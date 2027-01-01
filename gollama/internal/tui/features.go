package tui

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/usuario/gollama/internal/llama"
)

type modelCTX struct {
	budget       int
	serverBudget int  // n_ctx real reportado por llama-server (/props o error 400)
	userAdjusted bool // true si el usuario bajó o ajustó manualmente el tope
	used         int
	last         int
}

func (m *modelCTX) effectiveBudget() int {
	if m.serverBudget > 0 {
		if m.budget > 0 && m.budget < m.serverBudget {
			return m.budget
		}
		return m.serverBudget
	}
	if m.budget > 0 {
		return m.budget
	}
	return 4096
}

func (m *modelCTX) remaining() int {
	return max(0, m.effectiveBudget()-m.used)
}

func (m *modelCTX) ratio() float64 {
	b := m.effectiveBudget()
	if b <= 0 {
		return 1
	}
	r := float64(m.remaining()) / float64(b)
	if r < 0 {
		return 0
	}
	if r > 1 {
		return 1
	}
	return r
}

func (a *app) activeModelSlot() string {
	if a.cfg.MultiModelEnabled && a.cfg.ActiveProfile().Name == "programador" {
		return "M2"
	}
	return "M1"
}

func (a *app) ctxForSlot(slot string) *modelCTX {
	if slot == "M2" {
		return &a.ctxM2
	}
	return &a.ctxM1
}

// detectAllContextSizesAsync consulta n_ctx independiente para M1 (LLAMA_URL) y M2 (LLAMA_CODE_URL).
// Excluye nomic-embed-text (Embed) porque no comparte ventana de chat.
func (a *app) detectAllContextSizesAsync() {
	if a.router == nil {
		return
	}
	if a.router.primary != nil {
		go func() {
			pCtx, cancel := context.WithTimeout(a.ctx, 2*time.Second)
			defer cancel()
			if nCtx, err := a.router.primary.ContextSize(pCtx); err == nil && nCtx >= 512 && nCtx <= 1048576 {
				a.emit(uiEvent{kind: evSetCtxBudget, modelSlot: "M1", tokens: nCtx})
			}
		}()
	}
	if a.router.code != nil && a.cfg.LlamaCodeURL != "" && a.cfg.LlamaCodeURL != a.cfg.LlamaURL {
		go func() {
			cCtx, cancel := context.WithTimeout(a.ctx, 2*time.Second)
			defer cancel()
			if nCtx, err := a.router.code.ContextSize(cCtx); err == nil && nCtx >= 512 && nCtx <= 1048576 {
				a.emit(uiEvent{kind: evSetCtxBudget, modelSlot: "M2", tokens: nCtx})
			}
		}()
	}
}

