import { GeneratedFile, GoProjectConfig } from '../types';
import memoryGoRaw from '../../gollama/internal/memory/memory.go?raw';
import clientGoRaw from '../../gollama/internal/llama/client.go?raw';
import mainGoRaw from '../../gollama/main.go?raw';
import configGoRaw from '../../gollama/internal/config/config.go?raw';
import dotenvGoRaw from '../../gollama/internal/config/dotenv.go?raw';
import envRaw from '../../gollama/.env?raw';
import envExampleRaw from '../../gollama/.env.example?raw';
import readmeRaw from '../../gollama/README.md?raw';
import websearchGoRaw from '../../gollama/internal/websearch/search.go?raw';
import sandboxGoRaw from '../../gollama/internal/sandbox/runner.go?raw';
import sandboxEnvGoRaw from '../../gollama/internal/sandbox/env.go?raw';
import sandboxAuditGoRaw from '../../gollama/internal/sandbox/audit.go?raw';
import truthStoreGoRaw from '../../gollama/internal/truth/store.go?raw';
import truthRelationsGoRaw from '../../gollama/internal/truth/relations.go?raw';
import plannerGoRaw from '../../gollama/internal/planner/plan.go?raw';
import tuiPkgGoRaw from '../../gollama/internal/tui/tui.go?raw';
import tuiKeysGoRaw from '../../gollama/internal/tui/keys.go?raw';
import tuiUnixGoRaw from '../../gollama/internal/tui/term_unix.go?raw';
import tuiWinGoRaw from '../../gollama/internal/tui/term_windows.go?raw';
import tuiEventLogGoRaw from '../../gollama/internal/tui/eventlog.go?raw';
import tuiSessionsGoRaw from '../../gollama/internal/tui/sessions.go?raw';
import tuiSandboxPanelGoRaw from '../../gollama/internal/tui/sandbox_panel.go?raw';
import tuiTruthPanelGoRaw from '../../gollama/internal/tui/truth_panel.go?raw';
import tuiLoopRepairGoRaw from '../../gollama/internal/tui/loop_repair.go?raw';
import tuiFeaturesGoRaw from '../../gollama/internal/tui/features.go?raw';

export const DEFAULT_GO_CONFIG: GoProjectConfig = {
  moduleName: 'github.com/usuario/gollama',
  mode: 'both',
  serverPort: 8081,
  llamaUrl: 'http://127.0.0.1:8080',
  modelPath: './models/qwen2.5-7b-instruct-q4_k_m.gguf',
  contextSize: 4096,
  gpuLayers: 35,
  threads: 8,
  batchSize: 512,
  enableStreaming: true,
  enablePersistence: true,
  enableCors: true,
  enableFlashAttn: true,
  enableMetricsLog: true,
  dataDir: './data',
};

export function buildLlamaServerCommand(config: GoProjectConfig): string {
  const parts = [
    'llama-server',
    `-m ${config.modelPath}`,
    `-c ${config.contextSize}`,
    `-ngl ${config.gpuLayers}`,
    `-t ${config.threads}`,
    `-b ${config.batchSize}`,
    '--host 127.0.0.1',
  ];

  let port = 8080;
  try {
    const parsed = new URL(config.llamaUrl);
    if (parsed.port) port = Number(parsed.port);
  } catch {
    port = 8080;
  }
  parts.push(`--port ${port}`);

  if (config.enableFlashAttn) {
    parts.push('--flash-attn');
  }
  return parts.join(' \\\n  ');
}

function generateGoMod(config: GoProjectConfig): string {
  return `module ${config.moduleName}

go 1.22
`;
}

function generateConfigGo(config: GoProjectConfig): string {
  return `package config

import (
\t"os"
\t"strconv"
)

// Config almacena los parámetros de ejecución de GoLlama.
type Config struct {
\tMode       string // "web", "cli" o "both"
\tServerAddr string // Dirección HTTP del servidor Go
\tLlamaURL   string // URL base de llama-server (compatible con OpenAI)
\tAPIKey     string // Opcional: clave Bearer si llama-server usa --api-key
\tDataDir    string // Directorio donde se guarda el historial JSON
\tSystemText string // Instrucción inicial del sistema
}

// Load lee las variables de entorno o aplica los valores por defecto.
func Load() Config {
\treturn Config{
\t\tMode:       envOr("GOLLAMA_MODE", "${config.mode}"),
\t\tServerAddr: envOr("GOLLAMA_ADDR", ":${config.serverPort}"),
\t\tLlamaURL:   envOr("LLAMA_URL", "${config.llamaUrl}"),
\t\tAPIKey:     os.Getenv("LLAMA_API_KEY"),
\t\tDataDir:    envOr("GOLLAMA_DATA_DIR", "${config.dataDir}"),
\t\tSystemText: envOr("GOLLAMA_SYSTEM", "Eres un asistente local útil y conciso. Responde en español."),
\t}
}

func envOr(key, fallback string) string {
\tif v := os.Getenv(key); v != "" {
\t\treturn v
\t}
\treturn fallback
}

// EnvInt ayuda a leer parámetros numéricos desde el entorno.
func EnvInt(key string, fallback int) int {
\tif v := os.Getenv(key); v != "" {
\t\tif n, err := strconv.Atoi(v); err == nil {
\t\t\treturn n
\t\t}
\t}
\treturn fallback
}
`;
}

