package tools

import "github.com/usuario/gollama/internal/core"

// RegisterDefaults registra todos los módulos de herramientas desacoplados sobre core.Registry.
// Para añadir una nueva herramienta basta con crear internal/tools/mod_xxx.go y añadir una línea aquí.
func RegisterDefaults(r *core.Registry) {
	if r == nil {
		return
	}
	r.Register(&infoModule{})
	r.Register(&memoryModule{})
	r.Register(&truthModule{})
	r.Register(&webModule{})
	r.Register(&filesModule{})
	r.Register(&grepModule{})
	r.Register(&emailModule{})
	r.Register(&sandboxModule{})
	r.Register(&plannerModule{})
}
