package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/memory"
)

type saveErrorArgs struct {
	Context  string   `json:"contexto"`
	Error    string   `json:"error"`
	Solution string   `json:"solucion"`
	Tags     []string `json:"etiquetas"`
}

type searchErrorArgs struct {
	Query string `json:"consulta"`
}

// Run inicia una sesión de chat interactiva con perfiles (.env) y memoria con confirmación.
func Run(ctx context.Context, cfg *config.Config, client *llama.Client, mem *memory.Store) error {
	reader := bufio.NewReader(os.Stdin)
	history := []llama.Message{}

	fmt.Printf("GoLlama CLI conectado a %s\n", cfg.LlamaURL)
	printActiveProfile(cfg)
	fmt.Println("Comandos: /perfil [charla|programador|agente], /recargar, /restablecer")
	fmt.Println("          /memoria, /guardar [nota], /olvidar <id>, /models, /reset, /salir")
	fmt.Println(strings.Repeat("-", 64))

	for {
		active := cfg.ActiveProfile()
		fmt.Printf("\n[%s] Tú > ", active.Name)
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil
		}
		prompt := strings.TrimSpace(line)
		if prompt == "" {
			continue
		}

		switch {
		case prompt == "/salir" || prompt == "/exit" || prompt == "/quit":
			fmt.Println("Sesión cerrada.")
			return nil

		case prompt == "/reset":
			history = nil
			fmt.Println("Historial reiniciado (la memoria y el perfil se mantienen).")
			continue

		case prompt == "/restablecer":
			cfg.ResetToCharlaDefaults()
			history = nil
			fmt.Println("Ajustes restablecidos a los valores iniciales de modo charla.")
			printActiveProfile(cfg)
			continue

		case prompt == "/recargar":
			if err := cfg.Reload(); err != nil {
				fmt.Printf("Error recargando %s: %v\n", cfg.EnvFile, err)
				continue
			}
			fmt.Printf("Configuración recargada desde %s.\n", cfg.EnvFile)
			printActiveProfile(cfg)
			continue

		case prompt == "/perfil":
			printActiveProfile(cfg)
			continue

		case strings.HasPrefix(prompt, "/perfil "):
			target := strings.TrimSpace(strings.TrimPrefix(prompt, "/perfil "))
			if !cfg.SetProfile(target) {
				fmt.Println("Perfil no válido. Usa: charla, programador o agente.")
				continue
			}
			fmt.Printf("Perfil cambiado a %s.\n", cfg.ActiveProfile().Label)
			printActiveProfile(cfg)
			continue

		case prompt == "/models":
			models, err := client.ListModels(ctx)
			if err != nil {
				fmt.Printf("Error: %v\n", err)
				continue
			}
			for _, m := range models {
				fmt.Printf("- %s\n", m.ID)
			}
			continue

		case prompt == "/memoria":
			entries := mem.List()
			if len(entries) == 0 {
				fmt.Println("Memoria vacía.")
				continue
			}
			for _, e := range entries {
				if e.Context == "nota" || e.Error == e.Solution {
					fmt.Printf("[%s] Nota: %s (veces: %d)\n", e.ID, e.Solution, e.Hits)
				} else {
					fmt.Printf("[%s] %s -> %s (veces: %d)\n", e.ID, e.Error, e.Solution, e.Hits)
				}
			}
			continue

		case strings.HasPrefix(prompt, "/olvidar "):
			id := strings.TrimSpace(strings.TrimPrefix(prompt, "/olvidar "))
			if mem.Delete(id) {
				fmt.Printf("Regla %s eliminada.\n", id)
			} else {
				fmt.Printf("No se encontró la regla %s.\n", id)
			}
			continue

		case strings.HasPrefix(prompt, "/guardar "):
			note := strings.TrimSpace(strings.TrimPrefix(prompt, "/guardar "))
			if note == "" {
				manualSave(reader, mem)
				continue
			}
			args := saveErrorArgs{
				Context:  "nota",
				Error:    note,
				Solution: note,
				Tags:     []string{"nota"},
			}
			if !confirmSave(reader, args) {
				fmt.Println("Guardado cancelado.")
				continue
			}
			saved, err := mem.Save(args.Context, args.Error, args.Solution, args.Tags)
			if err != nil {
				fmt.Printf("Error al guardar: %v\n", err)
				continue
			}
			fmt.Printf("Guardado en memoria (%s).\n", saved.ID)
			continue

		case prompt == "/guardar":
			manualSave(reader, mem)
			continue
		}

		active = cfg.ActiveProfile()
		history = append(history, llama.Message{Role: "user", Content: prompt})

		sysText := active.SystemText + mem.FormatSystemBlock(prompt, 8)
		reqMsgs := make([]llama.Message, 0, len(history)+1)
		reqMsgs = append(reqMsgs, llama.Message{Role: "system", Content: sysText})
		reqMsgs = append(reqMsgs, history...)

		var tools []llama.Tool
		if active.EnableTools {
			tools = llama.MemoryTools()
		}

		start := time.Now()
		for round := 0; round < 3; round++ {
			fmt.Print("IA > ")
			res, err := client.ChatStream(ctx, llama.ChatRequest{
				Model:         active.Model,
				Messages:      reqMsgs,
				Tools:         tools,
				Stream:        true,
				Temperature:   active.Temperature,
				TopP:          active.TopP,
				MaxTokens:     active.MaxTokens,
				RepeatPenalty: active.RepeatPenalty,
			}, func(delta string, _ llama.StreamChunk) error {
				fmt.Print(delta)
				return nil
			})
			fmt.Println()

			if err != nil {
				fmt.Printf("Error de inferencia: %v\n", err)
				history = history[:len(history)-1]
				break
			}

			if len(res.ToolCalls) == 0 {
				history = append(history, llama.Message{Role: "assistant", Content: res.Text})
				if res.Timings != nil && res.Timings.PredictedPerSecond > 0 {
					fmt.Printf("[%s · %d tokens · %.1f tok/s · %s]\n",
						active.Name,
						res.Timings.PredictedN,
						res.Timings.PredictedPerSecond,
						time.Since(start).Round(time.Millisecond),
					)
				}
				break
			}

			reqMsgs = append(reqMsgs, llama.Message{Role: "assistant", Content: res.Text, ToolCalls: res.ToolCalls})

			for _, tc := range res.ToolCalls {
				var toolOutput string
				switch tc.Function.Name {
				case "buscar_errores":
					var args searchErrorArgs
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
					found := mem.Search(args.Query, 5)
					raw, _ := json.Marshal(found)
					toolOutput = string(raw)

				case "guardar_error":
					var args saveErrorArgs
					if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
						toolOutput = "Argumentos inválidos para guardar_error."
						break
					}
					if confirmSave(reader, args) {
						saved, err := mem.Save(args.Context, args.Error, args.Solution, args.Tags)
						if err != nil {
							toolOutput = fmt.Sprintf("No se pudo guardar: %v", err)
						} else {
							fmt.Printf("Guardado en memoria (%s).\n", saved.ID)
							toolOutput = fmt.Sprintf("Guardado confirmado por el usuario con ID %s.", saved.ID)
						}
					} else {
						fmt.Println("Guardado cancelado.")
						toolOutput = "El usuario canceló el guardado en memoria."
					}

				default:
					toolOutput = "Herramienta no soportada."
				}

				reqMsgs = append(reqMsgs, llama.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    toolOutput,
				})
			}
		}
	}
}

