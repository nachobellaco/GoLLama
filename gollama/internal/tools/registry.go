package tools

import "github.com/usuario/gollama/internal/core"

// RegisterDefaults conecta todos los módulos de herramientas al registro central.
// Para agregar una nueva herramienta a GoLlama, crea su archivo en internal/tools/
// y añade una línea reg.Register(...) aquí — sin tocar core ni tui.
func RegisterDefaults(reg *core.Registry) {
	if reg == nil {
		return
	}
	reg.Register(&infoModule{})
	reg.Register(&memoryModule{})
	reg.Register(&webModule{})
	reg.Register(&sandboxModule{})
}
