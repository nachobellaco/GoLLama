package tools

import (
	"context"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
)

// memoryModule declara el contrato desacoplado de memoria (guardar_error y buscar_errores).
type memoryModule struct{}

func (m *memoryModule) ID() string    { return "memoria" }
func (m *memoryModule) Title() string { return "Memoria de Notas y Errores" }
func (m *memoryModule) Group() string { return "MEMORIA DE NOTAS Y VERDAD (SQLite 5 MB)" }
func (m *memoryModule) Description() string {
	return "Consulta y guardado confirmado de errores técnicos, notas y plantillas en data/errors_memory.json."
}

func (m *memoryModule) Commands() []core.CommandHelp {
	return nil
}

func (m *memoryModule) LLMTools() []llama.Tool {
	return llama.MemoryTools()
}

func (m *memoryModule) HandleCommand(_ context.Context, _ core.UIHost, _ *core.Hub, _ string) (bool, error) {
	return false, nil
}

func (m *memoryModule) ExecuteToolCall(_ context.Context, _ core.UIHost, _ *core.Hub, _ llama.ToolCall) (bool, string, error) {
	return false, "", nil
}
