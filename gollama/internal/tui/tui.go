package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/memory"
	"github.com/usuario/gollama/internal/planner"
	"github.com/usuario/gollama/internal/sandbox"
	"github.com/usuario/gollama/internal/tools"
	"github.com/usuario/gollama/internal/truth"
	"github.com/usuario/gollama/internal/websearch"
)

const (
	// Paleta ANSI sobria y legible tanto en Linux como en Windows Terminal.
	ansiReset    = "\x1b[0m"
	ansiBold     = "\x1b[1m"
	ansiDim      = "\x1b[2m"
	ansiFgWhite  = "\x1b[97m"
	ansiFgMuted  = "\x1b[38;5;245m"
	ansiFgCyan   = "\x1b[38;5;81m"
	ansiFgGreen  = "\x1b[38;5;114m"
	ansiFgYellow = "\x1b[38;5;221m"
	ansiFgRed    = "\x1b[38;5;203m"
	ansiFgBlue   = "\x1b[38;5;111m"
	ansiBgHeader = "\x1b[48;5;236m"
	ansiBgBtn    = "\x1b[48;5;238m"
	ansiBgBtnAct = "\x1b[48;5;25m"
	ansiBgBtnYes = "\x1b[48;5;28m"
	ansiBgBtnNo  = "\x1b[48;5;88m"
	ansiBgPanel  = "\x1b[48;5;235m"
	ansiBgInput  = "\x1b[48;5;234m"
	ansiClearEOL = "\x1b[K"
)

type msgKind int

const (
	msgSystem msgKind = iota
	msgUser
	msgAssistant
	msgOK
	msgWarn
	msgError
)

type chatLine struct {
	kind   msgKind
	prefix string
	text   string
}

type overlayKind int

const (
	panelNone overlayKind = iota
	panelModels
	panelTools
	panelSandbox
	panelPlan
	panelMemory
	panelTruth
	panelSessions
	panelSettings
	panelLog
	panelThoughts
	panelHelp
)

type btnRect struct {
	x1     int // 1-indexed inclusive
	x2     int // 1-indexed inclusive
	y      int // 1-indexed row
	action string
}

type confirmRequest struct {
	title   string
	summary string
	yesText string
	noText  string
	replyCh chan bool
}

type truthChoiceRequest struct {
	title   string
	summary string
	oldID   string
	replyCh chan string
}

type saveErrorArgs struct {
	Context  string   `json:"contexto"`
	Error    string   `json:"error"`
	Solution string   `json:"solucion"`
	Tags     []string `json:"etiquetas"`
}

type searchErrorArgs struct {
	Query string `json:"consulta"`
}

type searchWebArgs struct {
	Query      string `json:"consulta"`
	MaxResults int    `json:"max_resultados"`
}

type fetchWebArgs struct {
	URL string `json:"url"`
}

type uiEventKind int

const (
	evLog uiEventKind = iota
	evStartStream
	evDelta
	evEndStream
	evStatus
	evConfirm
	evTruthChoice
	evDone
	evReloadPlan
	evRefreshTruth
	evSetHistory
	evSetSearchResults
	evSetWebPage
	evSetCtxBudget
	evSetCtxUsed
	evAddTokens
	evPortHealth
)

type portHealth struct {
	primary string
	code    string
	embed   string
}

type uiEvent struct {
	kind      uiEventKind
	msgKind   msgKind
	prefix    string
	text      string
	confirm     *confirmRequest
	truthChoice *truthChoiceRequest
	status      string
	history       []llama.Message
	searchResults []websearch.Result
	webPage       *websearch.PageContent
	tokens        int
	modelSlot string
	health    *portHealth
	err       error
}

type embedAdapter struct {
	client *llama.Client
	model  string
}

func (e *embedAdapter) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	embedCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return e.client.Embed(embedCtx, e.model, texts)
}

type modelRouter struct {
	primary *llama.Client
	code    *llama.Client
	embed   *llama.Client
	custom  map[string]*llama.Client
}

func newModelRouter(cfg *config.Config, initialPrimary *llama.Client) *modelRouter {
	r := &modelRouter{
		primary: initialPrimary,
		custom:  make(map[string]*llama.Client),
	}
	r.refresh(cfg)
	return r
}

func (r *modelRouter) refresh(cfg *config.Config) {
	r.primary = llama.NewClient(cfg.LlamaURL, cfg.APIKey)
	r.code = llama.NewClient(cfg.LlamaCodeURL, cfg.APIKey)
	r.embed = llama.NewClient(cfg.EmbedURL, cfg.APIKey)
	r.custom = make(map[string]*llama.Client)
	for name, p := range cfg.Profiles {
		if strings.TrimSpace(p.URL) != "" {
			r.custom[name] = llama.NewClient(p.URL, cfg.APIKey)
		}
	}
}

func (r *modelRouter) embedder(cfg *config.Config) memory.Embedder {
	if !cfg.EmbedEnabled || strings.TrimSpace(cfg.EmbedURL) == "" || r.embed == nil {
		return nil
	}
	return &embedAdapter{client: r.embed, model: cfg.EmbedModel}
}

func (r *modelRouter) forRole(ctx context.Context, cfg *config.Config, role string, logFn func(msgKind, string)) (*llama.Client, string) {
	c, url, _ := r.forRoleWithSlot(ctx, cfg, role, logFn)
	return c, url
}

