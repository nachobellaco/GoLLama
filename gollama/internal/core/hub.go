package core

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/memory"
	"github.com/usuario/gollama/internal/planner"
	"github.com/usuario/gollama/internal/truth"
	"github.com/usuario/gollama/internal/websearch"
)

// Hub exporta todas las conexiones y servicios centrales que las herramientas
// necesitan para funcionar sin depender de la interfaz (TUI).
type Hub struct {
	Config        *config.Config
	PrimaryClient *llama.Client
	CodeClient    *llama.Client
	EmbedClient   *llama.Client
	Memory        *memory.Store
	Truth         *truth.Store
	Planner       *planner.Store
}

// RefreshClients actualiza las referencias de clientes cuando cambia .env o se activa Multi-modelo.
func (h *Hub) RefreshClients(primary, code, embed *llama.Client) {
	if h == nil {
		return
	}
	h.PrimaryClient = primary
	h.CodeClient = code
	h.EmbedClient = embed
}

type hubEmbedAdapter struct {
	client *llama.Client
	model  string
}

func (e *hubEmbedAdapter) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	embedCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return e.client.Embed(embedCtx, e.model, texts)
}

// Embedder devuelve un adaptador semántico listo para memory.SearchSemantic si Embeddings está activo.
func (h *Hub) Embedder() memory.Embedder {
	if h == nil || h.Config == nil || !h.Config.EmbedEnabled || strings.TrimSpace(h.Config.EmbedURL) == "" || h.EmbedClient == nil {
		return nil
	}
	return &hubEmbedAdapter{client: h.EmbedClient, model: h.Config.EmbedModel}
}

// ClientForRole selecciona el cliente llama-server adecuado (M1/M2) con respaldo automático a M1.
func (h *Hub) ClientForRole(ctx context.Context, role string, onWarn func(string)) (*llama.Client, string, string) {
	if h == nil || h.Config == nil || h.PrimaryClient == nil {
		return nil, "", "M1"
	}
	targetURL := h.Config.ResolveProfileURL(role)
	if targetURL == h.PrimaryClient.BaseURL() {
		return h.PrimaryClient, targetURL, "M1"
	}
	candidate := h.CodeClient
	if candidate == nil || candidate.BaseURL() != targetURL {
		candidate = llama.NewClient(targetURL, h.Config.APIKey)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	err := candidate.Health(pingCtx)
	cancel()
	if err != nil {
		if onWarn != nil {
			onWarn("Multi-modelo: " + targetURL + " no responde; respaldo automático a M1 (" + h.PrimaryClient.BaseURL() + ")")
		}
		return h.PrimaryClient, h.PrimaryClient.BaseURL(), "M1"
	}
	return candidate, targetURL, "M2"
}

// FormatTruthBlock consulta la memoria de Verdad según el rol y las notas previas encontradas.
func (h *Hub) FormatTruthBlock(role, query, notesBlock string, limit int) string {
	if h == nil || h.Truth == nil {
		return ""
	}
	return h.Truth.FormatContextBlock(role, query, strings.TrimSpace(notesBlock) != "", limit)
}

// UIHost es el contrato que la interfaz exporta hacia las herramientas desacopladas.
// Permite registrar logs, eventos, consumo de tokens, confirmaciones [S/N], tareas en segundo plano,
// paneles, caché compartida de web y disparadores de UI sin acoplar ninguna herramienta a tui.go.
type UIHost interface {
	Log(level string, text string)
	LogEvent(tag string, detail string)
	AddTokens(slot string, tokens int)
	Confirm(ctx context.Context, title, body, yesLabel, noLabel string) bool
	RunAsync(label string, fn func(ctx context.Context)) bool
	SetStatus(text string)
	OpenPanel(name string)
	RefreshPanel(name string)
	TriggerUI(action, arg string)
	EffectiveBudget(slot string) int
	ActiveSlot() string
	LastSearchResults() []websearch.Result
	SetLastSearchResults(results []websearch.Result)
	LastWebPage() *websearch.PageContent
	SetLastWebPage(page *websearch.PageContent)
}

// CommandHelp describe un comando expuesto por un módulo para el menú de Ayuda.
type CommandHelp struct {
	Group   string
	Syntax  string
	Example string
	Summary string
}

// ToolModule define el contrato único que debe cumplir cualquier herramienta
// conectada al núcleo GoLlama.
type ToolModule interface {
	ID() string
	Title() string
	Group() string
	Description() string
	Commands() []CommandHelp
	LLMTools() []llama.Tool
	HandleCommand(ctx context.Context, host UIHost, hub *Hub, prompt string) (handled bool, err error)
	ExecuteToolCall(ctx context.Context, host UIHost, hub *Hub, call llama.ToolCall) (handled bool, output string, err error)
}

// PromptResult contiene el resultado de un módulo que preprocesa prompts antes de enviarlos al LLM.
type PromptResult struct {
	Matched      bool
	Abort        bool
	UserPrompt   string
	ForceNoTools bool
	Err          error
}

// PromptModule es una interfaz opcional para módulos que transforman prompts de chat
// (por ejemplo /buscar, /web <url>, detección directa de URLs o /archivo <ruta>).
type PromptModule interface {
	PreparePrompt(ctx context.Context, host UIHost, hub *Hub, prompt string, budget int) PromptResult
}

// ConfigAction describe el botón de configuración clicable que una herramienta expone en F3.
type ConfigAction struct {
	Label   string
	PanelID string
}

// ConfigurableModule es una interfaz opcional para módulos que ofrecen un menú clicable de configuración.
type ConfigurableModule interface {
	ConfigPanel() ConfigAction
}

// Registry almacena los módulos de herramientas conectados al núcleo.
// Agregar una herramienta nueva solo requiere registrarla aquí sin tocar core ni tui.
type Registry struct {
	mu      sync.RWMutex
	modules []ToolModule
	byID    map[string]ToolModule
}

// NewRegistry crea un registro vacío de módulos de herramientas.
func NewRegistry() *Registry {
	return &Registry{
		byID: make(map[string]ToolModule),
	}
}

// Register añade (o reemplaza por ID) un módulo de herramienta en el registro.
func (r *Registry) Register(mod ToolModule) {
	if r == nil || mod == nil || strings.TrimSpace(mod.ID()) == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id := mod.ID()
	if _, exists := r.byID[id]; exists {
		for i, existing := range r.modules {
			if existing.ID() == id {
				r.modules[i] = mod
				break
			}
		}
		r.byID[id] = mod
		return
	}
	r.byID[id] = mod
	r.modules = append(r.modules, mod)
}

// Modules devuelve una copia ordenada de los módulos registrados.
func (r *Registry) Modules() []ToolModule {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ToolModule, len(r.modules))
	copy(out, r.modules)
	return out
}

