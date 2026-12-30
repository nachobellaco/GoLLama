package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/sandbox"
)

func (a *app) refreshSandboxScripts() {
	scripts, err := sandbox.ListScripts(a.cfg.SandboxDir, a.cfg.SandboxAllowedExt)
	if err != nil {
		a.sandboxFiles = nil
		return
	}
	a.sandboxFiles = scripts
	if a.selectedScript != "" {
		found := false
		for _, s := range scripts {
			if s.RelPath == a.selectedScript {
				found = true
				break
			}
		}
		if !found {
			a.selectedScript = ""
		}
	}
	if a.selectedScript == "" && len(scripts) > 0 {
		a.selectedScript = scripts[0].RelPath
	}
}

func (a *app) renderSandboxPanel(out *strings.Builder, width, height, startRow int, writeLine func(string, string), linesDrawn *int) {
	sbState := "OFF"
	if a.cfg.SandboxEnabled {
		sbState = "ON"
	}
	writeLine(ansiBold+ansiFgCyan, fmt.Sprintf("EXPLORADOR SANDBOX [%s] · %s (%d archivos) — clic en archivo y acción", sbState, a.cfg.SandboxDir, len(a.sandboxFiles)))

	// Fila de botones de control general.
	if *linesDrawn < height {
		rowNum := startRow + *linesDrawn
		out.WriteString(ansiBgPanel + " ")
		bToggle := " [Sandbox: OFF] "
		tBG := ansiBgBtn
		if a.cfg.SandboxEnabled {
			bToggle = " [Sandbox: ON] "
			tBG = ansiBgBtnYes
		}
		bRef := " [Actualizar] "
		bClose := " [Esc: Cerrar] "
		x := 2
		out.WriteString(tBG + ansiFgWhite + bToggle + ansiReset + ansiBgPanel + " ")
		a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(bToggle) - 1, y: rowNum, action: "sandbox_toggle_switch"})
		x += utf8.RuneCountInString(bToggle) + 1
		out.WriteString(ansiBgBtn + ansiFgWhite + bRef + ansiReset + ansiBgPanel + " ")
		a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(bRef) - 1, y: rowNum, action: "sandbox_refresh"})
		x += utf8.RuneCountInString(bRef) + 1
		out.WriteString(ansiBgBtn + ansiFgWhite + bClose + ansiReset + ansiBgPanel)
		a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(bClose) - 1, y: rowNum, action: "close_panel"})
		x += utf8.RuneCountInString(bClose)
		out.WriteString(strings.Repeat(" ", max(0, width-x+1)) + ansiReset + "\r\n")
		(*linesDrawn)++
	}

	// Fila de acciones sobre el script seleccionado.
	if *linesDrawn < height && a.selectedScript != "" {
		rowNum := startRow + *linesDrawn
		out.WriteString(ansiBgPanel + " ")
		x := 2
		btns := []struct {
			lbl    string
			bg     string
			action string
		}{
			{" [Ejecutar] ", ansiBgBtnAct, "sb_run:" + a.selectedScript},
			{" [Revisar] ", ansiBgBtnAct, "sb_review:" + a.selectedScript},
			{" [Mejorar+Diff] ", ansiBgBtnYes, "sb_improve:" + a.selectedScript},
			{" [Ver] ", ansiBgBtn, "sb_view:" + a.selectedScript},
			{" [Deshacer .bak] ", ansiBgBtnNo, "sb_undo:" + a.selectedScript},
		}
		for _, b := range btns {
			l := utf8.RuneCountInString(b.lbl)
			if x+l >= width {
				break
			}
			out.WriteString(b.bg + ansiFgWhite + b.lbl + ansiReset + ansiBgPanel + " ")
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + l - 1, y: rowNum, action: b.action})
			x += l + 1
		}
		out.WriteString(strings.Repeat(" ", max(0, width-x+1)) + ansiReset + "\r\n")
		(*linesDrawn)++
	}

	if *linesDrawn < height {
		if a.selectedScript != "" {
			writeLine(ansiFgYellow, " Seleccionado: "+a.selectedScript+"  (usa /sandbox mejorar "+a.selectedScript+" o clic arriba)")
		} else {
			writeLine(ansiFgMuted, " Sin scripts aún en "+a.cfg.SandboxDir+" ("+strings.Join(a.cfg.SandboxAllowedExt, ", ")+")")
		}
	}

	avail := max(1, height-*linesDrawn)
	if a.panelScroll > max(0, len(a.sandboxFiles)-avail) {
		a.panelScroll = max(0, len(a.sandboxFiles)-avail)
	}
	end := min(len(a.sandboxFiles), a.panelScroll+avail)
	for i := a.panelScroll; i < end && *linesDrawn < height; i++ {
		f := a.sandboxFiles[i]
		rowNum := startRow + *linesDrawn
		bak := ""
		if f.HasBackup {
			bak = " [.bak]"
		}
		mark := "  "
		bg := ansiBgBtn
		if f.RelPath == a.selectedScript {
			mark = "> "
			bg = ansiBgBtnAct
		}
		label := padOrTrim(fmt.Sprintf("%s%s (%d B · %s)%s", mark, f.RelPath, f.Size, f.ModTime.Format("02/01 15:04"), bak), max(20, width-2))
		out.WriteString(ansiBgPanel + " ")
		out.WriteString(bg + ansiFgWhite + label + ansiReset + ansiBgPanel)
		a.buttons = append(a.buttons, btnRect{x1: 2, x2: 2 + utf8.RuneCountInString(label) - 1, y: rowNum, action: "sb_select:" + f.RelPath})
		out.WriteString(strings.Repeat(" ", max(0, width-utf8.RuneCountInString(label)-1)) + ansiReset + "\r\n")
		(*linesDrawn)++
	}
}