// startCompactContext resume turnos antiguos con M1 manteniendo los últimos 4 mensajes intactos.
func (a *app) startCompactContext(reason string) {
	if a.busy {
		a.addLog(msgWarn, "Espera a que termine la operación actual antes de compactar.")
		return
	}
	if len(a.history) < 4 {
		a.addLog(msgSystem, "El historial es muy corto todavía; no hace falta compactar.")
		return
	}

	a.busy = true
	a.busyStatus = "Compactando contexto..."
	workCtx, cancel := context.WithCancel(a.ctx)
	a.taskCancel = cancel
	histSnap := append([]llama.Message(nil), a.history...)
	cfgSnapshot := cloneConfig(a.cfg)
	slot := a.activeModelSlot()

	go func() {
		defer cancel()
		keep := 4
		if len(histSnap) <= keep {
			a.emit(uiEvent{kind: evDone})
			return
		}
		older := histSnap[:len(histSnap)-keep]
		recent := histSnap[len(histSnap)-keep:]

		var transcript strings.Builder
		for _, m := range older {
			fmt.Fprintf(&transcript, "[%s]: %s\n", m.Role, truncateOneLine(m.Content, 360))
		}
		compPrompt := "Resume en español (máximo 8 viñetas muy concretas) los hechos clave, decisiones técnicas, archivos mencionados y resultados de esta conversación previa. No inventes datos:\n\n" + transcript.String()
		beforeTok := 0
		for _, m := range histSnap {
			beforeTok += estimateTokens(m.Content) + 4
		}

		reqMsgs := []llama.Message{
			{Role: "system", Content: "Eres un sintetizador preciso de conversaciones. Conserva rutas, nombres, errores resueltos y decisiones."},
			{Role: "user", Content: compPrompt},
		}
		client := a.router.primary
		if client == nil {
			client = llama.NewClient(cfgSnapshot.LlamaURL, cfgSnapshot.APIKey)
		}
		res, err := client.ChatStream(workCtx, llama.ChatRequest{
			Model:         cfgSnapshot.Profiles["charla"].Model,
			Messages:      reqMsgs,
			Stream:        true,
			Temperature:   0.1,
			MaxTokens:     420,
			RepeatPenalty: 1.05,
		}, func(_ string, _ llama.StreamChunk) error { return nil })
		if err != nil {
			a.emit(uiEvent{kind: evDone, err: fmt.Errorf("no se pudo compactar contexto: %w", err)})
			return
		}

		summary := strings.TrimSpace(res.Text)
		if summary == "" {
			a.emitLog(msgWarn, "Resumen vacío; se mantuvo el historial original.")
			a.emit(uiEvent{kind: evDone})
			return
		}

		newHist := make([]llama.Message, 0, len(recent)+1)
		newHist = append(newHist, llama.Message{Role: "system", Content: "[Resumen de turnos previos compactados]\n" + summary})
		newHist = append(newHist, recent...)

		afterTok := 0
		for _, m := range newHist {
			afterTok += estimateTokens(m.Content) + 4
		}
		freed := max(0, beforeTok-afterTok)
		a.logEvent("CTX_COMPACT", fmt.Sprintf("slot=%s motivo=%s antes~%d despues~%d liberados~%d", slot, reason, beforeTok, afterTok, freed))
		a.emit(uiEvent{kind: evSetHistory, history: newHist})
		a.emit(uiEvent{kind: evSetCtxUsed, modelSlot: slot, tokens: afterTok})
		a.emitLog(msgOK, fmt.Sprintf("Contexto %s compactado (%s): ~%d → ~%d tok (liberados ~%d tok).\n%s", slot, reason, beforeTok, afterTok, freed, truncateOneBlock(summary, 500)))
		a.emit(uiEvent{kind: evDone})
	}()
}