function generateLlamaClientGo(config: GoProjectConfig): string {
  return `package llama

import (
\t"bufio"
\t"bytes"
\t"context"
\t"encoding/json"
\t"errors"
\t"fmt"
\t"io"
\t"net/http"
\t"strings"
\t"time"
)

// Message representa un turno de conversación compatible con OpenAI/llama.cpp.
type Message struct {
\tRole    string \`json:"role"\`
\tContent string \`json:"content"\`
}

// ChatRequest define el cuerpo enviado a /v1/chat/completions.
type ChatRequest struct {
\tModel         string    \`json:"model,omitempty"\`
\tMessages      []Message \`json:"messages"\`
\tStream        bool      \`json:"stream"\`
\tTemperature   float64   \`json:"temperature,omitempty"\`
\tTopP          float64   \`json:"top_p,omitempty"\`
\tMaxTokens     int       \`json:"max_tokens,omitempty"\`
\tRepeatPenalty float64   \`json:"repeat_penalty,omitempty"\`
}

// StreamChunk representa un fragmento SSE enviado por llama-server.
type StreamChunk struct {
\tID      string \`json:"id"\`
\tModel   string \`json:"model"\`
\tChoices []struct {
\t\tIndex int \`json:"index"\`
\t\tDelta struct {
\t\t\tRole    string \`json:"role"\`
\t\t\tContent string \`json:"content"\`
\t\t} \`json:"delta"\`
\t\tFinishReason *string \`json:"finish_reason"\`
\t} \`json:"choices"\`
\tTimings *Timings \`json:"timings,omitempty"\`
}

// Timings expone las métricas de inferencia propias de llama.cpp.
type Timings struct {
\tPredictedN         int     \`json:"predicted_n"\`
\tPredictedMS        float64 \`json:"predicted_ms"\`
\tPredictedPerSecond float64 \`json:"predicted_per_second"\`
\tPromptN            int     \`json:"prompt_n"\`
\tPromptMS           float64 \`json:"prompt_ms"\`
}

// ModelInfo representa un modelo reportado por /v1/models.
type ModelInfo struct {
\tID      string \`json:"id"\`
\tObject  string \`json:"object"\`
\tOwnedBy string \`json:"owned_by"\`
}

// Client se comunica por HTTP con una instancia local de llama-server.
type Client struct {
\tbaseURL string
\tapiKey  string
\thttp    *http.Client
}

// NewClient crea un cliente HTTP sin límite corto para permitir streaming largo.
func NewClient(baseURL, apiKey string) *Client {
\treturn &Client{
\t\tbaseURL: strings.TrimRight(baseURL, "/"),
\t\tapiKey:  apiKey,
\t\thttp: &http.Client{
\t\t\tTimeout: 0, // el tiempo límite se controla con context.Context
\t\t},
\t}
}

// Health comprueba que llama-server esté listo para recibir peticiones.
func (c *Client) Health(ctx context.Context) error {
\treq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/health", nil)
\tif err != nil {
\t\treturn err
\t}
\tc.applyAuth(req)

\tresp, err := c.http.Do(req)
\tif err != nil {
\t\treturn fmt.Errorf("no se pudo conectar a llama-server (%s): %w", c.baseURL, err)
\t}
\tdefer resp.Body.Close()

\tif resp.StatusCode >= 400 {
\t\treturn fmt.Errorf("llama-server respondió estado %d en /health", resp.StatusCode)
\t}
\treturn nil
}

// ListModels consulta los modelos disponibles en /v1/models.
func (c *Client) ListModels(ctx context.Context) ([]ModelInfo, error) {
\treq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/models", nil)
\tif err != nil {
\t\treturn nil, err
\t}
\tc.applyAuth(req)

\tresp, err := c.http.Do(req)
\tif err != nil {
\t\treturn nil, err
\t}
\tdefer resp.Body.Close()

\tif resp.StatusCode >= 400 {
\t\tbody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
\t\treturn nil, fmt.Errorf("error /v1/models (%d): %s", resp.StatusCode, string(body))
\t}

\tvar payload struct {
\t\tData []ModelInfo \`json:"data"\`
\t}
\tif err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
\t\treturn nil, err
\t}
\treturn payload.Data, nil
}

// Chat realiza una petición sin streaming y devuelve el texto completo.
func (c *Client) Chat(ctx context.Context, payload ChatRequest) (string, *Timings, error) {
\tpayload.Stream = false
\tvar b strings.Builder
\tvar lastTimings *Timings

\traw, err := json.Marshal(payload)
\tif err != nil {
\t\treturn "", nil, err
\t}
\treq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/chat/completions", bytes.NewReader(raw))
\tif err != nil {
\t\treturn "", nil, err
\t}
\treq.Header.Set("Content-Type", "application/json")
\tc.applyAuth(req)

\tresp, err := c.http.Do(req)
\tif err != nil {
\t\treturn "", nil, err
\t}
\tdefer resp.Body.Close()

\tif resp.StatusCode >= 400 {
\t\tmsg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
\t\treturn "", nil, fmt.Errorf("llama-server (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
\t}

\tvar result struct {
\t\tChoices []struct {
\t\t\tMessage Message \`json:"message"\`
\t\t} \`json:"choices"\`
\t\tTimings *Timings \`json:"timings,omitempty"\`
\t}
\tif err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
\t\treturn "", nil, err
\t}
\tif len(result.Choices) > 0 {
\t\tb.WriteString(result.Choices[0].Message.Content)
\t}
\tlastTimings = result.Timings
\treturn b.String(), lastTimings, nil
}

// ChatStream consume eventos SSE de llama-server y llama a onDelta por cada token.
func (c *Client) ChatStream(ctx context.Context, payload ChatRequest, onDelta func(text string, chunk StreamChunk) error) (string, *Timings, error) {
\tpayload.Stream = ${config.enableStreaming ? 'true' : 'false'}
\tif !payload.Stream {
\t\ttext, timings, err := c.Chat(ctx, payload)
\t\tif err != nil {
\t\t\treturn "", nil, err
\t\t}
\t\tif err := onDelta(text, StreamChunk{Timings: timings}); err != nil {
\t\t\treturn "", nil, err
\t\t}
\t\treturn text, timings, nil
\t}

\traw, err := json.Marshal(payload)
\tif err != nil {
\t\treturn "", nil, err
\t}

\treq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/chat/completions", bytes.NewReader(raw))
\tif err != nil {
\t\treturn "", nil, err
\t}
\treq.Header.Set("Content-Type", "application/json")
\treq.Header.Set("Accept", "text/event-stream")
\tc.applyAuth(req)

\tresp, err := c.http.Do(req)
\tif err != nil {
\t\treturn "", nil, err
\t}
\tdefer resp.Body.Close()

\tif resp.StatusCode >= 400 {
\t\tmsg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
\t\treturn "", nil, fmt.Errorf("llama-server (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
\t}

\tscanner := bufio.NewScanner(resp.Body)
\t// Ampliamos el búfer para respuestas largas con bloques JSON extensos.
\tscanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

\tvar full strings.Builder
\tvar timings *Timings
\tstart := time.Now()
\ttokens := 0

\tfor scanner.Scan() {
\t\tline := strings.TrimSpace(scanner.Text())
\t\tif line == "" || strings.HasPrefix(line, ":") {
\t\t\tcontinue
\t\t}
\t\tif !strings.HasPrefix(line, "data:") {
\t\t\tcontinue
\t\t}
\t\tdata := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
\t\tif data == "[DONE]" {
\t\t\tbreak
\t\t}

\t\tvar chunk StreamChunk
\t\tif err := json.Unmarshal([]byte(data), &chunk); err != nil {
\t\t\tcontinue
\t\t}
\t\tif chunk.Timings != nil {
\t\t\ttimings = chunk.Timings
\t\t}
\t\tif len(chunk.Choices) > 0 {
\t\t\tdelta := chunk.Choices[0].Delta.Content
\t\t\tif delta != "" {
\t\t\t\tfull.WriteString(delta)
\t\t\t\ttokens++
\t\t\t\tif err := onDelta(delta, chunk); err != nil {
\t\t\t\t\tif errors.Is(err, context.Canceled) {
\t\t\t\t\t\treturn full.String(), timings, err
\t\t\t\t\t}
\t\t\t\t\treturn full.String(), timings, err
\t\t\t\t}
\t\t\t}
\t\t}
\t}

\tif err := scanner.Err(); err != nil {
\t\treturn full.String(), timings, err
\t}

\tif timings == nil && tokens > 0 {
\t\telapsed := time.Since(start).Seconds()
\t\ttimings = &Timings{
\t\t\tPredictedN:         tokens,
\t\t\tPredictedMS:        elapsed * 1000,
\t\t\tPredictedPerSecond: float64(tokens) / max(elapsed, 0.001),
\t\t}
\t}
\treturn full.String(), timings, nil
}

func (c *Client) applyAuth(req *http.Request) {
\tif c.apiKey != "" {
\t\treq.Header.Set("Authorization", "Bearer "+c.apiKey)
\t}
}
`;
}

