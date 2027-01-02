package tools

import (
	"context"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
)

// sandboxModule declara el contrato desacoplado de la carpeta segura y auditoría de scripts.
type sandboxModule struct{}

func (m *sandboxModule) ID() string    { return "sandbox" }
func (m *sandboxModule) Title() string { return "Sandbox, Planificador y Auditoría" }
func (m *sandboxModule) Group() string { return "3 MODELOS, SANDBOX Y PLANIFICACIÓN" }
func (m *sandboxModule) Description() string {
	return "Ejecución aislada de scripts (.sh, .py, .go, .js, .ts, .lua), auditoría estricta y bucle controlado."
}

func (m *sandboxModule) Commands() []core.CommandHelp {
	return nil
}

func (m *sandboxModule) LLMTools() []llama.Tool { return nil }

func (m *sandboxModule) HandleCommand(_ context.Context, _ core.UIHost, _ *core.Hub, _ string) (bool, error) {
	return false, nil
}

func (m *sandboxModule) ExecuteToolCall(_ context.Context, _ core.UIHost, _ *core.Hub, _ llama.ToolCall) (bool, string, error) {
	return false, "", nil
}