func (r *modelRouter) forRoleWithSlot(ctx context.Context, cfg *config.Config, role string, logFn func(msgKind, string)) (*llama.Client, string, string) {
	targetURL := cfg.ResolveProfileURL(role)
	if targetURL == r.primary.BaseURL() {
		return r.primary, targetURL, "M1"
	}

	var candidate *llama.Client
	if c, ok := r.custom[role]; ok && c.BaseURL() == targetURL {
		candidate = c
	} else if r.code != nil && r.code.BaseURL() == targetURL {
		candidate = r.code
	} else {
		candidate = llama.NewClient(targetURL, cfg.APIKey)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	err := candidate.Health(pingCtx)
	cancel()
	if err != nil {
		if logFn != nil {
			logFn(msgWarn, fmt.Sprintf("Multi-modelo: %s no responde; respaldo automático a M1 (%s)", shortHostPort(targetURL), shortHostPort(r.primary.BaseURL())))
		}
		return r.primary, r.primary.BaseURL(), "M1"
	}
	return candidate, targetURL, "M2"
}

type app struct {
	ctx       context.Context
	cfg       *config.Config
	router    *modelRouter
	mem       *memory.Store
	truth     *truth.Store
	planStore *planner.Store
	hub       *core.Hub
	registry  *core.Registry

	width       int
	height      int
	messages    []chatLine
	history     []llama.Message
	inputRunes  []rune
	cursor      int
	cmdHistory  []string
	cmdHistIdx  int
	scrollLines   int // líneas desde el final (0 = pegado abajo)
	panelScroll   int // desplazamiento vertical dentro de paneles largos (Ayuda, Memoria, Plan)
	panel         overlayKind
	cachedPlan       *planner.Plan
	ctxM1            modelCTX // Modelo 1 general (LLAMA_URL) — independiente
	ctxM2            modelCTX // Modelo 2 código (LLAMA_CODE_URL) — independiente (no incluye nomic-embed)
	ctxBudget        int      // sincronizado con el modelo activo
	ctxUsed          int      // sincronizado con el modelo activo
	lastTurnTokens   int      // tokens drenados en la última iteración con el modelo
	sessionTokens    int      // total acumulado procesado en la sesión
	autoCompact        bool // compactar automáticamente al pasar del 75% del contexto
	compactPrompted    bool // evitar avisos repetidos seguidos
	pendingAutoCompact bool // disparar compactación justo al terminar el turno activo
	currentSessionID   string
	sandboxFiles       []sandbox.ScriptInfo
	selectedScript     string
	sandboxEnvMode     bool
	improvePromptMode  bool
	truthEntries       []truth.Entry
	truthStats         truth.Stats
	selectedTruthID    string
	truthQuery         string
	truthRoleFilter    string
	truthDateFilter    string
	truthKindFilter    string
	truthShowOld       bool
	truthVolumesView   bool
	truthHistoryView   bool
	truthHistoryItems  []truth.HistoryEntry
	truthInputMode     string
	health             portHealth
	lastSearchResults  []websearch.Result
	lastWebPage        *websearch.PageContent
	lastThought        string
	thoughtHistory     []string
	evLog              *eventLogger

	busy               bool
	busyStatus         string
	taskCancel         context.CancelFunc
	pendingConf        *confirmRequest
	pendingTruthChoice *truthChoiceRequest

	buttons  []btnRect
	uiCh     chan uiEvent
	inputCh  chan inputEvent
	quitting bool
}

// Run inicia la interfaz TUI ligera en Go puro (Linux y Windows, botones clicables y atajos F1-F10).
func Run(ctx context.Context, cfg *config.Config, client *llama.Client, mem *memory.Store) error {
	if !isInteractiveTTY() {
		return fmt.Errorf("GoLlama TUI requiere una terminal interactiva")
	}

	term, err := enterRawMode()
	if err != nil {
		return fmt.Errorf("no se pudo iniciar la TUI en modo raw: %w", err)
	}
	defer term.restore()
	defer func() {
		if r := recover(); r != nil {
			term.restore()
			panic(r)
		}
	}()

	planStore, planErr := planner.New(cfg.DataDir)
	truthStore, truthErr := truth.Open(cfg.DataDir)
	w, h := getTermSize()

	evLog := newEventLogger(cfg.DataDir)
	defer evLog.Close()

	initialBudget := readEnvCtxBudget()
	a := &app{
		ctx:             ctx,
		cfg:             cfg,
		router:          newModelRouter(cfg, client),
		mem:             mem,
		truth:           truthStore,
		planStore:       planStore,
		truthRoleFilter: "todos_filtro",
		truthDateFilter: "todas",
		truthKindFilter: "todos",
		truthShowOld:    true,
		width:           w,
		height:          h,
		cmdHistIdx:      -1,
		ctxM1:           modelCTX{budget: initialBudget},
		ctxM2:           modelCTX{budget: initialBudget},
		ctxBudget:       initialBudget,
		health:          portHealth{primary: "?", code: "?", embed: "?"},
		evLog:           evLog,
		uiCh:            make(chan uiEvent, 256),
		inputCh:         make(chan inputEvent, 256),
	}
	a.reloadPlan()
	a.refreshSandboxScripts()
	a.refreshTruthEntries()
	a.hub = &core.Hub{
		Config:        a.cfg,
		PrimaryClient: a.router.primary,
		CodeClient:    a.router.code,
		EmbedClient:   a.router.embed,
		Memory:        a.mem,
		Truth:         a.truth,
		Planner:       a.planStore,
	}
	a.registry = core.NewRegistry()
	tools.RegisterDefaults(a.registry)
	a.logEvent("APP_START", fmt.Sprintf("GoLlama TUI iniciado · perfil=%s · M1=%s · M2=%s · embed=%s · ctx=%d · verdad=%s · modulos=%d · log=%s",
		cfg.ActiveProfile().Name, cfg.LlamaURL, cfg.LlamaCodeURL, cfg.EmbedURL, a.ctxBudget, truthStore.Engine(), len(a.registry.Modules()), evLog.Path()))

	a.addLog(msgOK, fmt.Sprintf("GoLlama TUI listo (modo único) · M1: %s (%d tok) · Verdad: %s · log: %s", cfg.LlamaURL, a.ctxM1.effectiveBudget(), truthStore.Engine(), evLog.Path()))
	a.addLog(msgSystem, "Botones abajo: F2 3M · F4 Sandbox · F7 Memoria · Verdad (5MB) · Sesiones · Ajustes · Compactar · Log · Exportar.")
	if planErr != nil {
		a.logEvent("PLAN_WARN", planErr.Error())
		a.addLog(msgWarn, fmt.Sprintf("No se pudo inicializar data/current_plan.json: %v", planErr))
	}
	if truthErr != nil {
		a.logEvent("TRUTH_WARN", truthErr.Error())
		a.addLog(msgWarn, fmt.Sprintf("No se pudo inicializar Memoria de Verdad (data/verdad): %v", truthErr))
	}

	// checkPortsAsync comprueba salud de M1/M2/Embed y detecta n_ctx independiente de M1 y M2 (sin duplicar logs).
	a.checkPortsAsync()

	// Hilo dedicado para lectura de teclado y ratón (no bloquea el renderizado).
	go a.readInputLoop()

	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()

	a.render()

	for !a.quitting {
		select {
		case <-ctx.Done():
			a.cancelActiveTask()
			a.quitting = true

		case ev := <-a.inputCh:
			a.handleInput(ev)
			a.render()

		case uev := <-a.uiCh:
			a.handleUIEvent(uev)
			// Drenar ráfagas de tokens pendientes antes de redibujar para evitar parpadeo.
		drain:
			for {
				select {
				case next := <-a.uiCh:
					a.handleUIEvent(next)
				default:
					break drain
				}
			}
			a.render()

		case <-ticker.C:
			nw, nh := getTermSize()
			if nw != a.width || nh != a.height {
				a.width, a.height = nw, nh
				a.render()
			}
		}
	}

	a.cancelActiveTask()
	if len(a.messages) > 0 {
		_, _ = a.saveCurrentSession(true)
	}
	a.logEvent("APP_EXIT", fmt.Sprintf("Sesión cerrada · M1=%d/%d · M2=%d/%d · sesión_tok=%d", a.ctxM1.used, a.ctxM1.effectiveBudget(), a.ctxM2.used, a.ctxM2.effectiveBudget(), a.sessionTokens))
	return nil
}

func (a *app) readInputLoop() {
	buf := make([]byte, 4096)
	var pending []byte
	for {
		n, err := os.Stdin.Read(buf)
		if n > 0 {
			pending = append(pending, buf[:n]...)
			events, rest := parseInputChunk(pending)
			pending = append([]byte(nil), rest...)
			for _, ev := range events {
				select {
				case a.inputCh <- ev:
				case <-a.ctx.Done():
					return
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				select {
				case a.inputCh <- inputEvent{kind: keyCtrlC}:
				default:
				}
			}
			return
		}
	}
}

func (a *app) cancelActiveTask() {
	if a.pendingConf != nil {
		ch := a.pendingConf.replyCh
		a.pendingConf = nil
		select {
		case ch <- false:
		default:
		}
	}
	if a.pendingTruthChoice != nil {
		ch := a.pendingTruthChoice.replyCh
		a.pendingTruthChoice = nil
		select {
		case ch <- "cancel":
		default:
		}
	}
	if a.taskCancel != nil {
		a.taskCancel()
		a.taskCancel = nil
	}
}

func (a *app) addLog(kind msgKind, text string) {
	prefix := ""
	switch kind {
	case msgUser:
		prefix = "Tú > "
	case msgAssistant:
		prefix = "IA > "
	case msgOK:
		prefix = "OK · "
	case msgWarn:
		prefix = "Aviso · "
	case msgError:
		prefix = "Error · "
	case msgSystem:
		prefix = "· "
	}
	a.messages = append(a.messages, chatLine{kind: kind, prefix: prefix, text: text})
	if len(a.messages) > 500 {
		a.messages = a.messages[len(a.messages)-500:]
	}
	if a.scrollLines > 0 {
		// Mantener scroll quieto solo si el usuario subió manualmente.
		return
	}
}

func (a *app) appendStreamDelta(delta string) {
	if len(a.messages) > 0 && a.messages[len(a.messages)-1].kind == msgAssistant {
		a.messages[len(a.messages)-1].text += delta
		return
	}
	if a.busy {
		for i := len(a.messages) - 1; i >= 0 && i >= len(a.messages)-8; i-- {
			if a.messages[i].kind == msgAssistant {
				a.messages[i].text += delta
				return
			}
		}
	}
	a.messages = append(a.messages, chatLine{kind: msgAssistant, prefix: "IA > ", text: delta})
}

func (a *app) reloadPlan() {
	if a.planStore == nil {
		a.cachedPlan = nil
		return
	}
	p, err := a.planStore.Load()
	if err != nil {
		a.cachedPlan = nil
		return
	}
	a.cachedPlan = p
}

func (a *app) handleUIEvent(ev uiEvent) {
	switch ev.kind {
	case evLog:
		if ev.prefix != "" {
			a.messages = append(a.messages, chatLine{kind: ev.msgKind, prefix: ev.prefix, text: ev.text})
			if len(a.messages) > 500 {
				a.messages = a.messages[len(a.messages)-500:]
			}
		} else {
			a.addLog(ev.msgKind, ev.text)
		}
	case evStartStream:
		p := ev.prefix
		if p == "" {
			p = "IA > "
		}
		a.messages = append(a.messages, chatLine{kind: msgAssistant, prefix: p, text: ""})
		a.scrollLines = 0
	case evDelta:
		a.appendStreamDelta(ev.text)
		a.scrollLines = 0
	case evEndStream:
		if ev.text != "" {
			a.addLog(msgSystem, ev.text)
		}
	case evStatus:
		a.busyStatus = ev.status
	case evConfirm:
		a.panel = panelNone
		a.pendingConf = ev.confirm
		a.scrollLines = 0
	case evTruthChoice:
		a.pendingTruthChoice = ev.truthChoice
		a.scrollLines = 0
	case evSetHistory:
		a.history = ev.history
	case evSetSearchResults:
		a.lastSearchResults = append([]websearch.Result(nil), ev.searchResults...)
	case evSetWebPage:
		a.lastWebPage = ev.webPage
	case evSetCtxBudget:
		if ev.tokens > 0 {
			slot := ev.modelSlot
			if slot == "" {
				slot = "M1"
			}
			mc := a.ctxForSlot(slot)
			mc.serverBudget = ev.tokens
			if !mc.userAdjusted || mc.budget <= 0 || mc.budget > ev.tokens {
				mc.budget = ev.tokens
			}
			if slot == a.activeModelSlot() {
				a.ctxBudget = mc.effectiveBudget()
			}
			a.logEvent("CTX_BUDGET", fmt.Sprintf("slot=%s n_ctx=%d efectivo=%d tok", slot, ev.tokens, mc.effectiveBudget()))
		}
	case evSetCtxUsed:
		if ev.tokens >= 0 {
			slot := ev.modelSlot
			if slot == "" {
				slot = a.activeModelSlot()
			}
			mc := a.ctxForSlot(slot)
			delta := ev.tokens - mc.used
			if delta > 0 {
				mc.last = delta
				a.lastTurnTokens = delta
				a.sessionTokens += delta
			} else if ev.tokens > 0 {
				mc.last = ev.tokens
				a.lastTurnTokens = ev.tokens
			}
			mc.used = ev.tokens
			eff := mc.effectiveBudget()
			if slot == a.activeModelSlot() {
				a.ctxUsed = mc.used
				a.ctxBudget = eff
			}
			a.logEvent("CTX_DRAIN", fmt.Sprintf("slot=%s usados=%d restante=%d/%d delta=%+d", slot, mc.used, mc.remaining(), eff, delta))
			if mc.ratio() < 0.25 && len(a.history) >= 4 {
				if a.autoCompact {
					a.pendingAutoCompact = true
				} else if !a.compactPrompted {
					a.compactPrompted = true
					a.addLog(msgWarn, fmt.Sprintf("Contexto %s al %.0f%% usado. Pulsa [Compactar] o usa /compactar para liberar tokens.", slot, (1-mc.ratio())*100))
				}
			} else if mc.ratio() >= 0.40 {
				a.compactPrompted = false
			}
		}
	case evAddTokens:
		if ev.tokens > 0 {
			slot := ev.modelSlot
			if slot == "" {
				slot = a.activeModelSlot()
			}
			mc := a.ctxForSlot(slot)
			mc.used += ev.tokens
			mc.last = ev.tokens
			eff := mc.effectiveBudget()
			a.ctxUsed = mc.used
			a.ctxBudget = eff
			a.lastTurnTokens = ev.tokens
			a.sessionTokens += ev.tokens
			a.logEvent("CTX_DRAIN", fmt.Sprintf("slot=%s +%d tok -> usados=%d restante=%d/%d sesion=%d", slot, ev.tokens, mc.used, mc.remaining(), eff, a.sessionTokens))
		}
	case evPortHealth:
		if ev.health != nil {
			a.health = *ev.health
			a.logEvent("PORT_HEALTH", fmt.Sprintf("M1=%s M2=%s E=%s", ev.health.primary, ev.health.code, ev.health.embed))
		}
	case evReloadPlan:
		a.reloadPlan()
	case evRefreshTruth:
		a.refreshTruthEntries()
	case evDone:
		a.busy = false
		a.busyStatus = ""
		a.taskCancel = nil
		if ev.err != nil {
			a.pendingAutoCompact = false
			a.logEvent("ERROR", ev.err.Error())
			a.addLog(msgError, ev.err.Error())
		}
		a.reloadPlan()
		if a.pendingAutoCompact && len(a.history) >= 4 {
			a.pendingAutoCompact = false
			a.startCompactContext("auto 75%")
		}
	}
}

func (a *app) logEvent(category, detail string) {
	if a.evLog != nil {
		a.evLog.Log(category, detail)
	}
}

func (a *app) emit(ev uiEvent) {
	select {
	case a.uiCh <- ev:
	case <-a.ctx.Done():
	}
}

func (a *app) emitLog(kind msgKind, text string) {
	a.emit(uiEvent{kind: evLog, msgKind: kind, text: text})
}

func (a *app) handleInput(ev inputEvent) {
	// Si hay una decisión pendiente de duplicado/contradicción en Verdad, aceptar 1/2/3/Esc o clic.
	if a.pendingTruthChoice != nil {
		switch ev.kind {
		case keyRune:
			ch := strings.ToLower(string(ev.r))
			switch ch {
			case "1", "s", "y":
				a.resolveTruthChoice("replace")
				return
			case "2", "a":
				a.resolveTruthChoice("update")
				return
			case "3", "d":
				a.resolveTruthChoice("both")
				return
			case "n", "c":
				a.resolveTruthChoice("cancel")
				return
			}
		case keyEnter, keyEscape:
			a.resolveTruthChoice("cancel")
			return
		case keyMouseClick:
			if a.handleTruthChoiceMouseClick(ev.mouseX, ev.mouseY) {
				return
			}
		}
		return
	}
	// Si hay una confirmación pendiente, aceptar teclas rápidas s/n/Enter/Esc o clic en sus botones.
	if a.pendingConf != nil {
		switch ev.kind {
		case keyRune:
			ch := strings.ToLower(string(ev.r))
			if ch == "s" || ch == "y" {
				a.resolveConfirm(true)
				return
			}
			if ch == "n" {
				a.resolveConfirm(false)
				return
			}
		case keyEnter:
			// Por seguridad, Enter por defecto cancela ([s/N]).
			a.resolveConfirm(false)
			return
		case keyEscape:
			a.resolveConfirm(false)
			return
		case keyMouseClick:
			if a.handleConfirmMouseClick(ev.mouseX, ev.mouseY) {
				return
			}
		case keyCtrlC:
			a.resolveConfirm(false)
			a.cancelActiveTask()
			return
		case keyMouseWheelUp:
			a.scrollLines += 3
			return
		case keyMouseWheelDown:
			a.scrollLines = max(0, a.scrollLines-3)
			return
		case keyF10:
			a.resolveConfirm(false)
			a.quitting = true
			return
		}
		return
	}

	switch ev.kind {
	case keyCtrlC:
		if a.busy {
			a.cancelActiveTask()
			a.addLog(msgWarn, "Operación cancelada por Ctrl+C.")
		} else {
			a.quitting = true
		}
	case keyF1:
		a.executeAction("cycle_profile")
	case keyF2:
		a.executeAction("toggle_multi")
	case keyF3:
		a.executeAction("toggle_tools")
	case keyF4:
		a.executeAction("toggle_sandbox")
	case keyF5:
		a.executeAction("toggle_plan")
	case keyF6:
		a.executeAction("run_plan")
	case keyF7:
		a.executeAction("toggle_memory")
	case keyF8:
		a.executeAction("toggle_help")
	case keyF9:
		a.executeAction("clear_chat")
	case keyF10:
		a.quitting = true
	case keyEscape:
		if a.panel != panelNone {
			a.panel = panelNone
		} else if a.busy {
			a.cancelActiveTask()
			a.addLog(msgWarn, "Operación cancelada.")
		}
	case keyMouseWheelUp:
		if a.panel != panelNone {
			a.panelScroll = max(0, a.panelScroll-3)
		} else {
			a.scrollLines += 3
		}
	case keyMouseWheelDown:
		if a.panel != panelNone {
			a.panelScroll += 3
		} else {
			a.scrollLines = max(0, a.scrollLines-3)
		}
	case keyPageUp:
		step := max(4, a.height/2)
		if a.panel != panelNone {
			a.panelScroll = max(0, a.panelScroll-step)
		} else {
			a.scrollLines += step
		}
	case keyPageDown:
		step := max(4, a.height/2)
		if a.panel != panelNone {
			a.panelScroll += step
		} else {
			a.scrollLines = max(0, a.scrollLines-step)
		}
	case keyMouseClick:
		a.handleMouseClick(ev.mouseX, ev.mouseY)
	case keyCtrlL:
		a.executeAction("clear_chat")
	case keyCtrlU:
		a.inputRunes = nil
		a.cursor = 0
	case keyLeft:
		if a.cursor > 0 {
			a.cursor--
		}
	case keyRight:
		if a.cursor < len(a.inputRunes) {
			a.cursor++
		}
	case keyHome:
		a.cursor = 0
	case keyEnd:
		a.cursor = len(a.inputRunes)
	case keyUp:
		a.historyPrev()
	case keyDown:
		a.historyNext()
	case keyBackspace:
		if a.cursor > 0 {
			a.inputRunes = append(a.inputRunes[:a.cursor-1], a.inputRunes[a.cursor:]...)
			a.cursor--
		}
	case keyDelete:
		if a.cursor < len(a.inputRunes) {
			a.inputRunes = append(a.inputRunes[:a.cursor], a.inputRunes[a.cursor+1:]...)
		}
	case keyEnter:
		line := strings.TrimSpace(string(a.inputRunes))
		a.inputRunes = nil
		a.cursor = 0
		a.cmdHistIdx = -1
		if line != "" {
			a.cmdHistory = append(a.cmdHistory, line)
			if len(a.cmdHistory) > 100 {
				a.cmdHistory = a.cmdHistory[len(a.cmdHistory)-100:]
			}
			if a.handleTruthInputSubmit(line) {
				return
			}
			if a.panel == panelSandbox && a.improvePromptMode && a.selectedScript != "" && !strings.HasPrefix(line, "/") {
				a.startSandboxReviewOrImprove(a.selectedScript, true, line)
				return
			}
			a.handleSubmit(line)
		}
	case keyRune:
		// Atajos rápidos cuando el panel de herramientas está abierto y el input está vacío.
		if a.panel == panelTools && len(a.inputRunes) == 0 {
			switch ev.r {
			case '1', '2', '3', '4':
				a.toggleToolByIndex(string(ev.r))
				return
			case 't', 'T':
				a.cfg.SetAllTools(true)
				a.logEvent("TOOL_TOGGLE", "todas=ON")
				a.addLog(msgOK, "Todas las herramientas activadas.")
				return
			case 'n', 'N':
				a.cfg.SetAllTools(false)
				a.logEvent("TOOL_TOGGLE", "todas=OFF")
				a.addLog(msgOK, "Todas las herramientas desactivadas (máximo ahorro de tokens).")
				return
			}
		}
		if a.panel == panelModels && len(a.inputRunes) == 0 {
			switch ev.r {
			case '1':
				a.executeAction("models_all_toggle")
				return
			case 'a', 'A':
				a.executeAction("models_all_on")
				return
			case '2':
				a.executeAction("models_code_toggle")
				return
			case '3':
				a.executeAction("models_embed_toggle")
				return
			case 'd', 'D':
				a.executeAction("models_all_off")
				return
			case 'r', 'R':
				a.executeAction("models_check")
				return
			}
		}
		a.inputRunes = append(a.inputRunes[:a.cursor], append([]rune{ev.r}, a.inputRunes[a.cursor:]...)...)
		a.cursor++
	}
}

func (a *app) resolveConfirm(yes bool) {
	if a.pendingConf == nil {
		return
	}
	ch := a.pendingConf.replyCh
	a.pendingConf = nil
	select {
	case ch <- yes:
	default:
	}
}

func (a *app) handleMouseClick(x, y int) bool {
	for _, b := range a.buttons {
		if y == b.y && x >= b.x1 && x <= b.x2 {
			a.executeAction(b.action)
			return true
		}
	}
	return false
}

func (a *app) handleConfirmMouseClick(x, y int) bool {
	for _, b := range a.buttons {
		if y == b.y && x >= b.x1 && x <= b.x2 {
			if b.action == "confirm_yes" || b.action == "confirm_no" || b.action == "quit" {
				a.executeAction(b.action)
				return true
			}
		}
	}
	return false
}

func (a *app) handleTruthChoiceMouseClick(x, y int) bool {
	for _, b := range a.buttons {
		if y == b.y && x >= b.x1 && x <= b.x2 {
			switch b.action {
			case "truth_choice_replace", "truth_choice_update", "truth_choice_both", "truth_choice_cancel", "quit":
				a.executeAction(b.action)
				return true
			}
		}
	}
	return false
}

func (a *app) executeAction(action string) {
	switch action {
	case "confirm_yes":
		a.logEvent("CONFIRM_YES", "usuario confirmó operación")
		a.resolveConfirm(true)
	case "confirm_no":
		a.logEvent("CONFIRM_NO", "usuario canceló operación")
		a.resolveConfirm(false)
	case "cycle_profile":
		next := "charla"
		switch a.cfg.ActiveProfile().Name {
		case "charla":
			next = "programador"
		case "programador":
			next = "agente"
		case "agente":
			next = "charla"
		}
		a.cfg.SetProfile(next)
		a.logEvent("PROFILE_CHANGE", fmt.Sprintf("perfil=%s url=%s", next, a.cfg.ResolveProfileURL(next)))
		a.addLog(msgOK, fmt.Sprintf("Perfil cambiado a %s (%s)", a.cfg.ActiveProfile().Label, a.cfg.ResolveProfileURL(next)))
	case "toggle_multi":
		a.panelScroll = 0
		if a.panel == panelModels {
			a.panel = panelNone
		} else {
			a.panel = panelModels
			a.checkPortsAsync()
		}
	case "models_all_toggle":
		allOn := a.cfg.MultiModelEnabled && a.cfg.EmbedEnabled
		a.cfg.MultiModelEnabled = !allOn
		a.cfg.EmbedEnabled = !allOn
		state := "OFF (solo Modelo 1)"
		if !allOn {
			state = "ON (los 3 modelos activos: general + código + embeddings)"
		}
		a.logEvent("MODELS_3_SWITCH", "maestro="+state)
		a.addLog(msgOK, "Interruptor 3 modelos: "+state)
		a.checkPortsAsync()
	case "models_all_on":
		a.cfg.MultiModelEnabled = true
		a.cfg.EmbedEnabled = true
		a.logEvent("MODELS_3_SWITCH", "maestro=ON (los 3 modelos)")
		a.addLog(msgOK, "Los 3 modelos ACTIVADOS (general + código + nomic-embed-text).")
		a.checkPortsAsync()
	case "models_all_off":
		a.cfg.MultiModelEnabled = false
		a.cfg.EmbedEnabled = false
		a.logEvent("MODELS_3_SWITCH", "maestro=OFF (solo Modelo 1)")
		a.addLog(msgOK, "Multi-modelo y embeddings DESACTIVADOS (solo Modelo 1).")
		a.checkPortsAsync()
	case "models_code_toggle":
		a.cfg.MultiModelEnabled = !a.cfg.MultiModelEnabled
		st := "OFF"
		if a.cfg.MultiModelEnabled {
			st = "ON"
		}
		a.logEvent("MODELS_SWITCH", "codigo="+st+" url="+a.cfg.LlamaCodeURL)
		a.addLog(msgOK, fmt.Sprintf("Modelo 2 (código %s): %s", shortHostPort(a.cfg.LlamaCodeURL), st))
		a.checkPortsAsync()
	case "models_embed_toggle":
		a.cfg.EmbedEnabled = !a.cfg.EmbedEnabled
		st := "OFF"
		if a.cfg.EmbedEnabled {
			st = "ON"
		}
		a.logEvent("MODELS_SWITCH", "embed="+st+" url="+a.cfg.EmbedURL)
		a.addLog(msgOK, fmt.Sprintf("Modelo 3 (nomic-embed-text %s): %s", shortHostPort(a.cfg.EmbedURL), st))
		a.checkPortsAsync()
	case "models_check":
		a.checkPortsAsync()
	case "toggle_tools":
		a.panelScroll = 0
		if a.panel == panelTools {
			a.panel = panelNone
		} else {
			a.panel = panelTools
		}
	case "tool_1":
		a.toggleToolByIndex("1")
	case "tool_2":
		a.toggleToolByIndex("2")
	case "tool_3":
		a.toggleToolByIndex("3")
	case "tool_4":
		a.toggleToolByIndex("4")
	case "tools_all_on":
		a.cfg.SetAllTools(true)
		a.logEvent("TOOL_TOGGLE", "todas=ON")
		a.addLog(msgOK, "Todas las herramientas activadas.")
	case "tools_all_off":
		a.cfg.SetAllTools(false)
		a.logEvent("TOOL_TOGGLE", "todas=OFF")
		a.addLog(msgOK, "Todas las herramientas desactivadas.")
	case "toggle_sandbox":
		a.panelScroll = 0
		a.refreshSandboxScripts()
		if a.panel == panelSandbox {
			a.panel = panelNone
		} else {
			a.panel = panelSandbox
		}
	case "sandbox_toggle_switch":
		if a.cfg.SandboxEnabled {
			a.cfg.SandboxEnabled = false
			a.logEvent("SANDBOX_TOGGLE", "OFF")
			a.addLog(msgOK, "Sandbox DESACTIVADO.")
		} else {
			resolved, err := sandbox.ResolveSafeRoot(a.cfg.SandboxDir)
			if err != nil {
				a.logEvent("SANDBOX_ERROR", err.Error())
				a.addLog(msgError, fmt.Sprintf("No se pudo activar sandbox: %v", err))
				return
			}
			a.cfg.SandboxDir = resolved
			a.cfg.SandboxEnabled = true
			a.refreshSandboxScripts()
			a.logEvent("SANDBOX_TOGGLE", "ON dir="+resolved)
			a.addLog(msgOK, fmt.Sprintf("Sandbox ACTIVADO en %s", resolved))
		}
	case "sandbox_refresh":
		a.refreshSandboxScripts()
	case "sandbox_mode_files":
		a.sandboxEnvMode = false
		a.improvePromptMode = false
		a.refreshSandboxScripts()
	case "sandbox_mode_env":
		a.sandboxEnvMode = true
		a.improvePromptMode = false
	case "env_py_venv":
		a.startSandboxEnvAction("py", "venv", "")
	case "env_py_list":
		a.startSandboxEnvAction("py", "list", "")
	case "env_py_freeze":
		a.startSandboxEnvAction("py", "freeze", "")
	case "env_py_install_input":
		pkg := strings.TrimSpace(string(a.inputRunes))
		if pkg == "" {
			a.addLog(msgWarn, "Escribe el paquete Python en la barra inferior (ej: colorama) y pulsa [pip install texto], o usa /sandbox py install <pkg>.")
			a.panel = panelNone
			return
		}
		a.inputRunes = nil
		a.cursor = 0
		a.startSandboxEnvAction("py", "install", pkg)
	case "env_go_init":
		mod := strings.TrimSpace(string(a.inputRunes))
		a.inputRunes = nil
		a.cursor = 0
		a.startSandboxEnvAction("go", "init", mod)
	case "env_go_get_input":
		pkg := strings.TrimSpace(string(a.inputRunes))
		if pkg == "" {
			a.addLog(msgWarn, "Escribe el módulo Go en la barra inferior (ej: github.com/fatih/color) y pulsa [go get texto], o usa /sandbox go get <mod>.")
			a.panel = panelNone
			return
		}
		a.inputRunes = nil
		a.cursor = 0
		a.startSandboxEnvAction("go", "get", pkg)
	case "env_go_tidy":
		a.startSandboxEnvAction("go", "tidy", "")
	case "env_go_vet":
		a.startSandboxEnvAction("go", "vet", "")
	case "env_go_test":
		a.startSandboxEnvAction("go", "test", "")
	case "env_go_build":
		a.startSandboxEnvAction("go", "build", "")
	case "toggle_sessions":
		a.panelScroll = 0
		if a.panel == panelSessions {
			a.panel = panelNone
		} else {
			a.panel = panelSessions
		}
	case "session_save":
		if _, err := a.saveCurrentSession(false); err != nil {
			a.addLog(msgError, fmt.Sprintf("No se pudo guardar la sesión: %v", err))
		}
	case "session_new":
		if len(a.messages) > 0 {
			_, _ = a.saveCurrentSession(true)
		}
		a.currentSessionID = ""
		a.history = nil
		a.messages = nil
		a.ctxM1.used = 0
		a.ctxM2.used = 0
		a.ctxUsed = 0
		a.lastTurnTokens = 0
		a.compactPrompted = false
		a.panel = panelNone
		a.addLog(msgOK, "Nueva sesión iniciada (la anterior quedó guardada en data/sessions/).")
	case "toggle_settings":
		a.panelScroll = 0
		if a.panel == panelSettings {
			a.panel = panelNone
		} else {
			a.panel = panelSettings
		}
	case "compact_now":
		a.panel = panelNone
		a.startCompactContext("manual")
	case "toggle_plan":
		a.panelScroll = 0
		a.reloadPlan()
		if a.panel == panelPlan {
			a.panel = panelNone
		} else {
			a.panel = panelPlan
		}
	case "run_plan":
		if a.busy {
			a.addLog(msgWarn, "Ya hay una tarea en ejecución. Pulsa Ctrl+C para detenerla.")
			return
		}
		a.panel = panelNone
		a.startExecutionLoop("")
	case "toggle_memory":
		a.panelScroll = 0
		if a.panel == panelMemory {
			a.panel = panelNone
		} else {
			a.panel = panelMemory
		}
	case "toggle_log":
		a.panelScroll = 0
		if a.panel == panelLog {
			a.panel = panelNone
		} else {
			a.panel = panelLog
		}
	case "toggle_thoughts":
		a.panelScroll = 0
		if a.panel == panelThoughts {
			a.panel = panelNone
		} else {
			a.panel = panelThoughts
		}
	case "log_clear":
		if a.evLog != nil {
			if err := a.evLog.Clear(); err != nil {
				a.addLog(msgError, fmt.Sprintf("No se pudo limpiar el log: %v", err))
				return
			}
		}
		a.logEvent("LOG_CLEAR", "registro limpiado por el usuario")
		a.addLog(msgOK, "Log de eventos limpiado.")
	case "export_chat":
		a.exportChat()
	case "toggle_help":
		a.panelScroll = 0
		if a.panel == panelHelp {
			a.panel = panelNone
		} else {
			a.panel = panelHelp
		}
	case "close_panel":
		a.panel = panelNone
		a.panelScroll = 0
	case "clear_chat":
		if len(a.messages) > 0 {
			_, _ = a.saveCurrentSession(true)
		}
		a.currentSessionID = ""
		a.history = nil
		a.messages = nil
		a.scrollLines = 0
		a.ctxM1.used = 0
		a.ctxM2.used = 0
		a.ctxUsed = 0
		a.lastTurnTokens = 0
		a.compactPrompted = false
		a.logEvent("CTX_RESET", fmt.Sprintf("vista y contexto reiniciados (M1=%d M2=%d)", a.ctxM1.effectiveBudget(), a.ctxM2.effectiveBudget()))
		a.addLog(msgSystem, fmt.Sprintf("Vista reiniciada (guardada en Sesiones) · M1:%d/%d · M2:%d/%d tok.", a.ctxM1.effectiveBudget(), a.ctxM1.effectiveBudget(), a.ctxM2.effectiveBudget(), a.ctxM2.effectiveBudget()))
	case "quit":
		a.quitting = true
	default:
		switch {
		case strings.HasPrefix(action, "sb_select:"):
			a.selectedScript = strings.TrimPrefix(action, "sb_select:")
		case strings.HasPrefix(action, "sb_run:"):
			script := strings.TrimPrefix(action, "sb_run:")
			if !a.cfg.SandboxEnabled {
				a.executeAction("sandbox_toggle_switch")
			}
			a.panel = panelNone
			a.startExecutionLoop(script)
		case strings.HasPrefix(action, "sb_review:"):
			instr := strings.TrimSpace(string(a.inputRunes))
			if instr != "" {
				a.inputRunes = nil
				a.cursor = 0
			}
			a.startSandboxReviewOrImprove(strings.TrimPrefix(action, "sb_review:"), false, instr)
		case strings.HasPrefix(action, "sb_improve:"):
			target := strings.TrimPrefix(action, "sb_improve:")
			a.selectedScript = target
			instr := strings.TrimSpace(string(a.inputRunes))
			if instr != "" {
				a.inputRunes = nil
				a.cursor = 0
				a.startSandboxReviewOrImprove(target, true, instr)
				return
			}
			a.improvePromptMode = true
			a.sandboxEnvMode = false
		case strings.HasPrefix(action, "imp_preset:"):
			preset := strings.TrimPrefix(action, "imp_preset:")
			instr := ""
			switch preset {
			case "errors":
				instr = "Añade validación estricta de entradas, manejo claro de errores y evita fallos en casos borde."
			case "cli":
				instr = "Añade un menú interactivo en consola limpio con bucle para repetir operaciones y opción de salir."
			case "tests":
				instr = "Añade una función de autopruebas básicas que valide casos normales y de error sin romper el flujo principal."
			case "opt":
				instr = "Modulariza en funciones claras, elimina código duplicado y mejora legibilidad y rendimiento."
			case "libs":
				instr = "Si mejora realmente el script, propón e importa la librería estándar o externa más adecuada (indicando la línea LIBRERIAS: py:paquete o go:modulo)."
			}
			a.startSandboxReviewOrImprove(a.selectedScript, true, instr)
		case strings.HasPrefix(action, "sb_view:"):
			a.handleSandboxView(strings.TrimPrefix(action, "sb_view:"))
		case strings.HasPrefix(action, "sb_undo:"):
			a.handleSandboxUndo(strings.TrimPrefix(action, "sb_undo:"))
		case strings.HasPrefix(action, "session_load:"):
			if err := a.loadSavedSession(strings.TrimPrefix(action, "session_load:")); err != nil {
				a.addLog(msgError, fmt.Sprintf("No se pudo abrir sesión: %v", err))
			}
		case strings.HasPrefix(action, "session_del:"):
			if err := a.deleteSavedSession(strings.TrimPrefix(action, "session_del:")); err != nil {
				a.addLog(msgError, fmt.Sprintf("No se pudo borrar sesión: %v", err))
			}
		case strings.HasPrefix(action, "quick:"):
			a.runQuickPrompt(strings.TrimPrefix(action, "quick:"))
		default:
			if !a.handleTruthAction(action) {
				a.adjustSetting(action)
			}
		}
	}
}

func (a *app) toggleToolByIndex(idx string) {
	p := a.cfg.ActiveProfile()
	var current bool
	switch idx {
	case "1":
		current = p.Tools.SaveError
	case "2":
		current = p.Tools.SearchMemory
	case "3":
		current = p.Tools.WebSearch
	case "4":
		current = p.Tools.FetchURL
	default:
		return
	}
	a.cfg.SetTool(idx, !current)
	state := "OFF"
	if !current {
		state = "ON"
	}
	a.logEvent("TOOL_TOGGLE", fmt.Sprintf("idx=%s estado=%s", idx, state))
}

func (a *app) historyPrev() {
	if len(a.cmdHistory) == 0 {
		return
	}
	if a.cmdHistIdx == -1 {
		a.cmdHistIdx = len(a.cmdHistory) - 1
	} else if a.cmdHistIdx > 0 {
		a.cmdHistIdx--
	}
	a.inputRunes = []rune(a.cmdHistory[a.cmdHistIdx])
	a.cursor = len(a.inputRunes)
}

func (a *app) historyNext() {
	if a.cmdHistIdx == -1 {
		return
	}
	if a.cmdHistIdx < len(a.cmdHistory)-1 {
		a.cmdHistIdx++
		a.inputRunes = []rune(a.cmdHistory[a.cmdHistIdx])
	} else {
		a.cmdHistIdx = -1
		a.inputRunes = nil
	}
	a.cursor = len(a.inputRunes)
}

func (a *app) handleSubmit(prompt string) {
	switch {
	case prompt == "/salir" || prompt == "/exit" || prompt == "/quit":
		a.quitting = true
		return

	case prompt == "/ayuda" || prompt == "/help" || prompt == "/comandos" || prompt == "/?":
		a.panelScroll = 0
		a.panel = panelHelp
		a.logEvent("PANEL_OPEN", "ayuda")
		return

	case prompt == "/log" || prompt == "/logs" || prompt == "/eventos":
		a.panelScroll = 0
		a.panel = panelLog
		return

	case prompt == "/log limpiar" || prompt == "/logs limpiar" || prompt == "/log clear":
		a.executeAction("log_clear")
		return

	case prompt == "/exportar" || prompt == "/export" || prompt == "/guardar_chat":
		a.exportChat()
		return

	case prompt == "/sesiones" || prompt == "/sessions" || prompt == "/historial":
		a.panelScroll = 0
		a.panel = panelSessions
		return

	case prompt == "/sesiones guardar" || prompt == "/guardar sesion" || prompt == "/guardar sesión":
		_, _ = a.saveCurrentSession(false)
		return

	case prompt == "/ajustes" || prompt == "/config" || prompt == "/acciones":
		a.panelScroll = 0
		a.panel = panelSettings
		return

	case prompt == "/compactar" || prompt == "/compact":
		a.startCompactContext("manual")
		return

	case prompt == "/ctx" || prompt == "/tokens":
		srv1 := ""
		if a.ctxM1.serverBudget > 0 {
			srv1 = fmt.Sprintf(" srv:%d", a.ctxM1.serverBudget)
		}
		srv2 := ""
		if a.ctxM2.serverBudget > 0 {
			srv2 = fmt.Sprintf(" srv:%d", a.ctxM2.serverBudget)
		}
		a.addLog(msgSystem, fmt.Sprintf("Contexto independiente (Embed no cuenta aquí) — M1 (%s): %d/%d tok disp. (usados:%d%s) | M2 (%s): %d/%d tok disp. (usados:%d%s) | Sesión: %d tok",
			shortHostPort(a.cfg.LlamaURL), a.ctxM1.remaining(), a.ctxM1.effectiveBudget(), a.ctxM1.used, srv1,
			shortHostPort(a.cfg.LlamaCodeURL), a.ctxM2.remaining(), a.ctxM2.effectiveBudget(), a.ctxM2.used, srv2,
			a.sessionTokens))
		return

	case strings.HasPrefix(prompt, "/ctx ") || strings.HasPrefix(prompt, "/tokens "):
		raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(prompt, "/ctx "), "/tokens "))
		fields := strings.Fields(raw)
		targetSlot := a.activeModelSlot()
		valStr := raw
		if len(fields) == 2 {
			up := strings.ToUpper(fields[0])
			if up == "M1" || up == "M2" {
				targetSlot = up
				valStr = fields[1]
			}
		}
		n, err := strconv.Atoi(valStr)
		if err != nil || n < 512 || n > 1048576 {
			a.addLog(msgWarn, "Uso: /ctx [M1|M2] <512..1048576>  Ej: /ctx M2 4096")
			return
		}
		a.applyCtxBudgetCommand(targetSlot, n)
		return

	case prompt == "/herramientas" || prompt == "/tools":
		a.panelScroll = 0
		a.panel = panelTools
		return

	case strings.HasPrefix(prompt, "/herramientas ") || strings.HasPrefix(prompt, "/tools "):
		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(prompt, "/herramientas "), "/tools "))
		a.handleToolsCommand(rest)
		return

	case prompt == "/reset":
		a.history = nil
		a.ctxM1.used = 0
		a.ctxM2.used = 0
		a.ctxUsed = 0
		a.lastTurnTokens = 0
		a.compactPrompted = false
		a.logEvent("CTX_RESET", fmt.Sprintf("historial reiniciado (M1=%d M2=%d)", a.ctxM1.effectiveBudget(), a.ctxM2.effectiveBudget()))
		a.addLog(msgOK, fmt.Sprintf("Historial reiniciado · M1:%d/%d · M2:%d/%d tok.", a.ctxM1.effectiveBudget(), a.ctxM1.effectiveBudget(), a.ctxM2.effectiveBudget(), a.ctxM2.effectiveBudget()))
		return

	case prompt == "/restablecer":
		a.cfg.ResetToCharlaDefaults()
		a.history = nil
		a.ctxM1.used = 0
		a.ctxM2.used = 0
		a.ctxUsed = 0
		a.lastTurnTokens = 0
		a.compactPrompted = false
		a.logEvent("CONFIG_RESET", "restablecido a valores iniciales de charla")
		a.addLog(msgOK, fmt.Sprintf("Ajustes restablecidos a charla · M1:%d/%d tok.", a.ctxM1.effectiveBudget(), a.ctxM1.effectiveBudget()))
		return

	case prompt == "/recargar":
		if err := a.cfg.Reload(); err != nil {
			a.logEvent("CONFIG_ERROR", err.Error())
			a.addLog(msgError, fmt.Sprintf("Error recargando %s: %v", a.cfg.EnvFile, err))
			return
		}
		a.router.refresh(a.cfg)
		if a.hub != nil {
			a.hub.Config = a.cfg
			a.hub.RefreshClients(a.router.primary, a.router.code, a.router.embed)
		}
		a.logEvent("CONFIG_RELOAD", fmt.Sprintf("archivo=%s perfil=%s", a.cfg.EnvFile, a.cfg.ActiveProfile().Name))
		a.addLog(msgOK, fmt.Sprintf("Configuración recargada desde %s (perfil: %s · prompts .env actualizados).", a.cfg.EnvFile, a.cfg.ActiveProfile().Label))
		a.checkPortsAsync()
		return

	case prompt == "/modelos" || prompt == "/multi":
		a.panelScroll = 0
		a.panel = panelModels
		a.checkPortsAsync()
		return

	case strings.HasPrefix(prompt, "/modelos ") || strings.HasPrefix(prompt, "/multi "):
		arg := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(prompt, "/modelos "), "/multi ")))
		switch arg {
		case "3 on", "todos on", "all on":
			a.cfg.MultiModelEnabled = true
			a.cfg.EmbedEnabled = true
			a.logEvent("MODELS_3_SWITCH", "maestro=ON")
			a.addLog(msgOK, "Los 3 modelos ACTIVADOS (general + código + nomic-embed-text).")
		case "3 off", "todos off", "all off":
			a.cfg.MultiModelEnabled = false
			a.cfg.EmbedEnabled = false
			a.logEvent("MODELS_3_SWITCH", "maestro=OFF")
			a.addLog(msgOK, "Multi-modelo y embeddings DESACTIVADOS (solo Modelo 1).")
		case "on", "si", "sí", "true", "1", "activar", "code on":
			a.cfg.MultiModelEnabled = true
			a.logEvent("MODELS_SWITCH", "codigo=ON")
			a.addLog(msgOK, "Modelo 2 (código): ACTIVADO.")
		case "off", "no", "false", "0", "desactivar", "code off":
			a.cfg.MultiModelEnabled = false
			a.logEvent("MODELS_SWITCH", "codigo=OFF")
			a.addLog(msgOK, "Modelo 2 (código): DESACTIVADO (todo usa LLAMA_URL).")
		case "embed on", "embeddings on":
			a.cfg.EmbedEnabled = true
			a.logEvent("MODELS_SWITCH", "embed=ON")
			a.addLog(msgOK, "Modelo 3 (nomic-embed-text): ACTIVADO.")
		case "embed off", "embeddings off":
			a.cfg.EmbedEnabled = false
			a.logEvent("MODELS_SWITCH", "embed=OFF")
			a.addLog(msgOK, "Modelo 3 (nomic-embed-text): DESACTIVADO (búsqueda por palabras).")
		default:
			a.addLog(msgWarn, "Uso: /modelos | /modelos 3 on|off | /modelos on|off | /modelos embed on|off")
			return
		}
		a.checkPortsAsync()
		return

	case prompt == "/sandbox" || prompt == "/sandbox ver":
		a.refreshSandboxScripts()
		a.sandboxEnvMode = false
		a.improvePromptMode = false
		a.panelScroll = 0
		a.panel = panelSandbox
		return

	case prompt == "/sandbox env" || prompt == "/sandbox entorno":
		a.sandboxEnvMode = true
		a.improvePromptMode = false
		a.panelScroll = 0
		a.panel = panelSandbox
		return

	case strings.HasPrefix(prompt, "/sandbox py "):
		parts := strings.Fields(strings.TrimPrefix(prompt, "/sandbox py "))
		if len(parts) == 0 {
			a.addLog(msgWarn, "Uso: /sandbox py venv | install <pkg> | list | freeze")
			return
		}
		op := strings.ToLower(parts[0])
		arg := ""
		if len(parts) > 1 {
			arg = parts[1]
		}
		if op == "install" && arg == "" {
			a.addLog(msgWarn, "Uso: /sandbox py install <paquete>  Ej: /sandbox py install colorama")
			return
		}
		a.startSandboxEnvAction("py", op, arg)
		return

	case strings.HasPrefix(prompt, "/sandbox go "):
		parts := strings.Fields(strings.TrimPrefix(prompt, "/sandbox go "))
		if len(parts) == 0 {
			a.addLog(msgWarn, "Uso: /sandbox go init [modulo] | get <modulo> | tidy | vet | test | build")
			return
		}
		op := strings.ToLower(parts[0])
		arg := ""
		if len(parts) > 1 {
			arg = parts[1]
		}
		if op == "get" && arg == "" {
			a.addLog(msgWarn, "Uso: /sandbox go get <modulo>  Ej: /sandbox go get github.com/fatih/color")
			return
		}
		a.startSandboxEnvAction("go", op, arg)
		return

	case strings.HasPrefix(prompt, "/sandbox revisar "):
		target, instr := parsePathAndInstruction(strings.TrimPrefix(prompt, "/sandbox revisar "))
		a.startSandboxReviewOrImprove(target, false, instr)
		return

	case strings.HasPrefix(prompt, "/sandbox mejorar "):
		target, instr := parsePathAndInstruction(strings.TrimPrefix(prompt, "/sandbox mejorar "))
		a.startSandboxReviewOrImprove(target, true, instr)
		return

	case strings.HasPrefix(prompt, "/sandbox deshacer "):
		target := strings.TrimSpace(strings.TrimPrefix(prompt, "/sandbox deshacer "))
		a.handleSandboxUndo(target)
		return

	case strings.HasPrefix(prompt, "/sandbox "):
		a.handleSandboxCommand(strings.TrimSpace(strings.TrimPrefix(prompt, "/sandbox ")))
		return

	case prompt == "/plan":
		a.reloadPlan()
		a.panel = panelPlan
		return

	case prompt == "/plan limpiar" || prompt == "/plan clear" || prompt == "/plan borrar":
		if a.planStore != nil {
			_ = a.planStore.Clear()
		}
		a.cachedPlan = nil
		a.logEvent("PLAN_CLEAR", "plan actual eliminado")
		a.addLog(msgOK, "Plan actual eliminado.")
		return

	case strings.HasPrefix(prompt, "/plan "):
		if a.busy {
			a.addLog(msgWarn, "Espera a que termine la tarea actual o pulsa Ctrl+C.")
			return
		}
		goal := strings.TrimSpace(strings.TrimPrefix(prompt, "/plan "))
		a.panel = panelNone
		a.startPlanCreation(goal)
		return

	case prompt == "/ejecutar" || strings.HasPrefix(prompt, "/ejecutar "):
		if a.busy {
			a.addLog(msgWarn, "Ya hay una ejecución en curso. Pulsa Ctrl+C para cancelarla.")
			return
		}
		rawArgs := strings.TrimSpace(strings.TrimPrefix(prompt, "/ejecutar"))
		a.panel = panelNone
		a.startExecutionLoop(rawArgs)
		return

	case prompt == "/perfil":
		a.addLog(msgSystem, a.profileSummaryLine())
		return

	case strings.HasPrefix(prompt, "/perfil "):
		target := strings.TrimSpace(strings.TrimPrefix(prompt, "/perfil "))
		if !a.cfg.SetProfile(target) {
			a.addLog(msgWarn, "Perfil no válido. Usa: charla, programador o agente.")
			return
		}
		a.addLog(msgOK, fmt.Sprintf("Perfil cambiado a %s. %s", a.cfg.ActiveProfile().Label, a.profileSummaryLine()))
		return

	case prompt == "/models":
		a.listModelsAsync()
		return

	case prompt == "/memoria":
		a.panel = panelMemory
		return

	case prompt == "/verdad" || prompt == "/verdades":
		a.handleTruthCommand("")
		return

	case strings.HasPrefix(prompt, "/verdad ") || strings.HasPrefix(prompt, "/verdades "):
		raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(prompt, "/verdad "), "/verdades "))
		a.handleTruthCommand(raw)
		return

	case prompt == "/auditar" || strings.HasPrefix(prompt, "/auditar "):
		a.startAuditScript(strings.TrimSpace(strings.TrimPrefix(prompt, "/auditar")))
		return

	case strings.HasPrefix(prompt, "/olvidar "):
		id := strings.TrimSpace(strings.TrimPrefix(prompt, "/olvidar "))
		if a.mem.Delete(id) {
			a.logEvent("MEMORY_DELETE", fmt.Sprintf("id=%s", id))
			a.addLog(msgOK, fmt.Sprintf("Regla %s eliminada.", id))
		} else {
			a.addLog(msgWarn, fmt.Sprintf("No se encontró la regla %s.", id))
		}
		return

	case strings.HasPrefix(prompt, "/guardar ") || strings.HasPrefix(prompt, "/guardar_archivo ") || strings.HasPrefix(prompt, "/guardar_script "):
		arg := strings.TrimSpace(prompt)
		if strings.HasPrefix(arg, "/guardar ") {
			arg = strings.TrimSpace(strings.TrimPrefix(arg, "/guardar "))
		} else if strings.HasPrefix(arg, "/guardar_archivo ") {
			arg = "archivo " + strings.TrimSpace(strings.TrimPrefix(arg, "/guardar_archivo "))
		} else {
			arg = "script " + strings.TrimSpace(strings.TrimPrefix(arg, "/guardar_script "))
		}
		if arg == "" {
			a.addLog(msgWarn, "Uso: /guardar <nota> · /guardar archivo <ruta> · /guardar script <nombre> · /guardar lua")
			return
		}
		a.startManualNoteSave(arg)
		return

	case prompt == "/guardar":
		a.addLog(msgSystem, "Uso en TUI:\n  /guardar <nota o regla>\n  /guardar archivo <ruta> (o /guardar script <nombre>)\n  /guardar lua (guarda plantilla Lua avanzada en memoria y sandbox)\n  /guardar importar <data/errors_memory.json>\n  (Pide confirmación antes de guardar en disco)")
		return

	case strings.HasPrefix(prompt, "/memoria importar ") || strings.HasPrefix(prompt, "/memoria import "):
		target := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(prompt, "/memoria importar "), "/memoria import "))
		a.startManualNoteSave("importar " + target)
		return

	case prompt == "/archivo" || prompt == "/leer" || prompt == "/file" || prompt == "/resumir" || prompt == "/resume":
		a.addLog(msgSystem, "Uso: /archivo <ruta> [orden]  (alias: /leer, /file, /resumir, /resume)")
		return
	}

	// Despachar comandos publicados por módulos desacoplados registrados en internal/tools/registry.go.
	if a.registry != nil && strings.HasPrefix(prompt, "/") {
		if handled, err := a.registry.DispatchCommand(a.ctx, tuiUIHost{app: a}, a.hub, prompt); handled {
			if err != nil {
				a.addLog(msgError, err.Error())
			}
			return
		}
	}

	if a.busy {
		a.addLog(msgWarn, "El modelo está respondiendo. Espera un momento o pulsa Ctrl+C.")
		return
	}

	a.panel = panelNone
	a.scrollLines = 0
	a.addLog(msgUser, prompt)
	a.startChatTurn(prompt)
}

