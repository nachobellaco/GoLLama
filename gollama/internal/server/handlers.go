package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/memory"
	"github.com/usuario/gollama/internal/store"
)

type Server struct {
	cfg    *config.Config
	llama  *llama.Client
	store  *store.Store
	memory *memory.Store
	webFS  fs.FS
}

func New(cfg *config.Config, client *llama.Client, st *store.Store, mem *memory.Store, webFS fs.FS) http.Handler {
	s := &Server{
		cfg:    cfg,
		llama:  client,
		store:  st,
		memory: mem,
		webFS:  webFS,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/models", s.handleModels)
	mux.HandleFunc("GET /api/profiles", s.handleGetProfiles)
	mux.HandleFunc("POST /api/profile/reload", s.handleReloadEnv)
	mux.HandleFunc("POST /api/profile/reset", s.handleResetProfiles)
	mux.HandleFunc("GET /api/conversations", s.handleListConversations)
	mux.HandleFunc("DELETE /api/conversations/{id}", s.handleDeleteConversation)
	mux.HandleFunc("GET /api/memory", s.handleListMemory)
	mux.HandleFunc("POST /api/memory", s.handleSaveMemory)
	mux.HandleFunc("DELETE /api/memory/{id}", s.handleDeleteMemory)
	mux.HandleFunc("POST /api/chat", s.handleChat)

	if webFS != nil {
		mux.Handle("GET /", http.FileServerFS(webFS))
	}

	return withLogging(withCORS(mux))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	llamaErr := s.llama.Health(ctx)
	status := "ok"
	errText := ""
	if llamaErr != nil {
		status = "degraded"
		errText = llamaErr.Error()
	}
	active := s.cfg.ActiveProfile()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      status,
		"llama_url":   s.cfg.LlamaURL,
		"llama_error": errText,
		"memory_len":  len(s.memory.List()),
		"profile":     active.Name,
		"model":       active.Model,
		"env_loaded":  s.cfg.EnvLoaded,
	})
}

func (s *Server) handleGetProfiles(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"active":     s.cfg.Profile,
		"env_file":   s.cfg.EnvFile,
		"env_loaded": s.cfg.EnvLoaded,
		"profiles":   s.cfg.Profiles,
	})
}

func (s *Server) handleReloadEnv(w http.ResponseWriter, _ *http.Request) {
	if err := s.cfg.Reload(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active":     s.cfg.Profile,
		"env_loaded": s.cfg.EnvLoaded,
		"profiles":   s.cfg.Profiles,
	})
}

func (s *Server) handleResetProfiles(w http.ResponseWriter, _ *http.Request) {
	s.cfg.ResetToCharlaDefaults()
	writeJSON(w, http.StatusOK, map[string]any{
		"active":   s.cfg.Profile,
		"profiles": s.cfg.Profiles,
	})
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	models, err := s.llama.ListModels(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": models})
}

func (s *Server) handleListConversations(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"conversations": s.store.List()})
}

func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.store.Delete(id) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "conversación no encontrada"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleListMemory(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"entries": s.memory.List()})
}

func (s *Server) handleSaveMemory(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Context   string   `json:"contexto"`
		Error     string   `json:"error"`
		Solution  string   `json:"solucion"`
		Tags      []string `json:"etiquetas"`
		Confirmed bool     `json:"confirmed"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON inválido"})
		return
	}
	if !in.Confirmed {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "se requiere confirmación explícita del usuario (confirmed: true)"})
		return
	}
	saved, err := s.memory.Save(in.Context, in.Error, in.Solution, in.Tags)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handleDeleteMemory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.memory.Delete(id) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "regla no encontrada"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

type chatPayload struct {
	ConversationID string   `json:"conversation_id"`
	Profile        string   `json:"profile"`
	Message        string   `json:"message"`
	SystemPrompt   string   `json:"system_prompt"`
	Model          string   `json:"model"`
	Temperature    *float64 `json:"temperature"`
	TopP           *float64 `json:"top_p"`
	MaxTokens      *int     `json:"max_tokens"`
	RepeatPenalty  *float64 `json:"repeat_penalty"`
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var in chatPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON inválido"})
		return
	}
	in.Message = strings.TrimSpace(in.Message)
	if in.Message == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "el mensaje no puede estar vacío"})
		return
	}

	if in.Profile != "" {
		s.cfg.SetProfile(in.Profile)
	}
	active := s.cfg.ActiveProfile()

	conv := s.store.GetOrCreate(in.ConversationID, in.Message)
	_ = s.store.Append(conv.ID, llama.Message{Role: "user", Content: in.Message})

	sys := strings.TrimSpace(in.SystemPrompt)
	if sys == "" {
		sys = active.SystemText
	}
	sys += s.memory.FormatSystemBlock(in.Message, 8)

	msgs := make([]llama.Message, 0, len(conv.Messages)+1)
	msgs = append(msgs, llama.Message{Role: "system", Content: sys})
	msgs = append(msgs, conv.Messages...)

	model := strings.TrimSpace(in.Model)
	if model == "" {
		model = active.Model
	}
	temp := active.Temperature
	if in.Temperature != nil {
		temp = *in.Temperature
	}
	topP := active.TopP
	if in.TopP != nil {
		topP = *in.TopP
	}
	maxTokens := active.MaxTokens
	if in.MaxTokens != nil && *in.MaxTokens > 0 {
		maxTokens = *in.MaxTokens
	}
	repeatPenalty := active.RepeatPenalty
	if in.RepeatPenalty != nil {
		repeatPenalty = *in.RepeatPenalty
	}

	var tools []llama.Tool
	if active.EnableTools {
		tools = llama.MemoryTools()
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming no soportado"})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	writeSSE(w, map[string]any{"conversation_id": conv.ID, "profile": active.Name})
	flusher.Flush()

	req := llama.ChatRequest{
		Model:         model,
		Messages:      msgs,
		Tools:         tools,
		Stream:        true,
		Temperature:   temp,
		TopP:          topP,
		MaxTokens:     maxTokens,
		RepeatPenalty: repeatPenalty,
	}

	res, err := s.llama.ChatStream(r.Context(), req, func(delta string, _ llama.StreamChunk) error {
		writeSSE(w, map[string]any{"delta": delta})
		flusher.Flush()
		return nil
	})
	if err != nil {
		writeSSE(w, map[string]any{"error": err.Error()})
		flusher.Flush()
		return
	}

	for _, tc := range res.ToolCalls {
		if tc.Function.Name == "guardar_error" {
			var proposal map[string]any
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &proposal); err == nil {
				writeSSE(w, map[string]any{"pending_memory": proposal})
				flusher.Flush()
			}
		}
	}

	if res.Text != "" {
		_ = s.store.Append(conv.ID, llama.Message{Role: "assistant", Content: res.Text})
	}
	writeSSE(w, map[string]any{"done": true, "timings": res.Timings})
	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeSSE(w http.ResponseWriter, v any) {
	raw, _ := json.Marshal(v)
	fmt.Fprintf(w, "data: %s\n\n", raw)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s (%s)", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}