function generateStoreGo(config: GoProjectConfig): string {
  return `package store

import (
\t"encoding/json"
\t"fmt"
\t"os"
\t"path/filepath"
\t"sort"
\t"sync"
\t"time"

\t"${config.moduleName}/internal/llama"
)

// Conversation representa un hilo completo de chat.
type Conversation struct {
\tID        string          \`json:"id"\`
\tTitle     string          \`json:"title"\`
\tCreatedAt time.Time       \`json:"created_at"\`
\tUpdatedAt time.Time       \`json:"updated_at"\`
\tMessages  []llama.Message \`json:"messages"\`
}

// Store guarda conversaciones en memoria${config.enablePersistence ? ' y las persiste en disco en formato JSON' : ''}.
type Store struct {
\tmu          sync.RWMutex
\tfilePath    string
\tpersistDisk bool
\titems       map[string]*Conversation
}

// New crea el almacén de historial y carga datos previos si existen.
func New(dataDir string) (*Store, error) {
\ts := &Store{
\t\tfilePath:    filepath.Join(dataDir, "conversations.json"),
\t\tpersistDisk: ${config.enablePersistence ? 'true' : 'false'},
\t\titems:       make(map[string]*Conversation),
\t}
\tif s.persistDisk {
\t\tif err := os.MkdirAll(dataDir, 0o755); err != nil {
\t\t\treturn nil, err
\t\t}
\t\t_ = s.load()
\t}
\treturn s, nil
}

func (s *Store) List() []*Conversation {
\ts.mu.RLock()
\tdefer s.mu.RUnlock()

\tout := make([]*Conversation, 0, len(s.items))
\tfor _, c := range s.items {
\t\tcp := *c
\t\tcp.Messages = append([]llama.Message(nil), c.Messages...)
\t\tout = append(out, &cp)
\t}
\tsort.Slice(out, func(i, j int) bool {
\t\treturn out[i].UpdatedAt.After(out[j].UpdatedAt)
\t})
\treturn out
}

func (s *Store) GetOrCreate(id, firstPrompt string) *Conversation {
\ts.mu.Lock()
\tdefer s.mu.Unlock()

\tif id != "" {
\t\tif c, ok := s.items[id]; ok {
\t\t\treturn c
\t\t}
\t}
\tif id == "" {
\t\tid = fmt.Sprintf("conv-%d", time.Now().UnixNano())
\t}
\ttitle := firstPrompt
\tif len(title) > 48 {
\t\ttitle = title[:48] + "..."
\t}
\tif title == "" {
\t\ttitle = "Nueva conversación"
\t}
\tnow := time.Now()
\tc := &Conversation{
\t\tID:        id,
\t\tTitle:     title,
\t\tCreatedAt: now,
\t\tUpdatedAt: now,
\t\tMessages:  []llama.Message{},
\t}
\ts.items[id] = c
\t_ = s.saveLocked()
\treturn c
}

func (s *Store) Append(id string, msg llama.Message) error {
\ts.mu.Lock()
\tdefer s.mu.Unlock()

\tc, ok := s.items[id]
\tif !ok {
\t\treturn fmt.Errorf("conversación %s no encontrada", id)
\t}
\tc.Messages = append(c.Messages, msg)
\tc.UpdatedAt = time.Now()
\treturn s.saveLocked()
}

func (s *Store) Delete(id string) bool {
\ts.mu.Lock()
\tdefer s.mu.Unlock()

\tif _, ok := s.items[id]; !ok {
\t\treturn false
\t}
\tdelete(s.items, id)
\t_ = s.saveLocked()
\treturn true
}

func (s *Store) load() error {
\traw, err := os.ReadFile(s.filePath)
\tif err != nil {
\t\treturn err
\t}
\tvar list []*Conversation
\tif err := json.Unmarshal(raw, &list); err != nil {
\t\treturn err
\t}
\tfor _, c := range list {
\t\ts.items[c.ID] = c
\t}
\treturn nil
}

func (s *Store) saveLocked() error {
\tif !s.persistDisk {
\t\treturn nil
\t}
\tlist := make([]*Conversation, 0, len(s.items))
\tfor _, c := range s.items {
\t\tlist = append(list, c)
\t}
\traw, err := json.MarshalIndent(list, "", "  ")
\tif err != nil {
\t\treturn err
\t}
\ttmp := s.filePath + ".tmp"
\tif err := os.WriteFile(tmp, raw, 0o644); err != nil {
\t\treturn err
\t}
\treturn os.Rename(tmp, s.filePath)
}
`;
}