func (a *app) applyCtxBudgetCommand(targetSlot string, n int) {
	mc := a.ctxForSlot(targetSlot)
	if mc.serverBudget > 0 && n > mc.serverBudget {
		mc.budget = mc.serverBudget
		mc.userAdjusted = false
		if targetSlot == a.activeModelSlot() {
			a.ctxBudget = mc.effectiveBudget()
		}
		a.logEvent("CTX_LIMIT_CLAMPED", fmt.Sprintf("slot=%s solicitado=%d server_n_ctx=%d", targetSlot, n, mc.serverBudget))
		a.addLog(msgWarn, fmt.Sprintf("llama-server (%s) arrancó con n_ctx=%d y por API HTTP no puede ampliarse en vivo a %d. GoLlama mantiene el tope real en %d para evitar errores 400.\nPara usar %d tokens, reinicia llama-server con: -c %d",
			targetSlot, mc.serverBudget, n, mc.serverBudget, n, n))
		return
	}
	mc.budget = n
	mc.userAdjusted = true
	if targetSlot == a.activeModelSlot() {
		a.ctxBudget = mc.effectiveBudget()
	}
	a.logEvent("CTX_UPDATE", fmt.Sprintf("slot=%s budget=%d server=%d restante=%d", targetSlot, n, mc.serverBudget, mc.remaining()))
	if mc.serverBudget > 0 {
		a.addLog(msgOK, fmt.Sprintf("Presupuesto CTX de %s fijado en %d tok (tope servidor: %d · disp: %d tok).", targetSlot, n, mc.serverBudget, mc.remaining()))
	} else {
		a.addLog(msgOK, fmt.Sprintf("Presupuesto local CTX de %s fijado en %d tok (disp: %d tok · asegúrate de iniciar llama-server con -c >= %d).", targetSlot, n, mc.remaining(), n))
	}
}

func (a *app) profileSummaryLine() string {
	p := a.cfg.ActiveProfile()
	model := p.Model
	if model == "" {
		model = "por defecto"
	}
	activeTools := llama.ToolsFromNames(p.Tools.SaveError, p.Tools.SearchMemory, p.Tools.WebSearch, p.Tools.FetchURL)
	tokEst := llama.EstimateToolTokens(activeTools)
	mc := a.ctxForSlot(a.activeModelSlot())
	eff := mc.effectiveBudget()
	rem := max(0, eff-mc.used)
	return fmt.Sprintf("Perfil %s | modelo: %s | temp %.2f | max_tokens %d | herram %d/4 (~%d tok) | Ctx: %d/%d tok (sesión: %d)",
		p.Label, model, p.Temperature, p.MaxTokens, p.ActiveToolsCount(), tokEst, rem, eff, a.sessionTokens)
}

func (a *app) handleToolsCommand(rest string) {
	parts := strings.Fields(strings.ToLower(rest))
	if len(parts) < 2 || (parts[0] != "on" && parts[0] != "off") {
		a.addLog(msgWarn, "Uso: /herramientas | /herramientas on <1-4|nombre|todas> | /herramientas off <1-4|nombre|todas>")
		return
	}
	enable := parts[0] == "on"
	target := parts[1]
	if target == "todas" || target == "all" {
		a.cfg.SetAllTools(enable)
	} else if !a.cfg.SetTool(target, enable) {
		a.addLog(msgWarn, "Herramienta no válida. Usa 1-4, guardar_error, buscar_errores, buscar_web, leer_pagina o todas.")
		return
	}
	a.panel = panelTools
}

func (a *app) showSandboxStatus() {
	state := "OFF"
	if a.cfg.SandboxEnabled {
		state = "ON"
	}
	dirDisplay := a.cfg.SandboxDir
	if resolved, err := sandbox.ResolveSafeRoot(a.cfg.SandboxDir); err == nil {
		dirDisplay = resolved
	}
	a.addLog(msgSystem, fmt.Sprintf("Sandbox [%s] · carpeta: %s · ext: %s · timeout %ds · máx %d bucles · sleep %ds",
		state, dirDisplay, strings.Join(a.cfg.SandboxAllowedExt, ","), a.cfg.SandboxTimeoutSec, a.cfg.AgentMaxLoops, a.cfg.AgentSleepSec))
}

func (a *app) handleSandboxCommand(arg string) {
	lower := strings.ToLower(strings.TrimSpace(arg))
	switch lower {
	case "off", "no", "false", "0", "desactivar":
		a.cfg.SandboxEnabled = false
		a.logEvent("SANDBOX_TOGGLE", "OFF")
		a.addLog(msgOK, "Sandbox DESACTIVADO. No se ejecutarán scripts.")
		return
	case "on", "si", "sí", "true", "1", "activar":
		resolved, err := sandbox.ResolveSafeRoot(a.cfg.SandboxDir)
		if err != nil {
			a.logEvent("SANDBOX_ERROR", err.Error())
			a.addLog(msgError, fmt.Sprintf("No se pudo activar sandbox: %v", err))
			return
		}
		a.cfg.SandboxDir = resolved
		a.cfg.SandboxEnabled = true
		a.logEvent("SANDBOX_TOGGLE", fmt.Sprintf("ON dir=%s", resolved))
		a.addLog(msgOK, fmt.Sprintf("Sandbox ACTIVADO en %s", resolved))
		return
	}
	rawPath, _ := parsePathAndInstruction(arg)
	resolved, err := sandbox.ResolveSafeRoot(rawPath)
	if err != nil {
		a.logEvent("SANDBOX_ERROR", err.Error())
		a.addLog(msgError, fmt.Sprintf("Ruta segura inválida: %v", err))
		return
	}
	a.cfg.SandboxDir = resolved
	a.cfg.SandboxEnabled = true
	a.logEvent("SANDBOX_DIR", fmt.Sprintf("ON dir=%s", resolved))
	a.addLog(msgOK, fmt.Sprintf("Ruta segura activada: %s", resolved))
}

const advancedLuaTemplate = `-- ============================================================================
-- PLANTILLA LUA AVANZADA PARA GOLLAMA (SANDBOX, TESTS Y PRODUCCIÓN)
-- ============================================================================
-- 1. Manejo seguro de errores con pcall / xpcall y debug.traceback.
-- 2. Sistema de pruebas unitarias con aserciones [OK] y [FAIL] auditables.
-- 3. Programación Orientada a Objetos (metatablas, __index y constructores).
-- 4. Manipulación robusta de strings, patrones (%d, %a, etc.) y tablas.
-- 5. Manejo seguro de archivos y persistencia sin fugas de descriptores.
-- ============================================================================

local M = {}

-- ----------------------------------------------------------------------------
-- 1. Mini-Framework de Pruebas Unitarias y Aserciones
-- ----------------------------------------------------------------------------
local TestRunner = {
    passed = 0,
    failed = 0,
    cases = {}
}

function TestRunner:assert(cond, desc)
    if cond then
        self.passed = self.passed + 1
        print(string.format("[OK] %s", desc))
        table.insert(self.cases, { status = "OK", desc = desc })
        return true
    else
        self.failed = self.failed + 1
        print(string.format("[FAIL] %s", desc))
        table.insert(self.cases, { status = "FAIL", desc = desc })
        return false
    end
end

function TestRunner:assertEqual(actual, expected, desc)
    local ok = (actual == expected)
    local fullDesc = string.format("%s (esperado: %s, obtenido: %s)", desc, tostring(expected), tostring(actual))
    return self:assert(ok, fullDesc)
end

function TestRunner:summary()
    local total = self.passed + self.failed
    print(string.format("\nCasos: %d OK · %d FALLOS · 0 omitidos (total %d, exit=%d)",
        self.passed, self.failed, total, (self.failed == 0 and 0 or 1)))
    return self.failed == 0
end

-- ----------------------------------------------------------------------------
-- 2. Ejecución Protegida contra Errores (pcall / xpcall)
-- ----------------------------------------------------------------------------
function M.safeCall(fn, ...)
    local args = { ... }
    local status, result = xpcall(function()
        return fn(table.unpack(args))
    end, function(err)
        return debug.traceback(tostring(err), 2)
    end)
    return status, result
end

-- ----------------------------------------------------------------------------
-- 3. Clase / Objeto Base con Metatablas (POO en Lua)
-- ----------------------------------------------------------------------------
local Entidad = {}
Entidad.__index = Entidad

function Entidad:new(id, nombre, atributos)
    local self = setmetatable({}, Entidad)
    self.id = id or "sin-id"
    self.nombre = nombre or "anónimo"
    self.atributos = atributos or {}
    self.activo = true
    return self
end

function Entidad:actualizarAtributo(clave, valor)
    if type(clave) ~= "string" or clave == "" then
        error("La clave de atributo debe ser una cadena no vacía")
    end
    self.atributos[clave] = valor
    return true
end

function Entidad:obtener(clave, default)
    local v = self.atributos[clave]
    if v == nil then return default end
    return v
end

M.Entidad = Entidad

-- ----------------------------------------------------------------------------
-- 4. Utilidades de Strings y Patrones Lua
-- ----------------------------------------------------------------------------
function M.extraerNumeros(texto)
    local nums = {}
    for num in string.gmatch(texto, "%d+") do
        table.insert(nums, tonumber(num))
    end
    return nums
end

function M.limpiarEspacios(texto)
    return (string.gsub(texto, "^%s*(.-)%s*$", "%1"))
end

-- ----------------------------------------------------------------------------
-- 5. Suite de Pruebas Automáticas Ejecutable
-- ----------------------------------------------------------------------------
function M.ejecutarPruebas()
    print("=== INICIANDO PRUEBAS LUA (AUDITORÍA GOLLAMA) ===")
    
    -- Caso 1: Creación de Entidad y lectura de atributos
    local e = Entidad:new("ent-01", "Servidor Web", { puerto = 8080 })
    TestRunner:assertEqual(e.nombre, "Servidor Web", "Nombre de entidad correcto")
    TestRunner:assertEqual(e:obtener("puerto"), 8080, "Atributo numérico recuperado")
    
    -- Caso 2: Manejo de errores protegidos con pcall
    local okError, _ = M.safeCall(function()
        e:actualizarAtributo("", 123)
    end)
    TestRunner:assert(not okError, "Error controlado ante clave de atributo vacía")
    
    -- Caso 3: Patrones y extracción de números
    local lista = M.extraerNumeros("puerto 8080 y 8082 activos")
    TestRunner:assertEqual(#lista, 2, "Extracción de 2 números mediante patrones")
    TestRunner:assertEqual(lista[1], 8080, "Primer número extraído es 8080")
    
    -- Caso 4: Limpieza de espacios
    local limpio = M.limpiarEspacios("   hola mundo   ")
    TestRunner:assertEqual(limpio, "hola mundo", "Trim de espacios en string")
    
    return TestRunner:summary()
end

-- Ejecutar automáticamente si se invoca como script principal
if arg and arg[0] then
    local exito = M.ejecutarPruebas()
    if not exito then
        os.exit(1)
    end
end

return M
`

func (a *app) resolvePotentialFilePath(rawPath string) (string, bool) {
	raw := expandHomePath(strings.TrimSpace(rawPath))
	if raw == "" {
		return "", false
	}
	candidates := []string{
		raw,
		filepath.Join(a.cfg.SandboxDir, raw),
		filepath.Join("sandbox", raw),
		filepath.Join(a.cfg.DataDir, raw),
	}
	for _, c := range candidates {
		info, err := os.Stat(c)
		if err == nil && !info.IsDir() {
			return c, true
		}
	}
	return raw, false
}

func extractTitleFromCode(code, filename, ctxName string) string {
	lines := strings.Split(code, "\n")
	for i := 0; i < len(lines) && i < 15; i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		for _, prefix := range []string{"--", "//", "#", "/*", "*"} {
			if strings.HasPrefix(line, prefix) {
				clean := strings.TrimSpace(strings.TrimPrefix(line, prefix))
				clean = strings.Trim(clean, "-=*# ")
				if len(clean) >= 4 {
					if len(clean) > 80 {
						clean = clean[:77] + "..."
					}
					return clean
				}
			}
		}
	}
	return fmt.Sprintf("Script %s (%s)", filename, ctxName)
}

func previewSnippet(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes]) + "\n... (contenido restante disponible en memoria) ..."
}

