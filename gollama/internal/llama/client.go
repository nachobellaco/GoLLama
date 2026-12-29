package llama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Message representa un turno de conversación compatible con OpenAI/llama.cpp.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest define el cuerpo enviado a /v1/chat/completions.
type ChatRequest struct {
	Model         string    `json:"model,omitempty"`
	Messages      []Message `json:"messages"`
	Stream        bool      `json:"stream"`
	Temperature   float64   `json:"temperature,omitempty"`
	TopP          float64   `json:"top_p,omitempty"`
	MaxTokens     int       `json:"max_tokens,omitempty"`
	RepeatPenalty float64   `json:"repeat_penalty,omitempty"`
}

// StreamChunk representa un fragmento SSE enviado por llama-server.
type StreamChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Timings *Timings `json:"timings,omitempty"`
}

// Timings expone las métricas de inferencia propias de llama.cpp.
type Timings struct {
	PredictedN         int     `json:"predicted_n"`
	PredictedMS        float64 `json:"predicted_ms"`
	PredictedPerSecond float64 `json:"predicted_per_second"`
	PromptN            int     `json:"prompt_n"`
	PromptMS           float64 `json:"prompt_ms"`
}

// ModelInfo representa un modelo reportado por /v1/models.
type ModelInfo struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by"`
}

// Client se comunica por HTTP con una instancia local de llama-server.
type Client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

// NewClient crea un cliente HTTP sin límite corto para permitir streaming largo.
func NewClient(baseURL, apiKey string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		http: &http.Client{
			Timeout: 0,
		},
	}
}

// Health comprueba que llama-server esté listo para recibir peticiones.
func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/health", nil)
	if err != nil {
		return err
	}
	c.applyAuth(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("no se pudo conectar a llama-server (%s): %w", c.baseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("llama-server respondió estado %d en /health", resp.StatusCode)
	}
	return nil
}

// ListModels consulta los modelos disponibles en /v1/models.
func (c *Client) ListModels(ctx context.Context) ([]ModelInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/models", nil)
	if err != nil {
		return nil, err
	}
	c.applyAuth(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("error /v1/models (%d): %s", resp.StatusCode, string(body))
	}

	var payload struct {
		Data []ModelInfo `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Data, nil
}

// ChatStream consume eventos SSE de llama-server y llama a onDelta por cada token.
func (c *Client) ChatStream(ctx context.Context, payload ChatRequest, onDelta func(text string, chunk StreamChunk) error) (string, *Timings, error) {
	payload.Stream = true

	raw, err := json.Marshal(payload)
	if err != nil {
		return "", nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	c.applyAuth(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", nil, fmt.Errorf("llama-server (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var full strings.Builder
	var timings *Timings
	start := time.Now()
	tokens := 0

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}

		var chunk StreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Timings != nil {
			timings = chunk.Timings
		}
		if len(chunk.Choices) > 0 {
			delta := chunk.Choices[0].Delta.Content
			if delta != "" {
				full.WriteString(delta)
				tokens++
				if err := onDelta(delta, chunk); err != nil {
					if errors.Is(err, context.Canceled) {
						return full.String(), timings, err
					}
					return full.String(), timings, err
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return full.String(), timings, err
	}

	if timings == nil && tokens > 0 {
		elapsed := time.Since(start).Seconds()
		timings = &Timings{
			PredictedN:         tokens,
			PredictedMS:        elapsed * 1000,
			PredictedPerSecond: float64(tokens) / max(elapsed, 0.001),
		}
	}
	return full.String(), timings, nil
}

func (c *Client) applyAuth(req *http.Request) {
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
}