function generateServerHandlersGo(config: GoProjectConfig): string {
  return `package server

import (
\t"context"
\t"encoding/json"
\t"fmt"
\t"io/fs"
${config.enableMetricsLog ? '\t"log"\n' : ''}\t"net/http"
\t"strings"
\t"time"

\t"${config.moduleName}/internal/config"
\t"${config.moduleName}/internal/llama"
\t"${config.moduleName}/internal/store"
)

type Server struct {
\tcfg   config.Config
\tllama *llama.Client
\tstore *store.Store
\twebFS fs.FS
}

func New(cfg config.Config, client *llama.Client, st *store.Store, webFS fs.FS) http.Handler {
\ts := &Server{
\t\tcfg:   cfg,
\t\tllama: client,
\t\tstore: st,
\t\twebFS: webFS,
\t}

\tmux := http.NewServeMux()
\tmux.HandleFunc("GET /api/health", s.handleHealth)
\tmux.HandleFunc("GET /api/models", s.handleModels)
\tmux.HandleFunc("GET /api/conversations", s.handleListConversations)
\tmux.HandleFunc("DELETE /api/conversations/{id}", s.handleDeleteConversation)
\tmux.HandleFunc("POST /api/chat", s.handleChat)

\tif webFS != nil {
\t\tmux.Handle("GET /", http.FileServerFS(webFS))
\t}

\tvar handler http.Handler = mux
${config.enableCors ? '\thandler = withCORS(handler)\n' : ''}${config.enableMetricsLog ? '\thandler = withLogging(handler)\n' : ''}\treturn handler
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
\tctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
\tdefer cancel()

\tllamaErr := s.llama.Health(ctx)
\tstatus := "ok"
\terrText := ""
\tif llamaErr != nil {
\t\tstatus = "degraded"
\t\terrText = llamaErr.Error()
\t}
\twriteJSON(w, http.StatusOK, map[string]any{
\t\t"status":      status,
\t\t"llama_url":   s.cfg.LlamaURL,
\t\t"llama_error": errText,
\t})
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
\tctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
\tdefer cancel()

\tmodels, err := s.llama.ListModels(ctx)
\tif err != nil {
\t\twriteJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
\t\treturn
\t}
\twriteJSON(w, http.StatusOK, map[string]any{"data": models})
}

func (s *Server) handleListConversations(w http.ResponseWriter, _ *http.Request) {
\twriteJSON(w, http.StatusOK, map[string]any{"conversations": s.store.List()})
}

func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
\tid := r.PathValue("id")
\tif !s.store.Delete(id) {
\t\twriteJSON(w, http.StatusNotFound, map[string]string{"error": "conversación no encontrada"})
\t\treturn
\t}
\twriteJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

type chatPayload struct {
\tConversationID string  \`json:"conversation_id"\`
\tMessage        string  \`json:"message"\`
\tSystemPrompt   string  \`json:"system_prompt"\`
\tModel          string  \`json:"model"\`
\tTemperature    float64 \`json:"temperature"\`
\tTopP           float64 \`json:"top_p"\`
\tMaxTokens      int     \`json:"max_tokens"\`
\tRepeatPenalty  float64 \`json:"repeat_penalty"\`
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
\tvar in chatPayload
\tif err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
\t\twriteJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON inválido"})
\t\treturn
\t}
\tin.Message = strings.TrimSpace(in.Message)
\tif in.Message == "" {
\t\twriteJSON(w, http.StatusBadRequest, map[string]string{"error": "el mensaje no puede estar vacío"})
\t\treturn
\t}

\tconv := s.store.GetOrCreate(in.ConversationID, in.Message)
\t_ = s.store.Append(conv.ID, llama.Message{Role: "user", Content: in.Message})

\tsys := strings.TrimSpace(in.SystemPrompt)
\tif sys == "" {
\t\tsys = s.cfg.SystemText
\t}

\tmsgs := make([]llama.Message, 0, len(conv.Messages)+1)
\tmsgs = append(msgs, llama.Message{Role: "system", Content: sys})
\tmsgs = append(msgs, conv.Messages...)

\tflusher, ok := w.(http.Flusher)
\tif !ok {
\t\twriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming no soportado"})
\t\treturn
\t}

\tw.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
\tw.Header().Set("Cache-Control", "no-cache")
\tw.Header().Set("Connection", "keep-alive")
\twriteSSE(w, map[string]any{"conversation_id": conv.ID})
\tflusher.Flush()

\treq := llama.ChatRequest{
\t\tModel:         in.Model,
\t\tMessages:      msgs,
\t\tStream:        ${config.enableStreaming ? 'true' : 'false'},
\t\tTemperature:   in.Temperature,
\t\tTopP:          in.TopP,
\t\tMaxTokens:     in.MaxTokens,
\t\tRepeatPenalty: in.RepeatPenalty,
\t}

\treply, timings, err := s.llama.ChatStream(r.Context(), req, func(delta string, _ llama.StreamChunk) error {
\t\twriteSSE(w, map[string]any{"delta": delta})
\t\tflusher.Flush()
\t\treturn nil
\t})
\tif err != nil {
\t\twriteSSE(w, map[string]any{"error": err.Error()})
\t\tflusher.Flush()
\t\treturn
\t}

\t_ = s.store.Append(conv.ID, llama.Message{Role: "assistant", Content: reply})
\twriteSSE(w, map[string]any{"done": true, "timings": timings})
\tfmt.Fprint(w, "data: [DONE]\\n\\n")
\tflusher.Flush()
}

func writeJSON(w http.ResponseWriter, code int, v any) {
\tw.Header().Set("Content-Type", "application/json; charset=utf-8")
\tw.WriteHeader(code)
\t_ = json.NewEncoder(w).Encode(v)
}

func writeSSE(w http.ResponseWriter, v any) {
\traw, _ := json.Marshal(v)
\tfmt.Fprintf(w, "data: %s\\n\\n", raw)
}
${config.enableCors ? `
func withCORS(next http.Handler) http.Handler {
\treturn http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
\t\tw.Header().Set("Access-Control-Allow-Origin", "*")
\t\tw.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
\t\tw.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
\t\tif r.Method == http.MethodOptions {
\t\t\tw.WriteHeader(http.StatusNoContent)
\t\t\treturn
\t\t}
\t\tnext.ServeHTTP(w, r)
\t})
}
` : ''}${config.enableMetricsLog ? `
func withLogging(next http.Handler) http.Handler {
\treturn http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
\t\tstart := time.Now()
\t\tnext.ServeHTTP(w, r)
\t\tlog.Printf("%s %s (%s)", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
\t})
}
` : ''}`;
}