func (a *app) startManualNoteSave(rawArg string) {
	if a.busy {
		a.addLog(msgWarn, "Espera a que termine la operación actual.")
		return
	}
	a.busy = true
	a.busyStatus = "Confirmando nota..."
	workCtx, cancel := context.WithCancel(a.ctx)
	a.taskCancel = cancel
	go func() {
		defer cancel()

		arg := strings.TrimSpace(rawArg)

		// 1. Caso: Importación de archivo JSON o exportación
		if strings.HasPrefix(arg, "importar ") || strings.HasPrefix(arg, "import ") {
			srcPath := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(arg, "importar "), "import "))
			if srcPath == "" {
				srcPath = filepath.Join(a.cfg.DataDir, "errors_memory.json")
			}
			resolved := expandHomePath(srcPath)
			if !filepath.IsAbs(resolved) {
				if _, err := os.Stat(resolved); err != nil {
					candidate := filepath.Join(a.cfg.DataDir, resolved)
					if _, errC := os.Stat(candidate); errC == nil {
						resolved = candidate
					}
				}
			}
			if strings.HasSuffix(strings.ToLower(resolved), ".json") {
				imp, upd, err := a.mem.ImportJSON(resolved)
				if err != nil {
					a.emitLog(msgError, fmt.Sprintf("Error importando JSON %s: %v", resolved, err))
				} else {
					a.emitLog(msgOK, fmt.Sprintf("Memoria actualizada desde %s: %d importadas, %d actualizadas.", filepath.Base(resolved), imp, upd))
				}
			} else if a.truth != nil {
				imp, upd, skip, err := a.truth.ImportFromText(resolved)
				if err != nil {
					a.emitLog(msgError, fmt.Sprintf("Error importando texto %s: %v", resolved, err))
				} else {
					a.emitLog(msgOK, fmt.Sprintf("Verdad actualizada desde %s: %d nuevas, %d actualizadas, %d omitidas.", filepath.Base(resolved), imp, upd, skip))
				}
			} else {
				a.emitLog(msgWarn, "Formato no reconocido. Usa un archivo .json de memoria o .txt de Verdad.")
			}
			a.emit(uiEvent{kind: evDone})
			return
		}

		// 2. Caso: Plantilla Lua Avanzada incorporada (/guardar lua)
		lower := strings.ToLower(arg)
		if lower == "lua" || lower == "plantilla lua" || lower == "plantilla" || lower == "template lua" {
			targetFile := filepath.Join(a.cfg.SandboxDir, "plantilla.lua")
			_ = os.MkdirAll(a.cfg.SandboxDir, 0o755)
			_ = os.WriteFile(targetFile, []byte(advancedLuaTemplate), 0o644)

			title := "PLANTILLA LUA AVANZADA: Manejo Seguro con pcall, Asserts [OK]/[FAIL] y Patrones"
			preview := fmt.Sprintf("Plantilla Lua Avanzada para sandbox y pruebas automáticas.\nArchivo generado: %s\n\nVista previa:\n%s",
				targetFile, previewSnippet(advancedLuaTemplate, 180))
			ok := a.askConfirm(workCtx, "Guardar plantilla Lua en memoria", preview, "S: Guardar", "N: Cancelar")
			if ok {
				tags := []string{"lua", "plantilla", "sandbox", "pcall", "assert", "avanzado"}
				saved, err := a.mem.Save("lua", title, advancedLuaTemplate, tags)
				if err != nil {
					a.emit(uiEvent{kind: evDone, err: err})
					return
				}
				a.logEvent("MEMORY_SAVE", fmt.Sprintf("lua_template id=%s", saved.ID))
				a.emitLog(msgOK, fmt.Sprintf("Plantilla Lua guardada en memoria (%s) y disponible en %s.", saved.ID, targetFile))
			} else {
				a.emitLog(msgSystem, fmt.Sprintf("Guardado cancelado. El archivo sigue listo en %s.", targetFile))
			}
			a.emit(uiEvent{kind: evDone})
			return
		}

		// 3. Caso: Archivo / script en disco
		isExplicitFile := false
		filePath := arg
		if strings.HasPrefix(arg, "archivo ") {
			filePath = strings.TrimSpace(strings.TrimPrefix(arg, "archivo "))
			isExplicitFile = true
		} else if strings.HasPrefix(arg, "file ") {
			filePath = strings.TrimSpace(strings.TrimPrefix(arg, "file "))
			isExplicitFile = true
		} else if strings.HasPrefix(arg, "script ") {
			filePath = strings.TrimSpace(strings.TrimPrefix(arg, "script "))
			isExplicitFile = true
		} else if strings.HasPrefix(arg, "sandbox ") {
			filePath = strings.TrimSpace(strings.TrimPrefix(arg, "sandbox "))
			isExplicitFile = true
		}

		cleanPath, isFileFound := a.resolvePotentialFilePath(filePath)
		if isExplicitFile || isFileFound {
			if !isFileFound {
				a.emitLog(msgError, fmt.Sprintf("No se encontró el archivo: %s", filePath))
				a.emit(uiEvent{kind: evDone})
				return
			}
			content, _, _, err := readLocalTextFile(cleanPath, 256*1024)
			if err != nil {
				a.emitLog(msgError, fmt.Sprintf("No se pudo leer %s: %v", cleanPath, err))
				a.emit(uiEvent{kind: evDone})
				return
			}
			baseName := filepath.Base(cleanPath)
			ext := strings.ToLower(filepath.Ext(cleanPath))
			ctxName := strings.TrimPrefix(ext, ".")
			if ctxName == "" {
				ctxName = "archivo"
			}
			title := extractTitleFromCode(content, baseName, ctxName)
			preview := fmt.Sprintf("Guardar archivo %s en memoria:\nContexto: %s\nBytes: %d\n\nVista previa:\n%s",
				baseName, ctxName, len(content), previewSnippet(content, 180))
			ok := a.askConfirm(workCtx, fmt.Sprintf("Guardar %s en memoria", baseName), preview, "S: Guardar", "N: Cancelar")
			if ok {
				tags := []string{ctxName, "archivo", baseName, "plantilla"}
				saved, err := a.mem.Save(ctxName, title, content, tags)
				if err != nil {
					a.emit(uiEvent{kind: evDone, err: err})
					return
				}
				a.logEvent("MEMORY_SAVE", fmt.Sprintf("file id=%s file=%s", saved.ID, baseName))
				a.emitLog(msgOK, fmt.Sprintf("Archivo guardado en memoria (%s): %s (%d bytes).", saved.ID, baseName, len(content)))
			} else {
				a.emitLog(msgSystem, "Guardado cancelado.")
			}
			a.emit(uiEvent{kind: evDone})
			return
		}

		// 4. Caso general: Nota de texto plano
		ok := a.askConfirm(workCtx, "Guardar nota en memoria", arg, "S: Guardar", "N: Cancelar")
		if ok {
			saved, err := a.mem.Save("nota", arg, arg, []string{"nota"})
			if err != nil {
				a.emit(uiEvent{kind: evDone, err: err})
				return
			}
			a.logEvent("MEMORY_SAVE", fmt.Sprintf("nota id=%s", saved.ID))
			a.emitLog(msgOK, fmt.Sprintf("Guardado en memoria (%s).", saved.ID))
		} else {
			a.emitLog(msgSystem, "Guardado cancelado.")
		}
		a.emit(uiEvent{kind: evDone})
	}()
}

func langToExt(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "python", "py":
		return ".py"
	case "lua":
		return ".lua"
	case "go", "golang":
		return ".go"
	case "javascript", "js":
		return ".js"
	case "typescript", "ts":
		return ".ts"
	case "bash", "sh":
		return ".sh"
	case "sql":
		return ".sql"
	case "rust", "rs":
		return ".rs"
	case "c":
		return ".c"
	case "cpp", "c++":
		return ".cpp"
	default:
		return ".txt"
	}
}

func commentPrefixForExt(ext string) string {
	switch ext {
	case ".py", ".sh":
		return "# "
	case ".lua", ".sql":
		return "-- "
	case ".go", ".js", ".ts", ".rs", ".c", ".cpp":
		return "// "
	default:
		return "# "
	}
}

func sanitizeSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == ' ' || r == '-' || r == '_' {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "_") {
				b.WriteByte('_')
			}
		}
		if b.Len() >= 28 {
			break
		}
	}
	res := strings.Trim(b.String(), "_")
	if res == "" {
		return "web"
	}
	return res
}

func (a *app) saveWebExample(ctx context.Context, page websearch.PageContent, ex websearch.CodeExample, customName string) {
	ext := langToExt(ex.Lang)
	fileName := strings.TrimSpace(customName)
	if fileName == "" {
		fileName = fmt.Sprintf("web_ej%d_%s%s", ex.Index, sanitizeSlug(ex.Section), ext)
	} else {
		fileName = filepath.Base(fileName)
		if filepath.Ext(fileName) == "" {
			fileName += ext
		}
	}

	targetFile := filepath.Join(a.cfg.SandboxDir, fileName)
	cmt := commentPrefixForExt(filepath.Ext(fileName))
	fileContent := fmt.Sprintf("%sFuente fiable: %s\n%sSección: %s (Ejemplo #%d)\n\n%s\n",
		cmt, page.URL, cmt, ex.Section, ex.Index, ex.Code)

	preview := fmt.Sprintf("Guardar ejemplo #%d en sandbox y memoria fiable:\nOrigen: %s\nSección: %s (%s)\nArchivo: %s\n\nCódigo:\n%s",
		ex.Index, page.URL, ex.Section, ex.Lang, targetFile, previewSnippet(ex.Code, 280))

	ok := a.askConfirm(ctx, fmt.Sprintf("Guardar Ejemplo #%d de la web", ex.Index), preview, "S: Guardar", "N: Cancelar")
	if !ok {
		a.emitLog(msgSystem, "Guardado de ejemplo web cancelado.")
		return
	}

	_ = os.MkdirAll(a.cfg.SandboxDir, 0o755)
	if err := os.WriteFile(targetFile, []byte(fileContent), 0o644); err != nil {
		a.emitLog(msgError, fmt.Sprintf("No se pudo escribir %s: %v", targetFile, err))
		return
	}

	title := fmt.Sprintf("Ejemplo #%d (%s) — Fuente: %s", ex.Index, ex.Section, page.URL)
	memSolution := fmt.Sprintf("Fuente fiable: %s\nSección: %s\nArchivo sandbox: %s\n\n```%s\n%s\n```",
		page.URL, ex.Section, fileName, ex.Lang, ex.Code)
	tags := []string{ex.Lang, "web", "ejemplo", "fuente_fiable", fileName}

	saved, err := a.mem.Save(ex.Lang, title, memSolution, tags)
	if err != nil {
		a.emitLog(msgWarn, fmt.Sprintf("Archivo guardado en %s, pero falló memoria: %v", targetFile, err))
		return
	}

	a.logEvent("WEB_SAVE", fmt.Sprintf("ej=%d url=%s file=%s id=%s", ex.Index, page.URL, targetFile, saved.ID))
	a.logEvent("MEMORY_SAVE", fmt.Sprintf("web_example id=%s file=%s", saved.ID, fileName))
	a.emitLog(msgOK, fmt.Sprintf("Ejemplo #%d guardado en %s y en memoria fiable (%s) citando %s.",
		ex.Index, targetFile, saved.ID, page.URL))
}

func formatActiveWebReference(page websearch.PageContent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n\n[REFERENCIA ACTIVA DE LA PÁGINA CARGADA: %s", page.URL)
	if page.Title != "" {
		fmt.Fprintf(&b, " (%s)", page.Title)
	}
	b.WriteString("]\n")
	if len(page.Topics) > 0 {
		b.WriteString("Temas/Secciones exactas:\n")
		for i, t := range page.Topics {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, t)
		}
	}
	if len(page.Examples) > 0 {
		b.WriteString("Ejemplos de código exactos encontrados:\n")
		for _, ex := range page.Examples {
			fmt.Fprintf(&b, "  [Ejemplo %d] Sección: %s (%s)\n```%s\n%s\n```\n", ex.Index, ex.Section, ex.Lang, ex.Lang, ex.Code)
		}
		b.WriteString("Nota: Si el usuario pide guardar alguno, indícale el comando exacto: /web guardar <número> [nombre_archivo]")
	}
	return b.String()
}

