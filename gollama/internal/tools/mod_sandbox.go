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
func (m *sandboxModule) Title() string { return "Sandbox, Planificador y Auditoría" }
func (m *sandboxModule) Group() string { return "3 MODELOS, SANDBOX Y PLANIFICACIÓN" }
func (m *sandboxModule) Description() string {
	return "Ejecución aislada de scripts (.sh, .py, .go, .js, .ts, .lua), auditoría estricta y bucle controlado."
}

func (m *sandboxModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/sandbox ls",
			Example: "/sandbox ls",
			Summary: "lista scripts seguros detectados en ./sandbox/",
		},
	}
}

func (m *sandboxModule) LLMTools() []llama.Tool { return nil }

func (m *sandboxModule) HandleCommand(_ context.Context, host core.UIHost, hub *core.Hub, prompt string) (bool, error) {
	p := strings.TrimSpace(strings.ToLower(prompt))
	if p != "/sandbox ls" && p != "/sandbox lista" && p != "/sandbox list" {
		return false, nil
	}
	if hub == nil || hub.Config == nil {
		host.Log("warn", "El núcleo no tiene configuración de sandbox cargada.")
		return true, nil
	}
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
}

func (m *sandboxModule) ExecuteToolCall(_ context.Context, _ core.UIHost, _ *core.Hub, _ llama.ToolCall) (bool, string, error) {
	return false, "", nil
}