function generateCliTuiGo(config: GoProjectConfig): string {
  return `package cli

import (
\t"bufio"
\t"context"
\t"fmt"
\t"os"
\t"strings"
\t"time"

\t"${config.moduleName}/internal/config"
\t"${config.moduleName}/internal/llama"
)

// Run inicia una sesión de chat interactiva en terminal conectada a llama-server.
func Run(ctx context.Context, cfg config.Config, client *llama.Client) error {
\treader := bufio.NewReader(os.Stdin)
\tmessages := []llama.Message{
\t\t{Role: "system", Content: cfg.SystemText},
\t}

\tfmt.Printf("GoLlama CLI conectado a %s\\n", cfg.LlamaURL)
\tfmt.Println("Comandos: /reset, /models, /salir")
\tfmt.Println(strings.Repeat("-", 48))

\tfor {
\t\tfmt.Print("\\nTú > ")
\t\tline, err := reader.ReadString('\\n')
\t\tif err != nil {
\t\t\treturn nil
\t\t}
\t\tprompt := strings.TrimSpace(line)
\t\tif prompt == "" {
\t\t\tcontinue
\t\t}

\t\tswitch prompt {
\t\tcase "/salir", "/exit", "/quit":
\t\t\tfmt.Println("Sesión cerrada.")
\t\t\treturn nil
\t\tcase "/reset":
\t\t\tmessages = messages[:1]
\t\t\tfmt.Println("Historial reiniciado.")
\t\t\tcontinue
\t\tcase "/models":
\t\t\tmodels, err := client.ListModels(ctx)
\t\t\tif err != nil {
\t\t\t\tfmt.Printf("Error: %v\\n", err)
\t\t\t\tcontinue
\t\t\t}
\t\t\tfor _, m := range models {
\t\t\t\tfmt.Printf("- %s\\n", m.ID)
\t\t\t}
\t\t\tcontinue
\t\t}

\t\tmessages = append(messages, llama.Message{Role: "user", Content: prompt})
\t\tfmt.Print("IA > ")
\t\tstart := time.Now()

\t\treply, timings, err := client.ChatStream(ctx, llama.ChatRequest{
\t\t\tMessages:    messages,
\t\t\tStream:      ${config.enableStreaming ? 'true' : 'false'},
\t\t\tTemperature: 0.7,
\t\t\tTopP:        0.9,
\t\t\tMaxTokens:   1024,
\t\t}, func(delta string, _ llama.StreamChunk) error {
\t\t\tfmt.Print(delta)
\t\t\treturn nil
\t\t})
\t\tfmt.Println()

\t\tif err != nil {
\t\t\tfmt.Printf("Error de inferencia: %v\\n", err)
\t\t\tmessages = messages[:len(messages)-1]
\t\t\tcontinue
\t\t}

\t\tmessages = append(messages, llama.Message{Role: "assistant", Content: reply})
\t\tif timings != nil && timings.PredictedPerSecond > 0 {
\t\t\tfmt.Printf("[%d tokens · %.1f tok/s · %s]\\n",
\t\t\t\ttimings.PredictedN,
\t\t\t\ttimings.PredictedPerSecond,
\t\t\t\ttime.Since(start).Round(time.Millisecond),
\t\t\t)
\t\t}
\t}
}
`;
}