func (a *app) handleSandboxView(relPath string) {
	_, content, err := sandbox.ReadSafeScript(a.cfg.SandboxDir, relPath, a.cfg.SandboxAllowedExt)
	if err != nil {
		a.addLog(msgError, fmt.Sprintf("No se pudo leer %s: %v", relPath, err))
		return
	}
	a.panel = panelNone
	a.scrollLines = 0
	a.logEvent("SANDBOX_VIEW", fmt.Sprintf("script=%s bytes=%d", relPath, len(content)))
	a.addLog(msgSystem, fmt.Sprintf("=== %s (%d bytes) ===\n%s", relPath, len(content), truncateOneBlock(content, 4000)))
}

func (a *app) handleSandboxUndo(relPath string) {
	restored, err := sandbox.UndoSafeScript(a.cfg.SandboxDir, relPath, a.cfg.SandboxAllowedExt)
	if err != nil {
		a.logEvent("SANDBOX_ERROR", err.Error())
		a.addLog(msgError, err.Error())
		return
	}
	a.logEvent("SANDBOX_UNDO", fmt.Sprintf("restaurado=%s", restored))
	a.refreshSandboxScripts()
	a.panel = panelNone
	a.scrollLines = 0
	a.addLog(msgOK, fmt.Sprintf("Script restaurado desde respaldo .bak: %s", restored))
}