func hasWebFollowUpIntent(prompt string) bool {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	if lower == "" {
		return false
	}
	for _, kw := range []string{
		"tema", "secciones", "seccion", "sección", "apartado",
		"ejemplo", "codigo", "código", "cita", "citar",
		"aborda", "enumera", "lista", "guarda", "guardar",
		"pagina", "página", "articulo", "artículo", "wikipedia", "web", "fuente", "enlace",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func (a *app) checkPortsAsync() {
	go func() {
		ping := func(c *llama.Client) string {
			if c == nil || c.BaseURL() == "" {
				return "no configurado"
			}
			pCtx, cancel := context.WithTimeout(a.ctx, 1500*time.Millisecond)
			defer cancel()
			if err := c.Health(pCtx); err != nil {
				return "SIN RESPUESTA"
			}
			return "OK"
		}
		mm := "OFF"
		if a.cfg.MultiModelEnabled {
			mm = "ON"
		}
		em := "OFF"
		if a.cfg.EmbedEnabled {
			em = "ON"
		}
		pStatus := ping(a.router.primary)
		cStatus := ping(a.router.code)
		eStatus := ping(a.router.embed)
		a.emit(uiEvent{
			kind:   evPortHealth,
			health: &portHealth{primary: pStatus, code: cStatus, embed: eStatus},
		})
		a.emitLog(msgSystem, fmt.Sprintf("3 Modelos [%s] · M1 %s (%s) · M2 %s (%s) · Embed %s [%s] (%s)",
			mm,
			a.cfg.LlamaURL, pStatus,
			a.cfg.LlamaCodeURL, cStatus,
			a.cfg.EmbedURL, em, eStatus,
		))
		a.detectAllContextSizesAsync()
	}()
}

func (a *app) listModelsAsync() {
	go func() {
		activeClient, targetLabel := a.router.forRole(a.ctx, a.cfg, a.cfg.ActiveProfile().Name, nil)
		mCtx, cancel := context.WithTimeout(a.ctx, 3*time.Second)
		defer cancel()
		models, err := activeClient.ListModels(mCtx)
		if err != nil {
			a.emitLog(msgError, fmt.Sprintf("Error listando modelos (%s): %v", targetLabel, err))
			return
		}
		names := make([]string, 0, len(models))
		for _, m := range models {
			names = append(names, m.ID)
		}
		a.emitLog(msgSystem, fmt.Sprintf("Modelos en %s: %s", targetLabel, strings.Join(names, ", ")))
	}()
}

func (a *app) askConfirm(ctx context.Context, title, summary, yesText, noText string) bool {
	replyCh := make(chan bool, 1)
	a.emit(uiEvent{
		kind: evConfirm,
		confirm: &confirmRequest{
			title:   title,
			summary: summary,
			yesText: yesText,
			noText:  noText,
			replyCh: replyCh,
		},
	})
	select {
	case ans := <-replyCh:
		return ans
	case <-ctx.Done():
		return false
	}
}

func (a *app) startChatTurn(prompt string) {
	a.busy = true
	a.busyStatus = "Preparando..."
	workCtx, cancel := context.WithCancel(a.ctx)
	a.taskCancel = cancel

	active := a.cfg.ActiveProfile()
	cfgSnapshot := cloneConfig(a.cfg)
	historySnap := append([]llama.Message(nil), a.history...)
	searchSnap := append([]websearch.Result(nil), a.lastSearchResults...)
	var webSnap *websearch.PageContent
	if a.lastWebPage != nil {
		cp := *a.lastWebPage
		webSnap = &cp
	}

	activeSlot := a.activeModelSlot()
	slotMC := a.ctxForSlot(activeSlot)
	initialSlotBudget := slotMC.effectiveBudget()
	initialServerKnown := slotMC.serverBudget > 0

	go func() {
		defer cancel()
		userPrompt := prompt
		forceNoTools := false
		effectiveBudget := initialSlotBudget

		// Si aún no conocemos el n_ctx real del servidor activo, consultarlo antes de dimensionar /web o archivos.
		resolveBudgetForClient := func(cl *llama.Client, slot string) int {
			curMC := a.ctxForSlot(slot)
			b := curMC.effectiveBudget()
			if curMC.serverBudget <= 0 && cl != nil {
				pCtx, pCancel := context.WithTimeout(workCtx, 900*time.Millisecond)
				nCtx, pErr := cl.ContextSize(pCtx)
				pCancel()
				if pErr == nil && nCtx >= 512 && nCtx <= 1048576 {
					a.emit(uiEvent{kind: evSetCtxBudget, modelSlot: slot, tokens: nCtx})
					if b <= 0 || nCtx < b || !curMC.userAdjusted {
						b = nCtx
					}
				}
			}
			if b <= 0 {
				return 4096
			}
			return b
		}
		if !initialServerKnown && a.router != nil && a.router.primary != nil && activeSlot == "M1" {
			effectiveBudget = resolveBudgetForClient(a.router.primary, "M1")
		}
		webFetchChars, webPromptChars := computeWebCharBudgets(effectiveBudget, active.MaxTokens)

		switch {
		case strings.HasPrefix(prompt, "/buscar "):
			query := strings.TrimSpace(strings.TrimPrefix(prompt, "/buscar "))
			if query == "" {
				a.emitLog(msgWarn, "Uso: /buscar <consulta>")
				a.emit(uiEvent{kind: evDone})
				return
			}
			a.emit(uiEvent{kind: evStatus, status: "Buscando en web..."})
			results, err := websearch.Search(workCtx, query, cfgSnapshot.WebMaxResults)
			if err != nil {
				a.emit(uiEvent{kind: evDone, err: fmt.Errorf("error en búsqueda web: %w", err)})
				return
			}
			if len(results) == 0 {
				a.emitLog(msgSystem, "No se encontraron resultados.")
				a.emit(uiEvent{kind: evDone})
				return
			}
			a.emit(uiEvent{kind: evSetSearchResults, searchResults: results})
			formatted := websearch.FormatResultsForPrompt(query, results)
			searchTok := estimateTokens(formatted)
			var src strings.Builder
			fmt.Fprintf(&src, "Fuentes (%d) · herramienta /buscar (~%d tok):", len(results), searchTok)
			for i, r := range results {
				fmt.Fprintf(&src, "\n  %d. %s — %s", i+1, r.Title, r.URL)
			}
			src.WriteString("\n  Tip: usa /web 1 [pregunta] para abrir y preguntar sobre cualquiera de estos enlaces.")
			a.logEvent("WEB_SEARCH", fmt.Sprintf("q=%q res=%d tok~%d", query, len(results), searchTok))
			a.emit(uiEvent{kind: evAddTokens, tokens: searchTok})
			a.emitLog(msgSystem, src.String())
			userPrompt = fmt.Sprintf("Pregunta del usuario: %s\n\n%s", query, formatted)
			forceNoTools = true

		case prompt == "/web" || strings.HasPrefix(prompt, "/web "):
			rest := strings.TrimSpace(strings.TrimPrefix(prompt, "/web"))

			// Subcomando: /web temas
			if rest == "temas" || rest == "topics" || rest == "secciones" {
				if webSnap == nil {
					a.emitLog(msgWarn, "No hay ninguna página web cargada aún. Carga una primero con: /web <url> o /web <#>")
					a.emit(uiEvent{kind: evDone})
					return
				}
				if len(webSnap.Topics) == 0 {
					a.emitLog(msgWarn, fmt.Sprintf("No se detectó un índice estructurado de temas en %s.", webSnap.URL))
					a.emit(uiEvent{kind: evDone})
					return
				}
				var b strings.Builder
				fmt.Fprintf(&b, "Temas abordados en %s (%d secciones):", webSnap.URL, len(webSnap.Topics))
				for i, t := range webSnap.Topics {
					fmt.Fprintf(&b, "\n  %d. %s", i+1, t)
				}
				b.WriteString("\n\nTip: usa '/web ejemplos' para ver los bloques de código o '/web guardar <#ejemplo>' para guardarlos.")
				a.emitLog(msgOK, b.String())
				a.emit(uiEvent{kind: evDone})
				return
			}

			// Subcomando: /web ejemplos o /web codigo
			if rest == "ejemplos" || rest == "codigo" || rest == "código" || rest == "examples" {
				if webSnap == nil {
					a.emitLog(msgWarn, "No hay ninguna página web cargada aún. Carga una primero con: /web <url> o /web <#>")
					a.emit(uiEvent{kind: evDone})
					return
				}
				if len(webSnap.Examples) == 0 {
					a.emitLog(msgWarn, fmt.Sprintf("No se encontraron bloques de código en %s.", webSnap.URL))
					a.emit(uiEvent{kind: evDone})
					return
				}
				var b strings.Builder
				fmt.Fprintf(&b, "Ejemplos de código extraídos de %s (%d ejemplos):", webSnap.URL, len(webSnap.Examples))
				for _, ex := range webSnap.Examples {
					fmt.Fprintf(&b, "\n\n--- [Ejemplo %d] Sección: %s (%s) ---\n%s", ex.Index, ex.Section, ex.Lang, ex.Code)
				}
				b.WriteString("\n\nTip: usa /web guardar <#ejemplo> [nombre] para guardarlo en sandbox/ y memoria.")
				a.emitLog(msgOK, b.String())
				a.emit(uiEvent{kind: evDone})
				return
			}

			// Subcomando: /web guardar <#ejemplo> [nombre_archivo]
			if strings.HasPrefix(rest, "guardar ") || rest == "guardar" {
				arg := strings.TrimSpace(strings.TrimPrefix(rest, "guardar"))
				if webSnap == nil {
					a.emitLog(msgWarn, "No hay ninguna página web cargada para guardar ejemplos.")
					a.emit(uiEvent{kind: evDone})
					return
				}
				if len(webSnap.Examples) == 0 {
					a.emitLog(msgWarn, "La página actual no contiene ejemplos de código para guardar.")
					a.emit(uiEvent{kind: evDone})
					return
				}
				if arg == "" {
					a.emitLog(msgWarn, fmt.Sprintf("Indica qué ejemplo guardar (1 a %d). Ej: /web guardar 1 [archivo.py]", len(webSnap.Examples)))
					a.emit(uiEvent{kind: evDone})
					return
				}
				parts := strings.Fields(arg)
				idx, err := strconv.Atoi(parts[0])
				if err != nil || idx < 1 || idx > len(webSnap.Examples) {
					a.emitLog(msgWarn, fmt.Sprintf("Número de ejemplo inválido (%s). Debe ser entre 1 y %d.", parts[0], len(webSnap.Examples)))
					a.emit(uiEvent{kind: evDone})
					return
				}
				ex := webSnap.Examples[idx-1]
				customName := ""
				if len(parts) > 1 {
					customName = parts[1]
				}
				a.saveWebExample(workCtx, *webSnap, ex, customName)
				a.emit(uiEvent{kind: evDone})
				return
			}

			if rest == "" {
				msg := "Uso:\n  /web <url|#> [pregunta]  (ej: /web 1 ¿qué dice sobre precios?)\n  /web temas               (enumera los temas abordados en la última página)\n  /web ejemplos            (muestra los ejemplos de código extraídos)\n  /web guardar <#ejemplo>  (guarda el ejemplo oficial en sandbox y memoria)"
				if len(searchSnap) > 0 {
					var b strings.Builder
					b.WriteString(msg + "\n\nEnlaces guardados de la última búsqueda:")
					for i, r := range searchSnap {
						fmt.Fprintf(&b, "\n  %d. %s — %s", i+1, r.Title, r.URL)
					}
					msg = b.String()
				}
				a.emitLog(msgWarn, msg)
				a.emit(uiEvent{kind: evDone})
				return
			}
			parts := strings.SplitN(rest, " ", 2)
			rawTarget := strings.TrimSpace(parts[0])
			targetURL := rawTarget
			question := "Explica este artículo de forma clara en español, destacando los temas que aborda y los ejemplos de código encontrados."
			if len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
				question = strings.TrimSpace(parts[1])
			}
			// Permitir elegir enlaces por número posicional de /buscar (ej: /web 2, /web #2, /web 2. pregunta).
			numCandidate := strings.Trim(rawTarget, "#.")
			if numCandidate != "" {
				if idx, numErr := strconv.Atoi(numCandidate); numErr == nil {
					if len(searchSnap) == 0 {
						a.emitLog(msgWarn, "No hay enlaces de /buscar guardados aún. Ejecuta primero: /buscar <consulta>")
						a.emit(uiEvent{kind: evDone})
						return
					}
					if idx < 1 || idx > len(searchSnap) {
						a.emitLog(msgWarn, fmt.Sprintf("Número fuera de rango (%d). Usa un número entre 1 y %d.", idx, len(searchSnap)))
						a.emit(uiEvent{kind: evDone})
						return
					}
					picked := searchSnap[idx-1]
					targetURL = picked.URL
					a.logEvent("WEB_PICK", fmt.Sprintf("idx=%d url=%s", idx, picked.URL))
					a.emitLog(msgSystem, fmt.Sprintf("Enlace #%d de /buscar: %s — %s", idx, picked.Title, picked.URL))
				}
			}
			a.emit(uiEvent{kind: evStatus, status: "Consultando URL..."})
			page, err := websearch.FetchURL(workCtx, targetURL, webFetchChars)
			if err != nil {
				a.emit(uiEvent{kind: evDone, err: fmt.Errorf("error leyendo la página: %w", err)})
				return
			}
			a.emit(uiEvent{kind: evSetWebPage, webPage: &page})
			formatted := websearch.FormatPageForPromptBudgetWithInstructions(page, webPromptChars, cfgSnapshot.Prompts.WebInstructions)
			pageTok := estimateTokens(formatted)
			a.logEvent("WEB_FETCH", fmt.Sprintf("url=%s tok~%d budget=%d topics=%d ex=%d", page.URL, pageTok, effectiveBudget, len(page.Topics), len(page.Examples)))
			a.emit(uiEvent{kind: evAddTokens, tokens: pageTok})
			if page.Title != "" {
				a.emitLog(msgOK, fmt.Sprintf("Página: %s (%s) · %d temas · %d ejemplos de código · ~%d tok (ctx %d)", page.Title, page.URL, len(page.Topics), len(page.Examples), pageTok, effectiveBudget))
			} else {
				a.emitLog(msgOK, fmt.Sprintf("Página: %s · %d temas · %d ejemplos de código · ~%d tok (ctx %d)", page.URL, len(page.Topics), len(page.Examples), pageTok, effectiveBudget))
			}
			a.emitLog(msgSystem, "Tip: escribe 'dime los temas que aborda', /web temas, o /web ejemplos para ver los códigos.")
			userPrompt = fmt.Sprintf("Indicación del usuario: %s\n\n%s", question, formatted)
			forceNoTools = true

		case hasFileCommandPrefix(prompt):
			rest, isSummarizeAlias := stripFileCommandPrefix(prompt)
			filePath, instruction := parsePathAndInstruction(rest)
			if filePath == "" {
				a.emitLog(msgWarn, "Uso: /archivo <ruta> [orden]")
				a.emit(uiEvent{kind: evDone})
				return
			}
			if instruction == "" {
				if isSummarizeAlias {
					instruction = "Resume este archivo de forma clara y concisa en español."
				} else {
					instruction = "Resume los puntos principales de este archivo en español."
				}
			}
			fileLimit := min(maxFilePromptChars, webPromptChars+1500)
			content, totalRunes, truncated, err := readLocalTextFile(filePath, fileLimit)
			if err != nil {
				a.emit(uiEvent{kind: evDone, err: err})
				return
			}
			fileTok := estimateTokens(content)
			a.logEvent("FILE_READ", fmt.Sprintf("file=%s runes=%d trunc=%v tok~%d", filepath.Base(filePath), totalRunes, truncated, fileTok))
			a.emit(uiEvent{kind: evAddTokens, tokens: fileTok})
			if truncated {
				a.emitLog(msgSystem, fmt.Sprintf("Archivo cargado: %s (%d de %d car., truncado · ~%d tok).", filepath.Base(filePath), fileLimit, totalRunes, fileTok))
			} else {
				a.emitLog(msgSystem, fmt.Sprintf("Archivo cargado: %s (%d car. · ~%d tok).", filepath.Base(filePath), totalRunes, fileTok))
			}
			userPrompt = fmt.Sprintf(
				"Indicación del usuario: %s\n\nContenido del archivo %q (%s):\n---\n%s\n---\n\nResponde a la indicación del usuario basándote en el contenido del archivo anterior sin inventar datos que no aparezcan.",
				instruction, filepath.Base(filePath), filePath, content,
			)
			forceNoTools = true

		case !strings.HasPrefix(prompt, "/"):
			if targetURL, question, ok := extractDirectURLIntent(prompt); ok {
				a.emit(uiEvent{kind: evStatus, status: "Leyendo página..."})
				page, err := websearch.FetchURL(workCtx, targetURL, webFetchChars)
				if err != nil {
					a.emit(uiEvent{kind: evDone, err: fmt.Errorf("error leyendo la página: %w (no se usó el modelo para evitar inventar)", err)})
					return
				}
				a.emit(uiEvent{kind: evSetWebPage, webPage: &page})
				formatted := websearch.FormatPageForPromptBudgetWithInstructions(page, webPromptChars, cfgSnapshot.Prompts.WebInstructions)
				pageTok := estimateTokens(formatted)
				a.logEvent("WEB_FETCH", fmt.Sprintf("auto url=%s tok~%d budget=%d topics=%d ex=%d", page.URL, pageTok, effectiveBudget, len(page.Topics), len(page.Examples)))
				a.emit(uiEvent{kind: evAddTokens, tokens: pageTok})
				if page.Title != "" {
					a.emitLog(msgOK, fmt.Sprintf("Página: %s (%s) · %d temas · %d ejemplos · lectura auto (~%d tok)", page.Title, page.URL, len(page.Topics), len(page.Examples), pageTok))
				} else {
					a.emitLog(msgOK, fmt.Sprintf("Página: %s · %d temas · %d ejemplos · lectura auto (~%d tok)", page.URL, len(page.Topics), len(page.Examples), pageTok))
				}
				a.emitLog(msgSystem, "Tip: escribe 'dime los temas que aborda', /web temas, /web ejemplos o /web guardar <#>.")
				userPrompt = fmt.Sprintf("Indicación del usuario: %s\n\n%s", question, formatted)
				forceNoTools = true
			} else if webSnap != nil && hasWebFollowUpIntent(prompt) {
				userPrompt = prompt + formatActiveWebReference(*webSnap)
				forceNoTools = true
			}
		}

		historySnap = append(historySnap, llama.Message{Role: "user", Content: userPrompt})
		memBlock := a.mem.FormatSystemBlockWithEmbedder(workCtx, a.router.embedder(&cfgSnapshot), prompt, 8)
		truthBlock := a.truthContextBlock(active.Name, prompt, memBlock, 4)
		sysText := active.SystemText + memBlock + truthBlock
		reqMsgs := make([]llama.Message, 0, len(historySnap)+1)
		reqMsgs = append(reqMsgs, llama.Message{Role: "system", Content: sysText})
		reqMsgs = append(reqMsgs, historySnap...)
		turnStartIdx := max(1, len(reqMsgs)-1)

		activeClient, targetLabel, modelSlot := a.router.forRoleWithSlot(workCtx, &cfgSnapshot, active.Name, a.emitLog)
		effectiveBudget = resolveBudgetForClient(activeClient, modelSlot)
		var tools []llama.Tool
		if !forceNoTools {
			t := active.Tools
			tools = llama.ToolsFromNames(t.SaveError, t.SearchMemory, t.WebSearch, t.FetchURL)
		}

		start := time.Now()
		for round := 0; round < 3; round++ {
			var trimNote string
			var trimmed bool
			reqMsgs, trimNote, trimmed = fitMessagesToBudget(reqMsgs, turnStartIdx, tools, effectiveBudget, active.MaxTokens)
			if trimmed {
				a.logEvent("CTX_TRIM", fmt.Sprintf("slot=%s budget=%d note=%q", modelSlot, effectiveBudget, trimNote))
				a.emitLog(msgWarn, trimNote)
			}
			estPromptTok := estimateRequestPromptTokens(reqMsgs, tools)
			reqMaxTokens := safeReqMaxTokens(active.MaxTokens, estPromptTok, effectiveBudget)

			a.emit(uiEvent{kind: evStatus, status: fmt.Sprintf("Generando (%s %s @ %s)...", modelSlot, active.Name, shortHostPort(targetLabel))})
			a.emit(uiEvent{kind: evStartStream, prefix: "IA > "})

			// Capturar el pensamiento / razonamiento acumulado o el bloque de prompt enviado al modelo
			thoughtSummary := fmt.Sprintf("[%s] Pregunta/Turno %s (Modelo: %s · Host: %s)\nPrompt principal:\n%s",
				time.Now().Format("15:04:05"), active.Name, active.Model, shortHostPort(targetLabel), truncateOneBlock(userPrompt, 1200))
			a.lastThought = thoughtSummary
			a.thoughtHistory = append(a.thoughtHistory, thoughtSummary)
			if len(a.thoughtHistory) > 50 {
				a.thoughtHistory = a.thoughtHistory[len(a.thoughtHistory)-50:]
			}

			res, err := activeClient.ChatStream(workCtx, llama.ChatRequest{
				Model:         active.Model,
				Messages:      reqMsgs,
				Tools:         tools,
				Stream:        true,
				Temperature:   active.Temperature,
				TopP:          active.TopP,
				MaxTokens:     reqMaxTokens,
				RepeatPenalty: active.RepeatPenalty,
			}, func(delta string, _ llama.StreamChunk) error {
				a.emit(uiEvent{kind: evDelta, text: delta})
				return nil
			})

			if err != nil {
				if workCtx.Err() != nil {
					a.emit(uiEvent{kind: evDone})
					return
				}
				if pTok, nCtx, ok := parseContextExceededError(err); ok {
					effectiveBudget = nCtx
					a.emit(uiEvent{kind: evSetCtxBudget, modelSlot: modelSlot, tokens: nCtx})
					a.logEvent("CTX_OVERFLOW_RETRY", fmt.Sprintf("slot=%s server_n_ctx=%d sent=%d", modelSlot, nCtx, pTok))
					a.emitLog(msgWarn, fmt.Sprintf("llama-server (%s) tiene n_ctx real = %d tok (el envío ocupó %d tok). Ajustando al límite real (%d) y reintentando con contexto compacto...",
						modelSlot, nCtx, pTok, nCtx))

					// Calcular recorte proporcional usando el conteo real del servidor para garantizar que entre en nCtx.
					reserveOut := min(active.MaxTokens, max(256, nCtx/4))
					targetTok := max(320, nCtx-reserveOut-220)
					if pTok > targetTok {
						scaled := int(float64(estPromptTok) * (float64(targetTok) / float64(pTok)) * 0.85)
						if scaled < targetTok {
							targetTok = max(280, scaled)
						}
					}
					reqMsgs, _, _ = fitMessagesToBudget(reqMsgs, len(reqMsgs)-1, tools, targetTok+reserveOut+140, active.MaxTokens)
					reqMaxTokens = safeReqMaxTokens(active.MaxTokens, estimateRequestPromptTokens(reqMsgs, tools), nCtx)
					a.emit(uiEvent{kind: evStartStream, prefix: "IA > "})
					res, err = activeClient.ChatStream(workCtx, llama.ChatRequest{
						Model:         active.Model,
						Messages:      reqMsgs,
						Tools:         tools,
						Stream:        true,
						Temperature:   active.Temperature,
						TopP:          active.TopP,
						MaxTokens:     reqMaxTokens,
						RepeatPenalty: active.RepeatPenalty,
					}, func(delta string, _ llama.StreamChunk) error {
						a.emit(uiEvent{kind: evDelta, text: delta})
						return nil
					})
				}
				if err != nil {
					if workCtx.Err() != nil {
						a.emit(uiEvent{kind: evDone})
						return
					}
					a.emit(uiEvent{kind: evDone, err: fmt.Errorf("error de inferencia: %w", err)})
					return
				}
			}

			promptTok, genTok, totalTok, approx := responseTokenStats(res, reqMsgs, tools)
			toolSchemaTok := llama.EstimateToolTokens(tools)
			tilde := ""
			if approx {
				tilde = "~"
			}
			a.emit(uiEvent{kind: evSetCtxUsed, modelSlot: modelSlot, tokens: totalTok})

			if len(res.ToolCalls) == 0 {
				nextHistory := append(append([]llama.Message(nil), historySnap...), llama.Message{Role: "assistant", Content: res.Text})
				a.emit(uiEvent{kind: evSetHistory, history: nextHistory})
				speedPart := ""
				speedVal := 0.0
				if res.Timings != nil && res.Timings.PredictedPerSecond > 0 {
					speedVal = res.Timings.PredictedPerSecond
					speedPart = fmt.Sprintf(" · %.1f tok/s", speedVal)
				}
				schemaPart := ""
				if toolSchemaTok > 0 {
					schemaPart = fmt.Sprintf(" (herram ~%d)", toolSchemaTok)
				}
				meta := fmt.Sprintf("[%s · %s · ent: %s%d · sal: %s%d · total: %s%d tok%s%s · %s]",
					active.Name,
					shortHostPort(targetLabel),
					tilde, promptTok,
					tilde, genTok,
					tilde, totalTok,
					schemaPart,
					speedPart,
					time.Since(start).Round(time.Millisecond),
				)
				a.logEvent("LLM_RESPONSE", fmt.Sprintf("perfil=%s host=%s ent=%s%d sal=%s%d total=%s%d tok/s=%.1f", active.Name, shortHostPort(targetLabel), tilde, promptTok, tilde, genTok, tilde, totalTok, speedVal))
				a.emit(uiEvent{kind: evEndStream, text: meta})
				a.emit(uiEvent{kind: evDone})
				return
			}

			a.logEvent("LLM_TOOL_ROUND", fmt.Sprintf("perfil=%s ent=%s%d sal=%s%d total=%s%d herram~%d calls=%d", active.Name, tilde, promptTok, tilde, genTok, tilde, totalTok, toolSchemaTok, len(res.ToolCalls)))
			a.emit(uiEvent{kind: evEndStream, text: fmt.Sprintf("[ronda herramienta · ent: %s%d · sal: %s%d · total: %s%d tok (herram ~%d)]",
				tilde, promptTok, tilde, genTok, tilde, totalTok, toolSchemaTok)})

			reqMsgs = append(reqMsgs, llama.Message{Role: "assistant", Content: res.Text, ToolCalls: res.ToolCalls})

			var toolSummaryParts []string
			for _, tc := range res.ToolCalls {
				toolSummaryParts = append(toolSummaryParts, fmt.Sprintf("Herramienta: %s\nArgumentos:\n%s", tc.Function.Name, tc.Function.Arguments))
			}
			if len(toolSummaryParts) > 0 {
				tcThought := fmt.Sprintf("[%s] Llamada a herramientas en %s:\n%s\nRespuesta del modelo:\n%s",
					time.Now().Format("15:04:05"), active.Name, strings.Join(toolSummaryParts, "\n\n"), truncateOneBlock(res.Text, 800))
				a.lastThought = tcThought
				a.thoughtHistory = append(a.thoughtHistory, tcThought)
				if len(a.thoughtHistory) > 50 {
					a.thoughtHistory = a.thoughtHistory[len(a.thoughtHistory)-50:]
				}
			}

			for _, tc := range res.ToolCalls {
				var toolOutput string
				switch tc.Function.Name {
				case "buscar_errores":
					if !active.Tools.SearchMemory {
						toolOutput = "Herramienta buscar_errores desactivada por el usuario."
						break
					}
					var args searchErrorArgs
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
					found := a.mem.SearchSemantic(workCtx, a.router.embedder(&cfgSnapshot), args.Query, 5)
					raw, _ := json.Marshal(found)
					toolOutput = string(raw)
					tTok := estimateTokens(toolOutput)
					a.logEvent("TOOL_CALL", fmt.Sprintf("buscar_errores q=%q res=%d tok~%d", args.Query, len(found), tTok))
					a.emit(uiEvent{kind: evAddTokens, tokens: tTok})
					a.emitLog(msgSystem, fmt.Sprintf("[herramienta buscar_errores: %q · %d res. · ~%d tok]", args.Query, len(found), tTok))

				case "guardar_error":
					if !active.Tools.SaveError {
						toolOutput = "Herramienta guardar_error desactivada por el usuario."
						break
					}
					var args saveErrorArgs
					if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
						toolOutput = "Argumentos inválidos para guardar_error."
						break
					}
					summary := args.Solution
					if args.Context != "nota" && args.Error != args.Solution {
						summary = fmt.Sprintf("%s -> %s", truncateOneLine(args.Error, 90), truncateOneLine(args.Solution, 120))
					}
					if a.askConfirm(workCtx, "Guardar en memoria", summary, "S: Guardar", "N: Cancelar") {
						saved, err := a.mem.Save(args.Context, args.Error, args.Solution, args.Tags)
						if err != nil {
							toolOutput = fmt.Sprintf("No se pudo guardar: %v", err)
						} else {
							a.logEvent("MEMORY_SAVE", fmt.Sprintf("tool=guardar_error id=%s", saved.ID))
							a.emitLog(msgOK, fmt.Sprintf("Guardado en memoria (%s).", saved.ID))
							toolOutput = fmt.Sprintf("Guardado confirmado por el usuario con ID %s.", saved.ID)
						}
					} else {
						a.emitLog(msgSystem, "Guardado cancelado.")
						toolOutput = "El usuario canceló el guardado en memoria."
					}
					tTok := estimateTokens(toolOutput)
					a.logEvent("TOOL_CALL", fmt.Sprintf("guardar_error tok~%d", tTok))
					a.emit(uiEvent{kind: evAddTokens, tokens: tTok})
					a.emitLog(msgSystem, fmt.Sprintf("[herramienta guardar_error · ~%d tok]", tTok))

				case "buscar_web":
					if !active.Tools.WebSearch {
						toolOutput = "Herramienta buscar_web desactivada por el usuario."
						break
					}
					var args searchWebArgs
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
					maxRes := args.MaxResults
					if maxRes <= 0 {
						maxRes = cfgSnapshot.WebMaxResults
					}
					results, err := websearch.Search(workCtx, args.Query, maxRes)
					if err != nil {
						toolOutput = fmt.Sprintf("Error buscando en la web: %v", err)
					} else {
						if len(results) > 0 {
							a.emit(uiEvent{kind: evSetSearchResults, searchResults: results})
						}
						toolOutput = websearch.FormatResultsForPrompt(args.Query, results)
					}
					tTok := estimateTokens(toolOutput)
					a.logEvent("TOOL_CALL", fmt.Sprintf("buscar_web q=%q res=%d tok~%d", args.Query, len(results), tTok))
					a.emit(uiEvent{kind: evAddTokens, tokens: tTok})
					a.emitLog(msgSystem, fmt.Sprintf("[herramienta buscar_web: %q · %d res. · ~%d tok]", args.Query, len(results), tTok))

				case "leer_pagina":
					if !active.Tools.FetchURL {
						toolOutput = "Herramienta leer_pagina desactivada por el usuario."
						break
					}
					var args fetchWebArgs
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
					tFetch, tPrompt := computeWebCharBudgets(effectiveBudget, active.MaxTokens)
					page, err := websearch.FetchURL(workCtx, args.URL, tFetch)
					if err != nil {
						toolOutput = fmt.Sprintf("Error leyendo la página: %v", err)
					} else {
						a.emit(uiEvent{kind: evSetWebPage, webPage: &page})
						toolOutput = websearch.FormatPageForPromptBudgetWithInstructions(page, tPrompt, cfgSnapshot.Prompts.WebInstructions)
					}
					tTok := estimateTokens(toolOutput)
					a.logEvent("TOOL_CALL", fmt.Sprintf("leer_pagina url=%s tok~%d", args.URL, tTok))
					a.emit(uiEvent{kind: evAddTokens, tokens: tTok})
					a.emitLog(msgSystem, fmt.Sprintf("[herramienta leer_pagina: %s · ~%d tok]", args.URL, tTok))

				default:
					if a.registry != nil {
						if handled, out, callErr := a.registry.DispatchToolCall(workCtx, tuiUIHost{app: a}, a.hub, tc); handled {
							if callErr != nil {
								toolOutput = fmt.Sprintf("Error en herramienta %s: %v", tc.Function.Name, callErr)
							} else {
								toolOutput = out
							}
							tTok := estimateTokens(toolOutput)
							a.logEvent("TOOL_CALL", fmt.Sprintf("mod=%s tok~%d", tc.Function.Name, tTok))
							a.emit(uiEvent{kind: evAddTokens, tokens: tTok})
							break
						}
					}
					toolOutput = "Herramienta no soportada."
				}

				reqMsgs = append(reqMsgs, llama.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    toolOutput,
				})
			}
		}

		a.emit(uiEvent{kind: evDone})
	}()
}

func (a *app) startPlanCreation(goal string) {
	if strings.TrimSpace(goal) == "" {
		a.addLog(msgWarn, "Uso: /plan <objetivo>")
		return
	}
	a.cfg.SetProfile("agente")
	a.busy = true
	a.busyStatus = "Organizando plan (agente)..."
	workCtx, cancel := context.WithCancel(a.ctx)
	a.taskCancel = cancel
	cfgSnapshot := cloneConfig(a.cfg)
	active := a.cfg.ActiveProfile()

	go func() {
		defer cancel()
		activeClient, targetLabel := a.router.forRole(workCtx, &cfgSnapshot, "agente", a.emitLog)
		a.emitLog(msgSystem, fmt.Sprintf("[Planificador agente @ %s] Organizando: %s", shortHostPort(targetLabel), goal))
		memBlock := a.mem.FormatSystemBlockWithEmbedder(workCtx, a.router.embedder(&cfgSnapshot), goal, 6)
		memBlock += a.truthContextBlock("agente", goal, memBlock, 4)

		exhaustive := strings.HasPrefix(strings.ToLower(strings.TrimSpace(goal)), "exhaustivo ")
		cleanGoal := strings.TrimSpace(goal)
		extraPlanRule := ""
		if exhaustive {
			cleanGoal = strings.TrimSpace(goal[len("exhaustivo "):])
			extraPlanRule = "\n" + cfgSnapshot.Prompts.PlannerExhaustive
		}

		if lockedScript := planner.ExtractSingleGoalScript(cleanGoal); lockedScript != "" {
			extraPlanRule += fmt.Sprintf("\nARCHIVO OBLIGATORIO: el usuario pidió EXACTAMENTE '%s'. Usa '%s' en la tercera columna y en los títulos; NO lo renombres ni inventes otro archivo.", lockedScript, lockedScript)
		}

		sysPrompt := active.SystemText + memBlock + "\n\n" + cfgSnapshot.Prompts.PlannerRules + extraPlanRule

		planMsgs := []llama.Message{
			{Role: "system", Content: sysPrompt},
			{Role: "user", Content: cleanGoal},
		}
		res, err := activeClient.ChatStream(workCtx, llama.ChatRequest{
			Model:         active.Model,
			Messages:      planMsgs,
			Stream:        true,
			Temperature:   0.15,
			TopP:          0.8,
			MaxTokens:     900,
			RepeatPenalty: 1.05,
		}, func(_ string, _ llama.StreamChunk) error {
			return nil
		})
		if err != nil {
			if workCtx.Err() != nil {
				a.emit(uiEvent{kind: evDone})
				return
			}
			a.emit(uiEvent{kind: evDone, err: fmt.Errorf("error generando plan: %w", err)})
			return
		}
		pTok, gTok, totTok, approx := responseTokenStats(res, planMsgs, nil)
		tilde := ""
		if approx {
			tilde = "~"
		}
		a.emit(uiEvent{kind: evAddTokens, tokens: totTok})

		plan := planner.ParseTasksFromLLM(goal, res.Text)
		if a.planStore != nil {
			if err := a.planStore.Save(plan); err != nil {
				a.emitLog(msgWarn, fmt.Sprintf("No se pudo guardar el plan en disco: %v", err))
			}
		}
		a.logEvent("PLAN_CREATE", fmt.Sprintf("tareas=%d tok=%s%d goal=%q", len(plan.Tasks), tilde, totTok, truncateOneLine(goal, 80)))
		a.emitLog(msgOK, fmt.Sprintf("Plan guardado con %d tareas (ent: %s%d · sal: %s%d · total: %s%d tok). Pulsa [F5 Plan] o [F6 Ejecutar].",
			len(plan.Tasks), tilde, pTok, tilde, gTok, tilde, totTok))
		for _, t := range plan.Tasks {
			sc := ""
			if t.Script != "" {
				sc = " · " + t.Script
			}
			a.emitLog(msgSystem, fmt.Sprintf("  #%d (%s%s) %s", t.ID, t.Role, sc, t.Title))
		}
		a.emit(uiEvent{kind: evReloadPlan})
		a.emit(uiEvent{kind: evDone})
	}()
}

