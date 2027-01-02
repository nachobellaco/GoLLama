package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	defaultTimeout   = 12 * time.Second
	fxTimeout        = 4 * time.Second
	maxBodyBytes     = 1 << 20 // 1 MB
	maxRedirects     = 3
	defaultMaxChars  = 4000
	browserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	acceptHTML       = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	acceptLangES     = "es-ES,es;q=0.9,en;q=0.8"
)

// Result representa un resultado individual de búsqueda web.
type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// CodeExample representa un bloque de código o ejemplo extraído con su sección y lenguaje.
type CodeExample struct {
	Index   int    `json:"indice"`
	Section string `json:"seccion"`
	Code    string `json:"codigo"`
	Lang    string `json:"lenguaje"`
}

// PageContent contiene el texto estructurado, temas y catálogo de ejemplos de una página web.
type PageContent struct {
	URL      string        `json:"url"`
	Title    string        `json:"title"`
	Text     string        `json:"text"`
	Topics   []string      `json:"temas"`
	Examples []CodeExample `json:"ejemplos"`
}

var (
	reScript     = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	reStyle      = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	reNoScript   = regexp.MustCompile(`(?is)<noscript\b[^>]*>.*?</noscript>`)
	reSvg        = regexp.MustCompile(`(?is)<svg\b[^>]*>.*?</svg>`)
	reComment    = regexp.MustCompile(`(?s)<!--.*?-->`)
	reNavNoise   = regexp.MustCompile(`(?is)<(?:sup|div|table|nav|aside|footer|header)\b[^>]*class\s*=\s*["'][^"']*(?:reference|navbox|mw-jump|mw-editsection|toc|reflist|sidebar)[^"']*["'][^>]*>.*?</(?:sup|div|table|nav|aside|footer|header)>`)
	reTitle      = regexp.MustCompile(`(?is)<title\b[^>]*>(.*?)</title>`)
	reTags        = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpaces      = regexp.MustCompile(`\s+`)
	reHorizSpaces = regexp.MustCompile(`[ \t]+`)
	reHeadOrPre   = regexp.MustCompile(`(?is)(?:<h([1-6])\b[^>]*>(.*?)</h[1-6]>|<pre\b([^>]*)>(.*?)</pre>)`)
	reParagraph  = regexp.MustCompile(`(?is)<(?:p|div|section|article)\b[^>]*>`)
	reBreak      = regexp.MustCompile(`(?is)<br\b[^>]*>`)
	reList       = regexp.MustCompile(`(?is)<li\b[^>]*>`)
	reBlockquote = regexp.MustCompile(`(?is)<blockquote\b[^>]*>`)

	reAnchorTag   = regexp.MustCompile(`(?is)<a\b([^>]*)>(.*?)</a>`)
	reAttrHref    = regexp.MustCompile(`(?is)\bhref\s*=\s*(?:"([^"]+)"|'([^']+)')`)
	reAttrClass   = regexp.MustCompile(`(?is)\bclass\s*=\s*(?:"([^"]+)"|'([^']+)')`)
	reDDGSnippet  = regexp.MustCompile(`(?is)<(?:a|div)\b[^>]*class\s*=\s*["'][^"']*result__snippet[^"']*["'][^>]*>(.*?)</(?:a|div)>`)
	reLiteSnippet = regexp.MustCompile(`(?is)<td\b[^>]*class\s*=\s*["'][^"']*result-snippet[^"']*["'][^>]*>(.*?)</td>`)
)

