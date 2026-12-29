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
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/memory"
	"github.com/usuario/gollama/internal/planner"
	"github.com/usuario/gollama/internal/sandbox"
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
	router := newModelRouter(cfg, client)
	planStore, planErr := planner.New(cfg.DataDir)
	if planErr != nil {
		fmt.Printf("Aviso: no se pudo inicializar data/current_plan.json (%v)\n", planErr)
	}

	fmt.Printf("GoLlama CLI conectado a %s\n", cfg.LlamaURL)
	printActiveProfile(cfg)
	printQuickOrchestrationStatus(cfg)
	fmt.Println("Escribe /ayuda para ver todos los comandos (/plan, /ejecutar, /sandbox, /modelos, /archivo, /herramientas).")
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
			router.refresh(cfg)
			fmt.Printf("Configuración recargada desde %s.\n", cfg.EnvFile)
			printActiveProfile(cfg)
			printQuickOrchestrationStatus(cfg)
			continue

		case prompt == "/modelos" || prompt == "/multi":
			printModelsRouterStatus(ctx, cfg, router)
			continue

		case strings.HasPrefix(prompt, "/modelos ") || strings.HasPrefix(prompt, "/multi "):
			arg := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(prompt, "/modelos "), "/multi ")))
			switch arg {
			case "on", "si", "sí", "true", "1", "activar":
				cfg.MultiModelEnabled = true
				fmt.Println("Interruptor multi-modelo: ACTIVADO.")
			case "off", "no", "false", "0", "desactivar":
				cfg.MultiModelEnabled = false
				fmt.Println("Interruptor multi-modelo: DESACTIVADO (todo usa LLAMA_URL).")
			case "embed on", "embeddings on":
				cfg.EmbedEnabled = true
				fmt.Println("nomic-embed-text: ACTIVADO.")
			case "embed off", "embeddings off":
				cfg.EmbedEnabled = false
				fmt.Println("nomic-embed-text: DESACTIVADO (búsqueda por palabras).")
			default:
				fmt.Println("Uso: /modelos | /modelos on | /modelos off | /modelos embed on | /modelos embed off")
				continue
			}
			printModelsRouterStatus(ctx, cfg, router)
			continue

		case prompt == "/sandbox":
			printSandboxStatus(cfg)
			continue

		case strings.HasPrefix(prompt, "/sandbox "):
			handleSandboxCommand(cfg, strings.TrimSpace(strings.TrimPrefix(prompt, "/sandbox ")))
			continue

		case prompt == "/plan":
			showCurrentPlan(planStore)
			continue

		case prompt == "/plan limpiar" || prompt == "/plan clear" || prompt == "/plan borrar":
			if planStore != nil {
				_ = planStore.Clear()
			}
			fmt.Println("Plan actual eliminado.")
			continue

		case strings.HasPrefix(prompt, "/plan "):
			goal := strings.TrimSpace(strings.TrimPrefix(prompt, "/plan "))
			createAgentPlan(ctx, cfg, router, mem, planStore, goal)
			continue

		case prompt == "/ejecutar" || strings.HasPrefix(prompt, "/ejecutar "):
			rawArgs := strings.TrimSpace(strings.TrimPrefix(prompt, "/ejecutar"))
			if runAgentExecutionLoop(ctx, reader, cfg, router, mem, planStore, rawArgs) {
				return nil
			}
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
			activeClient, targetLabel := router.forRole(ctx, cfg, cfg.ActiveProfile().Name, false)
			models, err := activeClient.ListModels(ctx)
			if err != nil {
				fmt.Printf("Error (%s): %v\n", targetLabel, err)
				continue
			}
			fmt.Printf("Modelos en %s:\n", targetLabel)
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

		case prompt == "/archivo" || prompt == "/leer" || prompt == "/file" || prompt == "/resumir" || prompt == "/resume":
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
		} else if !isMultiline && hasFileCommandPrefix(prompt) {
			rest, isSummarizeAlias := stripFileCommandPrefix(prompt)
			filePath, instruction := parsePathAndInstruction(rest)
			if filePath == "" {
				printArchivoUsage()
				continue
			}
			if instruction == "" {
				if isSummarizeAlias {
					instruction = "Resume este archivo de forma clara y concisa en español."
				} else {
					instruction = "Resume los puntos principales de este archivo en español."
				}
			}
			content, totalRunes, truncated, err := readLocalTextFile(filePath, maxFilePromptChars)
			if err != nil {
				if isDirPath(filePath) {
					printDirectoryHint(filePath, isSummarizeAlias)
				} else {
					fmt.Printf("Error leyendo el archivo: %v\n", err)
				}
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
		} else if !isMultiline && !strings.HasPrefix(prompt, "/") {
			if targetURL, question, ok := extractDirectURLIntent(prompt); ok {
				fmt.Printf("Consultando página: %s...\n", targetURL)
				page, err := websearch.FetchURL(ctx, targetURL, 4000)
				if err != nil {
					fmt.Printf("Error leyendo la página: %v\n", err)
					fmt.Println("No se respondió usando el modelo para evitar inventar contenido.")
					continue
				}
				if page.Title != "" {
					fmt.Printf("Página: %s (%s)\n", page.Title, page.URL)
				} else {
					fmt.Printf("Página: %s\n", page.URL)
				}
				userPrompt = fmt.Sprintf("Indicación del usuario: %s\n\n%s", question, websearch.FormatPageForPrompt(page))
				forceNoTools = true
			}
		}

		history = append(history, llama.Message{Role: "user", Content: userPrompt})

		sysText := active.SystemText + mem.FormatSystemBlockWithEmbedder(ctx, router.embedder(cfg), prompt, 8)
		reqMsgs := make([]llama.Message, 0, len(history)+1)
		reqMsgs = append(reqMsgs, llama.Message{Role: "system", Content: sysText})
		reqMsgs = append(reqMsgs, history...)

		activeClient, targetLabel := router.forRole(ctx, cfg, active.Name, true)

		var tools []llama.Tool
		if !forceNoTools {
			t := active.Tools
			tools = llama.ToolsFromNames(t.SaveError, t.SearchMemory, t.WebSearch, t.FetchURL)
		}

		start := time.Now()
		for round := 0; round < 3; round++ {
			fmt.Print("IA > ")
			res, err := activeClient.ChatStream(ctx, llama.ChatRequest{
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
					fmt.Printf("[%s · %s · %d tokens · %.1f tok/s · %s]\n",
						active.Name,
						targetLabel,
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

	fmt.Println("\n[Orquestación, Sandbox y Multi-Modelo]")
	fmt.Println("  /modelos                   Verifica los puertos de los 2 modelos y nomic-embed-text.")
	fmt.Println("  /modelos on | off          Interruptor para repartir tareas entre LLAMA_URL y LLAMA_CODE_URL.")
	fmt.Println("  /modelos embed on | off    Activa o desactiva el apoyo semántico de nomic-embed-text.")
	fmt.Println("  /sandbox                   Muestra el estado de la ruta segura, timeout, sleep y extensiones.")
	fmt.Println("  /sandbox <ruta>            Activa y fija la carpeta segura para ejecutar scripts.")
	fmt.Println("  /sandbox on | off          Enciende o apaga la ejecución segura de scripts.")
	fmt.Println("  /plan <objetivo>           Pasa a modo agente y organiza tareas en data/current_plan.json.")
	fmt.Println("  /plan                      Muestra el plan activo y el estado de cada tarea (/plan limpiar).")
	fmt.Println("  /ejecutar                  Inicia el bucle controlado (con sleep) sobre las tareas pendientes.")
	fmt.Println("  /ejecutar <script> [orden] Prueba un script dentro del sandbox y analiza fallos con memoria.")
	fmt.Println("  /ejecutar --pasos N        Limita las iteraciones máximas de esta ejecución.")

	fmt.Println("\n[Sesión y modelo]")
	fmt.Println("  /archivo <ruta> [orden]    Lee un archivo local de texto y responde tu orden (alias: /leer, /file, /resumir, /resume).")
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
	pasteStartSeq = "\x1b[200~"
	pasteEndSeq   = "\x1b[201~"
)

func hasFileCommandPrefix(prompt string) bool {
	return strings.HasPrefix(prompt, "/archivo ") ||
		strings.HasPrefix(prompt, "/leer ") ||
		strings.HasPrefix(prompt, "/file ") ||
		strings.HasPrefix(prompt, "/resumir ") ||
		strings.HasPrefix(prompt, "/resume ")
}

func stripFileCommandPrefix(prompt string) (rest string, isSummarize bool) {
	switch {
	case strings.HasPrefix(prompt, "/archivo "):
		return strings.TrimPrefix(prompt, "/archivo "), false
	case strings.HasPrefix(prompt, "/leer "):
		return strings.TrimPrefix(prompt, "/leer "), false
	case strings.HasPrefix(prompt, "/file "):
		return strings.TrimPrefix(prompt, "/file "), false
	case strings.HasPrefix(prompt, "/resumir "):
		return strings.TrimPrefix(prompt, "/resumir "), true
	default:
		return strings.TrimPrefix(prompt, "/resume "), true
	}
}

func isDirPath(rawPath string) bool {
	if strings.ContainsRune(rawPath, 0) {
		return false
	}
	info, err := os.Stat(filepath.Clean(rawPath))
	return err == nil && info.IsDir()
}

func printDirectoryHint(dirPath string, isSummarize bool) {
	cleanDir := filepath.Clean(dirPath)
	entries, err := os.ReadDir(cleanDir)
	cmd := "/archivo"
	if isSummarize {
		cmd = "/resumir"
	}
	if err != nil {
		fmt.Printf("La ruta %q es una carpeta. Indica un archivo concreto (ej: %s %s).\n", cleanDir, cmd, filepath.Join(cleanDir, "archivo.txt"))
		return
	}
	fmt.Printf("La ruta %q es una carpeta, no un archivo.\n", cleanDir)
	var exampleFile string
	shown := 0
	for _, entry := range entries {
		name := entry.Name()
		if name == ".git" || name == "node_modules" || name == "dist" {
			continue
		}
		if shown == 0 {
			fmt.Println("Contenido disponible:")
		}
		if shown >= 20 {
			fmt.Println("  ...")
			break
		}
		if entry.IsDir() {
			fmt.Printf("  [carpeta] %s/\n", name)
		} else {
			fmt.Printf("  [archivo] %s\n", name)
			if exampleFile == "" {
				exampleFile = filepath.Join(cleanDir, name)
			}
		}
		shown++
	}
	if exampleFile != "" {
		fmt.Printf("Ejemplo:\n  %s %s\n", cmd, exampleFile)
	}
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
	fmt.Println("Uso: /archivo <ruta> [orden]  (alias: /leer, /file, /resumir, /resume)")
	fmt.Println("Ejemplos:")
	fmt.Println("  /archivo ./guia.txt resumelo en 3 puntos")
	fmt.Println("  /resumir ./guia.txt")
	fmt.Println("  /archivo \"~/Documentos/mi guia.md\" saca las ideas principales")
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

// --- Enrutador multi-modelo (2 puertos llama-server + nomic-embed-text) ---

type embedAdapter struct {
	client *llama.Client
	model  string
}

func (e *embedAdapter) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	embedCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return e.client.Embed(embedCtx, e.model, texts)
}

type modelRouter struct {
	primary *llama.Client
	code    *llama.Client
	embed   *llama.Client
	custom  map[string]*llama.Client
}

func newModelRouter(cfg *config.Config, initialPrimary *llama.Client) *modelRouter {
	r := &modelRouter{
		primary: initialPrimary,
		custom:  make(map[string]*llama.Client),
	}
	r.refresh(cfg)
	return r
}

func (r *modelRouter) refresh(cfg *config.Config) {
	r.primary = llama.NewClient(cfg.LlamaURL, cfg.APIKey)
	r.code = llama.NewClient(cfg.LlamaCodeURL, cfg.APIKey)
	r.embed = llama.NewClient(cfg.EmbedURL, cfg.APIKey)
	r.custom = make(map[string]*llama.Client)
	for name, p := range cfg.Profiles {
		if strings.TrimSpace(p.URL) != "" {
			r.custom[name] = llama.NewClient(p.URL, cfg.APIKey)
		}
	}
}

func (r *modelRouter) embedder(cfg *config.Config) memory.Embedder {
	if !cfg.EmbedEnabled || strings.TrimSpace(cfg.EmbedURL) == "" || r.embed == nil {
		return nil
	}
	return &embedAdapter{client: r.embed, model: cfg.EmbedModel}
}

func (r *modelRouter) forRole(ctx context.Context, cfg *config.Config, role string, announceFallback bool) (*llama.Client, string) {
	targetURL := cfg.ResolveProfileURL(role)
	if targetURL == r.primary.BaseURL() {
		return r.primary, targetURL
	}

	var candidate *llama.Client
	if c, ok := r.custom[role]; ok && c.BaseURL() == targetURL {
		candidate = c
	} else if r.code != nil && r.code.BaseURL() == targetURL {
		candidate = r.code
	} else {
		candidate = llama.NewClient(targetURL, cfg.APIKey)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	err := candidate.Health(pingCtx)
	cancel()
	if err != nil {
		if announceFallback {
			fmt.Printf("[Aviso multi-modelo: %s no responde; usando respaldo %s]\n", targetURL, r.primary.BaseURL())
		}
		return r.primary, r.primary.BaseURL()
	}
	return candidate, targetURL
}

func printQuickOrchestrationStatus(cfg *config.Config) {
	mm := "OFF"
	if cfg.MultiModelEnabled {
		mm = fmt.Sprintf("ON (%s + %s)", cfg.LlamaURL, cfg.LlamaCodeURL)
	}
	em := "OFF"
	if cfg.EmbedEnabled {
		em = fmt.Sprintf("ON (%s @ %s)", cfg.EmbedModel, cfg.EmbedURL)
	}
	sb := "OFF"
	if cfg.SandboxEnabled {
		sb = fmt.Sprintf("ON (%s)", cfg.SandboxDir)
	}
	fmt.Printf("Multi-modelo: %s | Embeddings: %s | Sandbox: %s | Bucle: máx %d · sleep %ds\n",
		mm, em, sb, cfg.AgentMaxLoops, cfg.AgentSleepSec)
}

func printModelsRouterStatus(ctx context.Context, cfg *config.Config, router *modelRouter) {
	ping := func(c *llama.Client) string {
		if c == nil || c.BaseURL() == "" {
			return "no configurado"
		}
		pCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		if err := c.Health(pCtx); err != nil {
			return "SIN RESPUESTA"
		}
		return "OK"
	}

	mmState := "OFF"
	if cfg.MultiModelEnabled {
		mmState = "ON"
	}
	emState := "OFF"
	if cfg.EmbedEnabled {
		emState = "ON"
	}

	fmt.Println("\n=== ESTADO DE MODELOS Y PUERTOS ===")
	fmt.Printf("  Interruptor multi-modelo: [%s]\n", mmState)
	fmt.Printf("  Modelo 1 (charla/agente): %s -> %s\n", cfg.LlamaURL, ping(router.primary))
	fmt.Printf("  Modelo 2 (programador):   %s -> %s\n", cfg.LlamaCodeURL, ping(router.code))
	fmt.Printf("  Embeddings (%s): [%s] %s -> %s\n", cfg.EmbedModel, emState, cfg.EmbedURL, ping(router.embed))
	fmt.Printf("  Enrutamiento actual: charla=%s | programador=%s | agente=%s\n",
		cfg.ResolveProfileURL("charla"), cfg.ResolveProfileURL("programador"), cfg.ResolveProfileURL("agente"))
}

func printSandboxStatus(cfg *config.Config) {
	state := "OFF"
	if cfg.SandboxEnabled {
		state = "ON"
	}
	dirDisplay := cfg.SandboxDir
	if resolved, err := sandbox.ResolveSafeRoot(cfg.SandboxDir); err == nil {
		dirDisplay = resolved
	}
	fmt.Println("\n=== RUTA SEGURA (SANDBOX) ===")
	fmt.Printf("  Estado:      [%s]\n", state)
	fmt.Printf("  Carpeta:     %s\n", dirDisplay)
	fmt.Printf("  Extensiones: %s\n", strings.Join(cfg.SandboxAllowedExt, ", "))
	fmt.Printf("  Timeout:     %ds por script | Salida máx.: %d caracteres\n", cfg.SandboxTimeoutSec, cfg.SandboxMaxOutputChars)
	fmt.Printf("  Bucle:       máx. %d iteraciones | Pausa (sleep): %ds\n", cfg.AgentMaxLoops, cfg.AgentSleepSec)
	fmt.Println("  Uso: /sandbox <ruta> | /sandbox on | /sandbox off")
}

func handleSandboxCommand(cfg *config.Config, arg string) {
	lower := strings.ToLower(strings.TrimSpace(arg))
	switch lower {
	case "off", "no", "false", "0", "desactivar":
		cfg.SandboxEnabled = false
		fmt.Println("Sandbox DESACTIVADO. No se ejecutarán scripts.")
		return
	case "on", "si", "sí", "true", "1", "activar":
		resolved, err := sandbox.ResolveSafeRoot(cfg.SandboxDir)
		if err != nil {
			fmt.Printf("No se pudo activar sandbox: %v\n", err)
			return
		}
		cfg.SandboxDir = resolved
		cfg.SandboxEnabled = true
		fmt.Printf("Sandbox ACTIVADO en %s.\n", resolved)
		printSandboxStatus(cfg)
		return
	}

	rawPath, _ := parsePathAndInstruction(arg)
	resolved, err := sandbox.ResolveSafeRoot(rawPath)
	if err != nil {
		fmt.Printf("No se pudo configurar la ruta segura: %v\n", err)
		return
	}
	cfg.SandboxDir = resolved
	cfg.SandboxEnabled = true
	fmt.Printf("Ruta segura activada y verificada: %s\n", resolved)
	printSandboxStatus(cfg)
}

func showCurrentPlan(planStore *planner.Store) {
	if planStore == nil {
		fmt.Println("El almacén de planes no está disponible.")
		return
	}
	p, err := planStore.Load()
	if err != nil {
		fmt.Printf("Error leyendo el plan: %v\n", err)
		return
	}
	if p == nil || len(p.Tasks) == 0 {
		fmt.Println("No hay ningún plan activo. Crea uno con: /plan <objetivo>")
		return
	}
	fmt.Printf("\n=== PLAN ACTIVO (%s) ===\n", p.Goal)
	for _, t := range p.Tasks {
		icon := "[ ]"
		switch t.Status {
		case "ok":
			icon = "[OK]"
		case "error":
			icon = "[ERR]"
		case "en_curso":
			icon = "[...]"
		}
		scriptInfo := ""
		if t.Script != "" {
			scriptInfo = " · script: " + t.Script
		}
		fmt.Printf("  %s #%d (%s%s) %s\n", icon, t.ID, t.Role, scriptInfo, t.Title)
		if t.Result != "" {
			fmt.Printf("       -> %s\n", truncateOneLine(t.Result, 110))
		}
	}
	fmt.Println("Usa /ejecutar para iniciar el bucle controlado o /plan limpiar para borrarlo.")
}

func createAgentPlan(ctx context.Context, cfg *config.Config, router *modelRouter, mem *memory.Store, planStore *planner.Store, goal string) {
	if strings.TrimSpace(goal) == "" {
		fmt.Println("Uso: /plan <objetivo>")
		return
	}
	cfg.SetProfile("agente")
	active := cfg.ActiveProfile()
	activeClient, targetLabel := router.forRole(ctx, cfg, "agente", true)

	fmt.Printf("\n[Modo agente · planificador %s] Organizando tareas para: %s\n", targetLabel, goal)
	memBlock := mem.FormatSystemBlockWithEmbedder(ctx, router.embedder(cfg), goal, 6)

	sysPrompt := active.SystemText + memBlock +
		"\n\nDivide el objetivo del usuario en 2 a 4 tareas reales y concretas (NO uses frases genéricas ni copies ejemplos)." +
		"\nResponde solo con una línea por tarea usando el separador | (sin saludos ni explicaciones):" +
		"\nTAREA 1 | programador | nombre.ext | redactar el código concreto" +
		"\nReglas: en la segunda columna escribe exactamente 'programador' (código/scripts) o 'agente' (análisis/revisión)." +
		" En la tercera columna escribe el nombre real del archivo si aplica (o '-' si no aplica). En la cuarta columna escribe la acción específica."

	res, err := activeClient.ChatStream(ctx, llama.ChatRequest{
		Model: active.Model,
		Messages: []llama.Message{
			{Role: "system", Content: sysPrompt},
			{Role: "user", Content: goal},
		},
		Stream:        true,
		Temperature:   0.15,
		TopP:          0.8,
		MaxTokens:     900,
		RepeatPenalty: 1.05,
	}, func(_ string, _ llama.StreamChunk) error {
		return nil
	})
	if err != nil {
		fmt.Printf("Error generando el plan: %v\n", err)
		return
	}

	plan := planner.ParseTasksFromLLM(goal, res.Text)
	if planStore != nil {
		if err := planStore.Save(plan); err != nil {
			fmt.Printf("Aviso: no se pudo guardar el plan en disco: %v\n", err)
		}
	}
	showCurrentPlan(planStore)
}

func runAgentExecutionLoop(ctx context.Context, reader *bufio.Reader, cfg *config.Config, router *modelRouter, mem *memory.Store, planStore *planner.Store, rawArgs string) (interrupted bool) {
	if planStore == nil {
		fmt.Println("El almacén de planes no está disponible.")
		return false
	}

	cfg.SetProfile("agente")
	maxLoops := cfg.AgentMaxLoops
	sleepDur := time.Duration(cfg.AgentSleepSec) * time.Second

	// Soporta: /ejecutar --pasos N  o  /ejecutar script.py [orden]
	remainingArgs := strings.TrimSpace(rawArgs)
	if strings.HasPrefix(remainingArgs, "--pasos ") {
		parts := strings.Fields(remainingArgs)
		if len(parts) >= 2 {
			if n, err := strconv.Atoi(parts[1]); err == nil && n > 0 && n <= 30 {
				maxLoops = n
			}
			remainingArgs = strings.TrimSpace(strings.Join(parts[2:], " "))
		}
	}

	var plan *planner.Plan
	var err error
	if remainingArgs != "" {
		scriptName, order := parsePathAndInstruction(remainingArgs)
		if order == "" {
			order = fmt.Sprintf("Ejecuta %s dentro del sandbox, verifica el resultado y explica si hay errores.", scriptName)
		}
		plan = &planner.Plan{
			Goal: order,
			Tasks: []planner.Task{
				{
					ID:     1,
					Title:  order,
					Role:   "programador",
					Script: scriptName,
					Status: "pendiente",
				},
			},
		}
		_ = planStore.Save(plan)
	} else {
		plan, err = planStore.Load()
		if err != nil {
			fmt.Printf("Error cargando plan: %v\n", err)
			return false
		}
		if plan == nil || len(plan.Tasks) == 0 {
			fmt.Println("No hay tareas pendientes. Primero crea un plan con: /plan <objetivo>")
			return false
		}
	}

	fmt.Printf("\n=== INICIANDO BUCLE CONTROLADO (agente) ===\n")
	fmt.Printf("Objetivo: %s | Máx. bucles: %d | Pausa (sleep): %s | Sandbox: %v\n",
		plan.Goal, maxLoops, sleepDur, cfg.SandboxEnabled)

	executed := 0
	executedScripts := make(map[string]bool)
	lastScriptSummary := ""
	for i := range plan.Tasks {
		if executed >= maxLoops {
			fmt.Printf("\nSe alcanzó el límite de %d bucles (AGENT_MAX_LOOPS). Usa /ejecutar para continuar.\n", maxLoops)
			break
		}
		if ctx.Err() != nil {
			fmt.Println("\nEjecución interrumpida por Ctrl+C.")
			return true
		}
		task := &plan.Tasks[i]
		if task.Status == "ok" {
			continue
		}

		executed++
		task.Attempts++
		task.Status = "en_curso"
		_ = planStore.Save(plan)

		role := task.Role
		if role == "" {
			role = "agente"
		}
		roleClient, targetLabel := router.forRole(ctx, cfg, role, true)
		roleProfile := cfg.Profiles[role]
		if roleProfile.Name == "" {
			roleProfile = cfg.ActiveProfile()
		}

		fmt.Printf("\n[bucle %d/%d · tarea #%d · rol: %s @ %s] %s\n",
			executed, maxLoops, task.ID, role, targetLabel, task.Title)

		memQuery := task.Title + " " + task.Script
		memBlock := mem.FormatSystemBlockWithEmbedder(ctx, router.embedder(cfg), memQuery, 6)

		// Si la tarea apunta a un script existente (y no es una tarea de escritura/creación ni ya fue ejecutado),
		// lo ejecutamos de forma segura dentro del sandbox.
		lowerTitle := strings.ToLower(task.Title)
		isWriteTask := strings.HasPrefix(lowerTitle, "escribir ") || strings.HasPrefix(lowerTitle, "crear ") || strings.HasPrefix(lowerTitle, "generar ")
		if task.Script != "" && cfg.SandboxEnabled && !isWriteTask && !executedScripts[task.Script] {
			safeRoot, rootErr := sandbox.ResolveSafeRoot(cfg.SandboxDir)
			if rootErr == nil {
				if _, valErr := sandbox.ValidateScriptPath(safeRoot, task.Script, cfg.SandboxAllowedExt); valErr == nil {
					executedScripts[task.Script] = true
					fmt.Printf("Ejecutando script seguro: %s (timeout %ds)...\n", task.Script, cfg.SandboxTimeoutSec)
					runRes := sandbox.RunScript(ctx, sandbox.RunOptions{
						SafeRoot:       safeRoot,
						ScriptPath:     task.Script,
						AllowedExts:    cfg.SandboxAllowedExt,
						Timeout:        time.Duration(cfg.SandboxTimeoutSec) * time.Second,
						MaxOutputChars: cfg.SandboxMaxOutputChars,
					})
					if runRes.ExitCode == 0 && runRes.Err == nil {
						fmt.Printf("Script OK (%s)\n", runRes.Duration.Round(time.Millisecond))
						if runRes.Output != "" {
							fmt.Printf("Salida:\n%s\n", runRes.Output)
						}
						lastScriptSummary = fmt.Sprintf("Script %s ejecutado correctamente (%s). Salida:\n%s",
							task.Script, runRes.Duration.Round(time.Millisecond), runRes.Output)
						task.Status = "ok"
						task.Result = "OK: " + truncateOneLine(runRes.Output, 160)
						_ = planStore.Save(plan)
						if sleepDur > 0 && executed < maxLoops && hasMorePending(plan.Tasks[i+1:]) {
							fmt.Printf("[pausa de enfriamiento: %s...]\n", sleepDur)
							if !sleepWithContext(ctx, sleepDur) {
								return true
							}
						}
						continue
					}

					// El script falló: pedimos diagnóstico al modelo de código con apoyo de memoria/nomic.
					errSummary := ""
					if runRes.Err != nil {
						errSummary = runRes.Err.Error()
					}
					lastScriptSummary = fmt.Sprintf("Script %s falló (código %d): %s\nSalida:\n%s",
						task.Script, runRes.ExitCode, errSummary, runRes.Output)
					fmt.Printf("Error ejecutando %s (código %d): %s\n", task.Script, runRes.ExitCode, errSummary)
					if runRes.Output != "" {
						fmt.Printf("Salida/Error:\n%s\n", runRes.Output)
					}

					diagPrompt := fmt.Sprintf(
						"El script %q falló al ejecutarse en el sandbox.\nCódigo de salida: %d\nError: %s\nSalida:\n%s\n\n"+
							"Indica brevemente:\n1) Causa exacta del fallo.\n2) Solución concreta en una frase.\n3) Qué evitar en el futuro.",
						task.Script, runRes.ExitCode, errSummary, runRes.Output,
					)
					fmt.Print("IA (diagnóstico) > ")
					diagRes, diagErr := roleClient.ChatStream(ctx, llama.ChatRequest{
						Model: roleProfile.Model,
						Messages: []llama.Message{
							{Role: "system", Content: roleProfile.SystemText + memBlock},
							{Role: "user", Content: diagPrompt},
						},
						Stream:        true,
						Temperature:   0.15,
						TopP:          0.8,
						MaxTokens:     700,
						RepeatPenalty: 1.05,
					}, func(delta string, _ llama.StreamChunk) error {
						fmt.Print(delta)
						return nil
					})
					fmt.Println()

					if diagErr != nil && ctx.Err() != nil {
						return true
					}
					task.Status = "error"
					task.Result = truncateOneLine(errSummary+" "+runRes.Output, 160)
					_ = planStore.Save(plan)

					// Confirmación obligatoria antes de guardar el error de ejecución en memoria.
					if diagErr == nil && strings.TrimSpace(diagRes.Text) != "" {
						args := saveErrorArgs{
							Context:  "sandbox:" + task.Script,
							Error:    truncateOneLine(firstNonEmpty(errSummary, runRes.Output), 220),
							Solution: truncateOneLine(diagRes.Text, 320),
							Tags:     []string{"sandbox", "ejecucion", strings.TrimPrefix(strings.ToLower(filepath.Ext(task.Script)), ".")},
						}
						if confirmSave(reader, args) {
							if saved, saveErr := mem.Save(args.Context, args.Error, args.Solution, args.Tags); saveErr == nil {
								fmt.Printf("Error y solución guardados en memoria (%s).\n", saved.ID)
							} else {
								fmt.Printf("No se pudo guardar en memoria: %v\n", saveErr)
							}
						} else {
							fmt.Println("Guardado en memoria omitido.")
						}
					}

					if sleepDur > 0 && executed < maxLoops && hasMorePending(plan.Tasks[i+1:]) {
						fmt.Printf("[pausa de enfriamiento: %s...]\n", sleepDur)
						if !sleepWithContext(ctx, sleepDur) {
							return true
						}
					}
					continue
				}
			}
		}

		// Tarea de razonamiento, redacción, revisión o generación de script.
		taskPrompt := fmt.Sprintf("Objetivo general: %s\nTarea #%d: %s", plan.Goal, task.ID, task.Title)
		if lastScriptSummary != "" && role == "agente" {
			taskPrompt += "\n\nResultado real del sandbox:\n" + lastScriptSummary
		}
		if task.Script != "" {
			taskPrompt += fmt.Sprintf("\nArchivo sugerido en sandbox: %s (si entregas código, inclúyelo en un único bloque ``` ... ```).", task.Script)
		}

		fmt.Printf("IA (%s) > ", role)
		res, chatErr := roleClient.ChatStream(ctx, llama.ChatRequest{
			Model: roleProfile.Model,
			Messages: []llama.Message{
				{Role: "system", Content: roleProfile.SystemText + memBlock},
				{Role: "user", Content: taskPrompt},
			},
			Stream:        true,
			Temperature:   roleProfile.Temperature,
			TopP:          roleProfile.TopP,
			MaxTokens:     roleProfile.MaxTokens,
			RepeatPenalty: roleProfile.RepeatPenalty,
		}, func(delta string, _ llama.StreamChunk) error {
			fmt.Print(delta)
			return nil
		})
		fmt.Println()

		if chatErr != nil {
			if ctx.Err() != nil {
				fmt.Println("Inferencia cancelada. Sesión cerrada.")
				return true
			}
			fmt.Printf("Error ejecutando tarea #%d: %v\n", task.ID, chatErr)
			task.Status = "error"
			task.Result = truncateOneLine(chatErr.Error(), 160)
			_ = planStore.Save(plan)
		} else {
			task.Status = "ok"
			task.Result = truncateOneLine(res.Text, 160)

			// Si el sandbox está activo y el modelo entregó un bloque de código para task.Script, pedir confirmación para guardarlo.
			if task.Script != "" && cfg.SandboxEnabled {
				if codeBlock := extractFirstCodeBlock(res.Text); codeBlock != "" {
					fmt.Printf("¿Guardar este script en %s/%s? [s/N]: ", cfg.SandboxDir, task.Script)
					ans, readErr := reader.ReadString('\n')
					if readErr == nil && isYesAnswer(ans) {
						safeRoot, rootErr := sandbox.ResolveSafeRoot(cfg.SandboxDir)
						if rootErr == nil {
							if written, wErr := sandbox.WriteSafeScript(safeRoot, task.Script, codeBlock, cfg.SandboxAllowedExt); wErr == nil {
								fmt.Printf("Script guardado en ruta segura: %s\n", written)
							} else {
								fmt.Printf("No se pudo guardar en sandbox: %v\n", wErr)
							}
						}
					}
				}
			}
			_ = planStore.Save(plan)
		}

		if sleepDur > 0 && executed < maxLoops && hasMorePending(plan.Tasks[i+1:]) {
			fmt.Printf("[pausa de enfriamiento: %s...]\n", sleepDur)
			if !sleepWithContext(ctx, sleepDur) {
				fmt.Println("\nPausa interrumpida por Ctrl+C.")
				return true
			}
		}
	}

	showCurrentPlan(planStore)
	return false
}

var reCodeFence = regexp.MustCompile("(?s)```(?:[a-zA-Z0-9_+-]+)?\\s*\\n(.*?)```")

func extractFirstCodeBlock(text string) string {
	m := reCodeFence.FindStringSubmatch(text)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1]) + "\n"
}

func isYesAnswer(raw string) bool {
	ans := strings.ToLower(strings.TrimSpace(raw))
	return ans == "s" || ans == "si" || ans == "sí" || ans == "y" || ans == "yes"
}

func hasMorePending(tasks []planner.Task) bool {
	for _, t := range tasks {
		if t.Status != "ok" {
			return true
		}
	}
	return false
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func truncateOneLine(s string, maxRunes int) string {
	one := strings.Join(strings.Fields(s), " ")
	runes := []rune(one)
	if len(runes) <= maxRunes {
		return one
	}
	return string(runes[:maxRunes]) + "…"
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

var (
	reInlineHTTPURL = regexp.MustCompile(`https?://\S+`)
	urlIntentVerbs  = []string{
		"lee ", "leer ", "leeme ", "léeme ",
		"resume ", "resumir ", "resumeme ", "resúmeme ",
		"abre ", "abrir ", "consulta ", "consultar ",
		"explica ", "explicar ", "revisa ", "revisar ",
		"mira ", "analiza ", "analizar ",
	}
)

func extractDirectURLIntent(prompt string) (targetURL, question string, ok bool) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return "", "", false
	}
	loc := reInlineHTTPURL.FindStringIndex(trimmed)
	if loc == nil {
		return "", "", false
	}
	rawURL := strings.TrimRight(trimmed[loc[0]:loc[1]], ".,;:!?)>]\"'")
	if rawURL == "" {
		return "", "", false
	}

	isBareURL := rawURL == strings.TrimRight(trimmed, ".,;:!?)>]\"'")
	lower := strings.ToLower(trimmed)
	hasVerb := false
	for _, v := range urlIntentVerbs {
		if strings.HasPrefix(lower, v) {
			hasVerb = true
			break
		}
	}
	if !isBareURL && !hasVerb {
		return "", "", false
	}

	extra := strings.TrimSpace(trimmed[:loc[0]] + " " + trimmed[loc[1]:])
	if isBareURL || extra == "" {
		extra = "Resume los datos principales de esta página en español."
	}
	return rawURL, extra, true
}