func (a *app) startExecutionLoop(rawArgs string) {
	if a.planStore == nil {
		a.addLog(msgError, "El almacén de planes no está disponible.")
		return
	}
	a.cfg.SetProfile("agente")
	a.busy = true
	a.busyStatus = "Ejecutando bucle..."
	workCtx, cancel := context.WithCancel(a.ctx)
	a.taskCancel = cancel
	cfgSnapshot := cloneConfig(a.cfg)
	pipOpts := a.pipOptions()
	goOpts := a.goOptions()

	go func() {
		defer cancel()
		maxLoops := cfgSnapshot.AgentMaxLoops
		sleepDur := time.Duration(cfgSnapshot.AgentSleepSec) * time.Second

		remainingArgs := strings.TrimSpace(rawArgs)
		if strings.HasPrefix(remainingArgs, "--pasos ") {
			parts := strings.Fields(remainingArgs)
			if len(parts) >= 2 {
				if n, err := strconv.Atoi(parts[1]); err == nil && n > 0 && n <= 30 {
					maxLoops = n
				}
				remainingArgs = strings.TrimSpace(strings.Join(parts[2:], " "))
			}
		}

		var plan *planner.Plan
		var err error
		if remainingArgs != "" {
			scriptName, order := parsePathAndInstruction(remainingArgs)
			if order == "" {
				order = fmt.Sprintf("Ejecuta %s dentro del sandbox, verifica el resultado y explica si hay errores.", scriptName)
			}
			plan = &planner.Plan{
				Goal: order,
				Tasks: []planner.Task{
					{
						ID:     1,
						Title:  order,
						Role:   "programador",
						Script: scriptName,
						Status: "pendiente",
					},
				},
			}
			_ = a.planStore.Save(plan)
			a.emit(uiEvent{kind: evReloadPlan})
		} else {
			plan, err = a.planStore.Load()
			if err != nil {
				a.emit(uiEvent{kind: evDone, err: fmt.Errorf("error cargando plan: %w", err)})
				return
			}
			if plan == nil || len(plan.Tasks) == 0 {
				a.emitLog(msgWarn, "No hay tareas pendientes. Crea un plan primero con: /plan <objetivo>")
				a.emit(uiEvent{kind: evDone})
				return
			}
		}

		a.logEvent("LOOP_START", fmt.Sprintf("max=%d sleep=%s sandbox=%v", maxLoops, sleepDur, cfgSnapshot.SandboxEnabled))
		a.emitLog(msgSystem, fmt.Sprintf("=== BUCLE CONTROLADO · máx %d · sleep %s · sandbox %v ===", maxLoops, sleepDur, cfgSnapshot.SandboxEnabled))

		executed := 0
		executedScripts := make(map[string]bool)
		lastScriptSummary := ""
		lastScriptName := ""
		lastScriptFailed := false

		for i := range plan.Tasks {
			if executed >= maxLoops {
				a.emitLog(msgWarn, fmt.Sprintf("Límite de %d bucles alcanzado. Pulsa [F6 Ejecutar] para continuar.", maxLoops))
				break
			}
			if workCtx.Err() != nil {
				a.emit(uiEvent{kind: evDone})
				return
			}
			task := &plan.Tasks[i]
			if task.Status == "ok" {
				continue
			}

			executed++
			task.Attempts++
			task.Status = "en_curso"
			_ = a.planStore.Save(plan)
			a.emit(uiEvent{kind: evReloadPlan})

			role := task.Role
			if role == "" {
				role = "agente"
			}
			roleClient, targetLabel, roleSlot := a.router.forRoleWithSlot(workCtx, &cfgSnapshot, role, a.emitLog)
			roleProfile := cfgSnapshot.Profiles[role]
			if roleProfile.Name == "" {
				roleProfile = cfgSnapshot.ActiveProfile()
			}

			a.logEvent("LOOP_STEP", fmt.Sprintf("bucle=%d/%d tarea=%d rol=%s host=%s", executed, maxLoops, task.ID, role, shortHostPort(targetLabel)))
			a.emit(uiEvent{kind: evStatus, status: fmt.Sprintf("Bucle %d/%d · #%d (%s @ %s)", executed, maxLoops, task.ID, role, shortHostPort(targetLabel))})
			a.emitLog(msgSystem, fmt.Sprintf("[bucle %d/%d · #%d · %s @ %s] %s", executed, maxLoops, task.ID, role, shortHostPort(targetLabel), task.Title))

			memQuery := task.Title + " " + task.Script
			memBlock := a.mem.FormatSystemBlockWithEmbedder(workCtx, a.router.embedder(&cfgSnapshot), memQuery, 6)
			memBlock += a.truthContextBlock(role, memQuery, memBlock, 4)

			lowerTitle := strings.ToLower(task.Title)
			isWriteTask := strings.HasPrefix(lowerTitle, "escribir ") || strings.HasPrefix(lowerTitle, "crear ") || strings.HasPrefix(lowerTitle, "generar ")
			if task.Script != "" && cfgSnapshot.SandboxEnabled && !isWriteTask && !executedScripts[task.Script] {
				safeRoot, rootErr := sandbox.ResolveSafeRoot(cfgSnapshot.SandboxDir)
				if rootErr == nil {
					if _, valErr := sandbox.ValidateScriptPath(safeRoot, task.Script, cfgSnapshot.SandboxAllowedExt); valErr == nil {
						executedScripts[task.Script] = true
						a.emitLog(msgSystem, fmt.Sprintf("Ejecutando script seguro: %s (timeout %ds)...", task.Script, cfgSnapshot.SandboxTimeoutSec))
						runRes := sandbox.RunScript(workCtx, sandbox.RunOptions{
							SafeRoot:       safeRoot,
							ScriptPath:     task.Script,
							AllowedExts:    cfgSnapshot.SandboxAllowedExt,
							Timeout:        time.Duration(cfgSnapshot.SandboxTimeoutSec) * time.Second,
							MaxOutputChars: cfgSnapshot.SandboxMaxOutputChars,
						})
						errSummary := ""
						if runRes.Err != nil {
							errSummary = runRes.Err.Error()
						}
						auditRep := sandbox.AnalyzeOutput(task.Script, runRes.ExitCode, runRes.Output, errSummary)
						lastScriptName = task.Script
						outPreview := truncateOneBlock(strings.TrimSpace(runRes.Output), 1200)
						if outPreview == "" {
							outPreview = "(sin salida)"
						}
						if !auditRep.HasFailures() {
							lastScriptSummary = fmt.Sprintf("%s\nSalida:\n%s", sandbox.FormatAuditReport(auditRep), runRes.Output)
							if auditRep.IsProven() {
								lastScriptFailed = false
								a.logEvent("SANDBOX_RUN", fmt.Sprintf("script=%s exit=0 ok=%d dur=%s", task.Script, auditRep.PassedCount, runRes.Duration.Round(time.Millisecond)))
								a.emitLog(msgOK, fmt.Sprintf("Script VERIFICADO (%s) · %s\nSalida real:\n%s", runRes.Duration.Round(time.Millisecond), auditRep.SummaryLine, outPreview))
								task.Status = "ok"
								task.Result = auditRep.SummaryLine
								_ = a.planStore.Save(plan)
								a.emit(uiEvent{kind: evReloadPlan})
								if a.truth != nil && a.askConfirm(workCtx, "Guardar éxito probado en Memoria de Verdad", fmt.Sprintf("%s · %s", task.Script, auditRep.SummaryLine), "S: Guardar", "N: Omitir") {
									lang := firstNonEmpty(sandbox.ScriptLang(task.Script), "general")
									a.saveTruthWithCheck(workCtx, truth.Entry{
										RoleAccess: "todos",
										Lang:       lang,
										Kind:       truth.KindSuccess,
										Title:      "Ejecución verificada: " + task.Script,
										Script:     task.Script,
										Result:     auditRep.SummaryLine + "\n" + truncateOneBlock(runRes.Output, 600),
										Tags:       []string{"sandbox", "verificado", lang},
										Reviewed:   true,
									}, true, true)
								}
							} else {
								lastScriptFailed = true
								a.logEvent("SANDBOX_UNVERIFIED", fmt.Sprintf("script=%s exit=0 ok=0 warn=%d dur=%s", task.Script, len(auditRep.WarningLines), runRes.Duration.Round(time.Millisecond)))
								a.emitLog(msgWarn, fmt.Sprintf("Ejecución SIN PRUEBAS (%s) · %s\nSalida real:\n%s", runRes.Duration.Round(time.Millisecond), auditRep.SummaryLine, outPreview))
								a.emitLog(msgWarn, "No se ofrece guardar como [PROBADO] porque no se detectaron asserts ni tests automáticos (ok=0). Revisa la salida real.")
								task.Status = "error"
								task.Result = "SIN PRUEBAS: " + auditRep.SummaryLine
								_ = a.planStore.Save(plan)
								a.emit(uiEvent{kind: evReloadPlan})
							}
							if sleepDur > 0 && executed < maxLoops && hasMorePending(plan.Tasks[i+1:]) {
								a.emit(uiEvent{kind: evStatus, status: fmt.Sprintf("Enfriando %s...", sleepDur)})
								if !sleepWithContext(workCtx, sleepDur) {
									a.emit(uiEvent{kind: evDone})
									return
								}
							}
							continue
						}

						a.logEvent("SANDBOX_RUN", fmt.Sprintf("script=%s exit=%d ok=%d fail=%d hidden=%v err=%s",
							task.Script, runRes.ExitCode, auditRep.PassedCount, auditRep.FailedCount, auditRep.HasHiddenFailures,
							truncateOneLine(firstNonEmpty(auditRep.SummaryLine, firstNonEmpty(errSummary, runRes.Output)), 100)))
						a.emitLog(msgError, sandbox.FormatAuditReport(auditRep)+"\nSalida real:\n"+outPreview)

						fixedOK, repSummary := a.repairAndVerifyLoop(
							workCtx, &cfgSnapshot, pipOpts, goOpts, safeRoot,
							plan, task, roleClient, roleProfile, roleSlot, memBlock,
							runRes, &executed, maxLoops, sleepDur,
						)
						lastScriptFailed = !fixedOK
						lastScriptSummary = repSummary

						if sleepDur > 0 && executed < maxLoops && hasMorePending(plan.Tasks[i+1:]) {
							a.emit(uiEvent{kind: evStatus, status: fmt.Sprintf("Enfriando %s...", sleepDur)})
							if !sleepWithContext(workCtx, sleepDur) {
								a.emit(uiEvent{kind: evDone})
								return
							}
						}
						continue
					}
				}
			}

			taskPrompt := fmt.Sprintf("Objetivo general: %s\nTarea #%d: %s", plan.Goal, task.ID, task.Title)
			isReviewTask := role == "agente" && lastScriptSummary != ""
			if isReviewTask {
				if lastScriptName != "" && cfgSnapshot.SandboxEnabled {
					if safeRoot, rootErr := sandbox.ResolveSafeRoot(cfgSnapshot.SandboxDir); rootErr == nil {
						if _, codeText, rErr := sandbox.ReadSafeScript(safeRoot, lastScriptName, cfgSnapshot.SandboxAllowedExt); rErr == nil && strings.TrimSpace(codeText) != "" {
							taskPrompt += fmt.Sprintf("\n\nCódigo real actual de %s:\n```\n%s\n```", lastScriptName, truncateOneBlock(strings.TrimSpace(codeText), 2500))
						}
					}
				}
				taskPrompt += "\n\nResultado real del sandbox:\n" + lastScriptSummary
				if lastScriptFailed {
					taskPrompt += "\n\nATENCIÓN CRÍTICA: El sandbox YA FALLÓ o quedó SIN PRUEBAS válidas. NO puedes aprobar el script como OK; explica el fallo en lenguaje llano."
				}
				taskPrompt += "\n\n" + cfgSnapshot.Prompts.ReviewRules
			} else if isWriteTask && role == "programador" {
				goalLow := strings.ToLower(plan.Goal)
				if strings.Contains(goalLow, "valid") || strings.Contains(goalLow, "caso") || strings.Contains(goalLow, "test") ||
					strings.Contains(goalLow, "prueba") || strings.Contains(goalLow, "verific") || strings.Contains(goalLow, "comprob") ||
					strings.Contains(goalLow, "assert") {
					taskPrompt += "\n\n" + cfgSnapshot.Prompts.VerifyRules
				}
			}
			if task.Script != "" {
				taskPrompt += fmt.Sprintf("\nArchivo sugerido en sandbox: %s (si entregas código, inclúyelo en un único bloque ``` ... ```).", task.Script)
			}

			taskMsgs := []llama.Message{
				{Role: "system", Content: roleProfile.SystemText + memBlock},
				{Role: "user", Content: taskPrompt},
			}
			a.emit(uiEvent{kind: evStartStream, prefix: fmt.Sprintf("IA (%s) > ", role)})
			res, chatErr := roleClient.ChatStream(workCtx, llama.ChatRequest{
				Model:         roleProfile.Model,
				Messages:      taskMsgs,
				Stream:        true,
				Temperature:   roleProfile.Temperature,
				TopP:          roleProfile.TopP,
				MaxTokens:     roleProfile.MaxTokens,
				RepeatPenalty: roleProfile.RepeatPenalty,
			}, func(delta string, _ llama.StreamChunk) error {
				a.emit(uiEvent{kind: evDelta, text: delta})
				return nil
			})

			if chatErr != nil {
				if workCtx.Err() != nil {
					a.emit(uiEvent{kind: evDone})
					return
				}
				a.emitLog(msgError, fmt.Sprintf("Error en tarea #%d: %v", task.ID, chatErr))
				task.Status = "error"
				task.Result = truncateOneLine(chatErr.Error(), 160)
				_ = a.planStore.Save(plan)
				a.emit(uiEvent{kind: evReloadPlan})
			} else {
				tp, tg, tt, tApprox := responseTokenStats(res, taskMsgs, nil)
				tTilde := ""
				if tApprox {
					tTilde = "~"
				}
				a.emit(uiEvent{kind: evAddTokens, modelSlot: roleSlot, tokens: tt})
				a.emit(uiEvent{kind: evEndStream, text: fmt.Sprintf("[tarea #%d · %s · ent: %s%d · sal: %s%d · total: %s%d tok]", task.ID, role, tTilde, tp, tTilde, tg, tTilde, tt)})
				upperRes := strings.ToUpper(res.Text)
				if isReviewTask && (lastScriptFailed || strings.Contains(upperRes, "VEREDICTO: FALLO")) {
					task.Status = "error"
					if lastScriptFailed {
						task.Result = "Sandbox falló / sin pruebas — el revisor no puede aprobarlo: " + truncateOneLine(res.Text, 120)
					} else {
						task.Result = "Revisión marcó FALLO: " + truncateOneLine(res.Text, 140)
					}
					a.logEvent("REVIEW_FAIL", fmt.Sprintf("tarea=%d script=%s sandbox_failed=%v", task.ID, lastScriptName, lastScriptFailed))
					a.emitLog(msgError, fmt.Sprintf("No verificado: %s falló en el sandbox o la revisión marcó FALLO (no se da por bueno aunque el modelo diga OK).", firstNonEmpty(lastScriptName, "el script")))
				} else {
					task.Status = "ok"
					task.Result = truncateOneLine(res.Text, 160)
				}

				if task.Script != "" && cfgSnapshot.SandboxEnabled {
					if codeBlock := extractBestScriptBlock(res.Text); codeBlock != "" {
						targetInfo := fmt.Sprintf("%s/%s (%d bytes)", cfgSnapshot.SandboxDir, task.Script, len(codeBlock))
						if a.askConfirm(workCtx, "Guardar script en sandbox", targetInfo, "S: Guardar", "N: Cancelar") {
							safeRoot, rootErr := sandbox.ResolveSafeRoot(cfgSnapshot.SandboxDir)
							if rootErr == nil {
								if written, wErr := sandbox.WriteSafeScript(safeRoot, task.Script, codeBlock, cfgSnapshot.SandboxAllowedExt); wErr == nil {
									a.logEvent("SANDBOX_WRITE", fmt.Sprintf("script=%s bytes=%d", written, len(codeBlock)))
									a.emitLog(msgOK, fmt.Sprintf("Script guardado en %s", written))
								} else {
									a.logEvent("SANDBOX_ERROR", wErr.Error())
									a.emitLog(msgError, fmt.Sprintf("No se pudo guardar en sandbox: %v", wErr))
								}
							}
						} else {
							a.emitLog(msgSystem, "Guardado de script cancelado.")
						}
					}
				}
				_ = a.planStore.Save(plan)
				a.emit(uiEvent{kind: evReloadPlan})
			}

			if sleepDur > 0 && executed < maxLoops && hasMorePending(plan.Tasks[i+1:]) {
				a.emit(uiEvent{kind: evStatus, status: fmt.Sprintf("Enfriando %s...", sleepDur)})
				if !sleepWithContext(workCtx, sleepDur) {
					a.emit(uiEvent{kind: evDone})
					return
				}
			}
		}

		hasErrors := false
		for _, t := range plan.Tasks {
			if t.Status == "error" {
				hasErrors = true
				break
			}
		}
		a.logEvent("LOOP_DONE", fmt.Sprintf("ejecutadas=%d errores=%v", executed, hasErrors))
		if hasErrors {
			a.emitLog(msgWarn, "Bucle finalizado CON FALLOS o tareas sin pruebas. Revisa [F5 Plan] antes de dar por bueno el resultado.")
		} else {
			a.emitLog(msgOK, "Bucle de ejecución finalizado. Pulsa [F5 Plan] para revisar el estado.")
		}
		a.emit(uiEvent{kind: evDone})
	}()
}

// --- Renderizado ANSI con barra inferior de botones clicables ---

func (a *app) render() {
	w := max(40, a.width)
	h := max(10, a.height)
	a.buttons = nil

	var out strings.Builder
	out.WriteString("\x1b[?25l\x1b[H") // ocultar cursor durante el dibujado

	// 1. Fila 1: barra superior de estado + salud compacta M1 / M2 / Embed.
	p := a.cfg.ActiveProfile()
	m1Dot := "M1:?"
	if a.health.primary == "OK" {
		m1Dot = "M1:OK"
	} else if a.health.primary == "SIN RESPUESTA" {
		m1Dot = "M1:ERR"
	}
	m2Dot := "M2:OFF"
	if a.cfg.MultiModelEnabled {
		if a.health.code == "OK" {
			m2Dot = "M2:OK"
		} else if a.health.code == "SIN RESPUESTA" {
			m2Dot = "M2:ERR"
		} else {
			m2Dot = "M2:?"
		}
	}
	eDot := "E:OFF"
	if a.cfg.EmbedEnabled {
		if a.health.embed == "OK" {
			eDot = "E:OK"
		} else if a.health.embed == "SIN RESPUESTA" {
			eDot = "E:ERR"
		} else {
			eDot = "E:?"
		}
	}
	sb := "OFF"
	if a.cfg.SandboxEnabled {
		sb = "ON"
	}
	headerText := fmt.Sprintf(" GoLlama TUI | %s | %s %s %s | SB:%s | H:%d/4",
		p.Label, m1Dot, m2Dot, eDot, sb, p.ActiveToolsCount())
	if a.busy && a.busyStatus != "" {
		headerText += " | " + a.busyStatus
	}
	headerText = padOrTrim(headerText, w)
	out.WriteString(ansiBgHeader + ansiBold + ansiFgCyan + headerText + ansiReset + "\r\n")

	// 2. Fila 2: contadores de contexto INDEPENDIENTES para M1 y M2 (nomic-embed-text excluido).
	slot := a.activeModelSlot()
	activeMC := a.ctxForSlot(slot)
	ctxColor := ansiFgGreen
	if activeMC.ratio() < 0.15 {
		ctxColor = ansiFgRed
	} else if activeMC.ratio() < 0.40 {
		ctxColor = ansiFgYellow
	}
	makeBar := func(mc *modelCTX, bw int) string {
		r := mc.ratio()
		fill := int(r * float64(bw))
		if mc.remaining() > 0 && fill == 0 {
			fill = 1
		}
		return strings.Repeat("█", fill) + strings.Repeat("░", max(0, bw-fill))
	}
	var ctxLine string
	if a.cfg.MultiModelEnabled && w >= 72 {
		m1Mark, m2Mark := "", ""
		if slot == "M1" {
			m1Mark = "*"
		} else {
			m2Mark = "*"
		}
		ctxLine = fmt.Sprintf(" %sM1[%s]%d/%d | %sM2[%s]%d/%d | ses:%d",
			m1Mark, makeBar(&a.ctxM1, 7), a.ctxM1.remaining(), a.ctxM1.effectiveBudget(),
			m2Mark, makeBar(&a.ctxM2, 7), a.ctxM2.remaining(), a.ctxM2.effectiveBudget(),
			a.sessionTokens)
	} else {
		bw := 14
		if w < 64 {
			bw = 7
		}
		ctxLine = fmt.Sprintf(" %s [%s] %d/%d tok disp.", slot, makeBar(activeMC, bw), activeMC.remaining(), activeMC.effectiveBudget())
		if w >= 66 {
			ctxLine += fmt.Sprintf(" (us:%d", activeMC.used)
			if activeMC.last > 0 {
				ctxLine += fmt.Sprintf(" · últ:-%d", activeMC.last)
			}
			ctxLine += fmt.Sprintf(" · ses:%d)", a.sessionTokens)
		}
	}
	ctxLine = padOrTrim(ctxLine, w)
	out.WriteString(ansiBgPanel + ansiBold + ctxColor + ctxLine + ansiReset + "\r\n")

	// 3. Calcular filas ocupadas por barra de botones (1 o 2 filas) + input + confirmación + panel.
	btnDefs := a.buttonDefs()
	btnRows := layoutButtonRows(btnDefs, w)
	confirmRows := 0
	if a.pendingConf != nil || a.pendingTruthChoice != nil {
		confirmRows = 2
	}
	truthBarRows := 0
	if a.truth != nil {
		truthBarRows = 1
	}
	inputRows := 1
	sepRows := 1

	bodyHeight := h - 2 - sepRows - inputRows - confirmRows - truthBarRows - len(btnRows)
	if bodyHeight < 3 {
		bodyHeight = 3
	}

	// 4. Dibujar contenido principal o panel superpuesto (inicia en fila 3).
	if a.panel != panelNone {
		a.renderPanel(&out, w, bodyHeight, 3)
	} else {
		a.renderChat(&out, w, bodyHeight)
	}

	// 5. Línea separadora.
	out.WriteString(ansiFgMuted + strings.Repeat("─", w) + ansiReset + "\r\n")

	// 6. Fila(s) de confirmación o decisión de duplicado/contradicción inline con botones clicables.
	currentRow := 2 + bodyHeight + 1
	if a.pendingTruthChoice != nil {
		currentRow++
		summary := strings.ReplaceAll(a.pendingTruthChoice.summary, "\n", " · ")
		titleLine := padOrTrim(fmt.Sprintf(" %s: %s", a.pendingTruthChoice.title, summary), w)
		out.WriteString(ansiBgPanel + ansiBold + ansiFgYellow + titleLine + ansiReset + "\r\n")

		currentRow++
		type cBtn struct {
			label  string
			bg     string
			action string
		}
		choices := []cBtn{
			{" [1: Reemplazar vieja] ", ansiBgBtnYes, "truth_choice_replace"},
			{" [2: Actualizar] ", ansiBgBtnAct, "truth_choice_update"},
			{" [3: Guardar ambas] ", ansiBgBtn, "truth_choice_both"},
			{" [Esc: Cancelar] ", ansiBgBtnNo, "truth_choice_cancel"},
		}
		out.WriteString(ansiBgPanel + " ")
		x := 2
		for _, c := range choices {
			l := utf8.RuneCountInString(c.label)
			if x+l >= w {
				break
			}
			out.WriteString(c.bg + ansiBold + ansiFgWhite + c.label + ansiReset + ansiBgPanel + " ")
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + l - 1, y: currentRow, action: c.action})
			x += l + 1
		}
		out.WriteString(strings.Repeat(" ", max(0, w-x+1)) + ansiReset + "\r\n")
	} else if a.pendingConf != nil {
		currentRow++
		titleLine := padOrTrim(fmt.Sprintf(" Confirmar [%s]: %s", a.pendingConf.title, a.pendingConf.summary), w)
		out.WriteString(ansiBgPanel + ansiBold + ansiFgYellow + titleLine + ansiReset + "\r\n")

		currentRow++
		yesLabel := " [" + a.pendingConf.yesText + "] "
		noLabel := " [" + a.pendingConf.noText + "] "
		hint := " (pulsa S, N o haz clic)"
		out.WriteString(ansiBgPanel + " ")
		x := 2
		yesLen := utf8.RuneCountInString(yesLabel)
		out.WriteString(ansiBgBtnYes + ansiBold + ansiFgWhite + yesLabel + ansiReset + ansiBgPanel)
		a.buttons = append(a.buttons, btnRect{x1: x, x2: x + yesLen - 1, y: currentRow, action: "confirm_yes"})
		x += yesLen
		out.WriteString("  ")
		x += 2
		noLen := utf8.RuneCountInString(noLabel)
		out.WriteString(ansiBgBtnNo + ansiBold + ansiFgWhite + noLabel + ansiReset + ansiBgPanel)
		a.buttons = append(a.buttons, btnRect{x1: x, x2: x + noLen - 1, y: currentRow, action: "confirm_no"})
		x += noLen
		used := x - 1
		rest := padOrTrim(hint, max(0, w-used))
		out.WriteString(ansiFgMuted + rest + ansiReset + "\r\n")
	}

	// 6. Línea de entrada.
	currentRow++
	inputRow := currentRow
	promptPrefix := fmt.Sprintf("[%s] > ", p.Name)
	promptLen := utf8.RuneCountInString(promptPrefix)
	availInput := max(8, w-promptLen-1)
	viewStart := 0
	if a.cursor > availInput-1 {
		viewStart = a.cursor - availInput + 1
	}
	viewEnd := min(len(a.inputRunes), viewStart+availInput)
	visibleInput := string(a.inputRunes[viewStart:viewEnd])
	cursorCol := promptLen + (a.cursor - viewStart) + 1

	inputFill := max(0, w-promptLen-utf8.RuneCountInString(visibleInput))
	out.WriteString(ansiBgInput + ansiBold + ansiFgCyan + promptPrefix + ansiReset + ansiBgInput + ansiFgWhite + visibleInput + strings.Repeat(" ", inputFill) + ansiReset + "\r\n")

	// 6b. Barra rápida de estado de Memoria de Verdad (cantidad, espacio y notas restantes antes de rotar).
	if a.truth != nil {
		currentRow++
		st := a.truthStats
		mbAct := float64(st.ActiveBytes) / (1024 * 1024)
		mbMax := float64(truth.MaxVolumeBytes) / (1024 * 1024)
		unread := ""
		if st.UnreadCount > 0 {
			unread = fmt.Sprintf(" · %d sin leer", st.UnreadCount)
		}
		barFG := ansiFgMuted
		if float64(st.ActiveBytes) >= float64(truth.MaxVolumeBytes)*0.85 {
			barFG = ansiFgYellow
		}
		barText := fmt.Sprintf(" Verdad [%s]: %d notas · %.2f/%.0fMB · ~%d rest. antes de rotar%s",
			firstNonEmpty(st.ActiveVolume, "verdad_001"), st.TotalRecords, mbAct, mbMax, st.EstRemainingNotes, unread)
		out.WriteString(ansiBgPanel + barFG + padOrTrim(barText, w) + ansiReset + "\r\n")
	}

	// 7. Barra inferior de botones clicables.
	for rIdx, row := range btnRows {
		currentRow++
		used := 0
		x := 1
		for _, item := range row {
			if used > 0 {
				out.WriteString(" ")
				used++
				x++
			}
			bg := ansiBgBtn
			fg := ansiFgWhite
			if item.active {
				bg = ansiBgBtnAct
				fg = ansiBold + ansiFgWhite
			}
			text := item.label
			tLen := utf8.RuneCountInString(text)
			out.WriteString(bg + fg + text + ansiReset)
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + tLen - 1, y: currentRow, action: item.action})
			x += tLen
			used += tLen
		}
		if used < w {
			out.WriteString(ansiClearEOL)
		}
		if rIdx < len(btnRows)-1 {
			out.WriteString("\r\n")
		}
	}

	// Posicionar cursor real en la caja de entrada.
	if a.pendingConf == nil && a.pendingTruthChoice == nil {
		fmt.Fprintf(&out, "\x1b[%d;%dH\x1b[?25h", inputRow, min(w, cursorCol))
	}

	_, _ = os.Stdout.WriteString(out.String())
}

type btnDef struct {
	label  string
	action string
	active bool
}

