package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/websearch"
)

type webModule struct{}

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

func (m *webModule) ID() string    { return "web" }
func (m *webModule) Title() string { return "Web y Extracción Estructurada" }
func (m *webModule) Group() string { return "WEB Y ARCHIVOS" }
func (m *webModule) Description() string {
	return "Búsqueda web, lectura de URLs (directa o /web), extracción de temas/ejemplos y guardado citado en sandbox y memoria."
}

func (m *webModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/buscar <consulta>",
			Example: "/buscar euro en dolares",
			Summary: "busca en internet y guarda los enlaces para abrirlos con /web <#>",
		},
		{
			Group:   m.Group(),
			Syntax:  "/web <url|#> [pregunta]",
			Example: "/web https://es.wikipedia.org/wiki/Python",
			Summary: "lee URL o enlace # de /buscar y se lo pasa al modelo",
		},
		{
			Group:   m.Group(),
			Syntax:  "/web temas",
			Example: "/web temas",
			Summary: "enumera los temas abordados en la última página cargada",
		},
		{
			Group:   m.Group(),
			Syntax:  "/web ejemplos",
			Example: "/web ejemplos",
			Summary: "muestra los bloques de código extraídos con número y sección",
		},
		{
			Group:   m.Group(),
			Syntax:  "/web guardar <#> [archivo]",
			Example: "/web guardar 1 ejemplo.py",
			Summary: "guarda un ejemplo web en sandbox y memoria citando la URL",
		},
	}
}

func (m *webModule) LLMTools() []llama.Tool {
	return llama.WebTools()
}

