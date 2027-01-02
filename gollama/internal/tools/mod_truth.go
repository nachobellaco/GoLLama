package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/sandbox"
	"github.com/usuario/gollama/internal/truth"
)

type truthModule struct{}

func (m *truthModule) ID() string    { return "verdad" }
func (m *truthModule) Title() string { return "Memoria de Verdad y Auditoría" }
func (m *truthModule) Group() string { return "MEMORIA DE NOTAS Y VERDAD (SQLite 5 MB)" }
func (m *truthModule) Description() string {
	return "Gestión de registros verificados [PROBADO]/[OPINIÓN], rotación 5 MB y auditoría real de scripts."
}

func (m *truthModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/verdad [volumenes|exportar|importar|buscar|rol|fecha|tipo|nuevo|borrar]",
			Example: "/verdad volumenes",
			Summary: "revisa, filtra, exporta o borra registros de Verdad",
		},
		{
			Group:   "3 MODELOS, SANDBOX Y PLANIFICACIÓN",
			Syntax:  "/auditar <script>",
			Example: "/auditar probar.py",
			Summary: "ejecuta y cuenta casos OK/FALLOS reales (detecta errores ocultos con exit=0)",
		},
	}
}

func (m *truthModule) LLMTools() []llama.Tool { return nil }

func (m *truthModule) HandleCommand(_ context.Context, host core.UIHost, hub *core.Hub, prompt string) (bool, error) {
	p := strings.TrimSpace(prompt)
	switch {
	case p == "/verdad" || p == "/verdades":
		host.TriggerUI("truth_cmd", "")
		return true, nil

	case strings.HasPrefix(p, "/verdad ") || strings.HasPrefix(p, "/verdades "):
		raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(p, "/verdad "), "/verdades "))
		if strings.HasPrefix(raw, "borrar ") {
			if hub == nil || hub.Truth == nil {
				host.Log("error", "Memoria de Verdad no inicializada.")
				return true, nil
			}
			id := strings.TrimSpace(strings.TrimPrefix(raw, "borrar "))
			if err := hub.Truth.Delete(id); err != nil {
				host.Log("error", err.Error())
			} else {
				host.LogEvent("TRUTH_DELETE", "id="+id)
				host.RefreshPanel("verdad")
				host.Log("ok", fmt.Sprintf("Registro %s eliminado.", id))
			}
			return true, nil
		}
		host.TriggerUI("truth_cmd", raw)
		return true, nil

	case p == "/auditar" || strings.HasPrefix(p, "/auditar "):
		script := strings.TrimSpace(strings.TrimPrefix(p, "/auditar"))
		if script == "" {
			host.Log("warn", "Uso: /auditar <script>  (ej: /auditar probar.py)")
			return true, nil
		}
		if !host.RunAsync("Auditando "+script+"...", func(workCtx context.Context) {
			runAuditScript(workCtx, host, hub, script)
		}) {
			host.Log("warn", "Espera a que termine la tarea actual o pulsa Ctrl+C.")
		}
		return true, nil
	}
	return false, nil
}

func runAuditScript(ctx context.Context, host core.UIHost, hub *core.Hub, script string) {
	if hub == nil || hub.Config == nil {
		host.Log("error", "El núcleo no tiene configuración de sandbox cargada.")
		return
	}
	host.OpenPanel("none")
	if !hub.Config.SandboxEnabled {
		hub.Config.SandboxEnabled = true
	}
	runRes := sandbox.RunScript(ctx, sandbox.RunOptions{
		SafeRoot:       hub.Config.SandboxDir,
		ScriptPath:     script,
		AllowedExts:    hub.Config.SandboxAllowedExt,
		Timeout:        time.Duration(hub.Config.SandboxTimeoutSec) * time.Second,
		MaxOutputChars: hub.Config.SandboxMaxOutputChars,
	})
	errTxt := ""
	if runRes.Err != nil {
		errTxt = runRes.Err.Error()
	}
	rep := sandbox.AnalyzeOutput(script, runRes.ExitCode, runRes.Output, errTxt)
	host.LogEvent("SANDBOX_AUDIT", fmt.Sprintf("script=%s exit=%d ok=%d fail=%d hidden=%v unverified=%v",
		script, runRes.ExitCode, rep.PassedCount, rep.FailedCount, rep.HasHiddenFailures, rep.Unverified))
	formatted := sandbox.FormatAuditReport(rep)
	outPreview := truncateBlock(strings.TrimSpace(runRes.Output), 1200)
	if outPreview == "" {
		outPreview = "(sin salida)"
	}
	lang := firstNonEmpty(sandbox.ScriptLang(script), "general")

	if rep.HasFailures() {
		host.Log("error", formatted+"\nSalida real:\n"+outPreview)
		kind := truth.KindFailure
		title := "Fallo en auditoría: " + script
		if rep.HasHiddenFailures {
			kind = truth.KindHiddenFix
			title = "Fallo oculto detectado: " + script
		}
		if hub.Truth != nil && host.Confirm(ctx, "Guardar fallo en Verdad", fmt.Sprintf("%s · %s", script, rep.SummaryLine), "S: Guardar", "N: Omitir") {
			saveVerifiedAuditEntry(host, hub, truth.Entry{
				RoleAccess: "todos",
				Lang:       lang,
				Kind:       kind,
				Title:      title,
				Script:     script,
				Result:     "Qué pasó: " + formatted + "\nSalida real:\n" + outPreview + "\nEstado: pendiente de corrección.",
				Tags:       []string{"auditoria", "fallo", lang},
				Reviewed:   true,
			})
		}
		return
	}

	if rep.IsProven() {
		host.Log("ok", formatted+"\nSalida real:\n"+outPreview)
		if hub.Truth != nil && host.Confirm(ctx, "Guardar éxito probado en Verdad", fmt.Sprintf("%s · %s", script, rep.SummaryLine), "S: Guardar", "N: Omitir") {
			saveVerifiedAuditEntry(host, hub, truth.Entry{
				RoleAccess: "todos",
				Lang:       lang,
				Kind:       truth.KindSuccess,
				Title:      "Auditoría OK: " + script,
				Script:     script,
				Result:     rep.SummaryLine + "\n" + truncateBlock(runRes.Output, 800),
				Tags:       []string{"auditoria", "probado", lang},
				Reviewed:   true,
			})
		}
		return
	}

	host.Log("warn", formatted+"\nSalida real:\n"+outPreview)
	host.Log("warn", "No se ofrece guardar como [PROBADO] porque no se detectaron asserts ni tests reales (ok=0).")
}

func saveVerifiedAuditEntry(host core.UIHost, hub *core.Hub, entry truth.Entry) {
	saved, volName, rotated, err := hub.Truth.SaveVerified(entry)
	if err != nil {
		host.Log("error", fmt.Sprintf("No se pudo guardar en Verdad: %v", err))
		return
	}
	host.LogEvent("TRUTH_SAVE", fmt.Sprintf("id=%s vol=%s rotated=%v", saved.ID, volName, rotated))
	host.RefreshPanel("verdad")
	if rotated {
		host.Log("ok", fmt.Sprintf("Guardado en Verdad (%s) — nuevo volumen %s creado (límite 5 MB).", saved.ID, volName))
	} else {
		host.Log("ok", fmt.Sprintf("Guardado en Verdad (%s) en %s.", saved.ID, volName))
	}
}

func (m *truthModule) ExecuteToolCall(_ context.Context, _ core.UIHost, _ *core.Hub, _ llama.ToolCall) (bool, string, error) {
	return false, "", nil
}
