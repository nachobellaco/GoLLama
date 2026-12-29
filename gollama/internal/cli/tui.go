package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/memory"
	"github.com/usuario/gollama/internal/websearch"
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

type searchWebArgs struct {
	Query      string `json:"consulta"`
	MaxResults int    `json:"max_resultados"`
}

type fetchWebArgs struct {
	URL string `json:"url"`
}

// Run inicia una sesión de chat interactiva con perfiles (.env), búsqueda web y memoria con confirmación.
func Run(ctx context.Context, cfg *config.Config, client *llama.Client, mem *memory.Store) error {
	reader := bufio.NewReader(os.Stdin)
	history := []llama.Message{}

	if isTerminal(os.Stdin) && isTerminal(os.Stdout) {
		fmt.Print(enableBracketedPaste)
		defer fmt.Print(disableBracketedPaste)
	}

	fmt.Printf("GoLlama CLI conectado a %s\n", cfg.LlamaURL)
	printActiveProfile(cfg)
	fmt.Println("Escribe /ayuda para ver todos los comandos, /archivo <ruta> [orden] para leer archivos o /herramientas para ahorrar tokens.")
	fmt.Println(strings.Repeat("-", 64))

	for {
		if ctx.Err() != nil {
			fmt.Println("\nSesión cerrada por interrupción.")
			return nil
		}

		active := cfg.ActiveProfile()
		fmt.Printf("\n[%s] Tú > ", active.Name)
		prompt, wasPasted, err := readPrompt(reader)
		if err != nil {
			return nil
		}
		if prompt == "" {
			continue
		}

		if wasPasted && (strings.Contains(prompt, "\n") || utf8.RuneCountInString(prompt) >= 200) {
			fmt.Printf("[Texto pegado: %d líneas · %d caracteres — enviado como un solo mensaje]\n",
				countLines(prompt), utf8.RuneCountInString(prompt))
		}

		isMultiline := wasPasted && strings.Contains(prompt, "\n")

		if !isMultiline {
			switch {
		case prompt == "/salir" || prompt == "/exit" || prompt == "/quit":
			fmt.Println("Sesión cerrada.")
			return nil

		case prompt == "/ayuda" || prompt == "/help" || prompt == "/comandos" || prompt == "/?":
			printHelpMenu()
			continue

		case prompt == "/herramientas" || prompt == "/tools":
			manageToolsMenu(reader, cfg)
			continue

		case strings.HasPrefix(prompt, "/herramientas ") || strings.HasPrefix(prompt, "/tools "):
			rest := prompt
			if strings.HasPrefix(rest, "/herramientas ") {
				rest = strings.TrimPrefix(rest, "/herramientas ")
			} else {
				rest = strings.TrimPrefix(rest, "/tools ")
			}
			handleToolsCommand(cfg, strings.TrimSpace(rest))
			continue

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

		case prompt == "/pegar" || prompt == "/paste" || prompt == "/multilinea":
			pasted, ok := readMultilinePrompt(reader)
			if !ok {
				continue
			}
			prompt = pasted
			isMultiline = true

		case prompt == "/archivo" || prompt == "/leer" || prompt == "/file":
			printArchivoUsage()
			continue
		}
		}

		active = cfg.ActiveProfile()
		userPrompt := prompt
		forceNoTools := false

		if !isMultiline && strings.HasPrefix(prompt, "/buscar ") {
			query := strings.TrimSpace(strings.TrimPrefix(prompt, "/buscar "))
			if query == "" {
				fmt.Println("Uso: /buscar <consulta>")
				continue
			}
			fmt.Printf("Buscando en web: %q...\n", query)
			results, err := websearch.Search(ctx, query, cfg.WebMaxResults)
			if err != nil {
				fmt.Printf("Error en búsqueda web: %v\n", err)
				continue
			}
			if len(results) == 0 {
				fmt.Println("No se encontraron resultados.")
				continue
			}
			fmt.Printf("Fuentes (%d):\n", len(results))
			for i, r := range results {
				fmt.Printf("  %d. %s — %s\n", i+1, r.Title, r.URL)
			}
			userPrompt = fmt.Sprintf("Pregunta del usuario: %s\n\n%s", query, websearch.FormatResultsForPrompt(query, results))
			forceNoTools = true
		} else if !isMultiline && strings.HasPrefix(prompt, "/web ") {
			rest := strings.TrimSpace(strings.TrimPrefix(prompt, "/web "))
			parts := strings.SplitN(rest, " ", 2)
			targetURL := strings.TrimSpace(parts[0])
			question := "Resume los datos principales de esta página en español."
			if len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
				question = strings.TrimSpace(parts[1])
			}
			fmt.Printf("Consultando página: %s...\n", targetURL)
			page, err := websearch.FetchURL(ctx, targetURL, 4000)
			if err != nil {
				fmt.Printf("Error leyendo la página: %v\n", err)
				continue
			}
			if page.Title != "" {
				fmt.Printf("Página: %s (%s)\n", page.Title, page.URL)
			} else {
				fmt.Printf("Página: %s\n", page.URL)
			}
			userPrompt = fmt.Sprintf("Indicación del usuario: %s\n\n%s", question, websearch.FormatPageForPrompt(page))
			forceNoTools = true
		} else if !isMultiline && (strings.HasPrefix(prompt, "/archivo ") || strings.HasPrefix(prompt, "/leer ") || strings.HasPrefix(prompt, "/file ")) {
			rest := prompt
			switch {
			case strings.HasPrefix(rest, "/archivo "):
				rest = strings.TrimPrefix(rest, "/archivo ")
			case strings.HasPrefix(rest, "/leer "):
				rest = strings.TrimPrefix(rest, "/leer ")
			default:
				rest = strings.TrimPrefix(rest, "/file ")
			}
			filePath, instruction := parsePathAndInstruction(rest)
			if filePath == "" {
				printArchivoUsage()
				continue
			}
			if instruction == "" {
				instruction = "Resume los puntos principales de este archivo en español."
			}
			content, totalRunes, truncated, err := readLocalTextFile(filePath, maxFilePromptChars)
			if err != nil {
				fmt.Printf("Error leyendo el archivo: %v\n", err)
				continue
			}
			if truncated {
				fmt.Printf("Archivo cargado: %s (%d de %d caracteres, truncado para caber en contexto).\n",
					filepath.Base(filePath), maxFilePromptChars, totalRunes)
			} else {
				fmt.Printf("Archivo cargado: %s (%d caracteres).\n", filepath.Base(filePath), totalRunes)
			}
			userPrompt = fmt.Sprintf(
				"Indicación del usuario: %s\n\nContenido del archivo %q (%s):\n---\n%s\n---\n\nResponde a la indicación del usuario basándote en el contenido del archivo anterior sin inventar datos que no aparezcan.",
				instruction, filepath.Base(filePath), filePath, content,
			)
			forceNoTools = true
		}

		history = append(history, llama.Message{Role: "user", Content: userPrompt})

		sysText := active.SystemText + mem.FormatSystemBlock(prompt, 8)
		reqMsgs := make([]llama.Message, 0, len(history)+1)
		reqMsgs = append(reqMsgs, llama.Message{Role: "system", Content: sysText})
		reqMsgs = append(reqMsgs, history...)

		var tools []llama.Tool
		if !forceNoTools {
			t := active.Tools
			tools = llama.ToolsFromNames(t.SaveError, t.SearchMemory, t.WebSearch, t.FetchURL)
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
				if ctx.Err() != nil {
					fmt.Println("Inferencia cancelada. Sesión cerrada.")
					return nil
				}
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
					if !active.Tools.SearchMemory {
						toolOutput = "Herramienta buscar_errores desactivada por el usuario."
						break
					}
					var args searchErrorArgs
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
					found := mem.Search(args.Query, 5)
					raw, _ := json.Marshal(found)
					toolOutput = string(raw)

				case "guardar_error":
					if !active.Tools.SaveError {
						toolOutput = "Herramienta guardar_error desactivada por el usuario."
						break
					}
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

				case "buscar_web":
					if !active.Tools.WebSearch {
						toolOutput = "Herramienta buscar_web desactivada por el usuario."
						break
					}
					var args searchWebArgs
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
					maxRes := args.MaxResults
					if maxRes <= 0 {
						maxRes = cfg.WebMaxResults
					}
					fmt.Printf("[herramienta buscar_web: %q]\n", args.Query)
					results, err := websearch.Search(ctx, args.Query, maxRes)
					if err != nil {
						toolOutput = fmt.Sprintf("Error buscando en la web: %v", err)
					} else {
						for i, r := range results {
							fmt.Printf("  %d. %s — %s\n", i+1, r.Title, r.URL)
						}
						toolOutput = websearch.FormatResultsForPrompt(args.Query, results)
					}

				case "leer_pagina":
					if !active.Tools.FetchURL {
						toolOutput = "Herramienta leer_pagina desactivada por el usuario."
						break
					}
					var args fetchWebArgs
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
					fmt.Printf("[herramienta leer_pagina: %s]\n", args.URL)
					page, err := websearch.FetchURL(ctx, args.URL, 4000)
					if err != nil {
						toolOutput = fmt.Sprintf("Error leyendo la página: %v", err)
					} else {
						toolOutput = websearch.FormatPageForPrompt(page)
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
	activeTools := llama.ToolsFromNames(p.Tools.SaveError, p.Tools.SearchMemory, p.Tools.WebSearch, p.Tools.FetchURL)
	tokEst := llama.EstimateToolTokens(activeTools)
	fmt.Printf("Perfil: %s | modelo: %s | temp: %.2f | top_p: %.2f | max_tokens: %d | repeat: %.2f | herramientas: %d/4 (~%d tok/turno)\n",
		p.Label, model, p.Temperature, p.TopP, p.MaxTokens, p.RepeatPenalty, p.ActiveToolsCount(), tokEst)
}

func printHelpMenu() {
	fmt.Println("\n=== MENÚ DE COMANDOS DE GOLLAMA ===")
	fmt.Println("\n[Herramientas y Web]")
	fmt.Println("  /herramientas              Abre el menú para activar/desactivar herramientas y ahorrar tokens.")
	fmt.Println("  /herramientas on <n|todas> Activa una herramienta (1-4 o nombre) o todas.")
	fmt.Println("  /herramientas off <n|todas>Desactiva una herramienta (1-4 o nombre) o todas.")
	fmt.Println("  /buscar <consulta>         Busca en internet (sin API key) y responde con las fuentes.")
	fmt.Println("                             Ej: /buscar precio actual del euro en dolares")
	fmt.Println("  /web <url> [pregunta]      Lee una página pública http/https y responde sobre su contenido.")
	fmt.Println("                             Ej: /web https://go.dev/doc/ que novedades trae")

	fmt.Println("\n[Memoria (siempre pide confirmación)]")
	fmt.Println("  /memoria                   Lista los hechos y errores guardados en data/errors_memory.json.")
	fmt.Println("  /guardar <nota>            Guarda un dato rápido pidiendo confirmación [s/N].")
	fmt.Println("                             Ej: /guardar mi perro se llama pluto")
	fmt.Println("  /guardar                   Asistente paso a paso para guardar un error y su solución.")
	fmt.Println("  /olvidar <id>              Elimina una entrada guardada usando el ID que muestra /memoria.")

	fmt.Println("\n[Perfiles y .env]")
	fmt.Println("  /perfil                    Muestra los ajustes del perfil activo y su consumo de herramientas.")
	fmt.Println("  /perfil charla             Modo conversación general (ligero, web off por defecto).")
	fmt.Println("  /perfil programador        Modo código (temperatura baja, respuestas técnicas).")
	fmt.Println("  /perfil agente             Modo preciso con pasos accionables y herramientas activas.")
	fmt.Println("  /recargar                  Relee el archivo .env al instante sin reiniciar GoLlama.")
	fmt.Println("  /restablecer               Vuelve a los valores iniciales de fábrica y activa charla.")

	fmt.Println("\n[Sesión y modelo]")
	fmt.Println("  /archivo <ruta> [orden]    Lee un archivo local de texto y responde tu orden (alias: /leer, /file).")
	fmt.Println("                             Ej: /archivo ./guia.txt resumelo en 3 puntos")
	fmt.Println("  /pegar                     Modo multilínea para pegar/escribir textos largos (termina con /fin).")
	fmt.Println("  /models                    Lista los modelos cargados en llama-server.")
	fmt.Println("  /reset                     Borra el historial de la charla actual (conserva memoria y perfil).")
	fmt.Println("  /ayuda                     Muestra este menú (alias: /help, /comandos, /?).")
	fmt.Println("  /salir                     Cierra la aplicación (alias: /exit, /quit).")
	fmt.Println("\nConsejo: usa /archivo para documentos largos (si la ruta tiene espacios, ponla entre comillas).")
	fmt.Println("Desactivar herramientas innecesarias ahorra tokens en cada mensaje.")
	fmt.Println("Los comandos /buscar y /web funcionan aunque las herramientas automáticas estén desactivadas.")
}

func printToolsStatus(cfg *config.Config) {
	p := cfg.ActiveProfile()
	allTools := llama.ToolsFromNames(true, true, true, true)
	activeTools := llama.ToolsFromNames(p.Tools.SaveError, p.Tools.SearchMemory, p.Tools.WebSearch, p.Tools.FetchURL)
	fullCost := llama.EstimateToolTokens(allTools)
	activeCost := llama.EstimateToolTokens(activeTools)
	saved := max(0, fullCost-activeCost)

	items := []struct {
		num   int
		key   string
		on    bool
		desc  string
		cost  int
	}{
		{1, "guardar_error", p.Tools.SaveError, "Proponer guardar errores/notas (pide confirmación)", llama.EstimateToolTokens(llama.ToolsFromNames(true, false, false, false))},
		{2, "buscar_errores", p.Tools.SearchMemory, "Buscar en memoria antes de responder", llama.EstimateToolTokens(llama.ToolsFromNames(false, true, false, false))},
		{3, "buscar_web", p.Tools.WebSearch, "Permitir búsquedas automáticas en internet", llama.EstimateToolTokens(llama.ToolsFromNames(false, false, true, false))},
		{4, "leer_pagina", p.Tools.FetchURL, "Permitir leer una URL pública indicada", llama.EstimateToolTokens(llama.ToolsFromNames(false, false, false, true))},
	}

	fmt.Printf("\n=== HERRAMIENTAS (%s) ===\n", p.Label)
	for _, it := range items {
		state := "OFF"
		if it.on {
			state = "ON "
		}
		fmt.Printf("  [%d] [%s] %-15s (~%d tok) - %s\n", it.num, state, it.key, it.cost, it.desc)
	}
	fmt.Printf("\nActivas: %d/4 · Costo aprox.: ~%d tok/turno · Ahorro: ~%d tok/turno\n",
		p.ActiveToolsCount(), activeCost, saved)
}

func manageToolsMenu(reader *bufio.Reader, cfg *config.Config) {
	for {
		printToolsStatus(cfg)
		fmt.Print("Escribe 1-4 para alternar, [t] todas ON, [n] todas OFF, o Enter para volver: ")
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		choice := strings.ToLower(strings.TrimSpace(line))
		if choice == "" || choice == "q" || choice == "salir" {
			fmt.Println("Listo. Ajustes de herramientas guardados para esta sesión.")
			return
		}
		switch choice {
		case "t", "todas", "all", "on":
			cfg.SetAllTools(true)
			fmt.Println("Todas las herramientas activadas.")
		case "n", "ninguna", "none", "off":
			cfg.SetAllTools(false)
			fmt.Println("Todas las herramientas desactivadas (máximo ahorro de tokens).")
		case "1", "2", "3", "4":
			p := cfg.ActiveProfile()
			var current bool
			switch choice {
			case "1":
				current = p.Tools.SaveError
			case "2":
				current = p.Tools.SearchMemory
			case "3":
				current = p.Tools.WebSearch
			case "4":
				current = p.Tools.FetchURL
			}
			cfg.SetTool(choice, !current)
		default:
			if norm, ok := config.NormalizeToolName(choice); ok {
				p := cfg.ActiveProfile()
				current := map[string]bool{
					"guardar_error":  p.Tools.SaveError,
					"buscar_errores": p.Tools.SearchMemory,
					"buscar_web":     p.Tools.WebSearch,
					"leer_pagina":    p.Tools.FetchURL,
				}[norm]
				cfg.SetTool(norm, !current)
			} else {
				fmt.Println("Opción no válida. Usa 1-4, t, n o Enter.")
			}
		}
	}
}

func handleToolsCommand(cfg *config.Config, rest string) {
	parts := strings.Fields(strings.ToLower(rest))
	if len(parts) < 2 || (parts[0] != "on" && parts[0] != "off") {
		fmt.Println("Uso: /herramientas | /herramientas on <1-4|nombre|todas> | /herramientas off <1-4|nombre|todas>")
		return
	}
	enable := parts[0] == "on"
	target := parts[1]
	if target == "todas" || target == "all" {
		cfg.SetAllTools(enable)
	} else if !cfg.SetTool(target, enable) {
		fmt.Println("Herramienta no válida. Usa 1-4, guardar_error, buscar_errores, buscar_web, leer_pagina o todas.")
		return
	}
	printToolsStatus(cfg)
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

const (
	enableBracketedPaste  = "\x1b[?2004h"
	disableBracketedPaste = "\x1b[?2004l"
	pasteStartSeq         = "\x1b[200~"
	pasteEndSeq           = "\x1b[201~"
)

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

func consumePasteChunk(chunk string, buf *strings.Builder, inPaste, sawPaste *bool) {
	remaining := chunk
	for len(remaining) > 0 {
		if !*inPaste {
			idx := strings.Index(remaining, pasteStartSeq)
			if idx == -1 {
				buf.WriteString(remaining)
				return
			}
			buf.WriteString(remaining[:idx])
			remaining = remaining[idx+len(pasteStartSeq):]
			*inPaste = true
			*sawPaste = true
		} else {
			idx := strings.Index(remaining, pasteEndSeq)
			if idx == -1 {
				buf.WriteString(remaining)
				return
			}
			buf.WriteString(remaining[:idx])
			remaining = remaining[idx+len(pasteEndSeq):]
			*inPaste = false
		}
	}
}

func drainBufferedPaste(reader *bufio.Reader) string {
	var extra strings.Builder
	for reader.Buffered() > 0 {
		n := reader.Buffered()
		chunk := make([]byte, n)
		readN, err := reader.Read(chunk)
		if readN > 0 {
			extra.Write(chunk[:readN])
		}
		if err != nil {
			break
		}
	}
	return extra.String()
}

func stripPasteMarkers(s string) string {
	s = strings.ReplaceAll(s, pasteStartSeq, "")
	s = strings.ReplaceAll(s, pasteEndSeq, "")
	return s
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func readPrompt(reader *bufio.Reader) (string, bool, error) {
	var buf strings.Builder
	inPaste := false
	sawPaste := false

	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			consumePasteChunk(line, &buf, &inPaste, &sawPaste)
		}

		if reader.Buffered() > 0 {
			extra := drainBufferedPaste(reader)
			if extra != "" {
				sawPaste = true
				consumePasteChunk(extra, &buf, &inPaste, &sawPaste)
			}
		}

		if err != nil {
			if buf.Len() > 0 {
				break
			}
			return "", false, err
		}

		if inPaste {
			continue
		}
		break
	}

	cleaned := strings.TrimSpace(normalizeNewlines(buf.String()))
	return cleaned, sawPaste, nil
}

func readMultilinePrompt(reader *bufio.Reader) (string, bool) {
	fmt.Println("\n--- Modo multilínea (/pegar) ---")
	fmt.Println("Pega o escribe todo el texto (se permiten líneas en blanco).")
	fmt.Println("Para enviar, escribe /fin en una línea aparte (o /cancelar para abortar).")

	var lines []string
	for {
		line, err := reader.ReadString('\n')
		cleaned := stripPasteMarkers(strings.TrimRight(normalizeNewlines(line), "\n"))
		trimmed := strings.TrimSpace(cleaned)

		if trimmed == "/cancelar" || trimmed == "/cancel" {
			fmt.Println("Modo multilínea cancelado.")
			return "", false
		}
		if trimmed == "/fin" || trimmed == "/end" || trimmed == "/enviar" {
			break
		}
		if err != nil {
			if cleaned != "" {
				lines = append(lines, cleaned)
			}
			break
		}
		lines = append(lines, cleaned)
	}

	result := strings.TrimSpace(strings.Join(lines, "\n"))
	if result == "" {
		fmt.Println("No se ingresó texto.")
		return "", false
	}
	fmt.Printf("[Texto multilínea listo: %d líneas · %d caracteres — enviado como un solo mensaje]\n",
		countLines(result), utf8.RuneCountInString(result))
	return result, true
}

const (
	maxFileReadBytes   = 256 * 1024 // 256 KB máx. leídos de disco
	maxFilePromptChars = 12000      // ~3k tokens aprox. para no desbordar contexto
)

func printArchivoUsage() {
	fmt.Println("Uso: /archivo <ruta> [orden]  (alias: /leer, /file)")
	fmt.Println("Ejemplos:")
	fmt.Println("  /archivo ./guia.txt resumelo en 3 puntos")
	fmt.Println("  /archivo \"~/Documentos/mi guia.md\" saca las ideas principales")
	fmt.Println("  /archivo ./notas.txt")
}

func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func parsePathAndInstruction(input string) (string, string) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", ""
	}

	var pathBuf strings.Builder
	i := 0
	if s[0] == '"' || s[0] == '\'' {
		quote := s[0]
		i++
		for i < len(s) {
			if s[i] == quote {
				i++
				break
			}
			pathBuf.WriteByte(s[i])
			i++
		}
	} else {
		for i < len(s) {
			ch := s[i]
			if ch == '\\' && i+1 < len(s) && s[i+1] == ' ' {
				pathBuf.WriteByte(' ')
				i += 2
				continue
			}
			if ch == ' ' || ch == '\t' {
				break
			}
			pathBuf.WriteByte(ch)
			i++
		}
	}

	filePath := expandHomePath(strings.TrimSpace(pathBuf.String()))
	instruction := strings.TrimSpace(s[i:])
	return filePath, instruction
}

