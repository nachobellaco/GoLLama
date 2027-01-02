package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/sandbox"
)

type sandboxModule struct{}

func (m *sandboxModule) ID() string    { return "sandbox" }
func (m *sandboxModule) Title() string { return "Sandbox y Entornos Seguros" }
func (m *sandboxModule) Group() string { return "3 MODELOS, SANDBOX Y PLANIFICACIÓN" }
func (m *sandboxModule) Description() string {
	return "Ejecución aislada de scripts (.sh, .py, .go, .js, .ts, .lua), listado, respaldo .bak, entornos py/go y revisión."
}

func (m *sandboxModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/sandbox <ruta|on|off>",
			Example: "/sandbox ./sandbox",
			Summary: "activa, apaga o cambia la carpeta segura de scripts",
		},
		{
			Group:   m.Group(),
			Syntax:  "/sandbox ls",
			Example: "/sandbox ls",
			Summary: "lista scripts seguros detectados en ./sandbox/",
		},
		{
			Group:   m.Group(),
			Syntax:  "/sandbox cat <arch> | /sandbox deshacer <arch>",
			Example: "/sandbox deshacer calc.py",
			Summary: "muestra un script o lo restaura desde su respaldo .bak",
		},
		{
			Group:   m.Group(),
			Syntax:  "/sandbox revisar|mejorar <arch> [orden]",
			Example: "/sandbox mejorar calc.py agrega menú",
			Summary: "revisa o mejora un script mostrando diff antes de guardar",
		},
		{
			Group:   m.Group(),
			Syntax:  "/sandbox env | py <venv|install> | go <init|get|tidy|vet|test|build>",
			Example: "/sandbox go vet",
			Summary: "gestiona entornos aislados de Python y Go dentro del sandbox",
		},
	}
}

func (m *sandboxModule) LLMTools() []llama.Tool { return nil }