function generateMainGo(config: GoProjectConfig): string {
  const needsWeb = config.mode === 'web' || config.mode === 'both';
  const needsCli = config.mode === 'cli' || config.mode === 'both';

  return `package main

import (
\t"context"
${needsWeb ? '\t"embed"\n\t"errors"\n' : ''}\t"flag"
${needsWeb ? '\t"io/fs"\n' : ''}\t"log"
${needsWeb ? '\t"net/http"\n' : ''}\t"os"
\t"os/signal"
\t"syscall"
\t"time"

${needsCli ? `\t"${config.moduleName}/internal/cli"\n` : ''}\t"${config.moduleName}/internal/config"
\t"${config.moduleName}/internal/llama"
${needsWeb ? `\t"${config.moduleName}/internal/server"\n\t"${config.moduleName}/internal/store"\n` : ''})
${needsWeb ? `
//go:embed web/*
var embeddedWeb embed.FS
` : ''}
func main() {
\tcfg := config.Load()

\tflag.StringVar(&cfg.Mode, "mode", cfg.Mode, "Modo de ejecución: web, cli o both")
\tflag.StringVar(&cfg.ServerAddr, "addr", cfg.ServerAddr, "Dirección HTTP del servidor web")
\tflag.StringVar(&cfg.LlamaURL, "llama-url", cfg.LlamaURL, "URL base de llama-server")
\tflag.StringVar(&cfg.SystemText, "system", cfg.SystemText, "Prompt de sistema inicial")
\tflag.Parse()

\tctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
\tdefer stop()

\tclient := llama.NewClient(cfg.LlamaURL, cfg.APIKey)

\thealthCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
\tif err := client.Health(healthCtx); err != nil {
\t\tlog.Printf("Aviso: llama-server no responde aún en %s (%v)", cfg.LlamaURL, err)
\t} else {
\t\tlog.Printf("Conectado a llama-server en %s", cfg.LlamaURL)
\t}
\tcancel()

${needsWeb ? `\tst, err := store.New(cfg.DataDir)
\tif err != nil {
\t\tlog.Fatalf("no se pudo inicializar el almacenamiento: %v", err)
\t}
\twebFS, err := fs.Sub(embeddedWeb, "web")
\tif err != nil {
\t\tlog.Fatalf("no se pudo cargar web/: %v", err)
\t}
\thttpSrv := &http.Server{
\t\tAddr:              cfg.ServerAddr,
\t\tHandler:           server.New(cfg, client, st, webFS),
\t\tReadHeaderTimeout: 10 * time.Second,
\t}

\tif cfg.Mode == "web" || cfg.Mode == "both" {
\t\tgo func() {
\t\t\tlog.Printf("Interfaz web disponible en http://localhost%s", cfg.ServerAddr)
\t\t\tif err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
\t\t\t\tlog.Fatalf("error HTTP: %v", err)
\t\t\t}
\t\t}()
\t}
` : ''}${needsCli ? `
\tif cfg.Mode == "cli" || cfg.Mode == "both" {
\t\tif err := cli.Run(ctx, cfg, client); err != nil {
\t\t\tlog.Fatalf("error en CLI: %v", err)
\t\t}
\t\tstop()
\t}
` : ''}
\t<-ctx.Done()
${needsWeb ? `\tshutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
\tdefer shutdownCancel()
\t_ = httpSrv.Shutdown(shutdownCtx)
` : ''}\tlog.Println("GoLlama finalizado.")
}
`;
}

function generateEmbeddedWebHtml(): string {
  return `<!doctype html>
<html lang="es">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>GoLlama · Chat Local</title>
  <style>
    :root { color-scheme: dark; }
    * { box-sizing: border-box; }
    body { margin: 0; font-family: system-ui, -apple-system, sans-serif; background: #0d1117; color: #e6edf3; display: flex; flex-direction: column; height: 100vh; }
    header { padding: 14px 20px; border-bottom: 1px solid #21262d; display: flex; justify-content: space-between; align-items: center; }
    header h1 { margin: 0; font-size: 16px; font-weight: 600; }
    #status { font-size: 12px; color: #8b949e; }
    #messages { flex: 1; overflow-y: auto; padding: 20px; display: flex; flex-direction: column; gap: 14px; max-width: 820px; width: 100%; margin: 0 auto; }
    .msg { padding: 12px 16px; border-radius: 10px; line-height: 1.55; white-space: pre-wrap; max-width: 88%; }
    .user { align-self: flex-end; background: #1f6feb26; border: 1px solid #388bfd55; }
    .assistant { align-self: flex-start; background: #161b22; border: 1px solid #21262d; }
    form { border-top: 1px solid #21262d; padding: 14px 20px; display: flex; gap: 10px; max-width: 820px; width: 100%; margin: 0 auto; }
    input { flex: 1; background: #161b22; color: #e6edf3; border: 1px solid #30363d; border-radius: 8px; padding: 10px 14px; font-size: 14px; }
    button { background: #00add8; color: #05161c; font-weight: 600; border: 0; border-radius: 8px; padding: 10px 18px; cursor: pointer; }
  </style>
</head>
<body>
  <header>
    <h1>GoLlama</h1>
    <span id="status">Comprobando llama-server...</span>
  </header>
  <main id="messages"></main>
  <form id="form">
    <input id="input" placeholder="Escribe tu mensaje local..." autocomplete="off" />
    <button type="submit">Enviar</button>
  </form>
  <script>
    let convId = '';
    const messagesEl = document.getElementById('messages');
    const statusEl = document.getElementById('status');
    const form = document.getElementById('form');
    const input = document.getElementById('input');

    async function checkHealth() {
      try {
        const res = await fetch('/api/health');
        const data = await res.json();
        statusEl.textContent = data.status === 'ok' ? 'Conectado a ' + data.llama_url : 'llama-server desconectado';
      } catch { statusEl.textContent = 'Sin conexión con GoLlama'; }
    }
    checkHealth();

    function addMsg(role, text) {
      const div = document.createElement('div');
      div.className = 'msg ' + role;
      div.textContent = text;
      messagesEl.appendChild(div);
      messagesEl.scrollTop = messagesEl.scrollHeight;
      return div;
    }

    form.addEventListener('submit', async (e) => {
      e.preventDefault();
      const text = input.value.trim();
      if (!text) return;
      input.value = '';
      addMsg('user', text);
      const bot = addMsg('assistant', '');

      const res = await fetch('/api/chat', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ conversation_id: convId, message: text, temperature: 0.7 })
      });

      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buf = '';
      while (true) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += decoder.decode(value, { stream: true });
        const lines = buf.split('\\n');
        buf = lines.pop() || '';
        for (const line of lines) {
          if (!line.startsWith('data:')) continue;
          const payload = line.slice(5).trim();
          if (payload === '[DONE]') return;
          const evt = JSON.parse(payload);
          if (evt.conversation_id) convId = evt.conversation_id;
          if (evt.delta) bot.textContent += evt.delta;
          if (evt.error) bot.textContent += '\\n[Error] ' + evt.error;
          messagesEl.scrollTop = messagesEl.scrollHeight;
        }
      }
    });
  </script>
</body>
</html>
`;
}