func readLocalTextFile(rawPath string, maxChars int) (content string, totalRunes int, truncated bool, err error) {
	if strings.ContainsRune(rawPath, 0) {
		return "", 0, false, fmt.Errorf("ruta inválida")
	}

	cleanPath := filepath.Clean(rawPath)
	info, err := os.Stat(cleanPath)
	if err != nil {
		return "", 0, false, fmt.Errorf("no se pudo acceder a %q: %w", cleanPath, err)
	}
	if info.IsDir() {
		return "", 0, false, fmt.Errorf("la ruta %q es una carpeta, no un archivo", cleanPath)
	}

	f, err := os.Open(cleanPath)
	if err != nil {
		return "", 0, false, fmt.Errorf("no se pudo abrir %q: %w", cleanPath, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxFileReadBytes))
	if err != nil {
		return "", 0, false, fmt.Errorf("error leyendo %q: %w", cleanPath, err)
	}
	if len(data) == 0 {
		return "", 0, false, fmt.Errorf("el archivo %q está vacío", cleanPath)
	}

	sample := data
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	if bytes.IndexByte(sample, 0) != -1 {
		return "", 0, false, fmt.Errorf("el archivo parece binario; solo se admiten archivos de texto plano")
	}

	text := strings.TrimSpace(normalizeNewlines(string(data)))
	if text == "" {
		return "", 0, false, fmt.Errorf("el archivo %q no contiene texto legible", cleanPath)
	}

	runes := []rune(text)
	totalRunes = len(runes)
	if info.Size() > maxFileReadBytes {
		truncated = true
	}
	if maxChars > 0 && len(runes) > maxChars {
		text = string(runes[:maxChars]) + "…"
		truncated = true
	}
	return text, totalRunes, truncated, nil
}