// renderSettingsPanel permite ajustar parámetros en vivo con clic + prompts rápidos.
func (a *app) renderSettingsPanel(out *strings.Builder, width, height, startRow int, writeLine func(string, string), linesDrawn *int) {
	p := a.cfg.ActiveProfile()
	slot := a.activeModelSlot()
	mc := a.ctxForSlot(slot)
	autoTxt := "OFF"
	autoBG := ansiBgBtn
	if a.autoCompact {
		autoTxt = "ON"
		autoBG = ansiBgBtnYes
	}

	writeLine(ansiBold+ansiFgCyan, fmt.Sprintf("AJUSTES EN VIVO (%s) Y ACCIONES RÁPIDAS — clic sin editar .env · [Esc] volver", p.Label))

	drawRow := func(items []struct {
		lbl    string
		bg     string
		action string
	}) {
		if *linesDrawn >= height {
			return
		}
		rowNum := startRow + *linesDrawn
		out.WriteString(ansiBgPanel + " ")
		x := 2
		for _, it := range items {
			l := utf8.RuneCountInString(it.lbl)
			if x+l >= width {
				break
			}
			out.WriteString(it.bg + ansiFgWhite + it.lbl + ansiReset + ansiBgPanel + " ")
			if it.action != "" {
				a.buttons = append(a.buttons, btnRect{x1: x, x2: x + l - 1, y: rowNum, action: it.action})
			}
			x += l + 1
		}
		out.WriteString(strings.Repeat(" ", max(0, width-x+1)) + ansiReset + "\r\n")
		(*linesDrawn)++
	}

	type item = struct {
		lbl    string
		bg     string
		action string
	}

	drawRow([]item{
		{fmt.Sprintf(" Temperatura: %.2f ", p.Temperature), ansiBgPanel, ""},
		{" [-] ", ansiBgBtn, "cfg_temp_down"},
		{" [+] ", ansiBgBtn, "cfg_temp_up"},
		{fmt.Sprintf("  MaxTok: %d ", p.MaxTokens), ansiBgPanel, ""},
		{" [-] ", ansiBgBtn, "cfg_maxtok_down"},
		{" [+] ", ansiBgBtn, "cfg_maxtok_up"},
	})

	ctxLabel := fmt.Sprintf(" CTX %s: %d ", slot, mc.effectiveBudget())
	if mc.serverBudget > 0 {
		ctxLabel = fmt.Sprintf(" CTX %s: %d (srv:%d) ", slot, mc.effectiveBudget(), mc.serverBudget)
	}
	drawRow([]item{
		{ctxLabel, ansiBgPanel, ""},
		{" [2048] ", ansiBgBtn, "cfg_ctx:2048"},
		{" [4096] ", ansiBgBtn, "cfg_ctx:4096"},
		{" [8192] ", ansiBgBtn, "cfg_ctx:8192"},
		{" [16384] ", ansiBgBtn, "cfg_ctx:16384"},
	})
	if mc.serverBudget > 0 {
		writeLine(ansiFgMuted, fmt.Sprintf(" Nota: Temp/MaxTok aplican en vivo. CTX en %s tiene tope real n_ctx=%d en llama-server (subirlo exige -c <N> al lanzar el servidor).", slot, mc.serverBudget))
	} else {
		writeLine(ansiFgMuted, " Nota: Temp/MaxTok aplican en vivo. CTX ajusta el presupuesto local (no supera el -c real de llama-server).")
	}

	drawRow([]item{
		{fmt.Sprintf(" Timeout sandbox: %ds ", a.cfg.SandboxTimeoutSec), ansiBgPanel, ""},
		{" [-] ", ansiBgBtn, "cfg_sbtime_down"},
		{" [+] ", ansiBgBtn, "cfg_sbtime_up"},
		{"  Auto-compactar (75%): " + autoTxt + " ", autoBG, "cfg_autocompact_toggle"},
	})

	writeLine(ansiFgMuted, "")
	writeLine(ansiBold+ansiFgYellow, "ACCIONES RÁPIDAS CON UN CLIC (sin escribir):")

	drawRow([]item{
		{" [Compactar CTX] ", ansiBgBtnAct, "compact_now"},
		{" [Resumir chat] ", ansiBgBtn, "quick:resume"},
		{" [Explicar último error] ", ansiBgBtn, "quick:error"},
	})
	drawRow([]item{
		{" [Revisar script actual] ", ansiBgBtnAct, "quick:review"},
		{" [Mejorar script + Diff] ", ansiBgBtnYes, "quick:improve"},
		{" [Optimizar código] ", ansiBgBtn, "quick:optimize"},
	})
	drawRow([]item{
		{" [Guardar sesión] ", ansiBgBtnYes, "session_save"},
		{" [Exportar chat] ", ansiBgBtnAct, "export_chat"},
		{" [Probar 3 modelos] ", ansiBgBtn, "models_check"},
		{" [Esc: Cerrar] ", ansiBgBtn, "close_panel"},
	})
}

