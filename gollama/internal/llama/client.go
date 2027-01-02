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

// ToolFunction define una función invocable por el modelo (tool calling).
type ToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Tool declara una herramienta disponible en llama-server.
type Tool struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

// ToolCall representa una llamada de herramienta solicitada por el modelo.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Message representa un turno de conversación compatible con OpenAI/llama.cpp.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ChatRequest define el cuerpo enviado a /v1/chat/completions.
type ChatRequest struct {
	Model         string    `json:"model,omitempty"`
	Messages      []Message `json:"messages"`
	Tools         []Tool    `json:"tools,omitempty"`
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
			Role      string `json:"role"`
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Timings *Timings `json:"timings,omitempty"`
}

// StreamResult devuelve texto, métricas y posibles llamadas a herramientas acumuladas.
type StreamResult struct {
	Text      string
	Timings   *Timings
	ToolCalls []ToolCall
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

// MemoryTools declara las herramientas de memoria con confirmación antes de guardar.
func MemoryTools() []Tool {
	return []Tool{
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "guardar_error",
				Description: "Propone guardar un error técnico y su solución para no repetirlo. Siempre requiere confirmación explícita del usuario.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"contexto": map[string]any{"type": "string", "description": "Contexto breve del comando o archivo"},
						"error":    map[string]any{"type": "string", "description": "Mensaje de error concreto"},
						"solucion": map[string]any{"type": "string", "description": "Solución verificada o regla para evitarlo"},
						"etiquetas": map[string]any{
							"type":  "array",
							"items": map[string]any{"type": "string"},
						},
					},
					"required": []string{"error", "solucion"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "buscar_errores",
				Description: "Busca errores previos guardados en memoria antes de responder.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"consulta": map[string]any{"type": "string", "description": "Palabras clave del error o tema"},
					},
					"required": []string{"consulta"},
				},
			},
		},
	}
}

// WebTools declara las herramientas para buscar datos en la web o leer una URL indicada.
func WebTools() []Tool {
	return []Tool{
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "buscar_web",
				Description: "Busca información actualizada en internet usando palabras clave. Úsala solo cuando el usuario pida datos recientes, precios, noticias o verificar hechos externos.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"consulta": map[string]any{"type": "string", "description": "Términos de búsqueda claros y concretos"},
						"max_resultados": map[string]any{
							"type":        "integer",
							"description": "Cantidad máxima de resultados (1 a 8)",
						},
					},
					"required": []string{"consulta"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "leer_pagina",
				Description: "Descarga y extrae el texto principal de una URL pública http/https que indique el usuario o aparezca en una búsqueda.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"url": map[string]any{"type": "string", "description": "URL completa con http:// o https://"},
					},
					"required": []string{"url"},
				},
			},
		},
	}
}

// FileSearchTools declara las herramientas locales de archivos fuera del sandbox (buscar texto y comparar archivos).
func FileSearchTools() []Tool {
	return []Tool{
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "buscar_en_archivos",
				Description: "Busca un texto literal (sin distinguir mayúsculas) dentro de archivos locales y devuelve ruta:línea.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"consulta": map[string]any{
							"type":        "string",
							"description": "Texto o símbolo a buscar dentro de los archivos.",
						},
						"carpeta": map[string]any{
							"type":        "string",
							"description": "Carpeta raíz opcional (por defecto '.' o 'sandbox').",
						},
					},
					"required": []string{"consulta"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "comparar_archivos",
				Description: "Compara dos archivos locales fuera del sandbox (SHA-256, detección de binarios y diff unificado línea a línea).",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"archivo_a": map[string]any{
							"type":        "string",
							"description": "Ruta del primer archivo (original).",
						},
						"archivo_b": map[string]any{
							"type":        "string",
							"description": "Ruta del segundo archivo (modificado).",
						},
					},
					"required": []string{"archivo_a", "archivo_b"},
				},
			},
		},
	}
}

// EmailTools declara la herramienta para preparar o enviar correos SMTP con confirmación [S/N].
func EmailTools() []Tool {
	return []Tool{
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "preparar_correo",
				Description: "Prepara y propone enviar un correo electrónico SMTP (siempre pide confirmación explícita [S/N] al usuario antes de enviarlo).",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"para": map[string]any{
							"type":        "string",
							"description": "Dirección de correo del destinatario.",
						},
						"asunto": map[string]any{
							"type":        "string",
							"description": "Asunto del correo.",
						},
						"cuerpo": map[string]any{
							"type":        "string",
							"description": "Texto del mensaje en plano.",
						},
						"solo_borrador": map[string]any{
							"type":        "boolean",
							"description": "Si es true, guarda como borrador local sin enviar.",
						},
					},
					"required": []string{"para", "asunto", "cuerpo"},
				},
			},
		},
	}
}

// AvailableTools combina herramientas de memoria y web según el perfil activo.
func AvailableTools(enableMemory, enableWeb bool) []Tool {
	return ToolsFromAll(enableMemory, enableMemory, enableWeb, enableWeb, false, false)
}

// ToolsFromNames devuelve únicamente las herramientas activadas de memoria/web (compatibilidad).
func ToolsFromNames(saveError, searchMemory, webSearch, fetchURL bool) []Tool {
	return ToolsFromAll(saveError, searchMemory, webSearch, fetchURL, false, false)
}