func (m *sandboxModule) HandleCommand(_ context.Context, host core.UIHost, hub *core.Hub, prompt string) (bool, error) {
	p := strings.TrimSpace(prompt)
	if p != "/sandbox" && !strings.HasPrefix(p, "/sandbox ") {
		return false, nil
	}
	if hub == nil || hub.Config == nil {
		host.Log("warn", "El núcleo no tiene configuración de sandbox cargada.")
		return true, nil
	}
	rest := strings.TrimSpace(strings.TrimPrefix(p, "/sandbox"))
	lower := strings.ToLower(rest)

	switch {
	case rest == "" || lower == "ver":
		host.OpenPanel("sandbox")
		return true, nil

	case lower == "ls" || lower == "lista" || lower == "list":
		safeRoot, err := sandbox.ResolveSafeRoot(hub.Config.SandboxDir)
		if err != nil {
			host.Log("error", fmt.Sprintf("Ruta sandbox inválida: %v", err))
			return true, nil
		}
		files, err := sandbox.ListScripts(safeRoot, hub.Config.SandboxAllowedExt)
		if err != nil {
			host.Log("error", fmt.Sprintf("No se pudo listar sandbox: %v", err))
			return true, nil
		}
		if len(files) == 0 {
			host.Log("system", fmt.Sprintf("Sandbox (%s) sin scripts ejecutables todavía.", hub.Config.SandboxDir))
			return true, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Scripts en %s (%d):", hub.Config.SandboxDir, len(files))
		for _, f := range files {
			fmt.Fprintf(&b, "\n  · %s (%d bytes)", f.RelPath, f.Size)
		}
		host.LogEvent("SANDBOX_LIST", fmt.Sprintf("count=%d", len(files)))
		host.Log("ok", b.String())
		return true, nil

	case lower == "env" || lower == "entorno":
		host.TriggerUI("sandbox_env_panel", "")
		return true, nil

	case strings.HasPrefix(lower, "cat ") || strings.HasPrefix(lower, "mostrar "):
		rel := strings.TrimSpace(rest[strings.IndexByte(rest, ' ')+1:])
		_, content, err := sandbox.ReadSafeScript(hub.Config.SandboxDir, rel, hub.Config.SandboxAllowedExt)
		if err != nil {
			host.Log("error", fmt.Sprintf("No se pudo leer %s: %v", rel, err))
			return true, nil
		}
		host.OpenPanel("none")
		host.LogEvent("SANDBOX_VIEW", fmt.Sprintf("script=%s bytes=%d", rel, len(content)))
		host.Log("system", fmt.Sprintf("=== %s (%d bytes) ===\n%s", rel, len(content), truncateBlock(content, 4000)))
		return true, nil

	case strings.HasPrefix(lower, "deshacer "):
		target := strings.TrimSpace(rest[len("deshacer "):])
		restored, err := sandbox.UndoSafeScript(hub.Config.SandboxDir, target, hub.Config.SandboxAllowedExt)
		if err != nil {
			host.LogEvent("SANDBOX_ERROR", err.Error())
			host.Log("error", err.Error())
			return true, nil
		}
		host.LogEvent("SANDBOX_UNDO", fmt.Sprintf("restaurado=%s", restored))
		host.RefreshPanel("sandbox")
		host.OpenPanel("none")
		host.Log("ok", fmt.Sprintf("Script restaurado desde respaldo .bak: %s", restored))
		return true, nil

	case strings.HasPrefix(lower, "py "):
		host.TriggerUI("sandbox_py", strings.TrimSpace(rest[len("py "):]))
		return true, nil

	case strings.HasPrefix(lower, "go "):
		host.TriggerUI("sandbox_go", strings.TrimSpace(rest[len("go "):]))
		return true, nil

	case strings.HasPrefix(lower, "revisar "):
		host.TriggerUI("sandbox_review", strings.TrimSpace(rest[len("revisar "):]))
		return true, nil

	case strings.HasPrefix(lower, "mejorar "):
		host.TriggerUI("sandbox_improve", strings.TrimSpace(rest[len("mejorar "):]))
		return true, nil

	case lower == "off" || lower == "no" || lower == "false" || lower == "0" || lower == "desactivar":
		hub.Config.SandboxEnabled = false
		host.LogEvent("SANDBOX_TOGGLE", "OFF")
		host.Log("ok", "Sandbox DESACTIVADO. No se ejecutarán scripts.")
		return true, nil

	case lower == "on" || lower == "si" || lower == "sí" || lower == "true" || lower == "1" || lower == "activar":
		resolved, err := sandbox.ResolveSafeRoot(hub.Config.SandboxDir)
		if err != nil {
			host.LogEvent("SANDBOX_ERROR", err.Error())
			host.Log("error", fmt.Sprintf("No se pudo activar sandbox: %v", err))
			return true, nil
		}
		hub.Config.SandboxDir = resolved
		hub.Config.SandboxEnabled = true
		host.LogEvent("SANDBOX_TOGGLE", fmt.Sprintf("ON dir=%s", resolved))
		host.Log("ok", fmt.Sprintf("Sandbox ACTIVADO en %s", resolved))
		return true, nil

	default:
		rawPath, _ := parsePathAndInstruction(rest)
		resolved, err := sandbox.ResolveSafeRoot(rawPath)
		if err != nil {
			host.LogEvent("SANDBOX_ERROR", err.Error())
			host.Log("error", fmt.Sprintf("Ruta segura inválida: %v", err))
			return true, nil
		}
		hub.Config.SandboxDir = resolved
		hub.Config.SandboxEnabled = true
		host.LogEvent("SANDBOX_DIR", fmt.Sprintf("ON dir=%s", resolved))
		host.Log("ok", fmt.Sprintf("Ruta segura activada: %s", resolved))
		return true, nil
	}
}

func (m *sandboxModule) ExecuteToolCall(_ context.Context, _ core.UIHost, _ *core.Hub, _ llama.ToolCall) (bool, string, error) {
	return false, "", nil
}