// startSandboxReviewOrImprove ejecuta el script (opcional), pide revisión o mejora al modelo de código (M2 con respaldo M1)
// y si es mejora muestra el diff compacto antes de pedir confirmación con respaldo .bak automático.
func (a *app) startSandboxReviewOrImprove(relPath string, improve bool) {
	if a.busy {
		a.addLog(msgWarn, "Espera a que termine la tarea actual o pulsa Ctrl+C.")
		return
	}
	rel, content, err := sandbox.ReadSafeScript(a.cfg.SandboxDir, relPath, a.cfg.SandboxAllowedExt)
	if err != nil {
		a.addLog(msgError, fmt.Sprintf("No se pudo leer %s: %v", relPath, err))
		return
	}
	a.panel = panelNone
	a.scrollLines = 0
	a.busy = true
	if improve {
		a.busyStatus = "Mejorando " + filepath.Base(rel) + "..."
	} else {
		a.busyStatus = "Revisando " + filepath.Base(rel) + "..."
	}
	workCtx, cancel := context.WithCancel(a.ctx)
	a.taskCancel = cancel
	cfgSnapshot := cloneConfig(a.cfg)
	codeProfile := cfgSnapshot.Profiles["programador"]
	if codeProfile.Name == "" {
		codeProfile = cfgSnapshot.ActiveProfile()
	}

	go func() {
		defer cancel()
		roleClient, targetLabel, slot := a.router.forRoleWithSlot(workCtx, &cfgSnapshot, "programador", a.emitLog)
		a.logEvent("SANDBOX_REVIEW", fmt.Sprintf("script=%s improve=%v slot=%s host=%s", rel, improve, slot, shortHostPort(targetLabel)))

		execReport := "(sandbox desactivado; no se ejecutó el script)"
		if cfgSnapshot.SandboxEnabled {
			a.emit(uiEvent{kind: evStatus, status: "Probando " + filepath.Base(rel) + "..."})
			runRes := sandbox.RunScript(workCtx, sandbox.RunOptions{
				SafeRoot:       cfgSnapshot.SandboxDir,
				ScriptPath:     rel,
				AllowedExts:    cfgSnapshot.SandboxAllowedExt,
				Timeout:        time.Duration(cfgSnapshot.SandboxTimeoutSec) * time.Second,
				MaxOutputChars: cfgSnapshot.SandboxMaxOutputChars,
			})
			a.logEvent("SANDBOX_RUN", fmt.Sprintf("script=%s exit=%d dur=%s", rel, runRes.ExitCode, runRes.Duration.Round(time.Millisecond)))
			errTxt := ""
			if runRes.Err != nil {
				errTxt = " | error: " + runRes.Err.Error()
			}
			execReport = fmt.Sprintf("Código salida: %d · %s%s\nSalida:\n%s", runRes.ExitCode, runRes.Duration.Round(time.Millisecond), errTxt, runRes.Output)
			a.emitLog(msgSystem, fmt.Sprintf("[prueba %s] exit=%d · %s", rel, runRes.ExitCode, runRes.Duration.Round(time.Millisecond)))
		}

		memBlock := a.mem.FormatSystemBlockWithEmbedder(workCtx, a.router.embedder(&cfgSnapshot), rel+" "+content[:min(len(content), 200)], 5)
		var prompt string
		if improve {
			prompt = fmt.Sprintf(
				"Revisa y mejora el script %q. Corrige errores, casos borde, legibilidad y seguridad.\n"+
					"1) Resume en máximo 4 viñetas qué mejoras hiciste.\n"+
					"2) Entrega el archivo COMPLETO mejorado dentro de un único bloque ``` ... ``` sin omitir código.\n\n"+
					"Resultado de ejecución actual:\n%s\n\nCódigo actual:\n```\n%s\n```",
				rel, execReport, content,
			)
		} else {
			prompt = fmt.Sprintf(
				"Haz una revisión técnica breve y accionable en español del script %q.\n"+
					"Indica: 1) Errores o riesgos reales, 2) Mejoras concretas recomendadas, 3) Cómo verificarlo.\n\n"+
					"Resultado de ejecución actual:\n%s\n\nCódigo actual:\n```\n%s\n```",
				rel, execReport, content,
			)
		}

		msgs := []llama.Message{
			{Role: "system", Content: codeProfile.SystemText + memBlock},
			{Role: "user", Content: prompt},
		}
		prefix := "IA (revisión) > "
		if improve {
			prefix = "IA (mejora) > "
		}
		a.emit(uiEvent{kind: evStartStream, prefix: prefix})
		res, chatErr := roleClient.ChatStream(workCtx, llama.ChatRequest{
			Model:         codeProfile.Model,
			Messages:      msgs,
			Stream:        true,
			Temperature:   0.15,
			TopP:          0.85,
			MaxTokens:     codeProfile.MaxTokens,
			RepeatPenalty: 1.05,
		}, func(delta string, _ llama.StreamChunk) error {
			a.emit(uiEvent{kind: evDelta, text: delta})
			return nil
		})
		if chatErr != nil {
			if workCtx.Err() != nil {
				a.emit(uiEvent{kind: evDone})
				return
			}
			a.emit(uiEvent{kind: evDone, err: fmt.Errorf("error analizando script: %w", chatErr)})
			return
		}

		pTok, gTok, totTok, approx := responseTokenStats(res, msgs, nil)
		tilde := ""
		if approx {
			tilde = "~"
		}
		a.emit(uiEvent{kind: evSetCtxUsed, modelSlot: slot, tokens: totTok})
		a.emit(uiEvent{kind: evEndStream, text: fmt.Sprintf("[%s · %s · ent: %s%d · sal: %s%d · total: %s%d tok]", slot, shortHostPort(targetLabel), tilde, pTok, tilde, gTok, tilde, totTok)})

		if improve {
			improved := extractFirstCodeBlock(res.Text)
			if improved == "" {
				a.emitLog(msgWarn, "El modelo no devolvió un bloque ``` con código completo; no se modificó el archivo.")
				a.emit(uiEvent{kind: evDone})
				return
			}
			diffText, added, removed := sandbox.BuildDiffSummary(content, improved, 16)
			a.emitLog(msgSystem, fmt.Sprintf("=== DIFF %s (+%d / -%d líneas) ===\n%s", rel, added, removed, diffText))
			if added == 0 && removed == 0 {
				a.emitLog(msgOK, "El código propuesto es idéntico al actual; no hace falta sobrescribir.")
				a.emit(uiEvent{kind: evDone})
				return
			}
			summary := fmt.Sprintf("%s (+%d / -%d líneas, guarda respaldo .bak)", rel, added, removed)
			if a.askConfirm(workCtx, "Aplicar mejora en sandbox", summary, "S: Guardar (.bak)", "N: Cancelar") {
				written, bak, wErr := sandbox.WriteSafeScriptWithBackup(cfgSnapshot.SandboxDir, rel, improved, cfgSnapshot.SandboxAllowedExt)
				if wErr != nil {
					a.logEvent("SANDBOX_ERROR", wErr.Error())
					a.emitLog(msgError, fmt.Sprintf("No se pudo guardar mejora: %v", wErr))
				} else {
					a.logEvent("SANDBOX_IMPROVE", fmt.Sprintf("script=%s bak=%s +%d -%d", written, bak, added, removed))
					a.emitLog(msgOK, fmt.Sprintf("Mejora aplicada en %s (respaldo: %s). Usa [Deshacer .bak] si quieres revertir.", written, filepath.Base(bak)))
					if cfgSnapshot.SandboxEnabled {
						verRes := sandbox.RunScript(workCtx, sandbox.RunOptions{
							SafeRoot:       cfgSnapshot.SandboxDir,
							ScriptPath:     rel,
							AllowedExts:    cfgSnapshot.SandboxAllowedExt,
							Timeout:        time.Duration(cfgSnapshot.SandboxTimeoutSec) * time.Second,
							MaxOutputChars: cfgSnapshot.SandboxMaxOutputChars,
						})
						a.logEvent("SANDBOX_VERIFY", fmt.Sprintf("script=%s exit=%d dur=%s", rel, verRes.ExitCode, verRes.Duration.Round(time.Millisecond)))
						if verRes.ExitCode == 0 && verRes.Err == nil {
							a.emitLog(msgOK, fmt.Sprintf("Verificación tras mejora OK (%s): %s", verRes.Duration.Round(time.Millisecond), truncateOneLine(verRes.Output, 160)))
						} else {
							a.emitLog(msgWarn, fmt.Sprintf("Verificación tras mejora falló (exit=%d): %s", verRes.ExitCode, truncateOneLine(verRes.Output, 160)))
						}
					}
				}
			} else {
				a.emitLog(msgSystem, "Mejora cancelada; archivo original intacto.")
			}
		}

		a.emit(uiEvent{kind: evDone})
	}()
}

func truncateOneBlock(s string, maxChars int) string {
	r := []rune(strings.ReplaceAll(s, "\r\n", "\n"))
	if len(r) <= maxChars {
		return string(r)
	}
	return string(r[:maxChars]) + "\n…(truncado)"
}
