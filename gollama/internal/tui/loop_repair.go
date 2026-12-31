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
)

// repairAndVerifyLoop guía al modelo cuando un script permitido (.py, .go, .js, .ts, .sh) falla en el sandbox:
// 1) Detecta dependencias faltantes y prepara el comando (pip/go/npm) esperando confirmación [S/N].
// 2) Pide al modelo un comando LIBRERIAS: y/o código corregido con historial de fallos previos para no repetir errores.
// 3) Re-ejecuta automáticamente tras confirmar cada paso hasta que pase, el usuario cancele o se alcance maxLoops.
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
	saveMemoryPrompt := func(errLine, solLine string) {
		if strings.TrimSpace(errLine) == "" || strings.TrimSpace(solLine) == "" {
			return
		}
		if a.askConfirm(workCtx, "Guardar aprendizaje en memoria", fmt.Sprintf("%s -> %s", truncateOneLine(errLine, 120), truncateOneLine(solLine, 150)), "S: Guardar", "N: Omitir") {
			tags := []string{"sandbox", "ejecucion", langTag}
			if saved, sErr := a.mem.Save("sandbox:"+task.Script, truncateOneLine(errLine, 220), truncateOneLine(solLine, 320), tags); sErr == nil {
				a.logEvent("MEMORY_SAVE", fmt.Sprintf("sandbox=%s id=%s", task.Script, saved.ID))
				a.emitLog(msgOK, fmt.Sprintf("Error y solución guardados (%s).", saved.ID))
			} else {
				a.logEvent("ERROR", fmt.Sprintf("mem.Save sandbox: %v", sErr))
				a.emitLog(msgError, fmt.Sprintf("No se pudo guardar en memoria: %v", sErr))
			}
		} else {
			a.emitLog(msgSystem, "Guardado en memoria omitido.")
		}
	}

	lastDiagnosis := ""
	round := 0

	for {
		if workCtx.Err() != nil {
			return false, "Cancelado por el usuario."
		}

		errSummary := errTextOf(runRes)
		shortErr := truncateOneLine(firstNonEmpty(errSummary, runRes.Output), 160)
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
				"El script %q (lenguaje: %s) falló en el sandbox (intento %d).\n"+
					"Código salida: %d\nError: %s\nSalida:\n%s%s\n\n"+
					"Código actual:\n```\n%s\n```\n\n"+
					"Responde exactamente así:\n"+
					"1) Si falta instalar un paquete externo, escribe una línea: %s (separados por coma si son varios).\n"+
					"2) Explica en 1-2 frases la causa exacta y qué cambiaste para no repetir el fallo.\n"+
					"3) Si hay que modificar el archivo, entrega el script COMPLETO corregido dentro de un único bloque ``` ... ```.",
				task.Script, firstNonEmpty(langTag, "desconocido"), round,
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
			if fixedCode := extractFirstCodeBlock(repRes.Text); fixedCode != "" {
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

		if runRes.ExitCode == 0 && runRes.Err == nil {
			a.logEvent("SANDBOX_VERIFIED", fmt.Sprintf("script=%s exit=0 dur=%s", task.Script, runRes.Duration.Round(time.Millisecond)))
			a.emitLog(msgOK, fmt.Sprintf("¡Verificado! %s funcionó (%s): %s", task.Script, runRes.Duration.Round(time.Millisecond), truncateOneLine(runRes.Output, 180)))
			task.Status = "ok"
			task.Result = "OK tras reparación: " + truncateOneLine(runRes.Output, 140)
			_ = a.planStore.Save(plan)
			a.emit(uiEvent{kind: evReloadPlan})
			saveMemoryPrompt(shortErr, "Verificado OK tras: "+strings.Join(actionNotes, "; "))
			return true, fmt.Sprintf("Script %s verificado OK tras reparación (%s). Acciones: %s\nSalida:\n%s",
				task.Script, runRes.Duration.Round(time.Millisecond), strings.Join(actionNotes, ", "), runRes.Output)
		}

		newErr := truncateOneLine(firstNonEmpty(errTextOf(runRes), runRes.Output), 160)
		a.logEvent("SANDBOX_RUN", fmt.Sprintf("script=%s exit=%d err=%s", task.Script, runRes.ExitCode, truncateOneLine(newErr, 100)))
		a.emitLog(msgWarn, fmt.Sprintf("%s aún falla (código %d): %s", task.Script, runRes.ExitCode, newErr))
		attempts = append(attempts, fmt.Sprintf("Error '%s' -> se aplicó [%s] -> nuevo error '%s'", shortErr, strings.Join(actionNotes, ", "), newErr))
		if len(attempts) > 4 {
			attempts = attempts[len(attempts)-4:]
		}
	}

	finalErr := truncateOneLine(firstNonEmpty(errTextOf(runRes), runRes.Output), 160)
	task.Status = "error"
	task.Result = finalErr
	_ = a.planStore.Save(plan)
	a.emit(uiEvent{kind: evReloadPlan})
	if lastDiagnosis != "" {
		saveMemoryPrompt(finalErr, truncateOneLine(lastDiagnosis, 240))
	}
	return false, fmt.Sprintf("Script %s sigue fallando (código %d): %s\nSalida:\n%s",
		task.Script, runRes.ExitCode, errTextOf(runRes), runRes.Output)
}
