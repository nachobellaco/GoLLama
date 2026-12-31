package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/planner"
	"github.com/usuario/gollama/internal/sandbox"
	"github.com/usuario/gollama/internal/truth"
)

// repairAndVerifyLoop guía al modelo cuando un script permitido (.py, .go, .js, .ts, .sh) falla en el sandbox:
// - Detecta dependencias faltantes (pip/go/npm) y fallos ocultos (incluso con exit=0).
// - Espera confirmación [S/N] antes de instalar o aplicar cualquier parche.
// - Si un fallo oculto se arregla, guarda AUTOMÁTICAMENTE una nota probada en Verdad explicando qué falló y cómo se arregló.
// - Si un fallo se resuelve o sigue abierto, ofrece guardar la lección en lenguaje llano (no solo los éxitos).
func (a *app) repairAndVerifyLoop(
	workCtx context.Context,
	cfgSnapshot *config.Config,
	pipOpts sandbox.PipOptions,
	goOpts sandbox.GoEnvOptions,
	safeRoot string,
	plan *planner.Plan,
	task *planner.Task,
	roleClient *llama.Client,
	roleProfile config.Profile,
	roleSlot string,
	memBlock string,
	initialRes sandbox.Result,
	executed *int,
	maxLoops int,
	sleepDur time.Duration,
) (fixed bool, summary string) {
	runRes := initialRes
	triedLibs := make(map[string]bool)
	var attempts []string
	langTag := firstNonEmpty(sandbox.ScriptLang(task.Script), strings.TrimPrefix(strings.ToLower(filepath.Ext(task.Script)), "."))

	errTextOf := func(r sandbox.Result) string {
		if r.Err != nil {
			return r.Err.Error()
		}
		return ""
	}
	initAudit := sandbox.AnalyzeOutput(task.Script, initialRes.ExitCode, initialRes.Output, errTextOf(initialRes))
	hadHiddenFailure := initAudit.HasHiddenFailures
	hiddenDetail := ""
	if hadHiddenFailure {
		hiddenDetail = sandbox.FormatAuditReport(initAudit)
	}
	firstProblem := truncateOneLine(firstNonEmpty(initAudit.SummaryLine, firstNonEmpty(errTextOf(initialRes), initialRes.Output)), 220)

	saveMemoryPrompt := func(errLine, solLine string) {
		if strings.TrimSpace(errLine) == "" || strings.TrimSpace(solLine) == "" {
			return
		}
		if a.askConfirm(workCtx, "Guardar aprendizaje en notas", fmt.Sprintf("%s -> %s", truncateOneLine(errLine, 120), truncateOneLine(solLine, 150)), "S: Guardar", "N: Omitir") {
			tags := []string{"sandbox", "ejecucion", langTag}
			if saved, sErr := a.mem.Save("sandbox:"+task.Script, truncateOneLine(errLine, 220), truncateOneLine(solLine, 320), tags); sErr == nil {
				a.logEvent("MEMORY_SAVE", fmt.Sprintf("sandbox=%s id=%s", task.Script, saved.ID))
				a.emitLog(msgOK, fmt.Sprintf("Error y solución guardados (%s).", saved.ID))
			} else {
				a.logEvent("ERROR", fmt.Sprintf("mem.Save sandbox: %v", sErr))
				a.emitLog(msgError, fmt.Sprintf("No se pudo guardar en memoria: %v", sErr))
			}
		} else {
			a.emitLog(msgSystem, "Guardado en notas omitido.")
		}
	}

	lastDiagnosis := ""
	round := 0

	for {
		if workCtx.Err() != nil {
			return false, "Cancelado por el usuario."
		}

		errSummary := errTextOf(runRes)
		auditRep := sandbox.AnalyzeOutput(task.Script, runRes.ExitCode, runRes.Output, errSummary)
		if auditRep.HasHiddenFailures && !hadHiddenFailure {
			hadHiddenFailure = true
			hiddenDetail = sandbox.FormatAuditReport(auditRep)
		}
		shortErr := truncateOneLine(firstNonEmpty(auditRep.SummaryLine, firstNonEmpty(errSummary, runRes.Output)), 160)
		acted := false
		var actionNotes []string

		// Paso 1: Detección automática de dependencia faltante (py, go, js/ts).
		if missLang, missPkg := sandbox.DetectMissingDependency(runRes.Output); missPkg != "" {
			libKey := missLang + ":" + missPkg
			if !triedLibs[libKey] {
				triedLibs[libKey] = true
				op := "install"
				if missLang == "go" {
					op = "get"
				}
				a.emitLog(msgSystem, fmt.Sprintf("Dependencia detectada en %s: %s:%s (esperando tu decisión [S/N])", task.Script, missLang, missPkg))
				if a.runSandboxEnvActionSync(workCtx, safeRoot, pipOpts, goOpts, missLang, op, missPkg) {
					acted = true
					actionNotes = append(actionNotes, fmt.Sprintf("Instalada dependencia %s:%s", missLang, missPkg))
				}
			}
		}

		// Paso 2: Si no se instaló nada ya, pedir al modelo diagnóstico + LIBRERIAS: + script corregido.
		if !acted {
			round++
			_, scriptContent, _ := sandbox.ReadSafeScript(safeRoot, task.Script, cfgSnapshot.SandboxAllowedExt)
			historyBlock := ""
			if len(attempts) > 0 {
				historyBlock = "\n\nIntentos previos que fallaron (NO repitas el mismo enfoque):\n- " + strings.Join(attempts, "\n- ")
			}
			auditBlock := sandbox.FormatAuditReport(auditRep)
			libHint := "LIBRERIAS: py:paquete"
			switch langTag {
			case "go":
				libHint = "LIBRERIAS: go:modulo"
			case "js":
				libHint = "LIBRERIAS: js:paquete"
			case "sh":
				libHint = "LIBRERIAS: ninguna (indica el ajuste en bash/sh)"
			}
			repairPrompt := fmt.Sprintf(
				"El script %q (lenguaje: %s) falló en el sandbox (intento %d).\n%s\n"+
					"Código salida: %d\nError: %s\nSalida:\n%s%s\n\n"+
					"Código actual:\n```\n%s\n```\n\n"+
					"Responde exactamente así:\n"+
					"1) Si falta instalar un paquete externo, escribe una línea: %s (separados por coma si son varios).\n"+
					"2) Explica en 1-2 frases en lenguaje llano qué falló exactamente y cómo lo arreglaste para no repetirlo.\n"+
					"3) Si hay que modificar el archivo, entrega el script COMPLETO corregido dentro de UN ÚNICO bloque ``` ... ``` (NO pongas fragmentos ni ejemplos de código sueltos antes).",
				task.Script, firstNonEmpty(langTag, "desconocido"), round, auditBlock,
				runRes.ExitCode, errSummary, runRes.Output, historyBlock, scriptContent, libHint,
			)
			repairMsgs := []llama.Message{
				{Role: "system", Content: roleProfile.SystemText + memBlock},
				{Role: "user", Content: repairPrompt},
			}
			a.emit(uiEvent{kind: evStartStream, prefix: fmt.Sprintf("IA (reparación %d) > ", round)})
			repRes, repErr := roleClient.ChatStream(workCtx, llama.ChatRequest{
				Model:         roleProfile.Model,
				Messages:      repairMsgs,
				Stream:        true,
				Temperature:   0.15,
				TopP:          0.85,
				MaxTokens:     max(700, roleProfile.MaxTokens),
				RepeatPenalty: 1.05,
			}, func(delta string, _ llama.StreamChunk) error {
				a.emit(uiEvent{kind: evDelta, text: delta})
				return nil
			})
			if repErr != nil {
				if workCtx.Err() != nil {
					return false, "Cancelado por el usuario."
				}
				a.emitLog(msgError, fmt.Sprintf("Error pidiendo reparación: %v", repErr))
				break
			}
			rp, rg, rt, rApprox := responseTokenStats(repRes, repairMsgs, nil)
			rTilde := ""
			if rApprox {
				rTilde = "~"
			}
			a.emit(uiEvent{kind: evAddTokens, modelSlot: roleSlot, tokens: rt})
			a.emit(uiEvent{kind: evEndStream, text: fmt.Sprintf("[reparación %d · ent: %s%d · sal: %s%d · total: %s%d tok]", round, rTilde, rp, rTilde, rg, rTilde, rt)})
			lastDiagnosis = strings.TrimSpace(repRes.Text)

			// 2a) Instalar librerías sugeridas por el modelo (siempre con confirmación [S/N]).
			for _, lib := range parseSuggestedLibs(repRes.Text) {
				libKey := lib[0] + ":" + lib[1]
				if triedLibs[libKey] {
					continue
				}
				triedLibs[libKey] = true
				op := "install"
				if lib[0] == "go" {
					op = "get"
				}
				if a.runSandboxEnvActionSync(workCtx, safeRoot, pipOpts, goOpts, lib[0], op, lib[1]) {
					acted = true
					actionNotes = append(actionNotes, fmt.Sprintf("Instalada dependencia %s:%s", lib[0], lib[1]))
				}
			}

			// 2b) Aplicar código corregido con diff y respaldo .bak (siempre con confirmación [S/N]).
			if fixedCode := extractBestScriptBlock(repRes.Text); fixedCode != "" {
				origNonEmpty := countNonEmptyLines(scriptContent)
				newNonEmpty := countNonEmptyLines(fixedCode)
				if origNonEmpty >= 10 && newNonEmpty*10 < origNonEmpty*4 {
					a.logEvent("SANDBOX_FIX_SKIP", fmt.Sprintf("script=%s orig=%d new=%d motivo=fragmento_parcial", task.Script, origNonEmpty, newNonEmpty))
					a.emitLog(msgWarn, fmt.Sprintf("Se ignoró un fragmento parcial (%d líneas frente a %d originales) para no destruir %s. Revisa el código o restaura %s.bak desde [F4 Sandbox].", newNonEmpty, origNonEmpty, task.Script, task.Script))
				} else {
					diffText, added, removed := sandbox.BuildDiffSummary(scriptContent, fixedCode, 14)
					if added > 0 || removed > 0 {
						a.emitLog(msgSystem, fmt.Sprintf("=== DIFF %s (+%d / -%d líneas) ===\n%s", task.Script, added, removed, diffText))
						desc := fmt.Sprintf("%s (+%d / -%d líneas, guarda respaldo .bak)", task.Script, added, removed)
						if a.askConfirm(workCtx, "Aplicar corrección en sandbox", desc, "S: Aplicar (.bak)", "N: Cancelar") {
							if written, bak, wErr := sandbox.WriteSafeScriptWithBackup(safeRoot, task.Script, fixedCode, cfgSnapshot.SandboxAllowedExt); wErr == nil {
								a.logEvent("SANDBOX_FIX", fmt.Sprintf("script=%s bak=%s +%d -%d", written, bak, added, removed))
								a.emitLog(msgOK, fmt.Sprintf("Corrección aplicada en %s (respaldo: %s)", written, filepath.Base(bak)))
								acted = true
								actionNotes = append(actionNotes, fmt.Sprintf("Parche aplicado (+%d/-%d)", added, removed))
							} else {
								a.logEvent("SANDBOX_ERROR", wErr.Error())
								a.emitLog(msgError, fmt.Sprintf("No se pudo guardar corrección: %v", wErr))
							}
						} else {
							a.emitLog(msgSystem, "Corrección cancelada por el usuario.")
						}
					} else {
						a.emitLog(msgWarn, "El código propuesto es idéntico al actual; no se sobrescribió.")
					}
				}
			}
		}

		if !acted {
			break
		}
		if *executed >= maxLoops {
			a.emitLog(msgWarn, fmt.Sprintf("Límite de %d bucles alcanzado antes de re-probar %s. Pulsa [F6 Ejecutar] para verificar.", maxLoops, task.Script))
			break
		}

		if sleepDur > 0 {
			a.emit(uiEvent{kind: evStatus, status: fmt.Sprintf("Enfriando %s antes de re-probar...", sleepDur)})
			if !sleepWithContext(workCtx, sleepDur) {
				return false, "Cancelado por el usuario."
			}
		}

		// Paso 3: Re-ejecutar el script para comprobar si el cambio/instalación funcionó.
		*executed++
		task.Attempts++
		a.logEvent("LOOP_RETRY", fmt.Sprintf("bucle=%d/%d script=%s acciones=%s", *executed, maxLoops, task.Script, strings.Join(actionNotes, "; ")))
		a.emit(uiEvent{kind: evStatus, status: fmt.Sprintf("Verificando %s (bucle %d/%d)...", task.Script, *executed, maxLoops)})
		a.emitLog(msgSystem, fmt.Sprintf("[verificación %d/%d] Re-ejecutando %s tras: %s", *executed, maxLoops, task.Script, strings.Join(actionNotes, " + ")))

		runRes = sandbox.RunScript(workCtx, sandbox.RunOptions{
			SafeRoot:       safeRoot,
			ScriptPath:     task.Script,
			AllowedExts:    cfgSnapshot.SandboxAllowedExt,
			Timeout:        time.Duration(cfgSnapshot.SandboxTimeoutSec) * time.Second,
			MaxOutputChars: cfgSnapshot.SandboxMaxOutputChars,
		})

		verAudit := sandbox.AnalyzeOutput(task.Script, runRes.ExitCode, runRes.Output, errTextOf(runRes))
		verOutPreview := truncateOneBlock(strings.TrimSpace(runRes.Output), 1200)
		if verOutPreview == "" {
			verOutPreview = "(sin salida)"
		}
		if !verAudit.HasFailures() {
			if !verAudit.IsProven() {
				a.logEvent("SANDBOX_UNVERIFIED", fmt.Sprintf("script=%s exit=0 dur=%s ok=0", task.Script, runRes.Duration.Round(time.Millisecond)))
				a.emitLog(msgWarn, fmt.Sprintf("Terminó con exit=0 (%s) pero SIN pruebas automáticas (ok=0) · %s\nSalida real:\n%s",
					runRes.Duration.Round(time.Millisecond), verAudit.SummaryLine, verOutPreview))
				a.emitLog(msgWarn, "No se guarda como [PROBADO]: agrega asserts/tests reales que verifiquen cada caso esperado.")
				task.Status = "error"
				task.Result = "SIN PRUEBAS: " + verAudit.SummaryLine
				_ = a.planStore.Save(plan)
				a.emit(uiEvent{kind: evReloadPlan})
				return false, fmt.Sprintf("%s\nAcciones: %s\nSalida:\n%s",
					sandbox.FormatAuditReport(verAudit), strings.Join(actionNotes, ", "), runRes.Output)
			}

			a.logEvent("SANDBOX_VERIFIED", fmt.Sprintf("script=%s exit=0 dur=%s ok=%d", task.Script, runRes.Duration.Round(time.Millisecond), verAudit.PassedCount))
			a.emitLog(msgOK, fmt.Sprintf("¡Verificado! %s funcionó (%s) · %s\nSalida real:\n%s",
				task.Script, runRes.Duration.Round(time.Millisecond), verAudit.SummaryLine, verOutPreview))
			task.Status = "ok"
			task.Result = "OK tras reparación: " + verAudit.SummaryLine
			_ = a.planStore.Save(plan)
			a.emit(uiEvent{kind: evReloadPlan})
			solSummary := "Verificado OK tras: " + strings.Join(actionNotes, "; ")
			saveMemoryPrompt(shortErr, solSummary)

			if a.truth != nil {
				// Si había un fallo oculto (exit=0 pero con errores), guardarlo AUTOMÁTICAMENTE en Verdad (queda sin leer para avisar).
				if hadHiddenFailure {
					detail := fmt.Sprintf("Qué se encontró (fallo oculto aunque exit=0):\n%s\n\nCómo se arregló:\n%s\n\nVerificación final:\n%s\nSalida real:\n%s",
						hiddenDetail, solSummary, verAudit.SummaryLine, verOutPreview)
					if _, ok := a.saveTruthWithCheck(workCtx, truth.Entry{
						RoleAccess: "todos",
						Lang:       firstNonEmpty(langTag, "general"),
						Kind:       truth.KindHiddenFix,
						Title:      "Fallo oculto arreglado: " + task.Script,
						Script:     task.Script,
						Result:     detail,
						Tags:       []string{"fallo_oculto", "verificado", langTag},
						Reviewed:   false,
					}, true, false); ok {
						a.logEvent("TRUTH_HIDDEN_AUTO", "script="+task.Script)
						a.emitLog(msgWarn, fmt.Sprintf("Aviso: se registró automáticamente el fallo oculto arreglado en Verdad (%s).", task.Script))
					}
				} else {
					// Guardar también qué falló y cómo se resolvió (no solo que terminó en verde).
					detail := fmt.Sprintf("Qué falló:\n%s\n\nCómo se resolvió:\n%s\n\nVerificación final:\n%s\n%s",
						firstProblem, solSummary, verAudit.SummaryLine, truncateOneBlock(runRes.Output, 500))
					if a.askConfirm(workCtx, "Guardar fallo resuelto en Verdad", fmt.Sprintf("%s -> %s", task.Script, truncateOneLine(solSummary, 140)), "S: Guardar", "N: Omitir") {
						a.saveTruthWithCheck(workCtx, truth.Entry{
							RoleAccess: "todos",
							Lang:       firstNonEmpty(langTag, "general"),
							Kind:       truth.KindFailure,
							Title:      "Fallo resuelto: " + task.Script,
							Script:     task.Script,
							Result:     detail,
							Tags:       []string{"fallo_resuelto", "probado", langTag},
							Reviewed:   true,
						}, true, true)
					}
				}
			}
			return true, fmt.Sprintf("%s\n%s\nAcciones: %s\nSalida:\n%s",
				sandbox.FormatAuditReport(verAudit), verAudit.SummaryLine, strings.Join(actionNotes, ", "), runRes.Output)
		}

		newErr := truncateOneLine(firstNonEmpty(verAudit.SummaryLine, firstNonEmpty(errTextOf(runRes), runRes.Output)), 160)
		a.logEvent("SANDBOX_RUN", fmt.Sprintf("script=%s exit=%d ok=%d fail=%d err=%s", task.Script, runRes.ExitCode, verAudit.PassedCount, verAudit.FailedCount, truncateOneLine(newErr, 100)))
		a.emitLog(msgWarn, sandbox.FormatAuditReport(verAudit))
		attempts = append(attempts, fmt.Sprintf("Error '%s' -> se aplicó [%s] -> nuevo error '%s'", shortErr, strings.Join(actionNotes, ", "), newErr))
		if len(attempts) > 4 {
			attempts = attempts[len(attempts)-4:]
		}
	}

	finalAudit := sandbox.AnalyzeOutput(task.Script, runRes.ExitCode, runRes.Output, errTextOf(runRes))
	finalErr := truncateOneLine(firstNonEmpty(finalAudit.SummaryLine, firstNonEmpty(errTextOf(runRes), runRes.Output)), 160)
	task.Status = "error"
	task.Result = finalErr
	_ = a.planStore.Save(plan)
	a.emit(uiEvent{kind: evReloadPlan})
	if lastDiagnosis != "" {
		saveMemoryPrompt(finalErr, truncateOneLine(lastDiagnosis, 240))
		// Guardar registro de fallo no resuelto si el usuario acepta (evita volver a tropezar).
		if a.truth != nil && a.askConfirm(workCtx, "Guardar fallo abierto en Verdad", fmt.Sprintf("%s · %s", task.Script, truncateOneLine(finalErr, 120)), "S: Guardar", "N: Omitir") {
			a.saveTruthWithCheck(workCtx, truth.Entry{
				RoleAccess: "todos",
				Lang:       firstNonEmpty(langTag, "general"),
				Kind:       truth.KindFailure,
				Title:      "Fallo pendiente: " + task.Script,
				Script:     task.Script,
				Result:     fmt.Sprintf("Qué pasó:\n%s\n\nDiagnóstico del modelo:\n%s", sandbox.FormatAuditReport(finalAudit), truncateOneBlock(lastDiagnosis, 600)),
				Tags:       []string{"fallo", "pendiente", langTag},
				Reviewed:   true,
			}, true, true)
		}
	}
	return false, fmt.Sprintf("%s\nSalida:\n%s", sandbox.FormatAuditReport(finalAudit), runRes.Output)
}
