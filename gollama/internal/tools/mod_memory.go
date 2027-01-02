package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
)

type memoryModule struct{}

func (m *memoryModule) ID() string    { return "memoria" }
func (m *memoryModule) Title() string { return "Memoria de Notas y Errores" }
func (m *memoryModule) Group() string { return "MEMORIA DE NOTAS Y VERDAD (SQLite 5 MB)" }
func (m *memoryModule) Description() string {
	return "Consulta semántica y guardado confirmado de errores técnicos, notas y plantillas en data/errors_memory.json."
}

func (m *memoryModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/memoria",
			Example: "/memoria",
			Summary: "abre panel de notas y errores (F7)",
		},
		{
			Group:   m.Group(),
			Syntax:  "/olvidar <id>",
			Example: "/olvidar err-17355",
			Summary: "elimina una regla o nota de memoria",
		},
	}
}

func (m *memoryModule) LLMTools() []llama.Tool {
	return llama.MemoryTools()
}

func (m *memoryModule) HandleCommand(_ context.Context, host core.UIHost, hub *core.Hub, prompt string) (bool, error) {
	if hub == nil || hub.Memory == nil {
		return false, nil
	}
	p := strings.TrimSpace(prompt)
	switch {
	case p == "/memoria":
		host.OpenPanel("memoria")
		return true, nil

	case strings.HasPrefix(p, "/olvidar "):
		id := strings.TrimSpace(strings.TrimPrefix(p, "/olvidar "))
		if hub.Memory.Delete(id) {
			host.LogEvent("MEMORY_DELETE", fmt.Sprintf("id=%s", id))
			host.Log("ok", fmt.Sprintf("Regla %s eliminada.", id))
		} else {
			host.Log("warn", fmt.Sprintf("No se encontró la regla %s.", id))
		}
		return true, nil
	}
	return false, nil
}

type saveErrorArgs struct {
	Context  string   `json:"contexto"`
	Error    string   `json:"error"`
	Solution string   `json:"solucion"`
	Tags     []string `json:"etiquetas"`
}

type searchErrorArgs struct {
	Query string `json:"consulta"`
}

func (m *memoryModule) ExecuteToolCall(ctx context.Context, host core.UIHost, hub *core.Hub, call llama.ToolCall) (bool, string, error) {
	if hub == nil || hub.Memory == nil {
		return false, "", nil
	}
	switch call.Function.Name {
	case "buscar_errores":
		var args searchErrorArgs
		_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
		found := hub.Memory.SearchSemantic(ctx, hub.Embedder(), args.Query, 5)
		raw, _ := json.Marshal(found)
		out := string(raw)
		host.Log("system", fmt.Sprintf("[herramienta buscar_errores: %q · %d res.]", args.Query, len(found)))
		return true, out, nil

	case "guardar_error":
		var args saveErrorArgs
		if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
			return true, "Argumentos inválidos para guardar_error.", nil
		}
		summary := args.Solution
		if args.Context != "nota" && args.Error != args.Solution {
			summary = fmt.Sprintf("%s -> %s", truncateOneLine(args.Error, 90), truncateOneLine(args.Solution, 120))
		}
		var output string
		if host.Confirm(ctx, "Guardar en memoria", summary, "S: Guardar", "N: Cancelar") {
			saved, err := hub.Memory.Save(args.Context, args.Error, args.Solution, args.Tags)
			if err != nil {
				output = fmt.Sprintf("No se pudo guardar: %v", err)
			} else {
				host.LogEvent("MEMORY_SAVE", fmt.Sprintf("tool=guardar_error id=%s", saved.ID))
				host.Log("ok", fmt.Sprintf("Guardado en memoria (%s).", saved.ID))
				output = fmt.Sprintf("Guardado confirmado por el usuario con ID %s.", saved.ID)
			}
		} else {
			host.Log("system", "Guardado cancelado.")
			output = "El usuario canceló el guardado en memoria."
		}
		host.Log("system", "[herramienta guardar_error]")
		return true, output, nil
	}
	return false, "", nil
}

func truncateOneLine(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= maxLen {
		return string(r)
	}
	if maxLen <= 1 {
		return "…"
	}
	return string(r[:maxLen-1]) + "…"
}