func (a *app) buttonDefs() []btnDef {
	m3Label := " F2 3M:OFF "
	m3Active := false
	if a.cfg.MultiModelEnabled && a.cfg.EmbedEnabled {
		m3Label = " F2 3M:ON "
		m3Active = true
	} else if a.cfg.MultiModelEnabled || a.cfg.EmbedEnabled {
		m3Label = " F2 3M:PARC "
		m3Active = true
	}
	truthLabel := " Verdad "
	truthActive := a.panel == panelTruth
	if a.truthStats.UnreadCount > 0 {
		truthLabel = fmt.Sprintf(" Verdad (%d) ", a.truthStats.UnreadCount)
		truthActive = true
	}
	return []btnDef{
		{label: " F1 Perfil ", action: "cycle_profile", active: false},
		{label: m3Label, action: "toggle_multi", active: m3Active || a.panel == panelModels},
		{label: " F3 Herram ", action: "toggle_tools", active: a.panel == panelTools},
		{label: " F4 Sandbox ", action: "toggle_sandbox", active: a.cfg.SandboxEnabled || a.panel == panelSandbox},
		{label: " F5 Plan ", action: "toggle_plan", active: a.panel == panelPlan},
		{label: " F6 Ejecutar ", action: "run_plan", active: a.busy},
		{label: " F7 Memoria ", action: "toggle_memory", active: a.panel == panelMemory},
		{label: truthLabel, action: "toggle_truth", active: truthActive},
		{label: " Sesiones ", action: "toggle_sessions", active: a.panel == panelSessions},
		{label: " Ajustes ", action: "toggle_settings", active: a.panel == panelSettings},
		{label: " Compactar ", action: "compact_now", active: false},
		{label: " Log ", action: "toggle_log", active: a.panel == panelLog},
		{label: " Pensamientos ", action: "toggle_thoughts", active: a.panel == panelThoughts},
		{label: " Exportar ", action: "export_chat", active: false},
		{label: " F8 Ayuda ", action: "toggle_help", active: a.panel == panelHelp},
		{label: " F9 Limpiar ", action: "clear_chat", active: false},
		{label: " F10 Salir ", action: "quit", active: false},
	}
}

func layoutButtonRows(defs []btnDef, width int) [][]btnDef {
	var rows [][]btnDef
	var current []btnDef
	used := 0
	for _, d := range defs {
		l := utf8.RuneCountInString(d.label)
		need := l
		if len(current) > 0 {
			need++ // espacio separador
		}
		if len(current) > 0 && used+need > width {
			rows = append(rows, current)
			current = []btnDef{d}
			used = l
		} else {
			current = append(current, d)
			used += need
		}
	}
	if len(current) > 0 {
		rows = append(rows, current)
	}
	return rows
}

func (a *app) renderChat(out *strings.Builder, width, height int) {
	type wrappedRow struct {
		color string
		text  string
	}
	var allRows []wrappedRow
	for _, m := range a.messages {
		color := ansiFgWhite
		switch m.kind {
		case msgUser:
			color = ansiBold + ansiFgCyan
		case msgAssistant:
			color = ansiFgWhite
		case msgOK:
			color = ansiFgGreen
		case msgWarn:
			color = ansiFgYellow
		case msgError:
			color = ansiFgRed
		case msgSystem:
			color = ansiFgMuted
		}
		full := m.prefix + m.text
		parts := wrapText(full, width)
		for i, part := range parts {
			rowColor := color
			if m.kind == msgAssistant && i == 0 && strings.HasPrefix(part, m.prefix) {
				// Dejar el prefijo IA destacado y el resto en blanco legible.
				allRows = append(allRows, wrappedRow{color: "", text: ansiBold + ansiFgBlue + m.prefix + ansiReset + ansiFgWhite + strings.TrimPrefix(part, m.prefix)})
				continue
			}
			allRows = append(allRows, wrappedRow{color: rowColor, text: part})
		}
	}

	maxScroll := max(0, len(allRows)-height)
	if a.scrollLines > maxScroll {
		a.scrollLines = maxScroll
	}
	end := len(allRows) - a.scrollLines
	start := max(0, end-height)

	shown := 0
	for i := start; i < end && shown < height; i++ {
		r := allRows[i]
		if r.color != "" {
			out.WriteString(r.color + r.text + ansiReset + ansiClearEOL + "\r\n")
		} else {
			out.WriteString(r.text + ansiReset + ansiClearEOL + "\r\n")
		}
		shown++
	}
	for shown < height {
		out.WriteString(ansiClearEOL + "\r\n")
		shown++
	}
}

func (a *app) renderPanel(out *strings.Builder, width, height, startRow int) {
	linesDrawn := 0
	writeLine := func(color, text string) {
		if linesDrawn >= height {
			return
		}
		trimmed := padOrTrim(" "+text, width)
		out.WriteString(ansiBgPanel + color + trimmed + ansiReset + "\r\n")
		linesDrawn++
	}

	switch a.panel {
	case panelModels:
		writeLine(ansiBold+ansiFgCyan, "INTERRUPTOR DE LOS 3 MODELOS — clic o teclas 1-3 · [A] activar 3 · [D] solo 1 · [R] probar · [Esc] volver")
		writeLine(ansiFgMuted, "")

		all3On := a.cfg.MultiModelEnabled && a.cfg.EmbedEnabled
		rows := []struct {
			key    string
			on     bool
			label  string
			detail string
			action string
		}{
			{"1", all3On, "Interruptor MAESTRO (3 modelos)", "Activa/apaga Modelo 2 (código) + Modelo 3 (nomic-embed-text)", "models_all_toggle"},
			{"2", a.cfg.MultiModelEnabled, "Modelo 2 · Código", fmt.Sprintf("%s  [estado: %s]", a.cfg.LlamaCodeURL, a.health.code), "models_code_toggle"},
			{"3", a.cfg.EmbedEnabled, "Modelo 3 · nomic-embed-text", fmt.Sprintf("%s  [estado: %s]", a.cfg.EmbedURL, a.health.embed), "models_embed_toggle"},
		}
		for _, r := range rows {
			rowNum := startRow + linesDrawn
			st := "[OFF]"
			col := ansiFgMuted
			if r.on {
				st = "[ON ]"
				col = ansiFgGreen
			}
			writeLine(col, fmt.Sprintf("[%s] %s %-31s %s", r.key, st, r.label, r.detail))
			a.buttons = append(a.buttons, btnRect{x1: 1, x2: width, y: rowNum, action: r.action})
		}
		writeLine(ansiFgWhite, fmt.Sprintf("    [SIEMPRE] Modelo 1 · General/Agente   %s  [estado: %s]", a.cfg.LlamaURL, a.health.primary))
		writeLine(ansiFgMuted, "")
		writeLine(ansiFgWhite, fmt.Sprintf("Rutas activas -> charla: %s | programador: %s | agente: %s",
			shortHostPort(a.cfg.ResolveProfileURL("charla")),
			shortHostPort(a.cfg.ResolveProfileURL("programador")),
			shortHostPort(a.cfg.ResolveProfileURL("agente"))))
		if linesDrawn < height {
			rowNum := startRow + linesDrawn
			out.WriteString(ansiBgPanel + " ")
			b1 := " [A: Activar los 3] "
			b2 := " [D: Solo Modelo 1] "
			b3 := " [R: Probar puertos] "
			b4 := " [Esc: Cerrar] "
			x := 2
			out.WriteString(ansiBgBtnYes + ansiBold + ansiFgWhite + b1 + ansiReset + ansiBgPanel + " ")
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(b1) - 1, y: rowNum, action: "models_all_on"})
			x += utf8.RuneCountInString(b1) + 1
			out.WriteString(ansiBgBtnNo + ansiBold + ansiFgWhite + b2 + ansiReset + ansiBgPanel + " ")
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(b2) - 1, y: rowNum, action: "models_all_off"})
			x += utf8.RuneCountInString(b2) + 1
			out.WriteString(ansiBgBtnAct + ansiFgWhite + b3 + ansiReset + ansiBgPanel + " ")
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(b3) - 1, y: rowNum, action: "models_check"})
			x += utf8.RuneCountInString(b3) + 1
			out.WriteString(ansiBgBtn + ansiFgWhite + b4 + ansiReset + ansiBgPanel)
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(b4) - 1, y: rowNum, action: "close_panel"})
			x += utf8.RuneCountInString(b4)
			out.WriteString(strings.Repeat(" ", max(0, width-x+1)) + ansiReset + "\r\n")
			linesDrawn++
		}

	case panelTools:
		p := a.cfg.ActiveProfile()
		allTools := llama.ToolsFromNames(true, true, true, true)
		activeTools := llama.ToolsFromNames(p.Tools.SaveError, p.Tools.SearchMemory, p.Tools.WebSearch, p.Tools.FetchURL)
		fullCost := llama.EstimateToolTokens(allTools)
		activeCost := llama.EstimateToolTokens(activeTools)
		saved := max(0, fullCost-activeCost)

		writeLine(ansiBold+ansiFgCyan, fmt.Sprintf("HERRAMIENTAS (%s) — clic o teclas 1-4 · [t] todas ON · [n] todas OFF · [Esc] volver", p.Label))
		writeLine(ansiFgMuted, "")

		items := []struct {
			num  string
			key  string
			on   bool
			desc string
			cost int
		}{
			{"1", "guardar_error", p.Tools.SaveError, "Proponer guardar errores/notas (pide confirmación)", llama.EstimateToolTokens(llama.ToolsFromNames(true, false, false, false))},
			{"2", "buscar_errores", p.Tools.SearchMemory, "Buscar en memoria antes de responder", llama.EstimateToolTokens(llama.ToolsFromNames(false, true, false, false))},
			{"3", "buscar_web", p.Tools.WebSearch, "Permitir búsquedas automáticas en internet", llama.EstimateToolTokens(llama.ToolsFromNames(false, false, true, false))},
			{"4", "leer_pagina", p.Tools.FetchURL, "Permitir leer una URL pública indicada", llama.EstimateToolTokens(llama.ToolsFromNames(false, false, false, true))},
		}
		for _, it := range items {
			rowNum := startRow + linesDrawn
			st := "[OFF]"
			col := ansiFgMuted
			if it.on {
				st = "[ON ]"
				col = ansiFgGreen
			}
			line := fmt.Sprintf("[%s] %s %-15s (~%d tok) - %s", it.num, st, it.key, it.cost, it.desc)
			writeLine(col, line)
			a.buttons = append(a.buttons, btnRect{x1: 1, x2: width, y: rowNum, action: "tool_" + it.num})
		}

		writeLine(ansiFgMuted, "")
		writeLine(ansiFgWhite, fmt.Sprintf("Activas: %d/4 · Costo aprox.: ~%d tok/turno · Ahorro: ~%d tok/turno", p.ActiveToolsCount(), activeCost, saved))
		if linesDrawn < height {
			rowNum := startRow + linesDrawn
			out.WriteString(ansiBgPanel + " ")
			b1 := " [T: Todas ON] "
			b2 := " [N: Todas OFF] "
			b3 := " [Esc: Cerrar] "
			x := 2
			out.WriteString(ansiBgBtnYes + ansiBold + ansiFgWhite + b1 + ansiReset + ansiBgPanel + " ")
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(b1) - 1, y: rowNum, action: "tools_all_on"})
			x += utf8.RuneCountInString(b1) + 1
			out.WriteString(ansiBgBtnNo + ansiBold + ansiFgWhite + b2 + ansiReset + ansiBgPanel + " ")
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(b2) - 1, y: rowNum, action: "tools_all_off"})
			x += utf8.RuneCountInString(b2) + 1
			out.WriteString(ansiBgBtn + ansiFgWhite + b3 + ansiReset + ansiBgPanel)
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(b3) - 1, y: rowNum, action: "close_panel"})
			x += utf8.RuneCountInString(b3)
			out.WriteString(strings.Repeat(" ", max(0, width-x+1)) + ansiReset + "\r\n")
			linesDrawn++
		}

	case panelPlan:
		writeLine(ansiBold+ansiFgCyan, "PLAN ACTIVO (data/current_plan.json) — [F6 Ejecutar] · [Esc] volver")
		writeLine(ansiFgMuted, "")
		if a.cachedPlan == nil || len(a.cachedPlan.Tasks) == 0 {
			writeLine(ansiFgMuted, "No hay ningún plan activo.")
			writeLine(ansiFgWhite, "Crea uno escribiendo: /plan <objetivo>")
		} else {
			writeLine(ansiFgWhite, "Objetivo: "+a.cachedPlan.Goal)
			writeLine(ansiFgMuted, "")
			for _, t := range a.cachedPlan.Tasks {
				icon := "[ ]"
				col := ansiFgWhite
				switch t.Status {
				case "ok":
					icon = "[OK]"
					col = ansiFgGreen
				case "error":
					icon = "[ERR]"
					col = ansiFgRed
				case "en_curso":
					icon = "[...]"
					col = ansiFgYellow
				}
				sc := ""
				if t.Script != "" {
					sc = " · " + t.Script
				}
				writeLine(col, fmt.Sprintf("%s #%d (%s%s) %s", icon, t.ID, t.Role, sc, t.Title))
				if t.Result != "" {
					writeLine(ansiFgMuted, "     -> "+truncateOneLine(t.Result, max(20, width-10)))
				}
			}
		}

	case panelMemory:
		entries := a.mem.List()
		writeLine(ansiBold+ansiFgCyan, fmt.Sprintf("MEMORIA CONFIRMADA (%d entradas) — /guardar <nota> · /olvidar <id> · [Esc] volver", len(entries)))
		writeLine(ansiFgMuted, "")
		if len(entries) == 0 {
			writeLine(ansiFgMuted, "La memoria está vacía.")
		} else {
			for _, e := range entries {
				if linesDrawn >= height {
					break
				}
				if e.Context == "nota" || e.Error == e.Solution {
					writeLine(ansiFgWhite, fmt.Sprintf("[%s] Nota: %s (x%d)", e.ID, e.Solution, e.Hits))
				} else {
					writeLine(ansiFgWhite, fmt.Sprintf("[%s] %s -> %s (x%d)", e.ID, truncateOneLine(e.Error, 45), truncateOneLine(e.Solution, 60), e.Hits))
				}
			}
		}

	case panelThoughts:
		entries := a.thoughtHistory
		header := fmt.Sprintf("RAZONAMIENTO Y PENSAMIENTOS DEL MODELO (%d turnos/herramientas) — [rueda / PgUp-PgDn] · [Esc] volver", len(entries))
		writeLine(ansiBold+ansiFgCyan, header)
		if len(entries) == 0 {
			writeLine(ansiFgMuted, "Todavía no hay pensamientos registrados en esta sesión. Envía una pregunta o usa herramientas.")
		} else {
			var wrapped []string
			for idx := len(entries) - 1; idx >= 0; idx-- {
				item := entries[idx]
				wrapped = append(wrapped, fmt.Sprintf("--- TURNO #%d ---", idx+1))
				for _, subLine := range strings.Split(item, "\n") {
					wrapped = append(wrapped, wrapText(subLine, max(20, width-2))...)
				}
				wrapped = append(wrapped, "")
			}
			avail := max(1, height-2)
			maxScroll := max(0, len(wrapped)-avail)
			if a.panelScroll > maxScroll {
				a.panelScroll = maxScroll
			}
			end := min(len(wrapped), a.panelScroll+avail)
			start := a.panelScroll
			for i := start; i < end; i++ {
				line := wrapped[i]
				col := ansiFgWhite
				if strings.HasPrefix(line, "--- TURNO") {
					col = ansiBold + ansiFgYellow
				} else if strings.HasPrefix(line, "Herramienta:") {
					col = ansiFgCyan
				} else if strings.HasPrefix(line, "Prompt principal:") {
					col = ansiFgMuted
				}
				writeLine(col, line)
			}
		}

	case panelLog:
		entries := a.evLog.Entries()
		path := a.evLog.Path()
		header := fmt.Sprintf("LOG DE EVENTOS (%d) · archivo: %s — [rueda / PgUp-PgDn] · [Esc] volver", len(entries), path)
		writeLine(ansiBold+ansiFgCyan, header)
		if len(entries) == 0 {
			writeLine(ansiFgMuted, "Todavía no hay eventos registrados.")
		} else {
			var wrapped []string
			for _, e := range entries {
				wrapped = append(wrapped, wrapText(e, max(20, width-2))...)
			}
			avail := max(1, height-2)
			maxScroll := max(0, len(wrapped)-avail)
			if a.panelScroll > maxScroll {
				a.panelScroll = maxScroll
			}
			// Mostrar por defecto los eventos más recientes arriba del botón limpiar.
			end := len(wrapped) - a.panelScroll
			start := max(0, end-avail)
			for i := start; i < end; i++ {
				col := ansiFgWhite
				line := wrapped[i]
				if strings.Contains(line, "ERROR") {
					col = ansiFgRed
				} else if strings.Contains(line, "WARN") || strings.Contains(line, "CONFIRM") {
					col = ansiFgYellow
				} else if strings.Contains(line, "CTX_DRAIN") || strings.Contains(line, "MODELS_") || strings.Contains(line, "LLM_") {
					col = ansiFgGreen
				}
				writeLine(col, line)
			}
		}
		if linesDrawn < height {
			rowNum := startRow + linesDrawn
			out.WriteString(ansiBgPanel + " ")
			b1 := " [Limpiar log] "
			b2 := " [Exportar chat] "
			b3 := " [Esc: Cerrar] "
			x := 2
			out.WriteString(ansiBgBtnNo + ansiFgWhite + b1 + ansiReset + ansiBgPanel + " ")
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(b1) - 1, y: rowNum, action: "log_clear"})
			x += utf8.RuneCountInString(b1) + 1
			out.WriteString(ansiBgBtnYes + ansiFgWhite + b2 + ansiReset + ansiBgPanel + " ")
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(b2) - 1, y: rowNum, action: "export_chat"})
			x += utf8.RuneCountInString(b2) + 1
			out.WriteString(ansiBgBtn + ansiFgWhite + b3 + ansiReset + ansiBgPanel)
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(b3) - 1, y: rowNum, action: "close_panel"})
			x += utf8.RuneCountInString(b3)
			out.WriteString(strings.Repeat(" ", max(0, width-x+1)) + ansiReset + "\r\n")
			linesDrawn++
		}

	case panelSandbox:
		a.renderSandboxPanel(out, width, height, startRow, writeLine, &linesDrawn)

	case panelTruth:
		a.renderTruthPanel(out, width, height, startRow, writeLine, &linesDrawn)

	case panelSessions:
		a.renderSessionsPanel(out, width, height, startRow, writeLine, &linesDrawn)

	case panelSettings:
		a.renderSettingsPanel(out, width, height, startRow, writeLine, &linesDrawn)

	case panelHelp:
		type helpRow struct {
			color string
			text  string
		}
		rawHelp := []helpRow{
			{ansiFgMuted, "Botones: F1 Perfil · F2 3M · F3 Herram · F4 Sandbox · F5 Plan · F6 Ejecutar · F7 Memoria · Verdad · Sesiones · Ajustes · Compactar · Log · Exportar · F8 Ayuda · F9 Limpiar · F10 Salir"},
			{ansiFgMuted, "Barra superior: M1 y M2 llevan su propio CTX real (nomic-embed-text no comparte ventana de chat)."},
			{ansiFgMuted, "Notas (F7 Memoria) y Verdad (5 MB c/u): los 3 roles (charla, programador, agente) leen notas; si no bastan, consultan Verdad priorizando [PROBADO] y votos útiles según su rol."},
			{ansiFgMuted, ""},
			{ansiBold + ansiFgYellow, "WEB Y ARCHIVOS"},
			{ansiFgWhite, "/buscar <q> -> busca en internet  |  Ej: /buscar euro en dolares"},
			{ansiFgWhite, "/web <url|#> [preg] -> lee URL o #enlace de /buscar  |  Ej: /web https://es.wikipedia.org/wiki/Python"},
			{ansiFgWhite, "/web temas | /web ejemplos | /web guardar <#> [arch] -> enumera temas, cita y guarda ejemplos"},
			{ansiFgWhite, "/archivo <ruta> [orden] -> lee txt  |  Ej: /archivo ./guia.txt resume"},
			{ansiFgWhite, "/resumir <ruta> -> resumen rápido (/leer /file /resume)  |  Ej: /resumir ./nota.md"},
			{ansiFgWhite, "lee <url> -> lectura auto en charla  |  Ej: lee https://es.wikipedia.org/wiki/Go"},
			{ansiFgMuted, ""},
			{ansiBold + ansiFgYellow, "3 MODELOS, SANDBOX Y PLANIFICACIÓN"},
			{ansiFgWhite, "/modelos -> abre panel de los 3 modelos  |  Ej: /modelos"},
			{ansiFgWhite, "/modelos 3 on|off -> activa/apaga los 3  |  Ej: /modelos 3 on"},
			{ansiFgWhite, "/modelos on|off -> Modelo 2 código (:8082)  |  Ej: /modelos on"},
			{ansiFgWhite, "/modelos embed on|off -> nomic-embed (:8083)  |  Ej: /modelos embed on"},
			{ansiFgWhite, "/sandbox <ruta|on|off> -> ruta segura  |  Ej: /sandbox ./sandbox"},
			{ansiFgWhite, "/plan <obj> -> crea plan en agente  |  Ej: /plan crear calc.py y probar"},
			{ansiFgWhite, "/plan exhaustivo <obj> -> plan con conteo OK/FALLOS  |  Ej: /plan exhaustivo probar calc.py"},
			{ansiFgWhite, "/plan | /plan limpiar -> ver o borrar  |  Ej: /plan limpiar"},
			{ansiFgWhite, "/auditar <script> -> cuenta casos OK/FALLOS (incluso exit=0)  |  Ej: /auditar probar.py"},
			{ansiFgWhite, "/ejecutar [script] -> bucle + reparación + [S/N]  |  Ej: /ejecutar --pasos 4 probar.py"},
			{ansiFgMuted, ""},
			{ansiBold + ansiFgYellow, "HERRAMIENTAS, TOKENS, LOG Y PERFILES"},
			{ansiFgWhite, "/herramientas -> panel ahorro tokens  |  Ej: /herramientas"},
			{ansiFgWhite, "/herramientas on|off <1-4|todas>  |  Ej: /herramientas off 3"},
			{ansiFgWhite, "/ctx [M1|M2] <n> -> CTX por modelo  |  Ej: /ctx M2 4096"},
			{ansiFgWhite, "/compactar -> resumir turnos viejos  |  Ej: /compactar"},
			{ansiFgWhite, "/sesiones -> guardar/reanudar chats  |  Ej: /sesiones"},
			{ansiFgWhite, "/ajustes -> temp, maxtok, prompts clic  |  Ej: /ajustes"},
			{ansiFgWhite, "/sandbox mejorar <arch> [orden]  |  Ej: /sandbox mejorar calc.py agrega menú"},
			{ansiFgWhite, "/sandbox env | py venv | py install <pkg>  |  Ej: /sandbox py install colorama"},
			{ansiFgWhite, "/sandbox go init | go get <mod> | go tidy|vet|test|build  |  Ej: /sandbox go vet"},
			{ansiFgWhite, "Soporte completo para scripts .sh, .py, .go, .js, .ts y .lua en sandbox y bucle agent"},
			{ansiFgWhite, "/log | /log limpiar -> ver eventos  |  Ej: /log"},
			{ansiFgWhite, "/exportar -> guarda chat+log y copia  |  Ej: /exportar"},
			{ansiFgWhite, "/perfil <modo> -> charla/programador/agente  |  Ej: /perfil programador"},
			{ansiFgWhite, "/models -> listar modelos del server  |  Ej: /models"},
			{ansiFgWhite, "/recargar -> releer .env sin reiniciar  |  Ej: /recargar"},
			{ansiFgWhite, "/restablecer -> volver a charla base  |  Ej: /restablecer"},
			{ansiFgMuted, ""},
			{ansiBold + ansiFgYellow, "MEMORIA DE NOTAS Y VERDAD (SQLite 5 MB)"},
			{ansiFgWhite, "/memoria -> ver notas/errores (acceso: 3 roles)  |  Ej: /memoria"},
			{ansiFgWhite, "/guardar <nota> · /guardar archivo <ruta> · /guardar script <nombre> · /guardar lua"},
			{ansiFgWhite, "/guardar importar <data/errors_memory.json> -> importa notas a memoria JSON"},
			{ansiFgWhite, "/olvidar <id> -> borra nota  |  Ej: /olvidar err-17355"},
			{ansiFgWhite, "/verdad -> revisor/editor (éxitos, fallos, fallos ocultos, [PROBADO] vs [OPINIÓN MODELO])"},
			{ansiFgWhite, "/verdad volumenes -> ver archivos verdad_001.db (rotación auto 5 MB)  |  Ej: /verdad volumenes"},
			{ansiFgWhite, "/verdad buscar <q> | rol <rol> | fecha <hoy|semana|mes|todas> | tipo <exito|fallo|fallo_oculto|nota>"},
			{ansiFgWhite, "/verdad exportar | /verdad importar [ruta] -> copia/importa Verdad en texto plano .txt"},
			{ansiFgWhite, "/verdad nuevo <titulo> | <resultado> -> guarda como opinión (pregunta si hay duplicado/contradicción)"},
			{ansiFgWhite, "/verdad borrar <id> -> borra registro  |  En el panel: +Sirvió/-Mal, Historia/Restaurar, Marcar vistas"},
			{ansiFgWhite, "/reset -> limpia chat y recarga CTX  |  Ej: /reset"},
			{ansiFgWhite, "/salir -> cierra GoLlama (o F10)  |  Ej: /salir"},
		}
		if a.registry != nil {
			if modHelp := a.registry.AllHelp(); len(modHelp) > 0 {
				rawHelp = append(rawHelp, helpRow{ansiFgMuted, ""})
				rawHelp = append(rawHelp, helpRow{ansiBold + ansiFgYellow, "NÚCLEO DESACOPLADO, MÓDULOS Y PROMPTS (.env)"})
				for _, mh := range modHelp {
					rawHelp = append(rawHelp, helpRow{ansiFgWhite, fmt.Sprintf("%s -> %s  |  Ej: %s", mh.Syntax, mh.Summary, mh.Example)})
				}
			}
		}
		var wrapped []helpRow
		maxW := max(24, width-2)
		for _, hr := range rawHelp {
			parts := wrapText(hr.text, maxW)
			for _, part := range parts {
				wrapped = append(wrapped, helpRow{color: hr.color, text: part})
			}
		}
		avail := max(1, height-1)
		maxScroll := max(0, len(wrapped)-avail)
		if a.panelScroll > maxScroll {
			a.panelScroll = maxScroll
		}
		endIdx := min(len(wrapped), a.panelScroll+avail)
		writeLine(ansiBold+ansiFgCyan, fmt.Sprintf("AYUDA Y EJEMPLOS (líneas %d-%d de %d) — [rueda/PgDn] más · [Esc] volver", a.panelScroll+1, endIdx, len(wrapped)))
		for i := a.panelScroll; i < endIdx; i++ {
			writeLine(wrapped[i].color, wrapped[i].text)
		}
	}

	for linesDrawn < height {
		out.WriteString(ansiBgPanel + strings.Repeat(" ", width) + ansiReset + "\r\n")
		linesDrawn++
	}
}