func printActiveProfile(cfg *config.Config) {
	p := cfg.ActiveProfile()
	model := p.Model
	if model == "" {
		model = "(por defecto de llama-server)"
	}
	fmt.Printf("Perfil: %s | modelo: %s | temp: %.2f | top_p: %.2f | max_tokens: %d | repeat: %.2f | tools: %v\n",
		p.Label, model, p.Temperature, p.TopP, p.MaxTokens, p.RepeatPenalty, p.EnableTools)
}

func confirmSave(reader *bufio.Reader, args saveErrorArgs) bool {
	fmt.Println("\n--- Confirmar guardado en memoria ---")
	if args.Context == "nota" || args.Error == args.Solution {
		fmt.Printf("Nota:     %s\n", args.Solution)
	} else {
		if args.Context != "" {
			fmt.Printf("Contexto: %s\n", args.Context)
		}
		fmt.Printf("Error:    %s\n", args.Error)
		fmt.Printf("Solución: %s\n", args.Solution)
		if len(args.Tags) > 0 {
			fmt.Printf("Tags:     %s\n", strings.Join(args.Tags, ", "))
		}
	}
	fmt.Print("¿Guardar en data/errors_memory.json? [s/N]: ")
	ans, err := reader.ReadString('\n')
	if err != nil {
		return false
	}
	ans = strings.ToLower(strings.TrimSpace(ans))
	return ans == "s" || ans == "si" || ans == "sí" || ans == "y" || ans == "yes"
}

func manualSave(reader *bufio.Reader, mem *memory.Store) {
	fmt.Print("Contexto (opcional): ")
	ctxLine, _ := reader.ReadString('\n')
	fmt.Print("Error: ")
	errLine, _ := reader.ReadString('\n')
	fmt.Print("Solución: ")
	solLine, _ := reader.ReadString('\n')
	fmt.Print("Etiquetas (separadas por coma): ")
	tagLine, _ := reader.ReadString('\n')

	var tags []string
	for _, t := range strings.Split(tagLine, ",") {
		if v := strings.TrimSpace(t); v != "" {
			tags = append(tags, v)
		}
	}

	args := saveErrorArgs{
		Context:  strings.TrimSpace(ctxLine),
		Error:    strings.TrimSpace(errLine),
		Solution: strings.TrimSpace(solLine),
		Tags:     tags,
	}
	if args.Error == "" || args.Solution == "" {
		fmt.Println("Cancelado: error y solución son obligatorios.")
		return
	}
	if !confirmSave(reader, args) {
		fmt.Println("Guardado cancelado.")
		return
	}
	saved, err := mem.Save(args.Context, args.Error, args.Solution, args.Tags)
	if err != nil {
		fmt.Printf("Error al guardar: %v\n", err)
		return
	}
	fmt.Printf("Guardado en memoria (%s).\n", saved.ID)
}