func (a *app) adjustSetting(action string) bool {
	p := a.cfg.ActiveProfile()
	updateProfile := func() {
		a.cfg.Profiles[p.Name] = p
	}
	switch {
	case action == "cfg_temp_down":
		p.Temperature = max(0.0, float64(int((p.Temperature-0.05)*100+0.5))/100)
		updateProfile()
		a.logEvent("CFG_EDIT", fmt.Sprintf("perfil=%s temp=%.2f", p.Name, p.Temperature))
		return true
	case action == "cfg_temp_up":
		p.Temperature = min(1.5, float64(int((p.Temperature+0.05)*100+0.5))/100)
		updateProfile()
		a.logEvent("CFG_EDIT", fmt.Sprintf("perfil=%s temp=%.2f", p.Name, p.Temperature))
		return true
	case action == "cfg_maxtok_down":
		p.MaxTokens = max(128, p.MaxTokens-256)
		updateProfile()
		a.logEvent("CFG_EDIT", fmt.Sprintf("perfil=%s max_tokens=%d", p.Name, p.MaxTokens))
		return true
	case action == "cfg_maxtok_up":
		p.MaxTokens = min(8192, p.MaxTokens+256)
		updateProfile()
		a.logEvent("CFG_EDIT", fmt.Sprintf("perfil=%s max_tokens=%d", p.Name, p.MaxTokens))
		slot := a.activeModelSlot()
		eff := a.ctxForSlot(slot).effectiveBudget()
		if p.MaxTokens > eff/2 {
			a.addLog(msgWarn, fmt.Sprintf("MaxTok=%d ocupa >50%% del contexto efectivo (%d tok); GoLlama lo ajustará automáticamente si un prompt largo necesita más espacio.", p.MaxTokens, eff))
		}
		return true
	case strings.HasPrefix(action, "cfg_ctx:"):
		var n int
		_, _ = fmt.Sscanf(strings.TrimPrefix(action, "cfg_ctx:"), "%d", &n)
		if n >= 512 && n <= 1048576 {
			slot := a.activeModelSlot()
			a.applyCtxBudgetCommand(slot, n)
		}
		return true
	case action == "cfg_sbtime_down":
		a.cfg.SandboxTimeoutSec = max(5, a.cfg.SandboxTimeoutSec-5)
		a.logEvent("CFG_EDIT", fmt.Sprintf("sandbox_timeout=%ds", a.cfg.SandboxTimeoutSec))
		return true
	case action == "cfg_sbtime_up":
		a.cfg.SandboxTimeoutSec = min(180, a.cfg.SandboxTimeoutSec+5)
		a.logEvent("CFG_EDIT", fmt.Sprintf("sandbox_timeout=%ds", a.cfg.SandboxTimeoutSec))
		return true
	case action == "cfg_autocompact_toggle":
		a.autoCompact = !a.autoCompact
		st := "OFF"
		if a.autoCompact {
			st = "ON"
		}
		a.logEvent("CFG_EDIT", "auto_compact="+st)
		a.addLog(msgOK, "Auto-compactar contexto (75%): "+st)
		return true
	}
	return false
}

func (a *app) runQuickPrompt(kind string) {
	a.panel = panelNone
	a.scrollLines = 0
	switch kind {
	case "resume":
		a.handleSubmit("Resume en español los puntos clave y acuerdos de esta conversación en máximo 5 viñetas.")
	case "error":
		a.handleSubmit("Revisa el último error o aviso de esta conversación y dime la causa exacta y la solución paso a paso.")
	case "optimize":
		a.handleSubmit("Analiza el último código que vimos y propón cómo optimizarlo en claridad, seguridad y rendimiento.")
	case "review":
		a.refreshSandboxScripts()
		if a.selectedScript == "" {
			a.addLog(msgWarn, "No hay scripts en "+a.cfg.SandboxDir+" para revisar.")
			return
		}
		a.startSandboxReviewOrImprove(a.selectedScript, false, "")
	case "improve":
		a.refreshSandboxScripts()
		if a.selectedScript == "" {
			a.addLog(msgWarn, "No hay scripts en "+a.cfg.SandboxDir+" para mejorar.")
			return
		}
		a.improvePromptMode = true
		a.sandboxEnvMode = false
		a.panel = panelSandbox
	}
}