// ToolsFromAll devuelve únicamente las herramientas activadas de forma individual (1 a 6) para ahorrar tokens.
func ToolsFromAll(saveError, searchMemory, webSearch, fetchURL, fileSearch, email bool) []Tool {
	var tools []Tool
	if saveError {
		tools = append(tools, MemoryTools()[0])
	}
	if searchMemory {
		tools = append(tools, MemoryTools()[1])
	}
	if webSearch {
		tools = append(tools, WebTools()[0])
	}
	if fetchURL {
		tools = append(tools, WebTools()[1])
	}
	if fileSearch {
		tools = append(tools, FileSearchTools()...)
	}
	if email {
		tools = append(tools, EmailTools()[0])
	}
	return tools
}

// EstimateToolTokens estima cuántos tokens ocupa la definición de herramientas en cada turno.
func EstimateToolTokens(tools []Tool) int {
	if len(tools) == 0 {
		return 0
	}
	raw, err := json.Marshal(tools)
	if err != nil {
		return 0
	}
	return max(1, (len(raw)+3)/4)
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

// BaseURL devuelve la URL configurada de esta instancia de llama-server.
func (c *Client) BaseURL() string {
	return c.baseURL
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

// ContextSize consulta /props en llama-server para detectar el tamaño real de contexto (n_ctx).
func (c *Client) ContextSize(ctx context.Context) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/props", nil)
	if err != nil {
		return 0, err
	}
	c.applyAuth(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("llama-server respondió estado %d en /props", resp.StatusCode)
	}

	var payload struct {
		DefaultGenerationSettings struct {
			NCtx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
		NCtx int `json:"n_ctx"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&payload); err != nil {
		return 0, err
	}
	if payload.DefaultGenerationSettings.NCtx > 0 {
		return payload.DefaultGenerationSettings.NCtx, nil
	}
	if payload.NCtx > 0 {
		return payload.NCtx, nil
	}
	return 0, fmt.Errorf("no se encontró n_ctx en /props")
}

// Embed solicita vectores de embeddings compatibles con OpenAI (/v1/embeddings), p. ej. nomic-embed-text.
func (c *Client) Embed(ctx context.Context, model string, texts []string) ([][]float64, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	body := map[string]any{
		"input": texts,
	}
	if strings.TrimSpace(model) != "" {
		body["model"] = strings.TrimSpace(model)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/embeddings", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	c.applyAuth(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("error consultando embeddings (%s): %w", c.baseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("embeddings (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	var payload struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8*1024*1024)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("respuesta inválida de /v1/embeddings: %w", err)
	}
	if len(payload.Data) != len(texts) {
		return nil, fmt.Errorf("embeddings devolvió %d vectores para %d textos", len(payload.Data), len(texts))
	}
	out := make([][]float64, len(texts))
	for i, item := range payload.Data {
		idx := item.Index
		if idx < 0 || idx >= len(out) {
			idx = i
		}
		out[idx] = item.Embedding
	}
	return out, nil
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

// ChatStream consume eventos SSE de llama-server y acumula tanto texto como tool_calls.
func (c *Client) ChatStream(ctx context.Context, payload ChatRequest, onDelta func(text string, chunk StreamChunk) error) (StreamResult, error) {
	payload.Stream = true

	raw, err := json.Marshal(payload)
	if err != nil {
		return StreamResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return StreamResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	c.applyAuth(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return StreamResult{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return StreamResult{}, fmt.Errorf("llama-server (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var full strings.Builder
	var timings *Timings
	toolMap := make(map[int]*ToolCall)
	maxIdx := -1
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
		if len(chunk.Choices) == 0 {
			continue
		}

		choice := chunk.Choices[0]
		if choice.Delta.Content != "" {
			full.WriteString(choice.Delta.Content)
			tokens++
			if err := onDelta(choice.Delta.Content, chunk); err != nil {
				if errors.Is(err, context.Canceled) {
					return StreamResult{Text: full.String(), Timings: timings}, err
				}
				return StreamResult{Text: full.String(), Timings: timings}, err
			}
		}

		for _, tc := range choice.Delta.ToolCalls {
			if tc.Index > maxIdx {
				maxIdx = tc.Index
			}
			entry, ok := toolMap[tc.Index]
			if !ok {
				entry = &ToolCall{Type: "function"}
				toolMap[tc.Index] = entry
			}
			if tc.ID != "" {
				entry.ID = tc.ID
			}
			if tc.Type != "" {
				entry.Type = tc.Type
			}
			if tc.Function.Name != "" {
				entry.Function.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				entry.Function.Arguments += tc.Function.Arguments
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return StreamResult{Text: full.String(), Timings: timings}, err
	}

	var calls []ToolCall
	for i := 0; i <= maxIdx; i++ {
		if tc, ok := toolMap[i]; ok {
			if tc.ID == "" {
				tc.ID = fmt.Sprintf("call-%d", i+1)
			}
			calls = append(calls, *tc)
		}
	}

	if timings == nil && tokens > 0 {
		elapsed := time.Since(start).Seconds()
		timings = &Timings{
			PredictedN:         tokens,
			PredictedMS:        elapsed * 1000,
			PredictedPerSecond: float64(tokens) / max(elapsed, 0.001),
		}
	}
	return StreamResult{
		Text:      full.String(),
		Timings:   timings,
		ToolCalls: calls,
	}, nil
}

func (c *Client) applyAuth(req *http.Request) {
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
}