func (m *webModule) HandleCommand(_ context.Context, host core.UIHost, hub *core.Hub, prompt string) (bool, error) {
	p := strings.TrimSpace(prompt)
	if p != "/web" && !strings.HasPrefix(p, "/web ") {
		return false, nil
	}
	rest := strings.TrimSpace(strings.TrimPrefix(p, "/web"))

	switch rest {
	case "":
		msg := "Uso:\n  /web <url|#> [pregunta]  (ej: /web 1 ¿qué dice sobre precios?)\n  /web temas               (enumera los temas abordados en la última página)\n  /web ejemplos            (muestra los ejemplos de código extraídos)\n  /web guardar <#ejemplo>  (guarda el ejemplo oficial en sandbox y memoria)"
		if searchSnap := host.LastSearchResults(); len(searchSnap) > 0 {
			var b strings.Builder
			b.WriteString(msg + "\n\nEnlaces guardados de la última búsqueda:")
			for i, r := range searchSnap {
				fmt.Fprintf(&b, "\n  %d. %s — %s", i+1, r.Title, r.URL)
			}
			msg = b.String()
		}
		host.Log("warn", msg)
		return true, nil

	case "temas", "topics", "secciones":
		webSnap := host.LastWebPage()
		if webSnap == nil {
			host.Log("warn", "No hay ninguna página web cargada aún. Carga una primero con: /web <url> o /web <#>")
			return true, nil
		}
		if len(webSnap.Topics) == 0 {
			host.Log("warn", fmt.Sprintf("No se detectó un índice estructurado de temas en %s.", webSnap.URL))
			return true, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Temas abordados en %s (%d secciones):", webSnap.URL, len(webSnap.Topics))
		for i, t := range webSnap.Topics {
			fmt.Fprintf(&b, "\n  %d. %s", i+1, t)
		}
		b.WriteString("\n\nTip: usa '/web ejemplos' para ver los bloques de código o '/web guardar <#ejemplo>' para guardarlos.")
		host.Log("ok", b.String())
		return true, nil

	case "ejemplos", "codigo", "código", "examples":
		webSnap := host.LastWebPage()
		if webSnap == nil {
			host.Log("warn", "No hay ninguna página web cargada aún. Carga una primero con: /web <url> o /web <#>")
			return true, nil
		}
		if len(webSnap.Examples) == 0 {
			host.Log("warn", fmt.Sprintf("No se encontraron bloques de código en %s.", webSnap.URL))
			return true, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Ejemplos de código extraídos de %s (%d ejemplos):", webSnap.URL, len(webSnap.Examples))
		for _, ex := range webSnap.Examples {
			fmt.Fprintf(&b, "\n\n--- [Ejemplo %d] Sección: %s (%s) ---\n%s", ex.Index, ex.Section, ex.Lang, ex.Code)
		}
		b.WriteString("\n\nTip: usa /web guardar <#ejemplo> [nombre] para guardarlo en sandbox/ y memoria.")
		host.Log("ok", b.String())
		return true, nil
	}

	if rest == "guardar" || strings.HasPrefix(rest, "guardar ") {
		arg := strings.TrimSpace(strings.TrimPrefix(rest, "guardar"))
		webSnap := host.LastWebPage()
		if webSnap == nil {
			host.Log("warn", "No hay ninguna página web cargada para guardar ejemplos.")
			return true, nil
		}
		if len(webSnap.Examples) == 0 {
			host.Log("warn", "La página actual no contiene ejemplos de código para guardar.")
			return true, nil
		}
		if arg == "" {
			host.Log("warn", fmt.Sprintf("Indica qué ejemplo guardar (1 a %d). Ej: /web guardar 1 [archivo.py]", len(webSnap.Examples)))
			return true, nil
		}
		parts := strings.Fields(arg)
		idx, err := strconv.Atoi(parts[0])
		if err != nil || idx < 1 || idx > len(webSnap.Examples) {
			host.Log("warn", fmt.Sprintf("Número de ejemplo inválido (%s). Debe ser entre 1 y %d.", parts[0], len(webSnap.Examples)))
			return true, nil
		}
		ex := webSnap.Examples[idx-1]
		customName := ""
		if len(parts) > 1 {
			customName = parts[1]
		}
		pageCopy := *webSnap
		if !host.RunAsync("Guardando ejemplo web...", func(workCtx context.Context) {
			saveWebExample(workCtx, host, hub, pageCopy, ex, customName)
		}) {
			host.Log("warn", "Espera a que termine la operación actual antes de guardar.")
		}
		return true, nil
	}

	// /web <url|#> [pregunta] pasa al turno de chat donde PreparePrompt hace la lectura.
	return false, nil
}

// PreparePrompt preprocesa /buscar <consulta>, /web <url|#> [preg], detección directa de URLs y repreguntas web.
func (m *webModule) PreparePrompt(ctx context.Context, host core.UIHost, hub *core.Hub, prompt string, budget int) core.PromptResult {
	if hub == nil || hub.Config == nil {
		return core.PromptResult{}
	}
	active := hub.Config.ActiveProfile()
	webFetchChars, webPromptChars := computeWebCharBudgets(budget, active.MaxTokens)
	slot := host.ActiveSlot()

	switch {
	case strings.HasPrefix(prompt, "/buscar "):
		query := strings.TrimSpace(strings.TrimPrefix(prompt, "/buscar "))
		if query == "" {
			host.Log("warn", "Uso: /buscar <consulta>")
			return core.PromptResult{Matched: true, Abort: true}
		}
		host.SetStatus("Buscando en web...")
		results, err := websearch.Search(ctx, query, hub.Config.WebMaxResults)
		if err != nil {
			return core.PromptResult{Matched: true, Abort: true, Err: fmt.Errorf("error en búsqueda web: %w", err)}
		}
		if len(results) == 0 {
			host.Log("system", "No se encontraron resultados.")
			return core.PromptResult{Matched: true, Abort: true}
		}
		host.SetLastSearchResults(results)
		formatted := websearch.FormatResultsForPrompt(query, results)
		searchTok := estimateTokens(formatted)
		var src strings.Builder
		fmt.Fprintf(&src, "Fuentes (%d) · herramienta /buscar (~%d tok):", len(results), searchTok)
		for i, r := range results {
			fmt.Fprintf(&src, "\n  %d. %s — %s", i+1, r.Title, r.URL)
		}
		src.WriteString("\n  Tip: usa /web 1 [pregunta] para abrir y preguntar sobre cualquiera de estos enlaces.")
		host.LogEvent("WEB_SEARCH", fmt.Sprintf("q=%q res=%d tok~%d", query, len(results), searchTok))
		host.AddTokens(slot, searchTok)
		host.Log("system", src.String())
		return core.PromptResult{
			Matched:      true,
			UserPrompt:   fmt.Sprintf("Pregunta del usuario: %s\n\n%s", query, formatted),
			ForceNoTools: true,
		}

	case prompt == "/web" || strings.HasPrefix(prompt, "/web "):
		rest := strings.TrimSpace(strings.TrimPrefix(prompt, "/web"))
		parts := strings.SplitN(rest, " ", 2)
		rawTarget := strings.TrimSpace(parts[0])
		targetURL := rawTarget
		question := "Explica este artículo de forma clara en español, destacando los temas que aborda y los ejemplos de código encontrados."
		if len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
			question = strings.TrimSpace(parts[1])
		}
		numCandidate := strings.Trim(rawTarget, "#.")
		searchSnap := host.LastSearchResults()
		if numCandidate != "" {
			if idx, numErr := strconv.Atoi(numCandidate); numErr == nil {
				if len(searchSnap) == 0 {
					host.Log("warn", "No hay enlaces de /buscar guardados aún. Ejecuta primero: /buscar <consulta>")
					return core.PromptResult{Matched: true, Abort: true}
				}
				if idx < 1 || idx > len(searchSnap) {
					host.Log("warn", fmt.Sprintf("Número fuera de rango (%d). Usa un número entre 1 y %d.", idx, len(searchSnap)))
					return core.PromptResult{Matched: true, Abort: true}
				}
				picked := searchSnap[idx-1]
				targetURL = picked.URL
				host.LogEvent("WEB_PICK", fmt.Sprintf("idx=%d url=%s", idx, picked.URL))
				host.Log("system", fmt.Sprintf("Enlace #%d de /buscar: %s — %s", idx, picked.Title, picked.URL))
			}
		}
		host.SetStatus("Consultando URL...")
		page, err := websearch.FetchURL(ctx, targetURL, webFetchChars)
		if err != nil {
			return core.PromptResult{Matched: true, Abort: true, Err: fmt.Errorf("error leyendo la página: %w", err)}
		}
		host.SetLastWebPage(&page)
		formatted := websearch.FormatPageForPromptBudgetWithInstructions(page, webPromptChars, hub.Config.Prompts.WebInstructions)
		pageTok := estimateTokens(formatted)
		host.LogEvent("WEB_FETCH", fmt.Sprintf("url=%s tok~%d budget=%d topics=%d ex=%d", page.URL, pageTok, budget, len(page.Topics), len(page.Examples)))
		host.AddTokens(slot, pageTok)
		if page.Title != "" {
			host.Log("ok", fmt.Sprintf("Página: %s (%s) · %d temas · %d ejemplos de código · ~%d tok (ctx %d)", page.Title, page.URL, len(page.Topics), len(page.Examples), pageTok, budget))
		} else {
			host.Log("ok", fmt.Sprintf("Página: %s · %d temas · %d ejemplos de código · ~%d tok (ctx %d)", page.URL, len(page.Topics), len(page.Examples), pageTok, budget))
		}
		host.Log("system", "Tip: escribe 'dime los temas que aborda', /web temas, o /web ejemplos para ver los códigos.")
		return core.PromptResult{
			Matched:      true,
			UserPrompt:   fmt.Sprintf("Indicación del usuario: %s\n\n%s", question, formatted),
			ForceNoTools: true,
		}

	case !strings.HasPrefix(prompt, "/"):
		if targetURL, question, ok := extractDirectURLIntent(prompt); ok {
			host.SetStatus("Leyendo página...")
			page, err := websearch.FetchURL(ctx, targetURL, webFetchChars)
			if err != nil {
				return core.PromptResult{Matched: true, Abort: true, Err: fmt.Errorf("error leyendo la página: %w (no se usó el modelo para evitar inventar)", err)}
			}
			host.SetLastWebPage(&page)
			formatted := websearch.FormatPageForPromptBudgetWithInstructions(page, webPromptChars, hub.Config.Prompts.WebInstructions)
			pageTok := estimateTokens(formatted)
			host.LogEvent("WEB_FETCH", fmt.Sprintf("auto url=%s tok~%d budget=%d topics=%d ex=%d", page.URL, pageTok, budget, len(page.Topics), len(page.Examples)))
			host.AddTokens(slot, pageTok)
			if page.Title != "" {
				host.Log("ok", fmt.Sprintf("Página: %s (%s) · %d temas · %d ejemplos · lectura auto (~%d tok)", page.Title, page.URL, len(page.Topics), len(page.Examples), pageTok))
			} else {
				host.Log("ok", fmt.Sprintf("Página: %s · %d temas · %d ejemplos · lectura auto (~%d tok)", page.URL, len(page.Topics), len(page.Examples), pageTok))
			}
			host.Log("system", "Tip: escribe 'dime los temas que aborda', /web temas, /web ejemplos o /web guardar <#>.")
			return core.PromptResult{
				Matched:      true,
				UserPrompt:   fmt.Sprintf("Indicación del usuario: %s\n\n%s", question, formatted),
				ForceNoTools: true,
			}
		}
		if webSnap := host.LastWebPage(); webSnap != nil && hasWebFollowUpIntent(prompt) {
			return core.PromptResult{
				Matched:      true,
				UserPrompt:   prompt + formatActiveWebReference(*webSnap),
				ForceNoTools: true,
			}
		}
	}
	return core.PromptResult{}
}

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

func formatActiveWebReference(page websearch.PageContent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n\n[REFERENCIA ACTIVA DE LA PÁGINA CARGADA: %s", page.URL)
	if page.Title != "" {
		fmt.Fprintf(&b, " (%s)", page.Title)
	}
	b.WriteString("]\n")
	if len(page.Topics) > 0 {
		b.WriteString("Temas/Secciones exactas:\n")
		for i, t := range page.Topics {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, t)
		}
	}
	if len(page.Examples) > 0 {
		b.WriteString("Ejemplos de código exactos encontrados:\n")
		for _, ex := range page.Examples {
			fmt.Fprintf(&b, "  [Ejemplo %d] Sección: %s (%s)\n```%s\n%s\n```\n", ex.Index, ex.Section, ex.Lang, ex.Lang, ex.Code)
		}
		b.WriteString("Nota: Si el usuario pide guardar alguno, indícale el comando exacto: /web guardar <número> [nombre_archivo]")
	}
	return b.String()
}

func hasWebFollowUpIntent(prompt string) bool {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	if lower == "" {
		return false
	}
	for _, kw := range []string{
		"tema", "secciones", "seccion", "sección", "apartado",
		"ejemplo", "codigo", "código", "cita", "citar",
		"aborda", "enumera", "lista", "guarda", "guardar",
		"pagina", "página", "articulo", "artículo", "wikipedia", "web", "fuente", "enlace",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

type searchWebArgs struct {
	Query      string `json:"consulta"`
	MaxResults int    `json:"max_resultados"`
}

type fetchWebArgs struct {
	URL string `json:"url"`
}

func (m *webModule) ExecuteToolCall(ctx context.Context, host core.UIHost, hub *core.Hub, call llama.ToolCall) (bool, string, error) {
	if hub == nil || hub.Config == nil {
		return false, "", nil
	}
	switch call.Function.Name {
	case "buscar_web":
		var args searchWebArgs
		_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
		maxRes := args.MaxResults
		if maxRes <= 0 {
			maxRes = hub.Config.WebMaxResults
		}
		results, err := websearch.Search(ctx, args.Query, maxRes)
		if err != nil {
			return true, fmt.Sprintf("Error buscando en la web: %v", err), nil
		}
		if len(results) > 0 {
			host.SetLastSearchResults(results)
		}
		out := websearch.FormatResultsForPrompt(args.Query, results)
		host.Log("system", fmt.Sprintf("[herramienta buscar_web: %q · %d res.]", args.Query, len(results)))
		return true, out, nil

	case "leer_pagina":
		var args fetchWebArgs
		_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
		eff := host.EffectiveBudget(host.ActiveSlot())
		maxOut := hub.Config.ActiveProfile().MaxTokens
		if maxOut <= 0 {
			maxOut = 1024
		}
		tFetch, tPrompt := computeWebCharBudgets(eff, maxOut)
		page, err := websearch.FetchURL(ctx, args.URL, tFetch)
		if err != nil {
			return true, fmt.Sprintf("Error leyendo la página: %v", err), nil
		}
		host.SetLastWebPage(&page)
		toolOutput := websearch.FormatPageForPromptBudgetWithInstructions(page, tPrompt, hub.Config.Prompts.WebInstructions)
		host.Log("system", fmt.Sprintf("[herramienta leer_pagina: %s · %d temas · %d ej.]", args.URL, len(page.Topics), len(page.Examples)))
		return true, toolOutput, nil
	}
	return false, "", nil
}

func saveWebExample(ctx context.Context, host core.UIHost, hub *core.Hub, page websearch.PageContent, ex websearch.CodeExample, customName string) {
	if hub == nil || hub.Config == nil {
		host.Log("error", "El núcleo no tiene configuración disponible para guardar ejemplos.")
		return
	}
	ext := langToExt(ex.Lang)
	fileName := strings.TrimSpace(customName)
	if fileName == "" {
		fileName = fmt.Sprintf("web_ej%d_%s%s", ex.Index, sanitizeSlug(ex.Section), ext)
	} else {
		fileName = filepath.Base(fileName)
		if filepath.Ext(fileName) == "" {
			fileName += ext
		}
	}

	sandboxDir := hub.Config.SandboxDir
	if strings.TrimSpace(sandboxDir) == "" {
		sandboxDir = "./sandbox"
	}
	targetFile := filepath.Join(sandboxDir, fileName)
	cmt := commentPrefixForExt(filepath.Ext(fileName))
	fileContent := fmt.Sprintf("%sFuente fiable: %s\n%sSección: %s (Ejemplo #%d)\n\n%s\n",
		cmt, page.URL, cmt, ex.Section, ex.Index, ex.Code)

	preview := fmt.Sprintf("Guardar ejemplo #%d en sandbox y memoria fiable:\nOrigen: %s\nSección: %s (%s)\nArchivo: %s\n\nCódigo:\n%s",
		ex.Index, page.URL, ex.Section, ex.Lang, targetFile, previewWebSnippet(ex.Code, 280))

	if !host.Confirm(ctx, fmt.Sprintf("Guardar Ejemplo #%d de la web", ex.Index), preview, "S: Guardar", "N: Cancelar") {
		host.Log("system", "Guardado de ejemplo web cancelado.")
		return
	}

	_ = os.MkdirAll(sandboxDir, 0o755)
	if err := os.WriteFile(targetFile, []byte(fileContent), 0o644); err != nil {
		host.Log("error", fmt.Sprintf("No se pudo escribir %s: %v", targetFile, err))
		return
	}

	if hub.Memory == nil {
		host.Log("ok", fmt.Sprintf("Ejemplo #%d guardado en %s citando %s.", ex.Index, targetFile, page.URL))
		return
	}

	title := fmt.Sprintf("Ejemplo #%d (%s) — Fuente: %s", ex.Index, ex.Section, page.URL)
	memSolution := fmt.Sprintf("Fuente fiable: %s\nSección: %s\nArchivo sandbox: %s\n\n```%s\n%s\n```",
		page.URL, ex.Section, fileName, ex.Lang, ex.Code)
	tags := []string{ex.Lang, "web", "ejemplo", "fuente_fiable", fileName}

	saved, err := hub.Memory.Save(ex.Lang, title, memSolution, tags)
	if err != nil {
		host.Log("warn", fmt.Sprintf("Archivo guardado en %s, pero falló memoria: %v", targetFile, err))
		return
	}

	host.LogEvent("WEB_SAVE", fmt.Sprintf("ej=%d url=%s file=%s id=%s", ex.Index, page.URL, targetFile, saved.ID))
	host.LogEvent("MEMORY_SAVE", fmt.Sprintf("web_example id=%s file=%s", saved.ID, fileName))
	host.Log("ok", fmt.Sprintf("Ejemplo #%d guardado en %s y en memoria fiable (%s) citando %s.",
		ex.Index, targetFile, saved.ID, page.URL))
}

func computeWebCharBudgets(effectiveCtx int, maxOut int) (fetchChars int, promptChars int) {
	if effectiveCtx <= 0 {
		effectiveCtx = 4096
	}
	reserveOut := min(maxOut, max(256, effectiveCtx/4))
	reserveOverhead := 750
	availTok := effectiveCtx - reserveOut - reserveOverhead
	if availTok < 700 {
		availTok = max(450, effectiveCtx/2)
	}
	promptChars = availTok * 2
	if promptChars < 1600 {
		promptChars = 1600
	}
	if promptChars > 14000 {
		promptChars = 14000
	}
	fetchChars = max(8000, min(12000, promptChars*2))
	return fetchChars, promptChars
}

func langToExt(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "python", "py":
		return ".py"
	case "lua":
		return ".lua"
	case "go", "golang":
		return ".go"
	case "javascript", "js":
		return ".js"
	case "typescript", "ts":
		return ".ts"
	case "bash", "sh":
		return ".sh"
	case "sql":
		return ".sql"
	case "rust", "rs":
		return ".rs"
	case "c":
		return ".c"
	case "cpp", "c++":
		return ".cpp"
	default:
		return ".txt"
	}
}

func commentPrefixForExt(ext string) string {
	switch ext {
	case ".py", ".sh":
		return "# "
	case ".lua", ".sql":
		return "-- "
	case ".go", ".js", ".ts", ".rs", ".c", ".cpp":
		return "// "
	default:
		return "# "
	}
}

func sanitizeSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == ' ' || r == '-' || r == '_' {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "_") {
				b.WriteByte('_')
			}
		}
		if b.Len() >= 28 {
			break
		}
	}
	res := strings.Trim(b.String(), "_")
	if res == "" {
		return "web"
	}
	return res
}

func previewWebSnippet(text string, maxRunes int) string {
	t := strings.TrimSpace(text)
	r := []rune(t)
	if len(r) <= maxRunes {
		return t
	}
	return string(r[:maxRunes]) + "\n…"
}