function generateMakefile(config: GoProjectConfig): string {
  return `.PHONY: run build llama clean

BINARY := gollama

run:
\tgo run . -llama-url ${config.llamaUrl}

build:
\tgo build -trimpath -ldflags="-s -w" -o bin/$(BINARY) .

llama:
\t${buildLlamaServerCommand(config).replace(/\n/g, '\n\t')}

clean:
\trm -rf bin
`;
}

function generateDockerfile(config: GoProjectConfig): string {
  return `FROM golang:1.22-alpine AS builder
WORKDIR /app
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /gollama .

FROM alpine:3.20
WORKDIR /app
COPY --from=builder /gollama /usr/local/bin/gollama
ENV GOLLAMA_MODE=tui
ENV LLAMA_URL=http://host.docker.internal:8080
ENTRYPOINT ["gollama"]
`;
}

function generateReadme(config: GoProjectConfig): string {
  return `# GoLlama

Chat con IA local escrito en **Go 1.22+** (solo biblioteca estándar) conectado a **llama.cpp** (\`llama-server\`).

## Requisitos

- Go 1.22 o superior
- \`llama.cpp\` compilado o instalado (\`brew install llama.cpp\`, \`winget install ggml.llamacpp\`, o desde el código fuente)
- Un modelo en formato \`.gguf\` (por ejemplo Qwen2.5 7B Instruct Q4_K_M o Llama 3.2 3B Q4_K_M)

## 1. Inicia llama-server

\`\`\`bash
${buildLlamaServerCommand(config)}
\`\`\`

## 2. Ejecuta GoLlama

\`\`\`bash
# Modo configurado (${config.mode})
go run .

# O forzar solo terminal / solo servidor web
go run . -mode cli
go run . -mode web -addr :${config.serverPort}
\`\`\`

Abre \`http://localhost:${config.serverPort}\` en tu navegador.

## 3. Compilar binario

\`\`\`bash
make build
./bin/gollama
\`\`\`

## Variables de entorno

| Variable | Por defecto | Descripción |
| :--- | :--- | :--- |
| \`GOLLAMA_MODE\` | \`${config.mode}\` | \`web\`, \`cli\` o \`both\` |
| \`GOLLAMA_ADDR\` | \`:${config.serverPort}\` | Dirección del servidor HTTP |
| \`LLAMA_URL\` | \`${config.llamaUrl}\` | URL de \`llama-server\` |
| \`LLAMA_API_KEY\` | _(vacía)_ | Clave opcional si usas \`--api-key\` |
| \`GOLLAMA_DATA_DIR\` | \`${config.dataDir}\` | Carpeta para \`conversations.json\` |
`;
}

