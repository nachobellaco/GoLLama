package tools

import (
	"context"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
)

// webModule declara el contrato desacoplado de las herramientas web (buscar_web y leer_pagina).
type webModule struct{}

func (m *webModule) ID() string    { return "web" }
func (m *webModule) Title() string { return "Web y Extracción Estructurada" }
func (m *webModule) Group() string { return "WEB Y ARCHIVOS" }
func (m *webModule) Description() string {
	return "Búsqueda web y lectura de URLs con extracción de temas, bloques de código y recorte automático por CTX."
}

func (m *webModule) Commands() []core.CommandHelp {
	return nil
}

func (m *webModule) LLMTools() []llama.Tool {
	return llama.WebTools()
}

func (m *webModule) HandleCommand(_ context.Context, _ core.UIHost, _ *core.Hub, _ string) (bool, error) {
	return false, nil
}

func (m *webModule) ExecuteToolCall(_ context.Context, _ core.UIHost, _ *core.Hub, _ llama.ToolCall) (bool, string, error) {
	return false, "", nil
}