func (a *app) exportChat() {
	now := time.Now()
	p := a.cfg.ActiveProfile()
	m3State := "OFF"
	if a.cfg.MultiModelEnabled && a.cfg.EmbedEnabled {
		m3State = "ON"
	} else if a.cfg.MultiModelEnabled || a.cfg.EmbedEnabled {
		m3State = "PARCIAL"
	}
	sbState := "OFF"
	if a.cfg.SandboxEnabled {
		sbState = "ON"
	}

	var sb strings.Builder
	sb.WriteString("=== EXPORTACIÓN DE GOLLAMA TUI ===\n")
	fmt.Fprintf(&sb, "Fecha: %s\n", now.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&sb, "Perfil: %s (%s)\n", p.Label, a.cfg.ResolveProfileURL(p.Name))
	fmt.Fprintf(&sb, "3 Modelos: %s (Multi=%v, Embed=%v)\n", m3State, a.cfg.MultiModelEnabled, a.cfg.EmbedEnabled)
	fmt.Fprintf(&sb, "Sandbox: %s (%s)\n", sbState, a.cfg.SandboxDir)
	fmt.Fprintf(&sb, "Herramientas activas: %d/4\n", p.ActiveToolsCount())
	fmt.Fprintf(&sb, "Contexto M1 (%s): %d/%d tok disp. (usados: %d)\n",
		shortHostPort(a.cfg.LlamaURL), a.ctxM1.remaining(), a.ctxM1.effectiveBudget(), a.ctxM1.used)
	fmt.Fprintf(&sb, "Contexto M2 (%s): %d/%d tok disp. (usados: %d)\n",
		shortHostPort(a.cfg.LlamaCodeURL), a.ctxM2.remaining(), a.ctxM2.effectiveBudget(), a.ctxM2.used)
	fmt.Fprintf(&sb, "Total acumulado sesión: %d tok (Embed no consume CTX de chat)\n", a.sessionTokens)
	sb.WriteString("\n=== CONVERSACIÓN ===\n")
	if len(a.messages) == 0 {
		sb.WriteString("(sin mensajes todavía)\n")
	} else {
		for _, m := range a.messages {
			fmt.Fprintf(&sb, "%s%s\n", m.prefix, m.text)
		}
	}

	if a.evLog != nil {
		entries := a.evLog.Entries()
		if len(entries) > 0 {
			start := 0
			if len(entries) > 80 {
				start = len(entries) - 80
			}
			fmt.Fprintf(&sb, "\n=== LOG DE EVENTOS (últimos %d de %d) ===\n", len(entries)-start, len(entries))
			for _, e := range entries[start:] {
				sb.WriteString(e)
				sb.WriteString("\n")
			}
		}
	}

	dataDir := a.cfg.DataDir
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "data"
	}
	exportDir := filepath.Join(dataDir, "exports")
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		a.logEvent("ERROR", fmt.Sprintf("export mkdir: %v", err))
		a.panel = panelNone
		a.addLog(msgError, fmt.Sprintf("No se pudo crear %s: %v", exportDir, err))
		return
	}

	report := sb.String()
	stampName := fmt.Sprintf("chat-%s.txt", now.Format("20060102-150405"))
	fullPath := filepath.Join(exportDir, stampName)
	latestPath := filepath.Join(exportDir, "ultimo_chat.txt")
	if err := os.WriteFile(fullPath, []byte(report), 0o644); err != nil {
		a.logEvent("ERROR", fmt.Sprintf("export write: %v", err))
		a.panel = panelNone
		a.addLog(msgError, fmt.Sprintf("No se pudo guardar el chat: %v", err))
		return
	}
	_ = os.WriteFile(latestPath, []byte(report), 0o644)

	absPath := fullPath
	if pAbs, err := filepath.Abs(fullPath); err == nil {
		absPath = pAbs
	}

	clipNote := ""
	if tool, ok := copyToClipboard(report); ok {
		clipNote = fmt.Sprintf(" · también copiado al portapapeles (%s)", tool)
	}

	a.logEvent("EXPORT_CHAT", fmt.Sprintf("archivo=%s msgs=%d bytes=%d clip=%v", absPath, len(a.messages), len(report), clipNote != ""))
	a.panel = panelNone
	a.scrollLines = 0
	a.addLog(msgOK, fmt.Sprintf("Chat exportado (%d mensajes) en: %s (copia rápida: %s)%s", len(a.messages), absPath, latestPath, clipNote))
}

func copyToClipboard(text string) (string, bool) {
	type clipCmd struct {
		name string
		args []string
	}
	var candidates []clipCmd
	switch runtime.GOOS {
	case "windows":
		candidates = []clipCmd{
			{name: "powershell", args: []string{"-NoProfile", "-Command", "[Console]::InputEncoding=[System.Text.Encoding]::UTF8; Set-Clipboard -Value ([Console]::In.ReadToEnd())"}},
			{name: "clip"},
		}
	case "darwin":
		candidates = []clipCmd{{name: "pbcopy"}}
	default:
		candidates = []clipCmd{
			{name: "wl-copy"},
			{name: "xclip", args: []string{"-selection", "clipboard"}},
			{name: "xsel", args: []string{"--clipboard", "--input"}},
		}
	}
	for _, c := range candidates {
		path, err := exec.LookPath(c.name)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		cmd := exec.CommandContext(ctx, path, c.args...)
		cmd.Stdin = strings.NewReader(text)
		err = cmd.Run()
		cancel()
		if err == nil {
			return c.name, true
		}
	}
	return "", false
}

// --- Utilidades compartidas de formato, archivos e intención de URL ---

func shortHostPort(rawURL string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(rawURL), "https://"), "http://")
	if idx := strings.Index(s, "/"); idx != -1 {
		s = s[:idx]
	}
	if s == "" {
		return rawURL
	}
	return s
}

func padOrTrim(s string, width int) string {
	runes := []rune(s)
	if len(runes) > width {
		if width <= 1 {
			return string(runes[:width])
		}
		return string(runes[:width-1]) + "…"
	}
	if len(runes) < width {
		return s + strings.Repeat(" ", width-len(runes))
	}
	return s
}

func wrapText(s string, width int) []string {
	if width <= 4 {
		return []string{s}
	}
	var out []string
	cleaned := strings.ReplaceAll(s, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "")
	cleaned = strings.ReplaceAll(cleaned, "\t", "    ")
	paragraphs := strings.Split(cleaned, "\n")
	for _, para := range paragraphs {
		if para == "" {
			out = append(out, "")
			continue
		}
		runes := []rune(para)
		for len(runes) > width {
			split := width
			// Intentar cortar en espacio para no partir palabras.
			for i := width; i > width/2; i-- {
				if runes[i-1] == ' ' {
					split = i
					break
				}
			}
			chunk := strings.TrimRight(string(runes[:split]), " ")
			out = append(out, chunk)
			runes = runes[split:]
			for len(runes) > 0 && runes[0] == ' ' {
				runes = runes[1:]
			}
		}
		out = append(out, string(runes))
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

const (
	maxFileReadBytes   = 256 * 1024
	maxFilePromptChars = 12000
)

func hasFileCommandPrefix(prompt string) bool {
	return strings.HasPrefix(prompt, "/archivo ") ||
		strings.HasPrefix(prompt, "/leer ") ||
		strings.HasPrefix(prompt, "/file ") ||
		strings.HasPrefix(prompt, "/resumir ") ||
		strings.HasPrefix(prompt, "/resume ")
}

func stripFileCommandPrefix(prompt string) (rest string, isSummarize bool) {
	switch {
	case strings.HasPrefix(prompt, "/archivo "):
		return strings.TrimPrefix(prompt, "/archivo "), false
	case strings.HasPrefix(prompt, "/leer "):
		return strings.TrimPrefix(prompt, "/leer "), false
	case strings.HasPrefix(prompt, "/file "):
		return strings.TrimPrefix(prompt, "/file "), false
	case strings.HasPrefix(prompt, "/resumir "):
		return strings.TrimPrefix(prompt, "/resumir "), true
	default:
		return strings.TrimPrefix(prompt, "/resume "), true
	}
}

func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func parsePathAndInstruction(input string) (string, string) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", ""
	}
	var pathBuf strings.Builder
	i := 0
	if s[0] == '"' || s[0] == '\'' {
		quote := s[0]
		i++
		for i < len(s) {
			if s[i] == quote {
				i++
				break
			}
			pathBuf.WriteByte(s[i])
			i++
		}
	} else {
		for i < len(s) {
			ch := s[i]
			if ch == '\\' && i+1 < len(s) && s[i+1] == ' ' {
				pathBuf.WriteByte(' ')
				i += 2
				continue
			}
			if ch == ' ' || ch == '\t' {
				break
			}
			pathBuf.WriteByte(ch)
			i++
		}
	}
	filePath := expandHomePath(strings.TrimSpace(pathBuf.String()))
	instruction := strings.TrimSpace(s[i:])
	return filePath, instruction
}

func readLocalTextFile(rawPath string, maxChars int) (content string, totalRunes int, truncated bool, err error) {
	if strings.ContainsRune(rawPath, 0) {
		return "", 0, false, fmt.Errorf("ruta inválida")
	}
	cleanPath := filepath.Clean(rawPath)
	info, err := os.Stat(cleanPath)
	if err != nil {
		return "", 0, false, fmt.Errorf("no se pudo acceder a %q: %w", cleanPath, err)
	}
	if info.IsDir() {
		return "", 0, false, fmt.Errorf("la ruta %q es una carpeta, no un archivo", cleanPath)
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return "", 0, false, fmt.Errorf("no se pudo abrir %q: %w", cleanPath, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxFileReadBytes))
	if err != nil {
		return "", 0, false, fmt.Errorf("error leyendo %q: %w", cleanPath, err)
	}
	if len(data) == 0 {
		return "", 0, false, fmt.Errorf("el archivo %q está vacío", cleanPath)
	}
	sample := data
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	if bytes.IndexByte(sample, 0) != -1 {
		return "", 0, false, fmt.Errorf("el archivo parece binario; solo se admiten archivos de texto plano")
	}
	text := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n", "\n"), "\r", "\n"))
	if text == "" {
		return "", 0, false, fmt.Errorf("el archivo %q no contiene texto legible", cleanPath)
	}
	runes := []rune(text)
	totalRunes = len(runes)
	if info.Size() > maxFileReadBytes {
		truncated = true
	}
	if maxChars > 0 && len(runes) > maxChars {
		text = string(runes[:maxChars]) + "…"
		truncated = true
	}
	return text, totalRunes, truncated, nil
}

var (
	reCodeFence     = regexp.MustCompile("(?s)```(?:[a-zA-Z0-9_+-]+)?\\s*\\n(.*?)```")
	reInlineHTTPURL = regexp.MustCompile(`https?://\S+`)
	urlIntentVerbs  = []string{
		"lee ", "leer ", "leeme ", "léeme ",
		"resume ", "resumir ", "resumeme ", "resúmeme ",
		"abre ", "abrir ", "consulta ", "consultar ",
		"explica ", "explicar ", "revisa ", "revisar ",
		"mira ", "analiza ", "analizar ",
	}
)

func extractFirstCodeBlock(text string) string {
	m := reCodeFence.FindStringSubmatch(text)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1]) + "\n"
}

// extractBestScriptBlock elige el bloque completo de script corregido (evita tomar fragmentos de 2 líneas
// que el modelo ponga antes del archivo completo).
func extractBestScriptBlock(text string) string {
	matches := reCodeFence.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return ""
	}
	if len(matches) == 1 {
		b := strings.TrimSpace(text[matches[0][2]:matches[0][3]])
		if b == "" {
			return ""
		}
		return b + "\n"
	}
	best := ""
	bestAfterMarker := ""
	markers := []string{"script corregido", "código corregido", "codigo corregido", "archivo completo", "código completo", "codigo completo", "script completo"}
	for _, idx := range matches {
		block := strings.TrimSpace(text[idx[2]:idx[3]])
		if block == "" {
			continue
		}
		if len(block) > len(best) {
			best = block
		}
		// Revisar los 120 caracteres previos por si el modelo etiquetó explícitamente el bloque final completo.
		start := idx[0] - 120
		if start < 0 {
			start = 0
		}
		ctxLow := strings.ToLower(text[start:idx[0]])
		for _, mk := range markers {
			if strings.Contains(ctxLow, mk) && len(block) >= len(bestAfterMarker) {
				bestAfterMarker = block
				break
			}
		}
	}
	// Solo priorizar el bloque etiquetado si también tiene un tamaño razonable (al menos 50% del más grande).
	if bestAfterMarker != "" && len(bestAfterMarker)*2 >= len(best) {
		return bestAfterMarker + "\n"
	}
	if best == "" {
		return ""
	}
	return best + "\n"
}

func countNonEmptyLines(s string) int {
	n := 0
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

func extractDirectURLIntent(prompt string) (targetURL, question string, ok bool) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return "", "", false
	}
	loc := reInlineHTTPURL.FindStringIndex(trimmed)
	if loc == nil {
		return "", "", false
	}
	rawURL := strings.TrimRight(trimmed[loc[0]:loc[1]], ".,;:!?)>]\"'")
	if rawURL == "" {
		return "", "", false
	}
	isBareURL := rawURL == strings.TrimRight(trimmed, ".,;:!?)>]\"'")
	lower := strings.ToLower(trimmed)
	hasVerb := false
	for _, v := range urlIntentVerbs {
		if strings.HasPrefix(lower, v) {
			hasVerb = true
			break
		}
	}
	if !isBareURL && !hasVerb {
		return "", "", false
	}
	extra := strings.TrimSpace(trimmed[:loc[0]] + " " + trimmed[loc[1]:])
	if isBareURL || extra == "" {
		extra = "Resume los datos principales de esta página en español."
	}
	return rawURL, extra, true
}

func hasMorePending(tasks []planner.Task) bool {
	for _, t := range tasks {
		if t.Status != "ok" {
			return true
		}
	}
	return false
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func truncateOneLine(s string, maxRunes int) string {
	one := strings.Join(strings.Fields(s), " ")
	runes := []rune(one)
	if len(runes) <= maxRunes {
		return one
	}
	return string(runes[:maxRunes]) + "…"
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func cloneConfig(src *config.Config) config.Config {
	cp := *src
	if src.Profiles != nil {
		cp.Profiles = make(map[string]config.Profile, len(src.Profiles))
		for k, v := range src.Profiles {
			cp.Profiles[k] = v
		}
	}
	if src.SandboxAllowedExt != nil {
		cp.SandboxAllowedExt = append([]string(nil), src.SandboxAllowedExt...)
	}
	return cp
}

func readEnvCtxBudget() int {
	for _, key := range []string{"GOLLAMA_CTX_SIZE", "LLAMA_CTX_SIZE", "CTX_SIZE"} {
		if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 512 && n <= 1048576 {
				return n
			}
		}
	}
	return 4096
}

func estimateTokens(text string) int {
	t := strings.TrimSpace(text)
	if t == "" {
		return 0
	}
	return max(1, (len(t)+2)/3+strings.Count(t, "\n")/4)
}

var (
	rePromptTokErr = regexp.MustCompile(`"n_prompt_tokens"\s*:\s*(\d+)`)
	reNCtxErr      = regexp.MustCompile(`"n_ctx"\s*:\s*(\d+)`)
	reParensCtxErr = regexp.MustCompile(`\((\d+)\s+tokens\).*?\((\d+)\s+tokens\)`)
)

func parseContextExceededError(err error) (promptTok int, nCtx int, ok bool) {
	if err == nil {
		return 0, 0, false
	}
	s := err.Error()
	if !strings.Contains(s, "exceed_context_size_error") && !strings.Contains(s, "exceeds the available context size") {
		return 0, 0, false
	}
	if m := rePromptTokErr.FindStringSubmatch(s); len(m) >= 2 {
		promptTok, _ = strconv.Atoi(m[1])
	}
	if m := reNCtxErr.FindStringSubmatch(s); len(m) >= 2 {
		nCtx, _ = strconv.Atoi(m[1])
	}
	if promptTok == 0 || nCtx == 0 {
		if m := reParensCtxErr.FindStringSubmatch(s); len(m) >= 3 {
			if promptTok == 0 {
				promptTok, _ = strconv.Atoi(m[1])
			}
			if nCtx == 0 {
				nCtx, _ = strconv.Atoi(m[2])
			}
		}
	}
	return promptTok, nCtx, nCtx >= 256
}

func computeWebCharBudgets(effectiveCtx int, maxOut int) (fetchChars int, promptChars int) {
	if effectiveCtx <= 0 {
		effectiveCtx = 4096
	}
	reserveOut := min(maxOut, max(256, effectiveCtx/4))
	reserveOverhead := 750
	availTok := effectiveCtx - reserveOut - reserveOverhead
	if availTok < 700 {
		availTok = max(450, effectiveCtx/2)
	}
	promptChars = availTok * 2
	if promptChars < 1600 {
		promptChars = 1600
	}
	if promptChars > 14000 {
		promptChars = 14000
	}
	fetchChars = max(8000, min(12000, promptChars*2))
	return fetchChars, promptChars
}

func estimateRequestPromptTokens(msgs []llama.Message, tools []llama.Tool) int {
	sum := llama.EstimateToolTokens(tools)
	for _, m := range msgs {
		sum += estimateTokens(m.Content) + 4
		for _, tc := range m.ToolCalls {
			sum += estimateTokens(tc.Function.Name) + estimateTokens(tc.Function.Arguments) + 6
		}
	}
	return sum
}

func safeReqMaxTokens(requested int, estPromptTok int, budget int) int {
	if requested <= 0 {
		requested = 512
	}
	if budget <= 0 {
		return requested
	}
	avail := budget - estPromptTok - 64
	if avail < 128 {
		avail = 128
	}
	if requested > avail {
		return avail
	}
	return requested
}

func truncateRunesForTokens(s string, maxTok int) string {
	if maxTok <= 0 {
		return ""
	}
	maxRunes := maxTok * 2
	if maxRunes < 120 {
		maxRunes = 120
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	note := "\n\n[...recortado automáticamente para ajustarse al contexto real del modelo...]"
	noteLen := len([]rune(note))
	keep := maxRunes - noteLen
	if keep < 80 {
		keep = 80
	}
	if keep > len(r) {
		keep = len(r)
	}
	return string(r[:keep]) + note
}

func fitMessagesToBudget(msgs []llama.Message, protectFromIdx int, tools []llama.Tool, budget int, maxOut int) ([]llama.Message, string, bool) {
	if len(msgs) == 0 || budget <= 0 {
		return msgs, "", false
	}
	reserveOut := min(maxOut, max(256, budget/4))
	maxPromptTok := budget - reserveOut - 140
	if maxPromptTok < 384 {
		maxPromptTok = max(256, budget-256)
	}

	out := append([]llama.Message(nil), msgs...)
	if estimateRequestPromptTokens(out, tools) <= maxPromptTok {
		return out, "", false
	}

	droppedTurns := 0
	limitIdx := protectFromIdx
	if limitIdx >= len(out) {
		limitIdx = len(out) - 1
	}
	for limitIdx > 1 && estimateRequestPromptTokens(out, tools) > maxPromptTok {
		out = append(out[:1], out[2:]...)
		limitIdx--
		droppedTurns++
	}

	trimmedSys := false
	trimmedCur := false
	if estimateRequestPromptTokens(out, tools) > maxPromptTok && out[0].Role == "system" {
		sysCap := max(220, maxPromptTok/4)
		if estimateTokens(out[0].Content) > sysCap {
			out[0].Content = truncateRunesForTokens(out[0].Content, sysCap)
			trimmedSys = true
		}
	}

	if estimateRequestPromptTokens(out, tools) > maxPromptTok && len(out) > 1 {
		lastIdx := len(out) - 1
		otherTok := estimateRequestPromptTokens(out[:lastIdx], tools) + 8
		availForLast := maxPromptTok - otherTok
		if availForLast < 220 {
			availForLast = 220
		}
		if estimateTokens(out[lastIdx].Content) > availForLast {
			out[lastIdx].Content = truncateRunesForTokens(out[lastIdx].Content, availForLast)
			trimmedCur = true
		}
	}

	var notes []string
	if droppedTurns > 0 {
		notes = append(notes, fmt.Sprintf("%d mensajes previos omitidos", droppedTurns))
	}
	if trimmedSys {
		notes = append(notes, "contexto de sistema compactado")
	}
	if trimmedCur {
		notes = append(notes, "contenido actual recortado")
	}
	if len(notes) == 0 {
		return out, "", false
	}
	return out, fmt.Sprintf("Ajuste automático al límite real de contexto (%d tok): %s.", budget, strings.Join(notes, ", ")), true
}

func responseTokenStats(res llama.StreamResult, reqMsgs []llama.Message, tools []llama.Tool) (promptTok, genTok, totalTok int, approx bool) {
	if res.Timings != nil && res.Timings.PromptN > 0 {
		promptTok = res.Timings.PromptN
	} else {
		sum := llama.EstimateToolTokens(tools)
		for _, m := range reqMsgs {
			sum += estimateTokens(m.Content) + 4
			for _, tc := range m.ToolCalls {
				sum += estimateTokens(tc.Function.Name) + estimateTokens(tc.Function.Arguments) + 6
			}
		}
		promptTok = sum
		approx = true
	}

	if res.Timings != nil && res.Timings.PredictedN > 0 {
		genTok = res.Timings.PredictedN
	} else {
		out := estimateTokens(res.Text)
		for _, tc := range res.ToolCalls {
			out += estimateTokens(tc.Function.Name) + estimateTokens(tc.Function.Arguments) + 6
		}
		genTok = out
		approx = true
	}

	totalTok = promptTok + genTok
	return promptTok, genTok, totalTok, approx
}

// tuiUIHost implementa core.UIHost para que los módulos desacoplados en internal/tools/
// puedan interactuar con la interfaz sin depender de detalles internos de tui.go.
type tuiUIHost struct {
	app *app
}

func (h tuiUIHost) Log(level string, text string) {
	if h.app == nil {
		return
	}
	kind := msgSystem
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "ok", "success":
		kind = msgOK
	case "warn", "warning":
		kind = msgWarn
	case "error", "err":
		kind = msgError
	}
	h.app.emitLog(kind, text)
}

func (h tuiUIHost) LogEvent(tag string, detail string) {
	if h.app == nil {
		return
	}
	h.app.logEvent(tag, detail)
}

func (h tuiUIHost) AddTokens(slot string, tokens int) {
	if h.app == nil || tokens <= 0 {
		return
	}
	h.app.emit(uiEvent{kind: evAddTokens, modelSlot: slot, tokens: tokens})
}

func (h tuiUIHost) Confirm(ctx context.Context, title, body, yesLabel, noLabel string) bool {
	if h.app == nil {
		return false
	}
	return h.app.askConfirm(ctx, title, body, yesLabel, noLabel)
}

func (h tuiUIHost) EffectiveBudget(slot string) int {
	if h.app == nil {
		return 4096
	}
	return h.app.ctxForSlot(slot).effectiveBudget()
}

func (h tuiUIHost) ActiveSlot() string {
	if h.app == nil {
		return "M1"
	}
	return h.app.activeModelSlot()
}