export function generateGoProject(
  config: GoProjectConfig,
  customFiles: Record<string, { content: string; description?: string }> = {}
): GeneratedFile[] {
  const baseFiles: GeneratedFile[] = [
    {
      path: 'go.mod',
      language: 'mod',
      description: 'Definición del módulo Go sin dependencias externas.',
      content: generateGoMod(config),
    },
    {
      path: 'main.go',
      language: 'go',
      description: 'Punto de entrada único para GoLlama TUI (Linux y Windows, sin modos CLI/Web).',
      content: mainGoRaw.replaceAll('github.com/usuario/gollama', config.moduleName),
    },
    {
      path: '.env',
      language: 'env',
      description: 'Ajustes de llama-server y perfiles independientes (charla, programador, agente).',
      content: envRaw
        .replace('GOLLAMA_MODE=both', 'GOLLAMA_MODE=tui')
        .replace('GOLLAMA_ADDR=:8081', `GOLLAMA_ADDR=:${config.serverPort}`)
        .replace('LLAMA_URL=http://127.0.0.1:8080', `LLAMA_URL=${config.llamaUrl}`),
    },
    {
      path: '.env.example',
      language: 'env',
      description: 'Plantilla de variables de entorno y perfiles para compartir en Git.',
      content: envExampleRaw,
    },
    {
      path: 'internal/config/dotenv.go',
      language: 'go',
      description: 'Cargador de archivos .env sin dependencias externas (con recarga en vivo).',
      content: dotenvGoRaw,
    },
    {
      path: 'internal/config/config.go',
      language: 'go',
      description: 'Perfiles charla, programador y agente cargados desde .env.',
      content: configGoRaw,
    },
    {
      path: 'internal/llama/client.go',
      language: 'go',
      description: 'Cliente HTTP + SSE para llama.cpp con tool calling (memoria y búsqueda/lectura web).',
      content: clientGoRaw,
    },
    {
      path: 'internal/websearch/search.go',
      language: 'go',
      description: 'Búsqueda web sin API key (DuckDuckGo HTML) y lector seguro de URLs públicas.',
      content: websearchGoRaw,
    },
    {
      path: 'internal/memory/memory.go',
      language: 'go',
      description: 'Memoria local de errores y hechos (data/errors_memory.json) con búsqueda semántica opcional vía nomic-embed-text.',
      content: memoryGoRaw,
    },
    {
      path: 'internal/sandbox/runner.go',
      language: 'go',
      description: 'Ejecutor seguro (sandbox) de scripts con validación de ruta, extensiones permitidas, timeout y límite de salida.',
      content: sandboxGoRaw,
    },
    {
      path: 'internal/sandbox/env.go',
      language: 'go',
      description: 'Gestión segura de entornos Python (.venv/pip), Go (go.mod/go get/tidy/vet/test/build) y JS/TS (npm) con validación y detección de librerías faltantes.',
      content: sandboxEnvGoRaw,
    },
    {
      path: 'internal/sandbox/audit.go',
      language: 'go',
      description: 'Analizador exhaustivo de salidas de pruebas/scripts que cuenta casos OK/FALLOS y detecta fallos ocultos incluso con exit=0.',
      content: sandboxAuditGoRaw,
    },
    {
      path: 'internal/truth/store.go',
      language: 'go',
      description: 'Memoria de Verdad en volúmenes SQLite de 5 MB (rotación automática, respaldo JSON, historia de ediciones, votos, fecha, éxitos y fallos).',
      content: truthStoreGoRaw,
    },
    {
      path: 'internal/truth/relations.go',
      language: 'go',
      description: 'Detección de duplicados y contradicciones, priorización de notas probadas/útiles por rol y exportación/importación en texto plano (.txt).',
      content: truthRelationsGoRaw,
    },
    {
      path: 'internal/planner/plan.go',
      language: 'go',
      description: 'Planificador persistente de tareas (data/current_plan.json) para /plan y /ejecutar en modo agente.',
      content: plannerGoRaw,
    },
    {
      path: 'internal/tui/tui.go',
      language: 'go',
      description: 'Interfaz TUI ligera en Go puro con botones clicables, atajos F1-F10, paneles y confirmación inline.',
      content: tuiPkgGoRaw.replaceAll('github.com/usuario/gollama', config.moduleName),
    },
    {
      path: 'internal/tui/keys.go',
      language: 'go',
      description: 'Decodificador ANSI/VT sin dependencias para teclas, F1-F10, flechas y ratón SGR.',
      content: tuiKeysGoRaw,
    },
    {
      path: 'internal/tui/term_unix.go',
      language: 'go',
      description: 'Control de terminal en modo raw, pantalla alternativa y ratón SGR para Linux/macOS.',
      content: tuiUnixGoRaw,
    },
    {
      path: 'internal/tui/term_windows.go',
      language: 'go',
      description: 'Control de consola VT y ratón SGR usando kernel32.dll sin dependencias para Windows.',
      content: tuiWinGoRaw,
    },
    {
      path: 'internal/tui/eventlog.go',
      language: 'go',
      description: 'Registro persistente de eventos (data/events.log) con búfer en memoria para el panel /log.',
      content: tuiEventLogGoRaw,
    },
    {
      path: 'internal/tui/sessions.go',
      language: 'go',
      description: 'Sesiones guardadas y reanudables (data/sessions/) con panel clicable.',
      content: tuiSessionsGoRaw.replaceAll('github.com/usuario/gollama', config.moduleName),
    },
    {
      path: 'internal/tui/sandbox_panel.go',
      language: 'go',
      description: 'Explorador de scripts en sandbox con revisión, mejora, vista diff, respaldo .bak y deshacer.',
      content: tuiSandboxPanelGoRaw.replaceAll('github.com/usuario/gollama', config.moduleName),
    },
    {
      path: 'internal/tui/truth_panel.go',
      language: 'go',
      description: 'Panel revisor/editor clicable de Memoria de Verdad (volúmenes de 5 MB, roles, búsqueda, edición) y comando /auditar.',
      content: tuiTruthPanelGoRaw.replaceAll('github.com/usuario/gollama', config.moduleName),
    },
    {
      path: 'internal/tui/loop_repair.go',
      language: 'go',
      description: 'Bucle guiado de reparación, instalación de paquetes con confirmación [S/N] y re-verificación en todos los lenguajes del sandbox.',
      content: tuiLoopRepairGoRaw.replaceAll('github.com/usuario/gollama', config.moduleName),
    },
    {
      path: 'internal/tui/features.go',
      language: 'go',
      description: 'Contadores CTX independientes M1/M2, compactación automática/manual, ajustes en vivo y prompts rápidos.',
      content: tuiFeaturesGoRaw.replaceAll('github.com/usuario/gollama', config.moduleName),
    },
  ];

  baseFiles.push(
    {
      path: 'Makefile',
      language: 'makefile',
      description: 'Atajos para iniciar llama-server, ejecutar y compilar el binario.',
      content: generateMakefile(config),
    },
    {
      path: 'Dockerfile',
      language: 'dockerfile',
      description: 'Imagen Docker multi-etapa con binario estático.',
      content: generateDockerfile(config),
    },
    {
      path: 'README.md',
      language: 'markdown',
      description: 'Guía rápida de .env, perfiles, memoria y ejecución.',
      content: readmeRaw,
    }
  );

  // Merge user/assistant overrides or added files
  const merged = baseFiles.map((f) => {
    const override = customFiles[f.path];
    if (!override) return f;
    return {
      ...f,
      content: override.content,
      description: override.description ?? f.description,
      custom: true,
    };
  });

  const existingPaths = new Set(baseFiles.map((f) => f.path));
  for (const [filePath, extra] of Object.entries(customFiles)) {
    if (!existingPaths.has(filePath)) {
      merged.push({
        path: filePath,
        language: filePath.endsWith('.go')
          ? 'go'
          : filePath.endsWith('.json')
            ? 'json'
            : filePath.endsWith('.html')
              ? 'html'
              : filePath.endsWith('.md')
                ? 'markdown'
                : 'go',
        description: extra.description ?? 'Archivo añadido con el asistente.',
        content: extra.content,
        custom: true,
      });
    }
  }

  return merged;
}