// Search consulta DuckDuckGo HTML (con respaldo Lite y cotizaciones en vivo vía Frankfurter) sin API key ni dependencias externas.
func Search(ctx context.Context, query string, maxResults int) ([]Result, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("la consulta de búsqueda no puede estar vacía")
	}
	if maxResults <= 0 || maxResults > 10 {
		maxResults = 5
	}

	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	client := &http.Client{Timeout: defaultTimeout}

	var results []Result
	if fx := tryCurrencyLookup(ctx, client, query); fx != nil {
		results = append(results, *fx)
	}

	webLimit := maxResults - len(results)
	if webLimit <= 0 {
		return results, nil
	}

	endpoints := []struct {
		url      string
		linkCls  string
		snipExpr *regexp.Regexp
	}{
		{
			url:      "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(query) + "&kl=es-es",
			linkCls:  "result__a",
			snipExpr: reDDGSnippet,
		},
		{
			url:      "https://lite.duckduckgo.com/lite/?q=" + url.QueryEscape(query) + "&kl=es-es",
			linkCls:  "result-link",
			snipExpr: reLiteSnippet,
		},
	}

	var lastErr error
	blockedByChallenge := false

	for _, ep := range endpoints {
		items, challenged, err := fetchDDGResults(ctx, client, ep.url, ep.linkCls, ep.snipExpr, webLimit)
		if err != nil {
			lastErr = err
			continue
		}
		if challenged {
			blockedByChallenge = true
			continue
		}
		if len(items) > 0 {
			results = append(results, items...)
			return results, nil
		}
	}

	if len(results) > 0 {
		return results, nil
	}
	if blockedByChallenge {
		return nil, errors.New("el buscador pidió verificación antibot (estado 202); intenta de nuevo en unos segundos o usa /web <url>")
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return results, nil
}

func fetchDDGResults(ctx context.Context, client *http.Client, endpoint, linkClass string, snippetRegex *regexp.Regexp, maxResults int) ([]Result, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", browserUserAgent)
	req.Header.Set("Accept", acceptHTML)
	req.Header.Set("Accept-Language", acceptLangES)

	resp, err := client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("error consultando buscador web: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusAccepted {
		return nil, true, nil
	}
	if resp.StatusCode >= 400 {
		return nil, false, fmt.Errorf("el buscador respondió estado %d", resp.StatusCode)
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, false, err
	}
	body := string(rawBytes)

	if isDDGChallenge(body) {
		return nil, true, nil
	}

	results := parseDDGHTML(body, linkClass, snippetRegex, maxResults)
	return results, false, nil
}

func isDDGChallenge(body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "anomaly-modal") ||
		strings.Contains(lower, "challenge-form") ||
		strings.Contains(lower, "cc=botnet") ||
		strings.Contains(lower, "unfortunately, bots use duckduckgo too")
}

func parseDDGHTML(body, linkClass string, snippetRegex *regexp.Regexp, maxResults int) []Result {
	type matchedLink struct {
		start int
		end   int
		href  string
		title string
	}

	allAnchors := reAnchorTag.FindAllStringSubmatchIndex(body, -1)
	matched := make([]matchedLink, 0, maxResults*2)
	for _, m := range allAnchors {
		attrs := body[m[2]:m[3]]
		cls := extractAttr(reAttrClass, attrs)
		if !hasCSSClass(cls, linkClass) {
			continue
		}
		href := html.UnescapeString(extractAttr(reAttrHref, attrs))
		title := cleanText(body[m[4]:m[5]])
		if href == "" || title == "" {
			continue
		}
		matched = append(matched, matchedLink{
			start: m[0],
			end:   m[1],
			href:  href,
			title: title,
		})
		if len(matched) >= maxResults*2 {
			break
		}
	}

	results := make([]Result, 0, maxResults)
	for i, item := range matched {
		if len(results) >= maxResults {
			break
		}
		targetURL := unwrapDDGURL(item.href)
		if !isSafePublicHTTPURL(targetURL) {
			continue
		}
		snippet := ""
		segEnd := len(body)
		if i+1 < len(matched) {
			segEnd = matched[i+1].start
		}
		if segEnd > item.end {
			segment := body[item.end:segEnd]
			if sm := snippetRegex.FindStringSubmatch(segment); len(sm) >= 2 {
				snippet = cleanText(sm[1])
			}
		}
		results = append(results, Result{
			Title:   item.title,
			URL:     targetURL,
			Snippet: snippet,
		})
	}
	return results
}