// AllHelp recopila la ayuda y ejemplos publicados por cada módulo registrado.
func (r *Registry) AllHelp() []CommandHelp {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []CommandHelp
	for _, mod := range r.modules {
		out = append(out, mod.Commands()...)
	}
	return out
}

// AllLLMTools recopila las definiciones de herramientas compatibles con llama-server.
func (r *Registry) AllLLMTools() []llama.Tool {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []llama.Tool
	for _, mod := range r.modules {
		out = append(out, mod.LLMTools()...)
	}
	return out
}

// DispatchCommand permite que cualquier módulo registrado intercepte y maneje su comando /.
func (r *Registry) DispatchCommand(ctx context.Context, host UIHost, hub *Hub, prompt string) (handled bool, err error) {
	if r == nil {
		return false, nil
	}
	mods := r.Modules()
	for _, mod := range mods {
		ok, callErr := mod.HandleCommand(ctx, host, hub, prompt)
		if ok {
			return true, callErr
		}
	}
	return false, nil
}

// DispatchToolCall delega una llamada tool_call del modelo al módulo que la declara.
func (r *Registry) DispatchToolCall(ctx context.Context, host UIHost, hub *Hub, call llama.ToolCall) (handled bool, output string, err error) {
	if r == nil {
		return false, "", nil
	}
	mods := r.Modules()
	for _, mod := range mods {
		ok, out, callErr := mod.ExecuteToolCall(ctx, host, hub, call)
		if ok {
			return true, out, callErr
		}
	}
	return false, "", nil
}

// PreparePrompt delega el preprocesamiento de prompts a módulos que implementan PromptModule.
func (r *Registry) PreparePrompt(ctx context.Context, host UIHost, hub *Hub, prompt string, budget int) PromptResult {
	if r == nil {
		return PromptResult{}
	}
	for _, mod := range r.Modules() {
		if pm, ok := mod.(PromptModule); ok {
			if res := pm.PreparePrompt(ctx, host, hub, prompt, budget); res.Matched {
				return res
			}
		}
	}
	return PromptResult{}
}

// ConfigPanelFor devuelve el botón de configuración exportado por un módulo si implementa ConfigurableModule.
func (r *Registry) ConfigPanelFor(id string) (ConfigAction, bool) {
	if r == nil {
		return ConfigAction{}, false
	}
	r.mu.RLock()
	mod, ok := r.byID[id]
	r.mu.RUnlock()
	if !ok {
		return ConfigAction{}, false
	}
	if cm, ok := mod.(ConfigurableModule); ok {
		action := cm.ConfigPanel()
		if strings.TrimSpace(action.PanelID) != "" {
			return action, true
		}
	}
	return ConfigAction{}, false
}