func extractAttr(re *regexp.Regexp, attrs string) string {
	m := re.FindStringSubmatch(attrs)
	if len(m) < 3 {
		return ""
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}

func hasCSSClass(classAttr, target string) bool {
	for _, part := range strings.Fields(classAttr) {
		if part == target {
			return true
		}
	}
	return false
}

type currencyPattern struct {
	code string
	re   *regexp.Regexp
}

var (
	currencyPatterns = []currencyPattern{
		{"EUR", regexp.MustCompile(`\b(?:eur|euros?)\b`)},
		{"USD", regexp.MustCompile(`\b(?:usd|dolares?(?: americanos?| estadounidenses?)?|dollars?)\b`)},
		{"GBP", regexp.MustCompile(`\b(?:gbp|libras?(?: esterlinas?)?|pounds?)\b`)},
		{"JPY", regexp.MustCompile(`\b(?:jpy|yenes?|yen)\b`)},
		{"CHF", regexp.MustCompile(`\b(?:chf|francos?(?: suizos?)?)\b`)},
		{"MXN", regexp.MustCompile(`\b(?:mxn|pesos? mexicanos?)\b`)},
		{"BRL", regexp.MustCompile(`\b(?:brl|reales?(?: brasilenos?)?)\b`)},
		{"CAD", regexp.MustCompile(`\b(?:cad|dolares? canadienses?)\b`)},
		{"AUD", regexp.MustCompile(`\b(?:aud|dolares? australianos?)\b`)},
	}
	reFXIntent = regexp.MustCompile(`\b(?:precio|valor|cotizacion|cambio|cuanto|cuantos|equivalente|equivale|vale|convertir|conversion|tasa|hoy|actual|en|a)\b`)
)

func foldSpanishAccents(s string) string {
	r := strings.NewReplacer(
		"á", "a", "à", "a", "ä", "a",
		"é", "e", "è", "e", "ë", "e",
		"í", "i", "ì", "i", "ï", "i",
		"ó", "o", "ò", "o", "ö", "o",
		"ú", "u", "ù", "u", "ü", "u",
		"ñ", "n",
	)
	return r.Replace(strings.ToLower(s))
}

func detectCurrencyPair(query string) (from, to string, ok bool) {
	norm := foldSpanishAccents(query)
	if !reFXIntent.MatchString(norm) {
		return "", "", false
	}

	type found struct {
		code string
		pos  int
	}
	matches := make([]found, 0, 2)
	seen := make(map[string]bool)

	for _, cp := range currencyPatterns {
		loc := cp.re.FindStringIndex(norm)
		if loc == nil || seen[cp.code] {
			continue
		}
		// Evitar que "dolar canadiense" o "dolar australiano" también sume USD genérico.
		if cp.code == "USD" && (strings.Contains(norm, "dolar canadiense") || strings.Contains(norm, "dolares canadienses") || strings.Contains(norm, "dolar australiano") || strings.Contains(norm, "dolares australianos")) {
			// Solo ignorar USD si el único match de USD cae dentro de esas frases.
			withoutSpecific := strings.NewReplacer(
				"dolares canadienses", "", "dolar canadiense", "",
				"dolares australianos", "", "dolar australiano", "",
			).Replace(norm)
			if !cp.re.MatchString(withoutSpecific) {
				continue
			}
		}
		seen[cp.code] = true
		matches = append(matches, found{code: cp.code, pos: loc[0]})
	}

	if len(matches) != 2 {
		return "", "", false
	}
	if matches[0].pos > matches[1].pos {
		matches[0], matches[1] = matches[1], matches[0]
	}
	return matches[0].code, matches[1].code, true
}

func tryCurrencyLookup(ctx context.Context, client *http.Client, query string) *Result {
	from, to, ok := detectCurrencyPair(query)
	if !ok {
		return nil
	}

	fxCtx, cancel := context.WithTimeout(ctx, fxTimeout)
	defer cancel()

	apiURL := fmt.Sprintf("https://api.frankfurter.app/latest?from=%s&to=%s", url.QueryEscape(from), url.QueryEscape(to))
	req, err := http.NewRequestWithContext(fxCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", browserUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil
	}

	var payload struct {
		Base  string             `json:"base"`
		Date  string             `json:"date"`
		Rates map[string]float64 `json:"rates"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&payload); err != nil {
		return nil
	}
	rate, exists := payload.Rates[to]
	if !exists || rate <= 0 {
		return nil
	}
	inverse := 1.0 / rate
	dateStr := payload.Date
	if dateStr == "" {
		dateStr = "última disponible"
	}

	return &Result{
		Title: fmt.Sprintf("Tipo de cambio actual: 1 %s = %.4f %s", from, rate, to),
		URL:   apiURL,
		Snippet: fmt.Sprintf("Cotización de referencia oficial (BCE vía Frankfurter, fecha %s): 1 %s equivale a %.4f %s (1 %s = %.4f %s).",
			dateStr, from, rate, to, to, inverse, from),
	}
}

// FetchURL descarga y extrae texto legible de una URL pública http/https con protección contra redes privadas.
func FetchURL(ctx context.Context, rawURL string, maxChars int) (PageContent, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return PageContent{}, errors.New("la URL no puede estar vacía")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	if maxChars <= 0 || maxChars > 16000 {
		maxChars = 8000
	}

	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	if err := validatePublicURL(ctx, rawURL); err != nil {
		return PageContent{}, err
	}

	client := &http.Client{
		Timeout: defaultTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("demasiadas redirecciones")
			}
			return validatePublicURL(req.Context(), req.URL.String())
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return PageContent{}, err
	}
	req.Header.Set("User-Agent", browserUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5")
	req.Header.Set("Accept-Language", "es-ES,es;q=0.9,en;q=0.7")

	resp, err := client.Do(req)
	if err != nil {
		return PageContent{}, fmt.Errorf("no se pudo abrir %s: %w", rawURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusServiceUnavailable {
		if page, ok := tryMediaWikiAPI(ctx, client, rawURL, maxChars); ok {
			return page, nil
		}
	}
	if resp.StatusCode >= 400 {
		return PageContent{}, fmt.Errorf("la página respondió estado %d", resp.StatusCode)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if contentType != "" && !strings.Contains(contentType, "text/") && !strings.Contains(contentType, "json") && !strings.Contains(contentType, "xml") {
		return PageContent{}, fmt.Errorf("tipo de contenido no soportado: %s", contentType)
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return PageContent{}, err
	}
	raw := string(rawBytes)

	if strings.Contains(strings.ToLower(raw[:min(len(raw), 1024)]), "just a moment") {
		if page, ok := tryMediaWikiAPI(ctx, client, rawURL, maxChars); ok {
			return page, nil
		}
	}

	title := ""
	if tm := reTitle.FindStringSubmatch(raw); len(tm) >= 2 {
		title = cleanText(tm[1])
	}

	var text string
	var topics []string
	var examples []CodeExample
	if strings.Contains(contentType, "html") || strings.Contains(strings.ToLower(raw[:min(len(raw), 512)]), "<html") || strings.Contains(strings.ToLower(raw[:min(len(raw), 512)]), "<body") {
		text, topics, examples = cleanStructuredHTML(raw, rawURL, maxChars)
	} else {
		text = strings.TrimSpace(reSpaces.ReplaceAllString(raw, " "))
		if len([]rune(text)) > maxChars {
			runes := []rune(text)
			text = string(runes[:maxChars]) + "…"
		}
	}

	return PageContent{
		URL:      resp.Request.URL.String(),
		Title:    title,
		Text:     text,
		Topics:   topics,
		Examples: examples,
	}, nil
}

func buildMediaWikiAPIURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	isFandom := strings.HasSuffix(host, ".fandom.com") || host == "fandom.com"
	isWiki := strings.HasSuffix(host, ".wikipedia.org") || strings.HasSuffix(host, ".wiktionary.org")
	if !isFandom && !isWiki {
		return ""
	}

	escPath := u.EscapedPath()
	idx := strings.Index(escPath, "/wiki/")
	if idx == -1 {
		return ""
	}
	prefix := strings.TrimSuffix(escPath[:idx], "/")
	pageRaw := strings.TrimPrefix(escPath[idx:], "/wiki/")
	pageTitle, err := url.PathUnescape(pageRaw)
	if err != nil || strings.TrimSpace(pageTitle) == "" {
		return ""
	}

	apiBase := prefix
	if isWiki && apiBase == "" {
		apiBase = "/w"
	}
	return fmt.Sprintf("https://%s%s/api.php?action=parse&page=%s&prop=text&format=json&formatversion=2&redirects=1",
		u.Host, apiBase, url.QueryEscape(pageTitle))
}

func tryMediaWikiAPI(ctx context.Context, client *http.Client, originalURL string, maxChars int) (PageContent, bool) {
	apiURL := buildMediaWikiAPIURL(originalURL)
	if apiURL == "" {
		return PageContent{}, false
	}
	if err := validatePublicURL(ctx, apiURL); err != nil {
		return PageContent{}, false
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return PageContent{}, false
	}
	req.Header.Set("User-Agent", browserUserAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", acceptLangES)

	resp, err := client.Do(req)
	if err != nil {
		return PageContent{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return PageContent{}, false
	}

	var payload struct {
		Parse struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"parse"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(&payload); err != nil {
		return PageContent{}, false
	}
	if strings.TrimSpace(payload.Parse.Text) == "" {
		return PageContent{}, false
	}

	text, topics, examples := cleanStructuredHTML(payload.Parse.Text, originalURL, maxChars)
	return PageContent{
		URL:      originalURL,
		Title:    strings.TrimSpace(payload.Parse.Title),
		Text:     text,
		Topics:   topics,
		Examples: examples,
	}, true
}

// FormatResultsForPrompt formatea resultados de búsqueda para inyectar contexto conciso al modelo.
func FormatResultsForPrompt(query string, results []Result) string {
	if len(results) == 0 {
		return fmt.Sprintf("Búsqueda web para %q: no se encontraron resultados.", query)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Resultados de búsqueda web para %q:\n", query)
	for i, r := range results {
		fmt.Fprintf(&b, "%d. %s\n   URL: %s\n", i+1, r.Title, r.URL)
		if r.Snippet != "" {
			fmt.Fprintf(&b, "   Resumen: %s\n", r.Snippet)
		}
	}
	b.WriteString("\nUsa únicamente estos datos para responder con precisión y cita la fuente si corresponde.")
	return b.String()
}

// FormatPageForPrompt formatea el texto extraído de una URL con índice de temas y catálogo de ejemplos.
func FormatPageForPrompt(page PageContent) string {
	return FormatPageForPromptBudget(page, 0)
}

// FormatPageForPromptBudget formatea la URL extraída ajustándose a maxTotalChars (en runas) si es > 0,
// priorizando siempre el índice de temas y ejemplos compactos para que quepan en n_ctx.
func FormatPageForPromptBudget(page PageContent, maxTotalChars int) string {
	return FormatPageForPromptBudgetWithInstructions(page, maxTotalChars, "")
}

// FormatPageForPromptBudgetWithInstructions permite sobreescribir el bloque final de instrucciones
// desde la configuración (.env) sin dejar prompts fijos en el código.
func FormatPageForPromptBudgetWithInstructions(page PageContent, maxTotalChars int, customInstructions string) string {
	var head strings.Builder
	fmt.Fprintf(&head, "=== FUENTE FIABLE DE CONOCIMIENTO ===\nURL: %s", page.URL)
	if page.Title != "" {
		fmt.Fprintf(&head, "\nTítulo: %s", page.Title)
	}
	head.WriteString("\n\n")

	var topicsBlock strings.Builder
	if len(page.Topics) > 0 {
		topicsBlock.WriteString("--- TEMAS Y SECCIONES ABORDADAS EN ESTA FUENTE ---\n")
		for i, t := range page.Topics {
			fmt.Fprintf(&topicsBlock, "%d. %s\n", i+1, t)
		}
		topicsBlock.WriteString("\n")
	}

	instructions := strings.TrimSpace(customInstructions)
	if instructions == "" {
		instructions = "INSTRUCCIONES PARA RESPONDER CON EXACTITUD:" +
			"\n1. Si el usuario pregunta qué temas aborda la página, enumera de forma ordenada los temas listados arriba." +
			"\n2. Si el usuario pide citar los ejemplos encontrados en cada tema, reproduce con fidelidad los bloques de código exactos indicando su número de ejemplo y sección." +
			"\n3. Si el usuario indica guardar un ejemplo, sugiérele el comando para guardarlo citando esta URL de procedencia (ej: /web guardar <#ejemplo> o /guardar archivo sandbox/<nombre>)." +
			"\n4. Basa todas tus explicaciones estrictamente en esta fuente fiable."
	}
	instructions = "\n\n" + instructions

	// Sin tope explícito: comportamiento completo.
	if maxTotalChars <= 0 {
		var b strings.Builder
		b.WriteString(head.String())
		b.WriteString(topicsBlock.String())
		if len(page.Examples) > 0 {
			b.WriteString("--- CATÁLOGO DE EJEMPLOS DE CÓDIGO EXTRAÍDOS ---\n")
			for _, ex := range page.Examples {
				fmt.Fprintf(&b, "[Ejemplo %d] Sección: %s (lenguaje: %s)\n```%s\n%s\n```\n\n", ex.Index, ex.Section, ex.Lang, ex.Lang, ex.Code)
			}
		}
		b.WriteString("--- CONTENIDO ESTRUCTURADO ---\n")
		b.WriteString(page.Text)
		b.WriteString(instructions)
		return b.String()
	}

	trimRunes := func(s string, limit int) string {
		if limit <= 0 {
			return ""
		}
		r := []rune(s)
		if len(r) <= limit {
			return s
		}
		if limit <= 1 {
			return "…"
		}
		return string(r[:limit-1]) + "…"
	}

	headStr := head.String()
	topicsStr := topicsBlock.String()
	fixedRunes := len([]rune(headStr)) + len([]rune(instructions)) + 64
	remRunes := maxTotalChars - fixedRunes
	if remRunes < 400 {
		remRunes = 400
	}

	// Reservar temas completos salvo que sean desproporcionados (>45% del presupuesto).
	topicsMax := (remRunes * 45) / 100
	if len([]rune(topicsStr)) > topicsMax {
		topicsStr = trimRunes(topicsStr, topicsMax) + "\n"
	}
	remRunes -= len([]rune(topicsStr))
	if remRunes < 200 {
		remRunes = 200
	}

	var exBlock strings.Builder
	if len(page.Examples) > 0 {
		exBudget := (remRunes * 45) / 100
		if strings.TrimSpace(page.Text) == "" {
			exBudget = remRunes
		}
		exHeader := "--- CATÁLOGO DE EJEMPLOS DE CÓDIGO EXTRAÍDOS ---\n"
		if exBudget > len([]rune(exHeader))+80 {
			exBlock.WriteString(exHeader)
			usedEx := len([]rune(exHeader))
			omitted := 0
			for _, ex := range page.Examples {
				entry := fmt.Sprintf("[Ejemplo %d] Sección: %s (lenguaje: %s)\n```%s\n%s\n```\n\n", ex.Index, ex.Section, ex.Lang, ex.Lang, ex.Code)
				entryRunes := len([]rune(entry))
				if usedEx+entryRunes > exBudget {
					omitted++
					continue
				}
				exBlock.WriteString(entry)
				usedEx += entryRunes
			}
			if omitted > 0 {
				fmt.Fprintf(&exBlock, "(+%d ejemplos adicionales disponibles con /web ejemplos o /web guardar <#>)\n\n", omitted)
			}
		} else {
			fmt.Fprintf(&exBlock, "(%d ejemplos disponibles con /web ejemplos o /web guardar <#>)\n\n", len(page.Examples))
		}
	}
	exStr := exBlock.String()
	remForText := remRunes - len([]rune(exStr))

	var b strings.Builder
	b.WriteString(headStr)
	b.WriteString(topicsStr)
	b.WriteString(exStr)
	if remForText > 80 && strings.TrimSpace(page.Text) != "" {
		b.WriteString("--- CONTENIDO ESTRUCTURADO ---\n")
		b.WriteString(trimRunes(page.Text, remForText-40))
	}
	b.WriteString(instructions)
	return b.String()
}

func unwrapDDGURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if strings.Contains(u.Host, "duckduckgo.com") {
		if target := u.Query().Get("uddg"); target != "" {
			return target
		}
	}
	return u.String()
}

func isSafePublicHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

func validatePublicURL(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("URL inválida")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("solo se permiten URLs http:// o https://")
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return errors.New("la URL no tiene un dominio válido")
	}
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") {
		return errors.New("por seguridad no se permiten direcciones locales")
	}

	if ip := net.ParseIP(host); ip != nil {
		if isDisallowedIP(ip) {
			return errors.New("por seguridad no se permiten direcciones IP privadas o locales")
		}
		return nil
	}

	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("no se pudo resolver el dominio %s: %w", host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("el dominio %s no devolvió direcciones IP", host)
	}
	for _, ipAddr := range ips {
		if isDisallowedIP(ipAddr.IP) {
			return errors.New("por seguridad no se permiten direcciones IP privadas o locales")
		}
	}
	return nil
}

func isDisallowedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		// Bloquear carrier-grade NAT 100.64.0.0/10
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
	}
	return false
}

func cleanStructuredHTML(raw, rawURL string, maxChars int) (textOut string, topics []string, examples []CodeExample) {
	if maxChars <= 0 {
		maxChars = 8000
	}
	s := reComment.ReplaceAllString(raw, " ")
	s = reScript.ReplaceAllString(s, " ")
	s = reStyle.ReplaceAllString(s, " ")
	s = reNoScript.ReplaceAllString(s, " ")
	s = reSvg.ReplaceAllString(s, " ")
	s = reNavNoise.ReplaceAllString(s, " ")

	currentSection := "Introducción y visión general"
	var codePlaceholders []string
	var outParts []string
	lastIdx := 0

	matches := reHeadOrPre.FindAllStringSubmatchIndex(s, -1)
	for _, loc := range matches {
		outParts = append(outParts, s[lastIdx:loc[0]])

		// Heading <h[1-6]>
		if loc[2] != -1 && loc[4] != -1 {
			titleHTML := s[loc[4]:loc[5]]
			title := strings.TrimSpace(cleanText(titleHTML))
			if title != "" && !isGenericSection(title) {
				currentSection = title
				found := false
				for _, t := range topics {
					if strings.EqualFold(t, title) {
						found = true
						break
					}
				}
				if !found {
					topics = append(topics, title)
				}
				outParts = append(outParts, fmt.Sprintf("\n\n## %s\n", title))
			}
		} else if loc[6] != -1 && loc[8] != -1 {
			// Pre code block
			attrs := s[loc[6]:loc[7]]
			codeHTML := s[loc[8]:loc[9]]
			cleanCode := html.UnescapeString(reTags.ReplaceAllString(codeHTML, ""))
			cleanCode = strings.TrimSpace(cleanCode)
			if len(cleanCode) >= 5 {
				lang := detectLanguage(cleanCode, attrs, rawURL)
				exIndex := len(examples) + 1
				examples = append(examples, CodeExample{
					Index:   exIndex,
					Section: currentSection,
					Code:    cleanCode,
					Lang:    lang,
				})
				placeholder := fmt.Sprintf("___GOLLAMA_CODE_EX_%d___", exIndex)
				outParts = append(outParts, fmt.Sprintf("\n\n%s\n\n", placeholder))
				codePlaceholders = append(codePlaceholders, fmt.Sprintf("\n```%s\n%s\n```\n", lang, cleanCode))
			}
		}
		lastIdx = loc[1]
	}
	outParts = append(outParts, s[lastIdx:])
	body := strings.Join(outParts, "")

	body = reParagraph.ReplaceAllString(body, "\n\n")
	body = reBreak.ReplaceAllString(body, "\n")
	body = reList.ReplaceAllString(body, "\n• ")
	body = reBlockquote.ReplaceAllString(body, "\n> ")
	body = reTags.ReplaceAllString(body, " ")
	body = html.UnescapeString(body)

	lines := strings.Split(body, "\n")
	var cleanedLines []string
	for _, l := range lines {
		trimmed := strings.TrimSpace(reHorizSpaces.ReplaceAllString(l, " "))
		if trimmed != "" {
			cleanedLines = append(cleanedLines, trimmed)
		} else if len(cleanedLines) > 0 && cleanedLines[len(cleanedLines)-1] != "" {
			cleanedLines = append(cleanedLines, "")
		}
	}
	finalBody := strings.Join(cleanedLines, "\n")

	for i, ph := range codePlaceholders {
		token := fmt.Sprintf("___GOLLAMA_CODE_EX_%d___", i+1)
		finalBody = strings.Replace(finalBody, token, ph, 1)
	}

	if len([]rune(finalBody)) > maxChars {
		runes := []rune(finalBody)
		finalBody = string(runes[:maxChars]) + "…"
	}

	return finalBody, topics, examples
}

func detectLanguage(code, hint, pageURL string) string {
	hint = strings.ToLower(hint)
	pageURL = strings.ToLower(pageURL)
	for _, l := range []string{"python", "py", "lua", "golang", "go", "javascript", "js", "typescript", "ts", "bash", "sh", "sql", "rust", "c", "cpp"} {
		if strings.Contains(hint, l) {
			switch l {
			case "py":
				return "python"
			case "golang":
				return "go"
			case "js":
				return "javascript"
			case "ts":
				return "typescript"
			case "sh":
				return "bash"
			default:
				return l
			}
		}
	}
	for _, l := range []string{"python", "lua", "golang", "go", "rust", "javascript", "typescript"} {
		if strings.Contains(pageURL, "/"+l) || strings.Contains(pageURL, "_("+l) {
			if l == "golang" {
				return "go"
			}
			return l
		}
	}
	if strings.Contains(code, "def ") || strings.Contains(code, "import ") || strings.Contains(code, "print(") || strings.Contains(code, "__init__") {
		return "python"
	}
	if strings.Contains(code, "local ") || strings.Contains(code, "function(") || strings.Contains(code, "pcall(") || strings.Contains(code, "then\n") {
		return "lua"
	}
	if strings.Contains(code, "package ") || strings.Contains(code, "func ") || strings.Contains(code, "fmt.Print") {
		return "go"
	}
	if strings.Contains(code, "const ") || strings.Contains(code, "let ") || strings.Contains(code, "console.log") {
		return "javascript"
	}
	return "txt"
}

func isGenericSection(title string) bool {
	lower := strings.ToLower(title)
	for _, g := range []string{"referencias", "enlaces externos", "véase también", "bibliografía", "notas", "editar", "navigation", "contents"} {
		if lower == g || strings.HasPrefix(lower, g) {
			return true
		}
	}
	return false
}

func cleanHTML(raw string) string {
	text, _, _ := cleanStructuredHTML(raw, "", 8000)
	return text
}

func cleanText(raw string) string {
	s := reTags.ReplaceAllString(raw, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}
