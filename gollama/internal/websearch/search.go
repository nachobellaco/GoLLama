package websearch

import (
	"context"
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
	maxBodyBytes     = 1 << 20 // 1 MB
	maxRedirects     = 3
	defaultMaxChars  = 4000
	browserUserAgent = "Mozilla/5.0 (compatible; GoLlama/1.0; +https://github.com/nachobellaco/GoLLama)"
)

// Result representa un resultado individual de búsqueda web.
type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// PageContent contiene el texto limpio extraído de una página web específica.
type PageContent struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

var (
	reScript   = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	reStyle    = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	reNoScript = regexp.MustCompile(`(?is)<noscript\b[^>]*>.*?</noscript>`)
	reSvg      = regexp.MustCompile(`(?is)<svg\b[^>]*>.*?</svg>`)
	reComment  = regexp.MustCompile(`(?s)<!--.*?-->`)
	reTitle    = regexp.MustCompile(`(?is)<title\b[^>]*>(.*?)</title>`)
	reTags     = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpaces   = regexp.MustCompile(`\s+`)

	reDDGLink    = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	reDDGSnippet = regexp.MustCompile(`(?is)<(?:a|div)[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</(?:a|div)>`)
)

// Search consulta DuckDuckGo HTML (sin API key ni dependencias externas) y devuelve resultados limpios.
func Search(ctx context.Context, query string, maxResults int) ([]Result, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("la consulta de búsqueda no puede estar vacía")
	}
	if maxResults <= 0 || maxResults > 10 {
		maxResults = 5
	}

	endpoint := "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(query)
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	client := &http.Client{Timeout: defaultTimeout}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browserUserAgent)
	req.Header.Set("Accept-Language", "es-ES,es;q=0.9,en;q=0.7")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("error consultando buscador web: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("el buscador respondió estado %d", resp.StatusCode)
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, err
	}
	body := string(rawBytes)

	linkMatches := reDDGLink.FindAllStringSubmatchIndex(body, maxResults*2)
	results := make([]Result, 0, maxResults)

	for i, m := range linkMatches {
		if len(results) >= maxResults {
			break
		}
		rawHref := html.UnescapeString(body[m[2]:m[3]])
		title := cleanText(body[m[4]:m[5]])
		targetURL := unwrapDDGURL(rawHref)
		if !isSafePublicHTTPURL(targetURL) || title == "" {
			continue
		}

		snippet := ""
		segEnd := len(body)
		if i+1 < len(linkMatches) {
			segEnd = linkMatches[i+1][0]
		}
		segment := body[m[1]:segEnd]
		if sm := reDDGSnippet.FindStringSubmatch(segment); len(sm) >= 2 {
			snippet = cleanText(sm[1])
		}

		results = append(results, Result{
			Title:   title,
			URL:     targetURL,
			Snippet: snippet,
		})
	}

	return results, nil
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
	if maxChars <= 0 || maxChars > 12000 {
		maxChars = defaultMaxChars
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

	title := ""
	if tm := reTitle.FindStringSubmatch(raw); len(tm) >= 2 {
		title = cleanText(tm[1])
	}

	text := raw
	if strings.Contains(contentType, "html") || strings.Contains(strings.ToLower(raw[:min(len(raw), 512)]), "<html") || strings.Contains(strings.ToLower(raw[:min(len(raw), 512)]), "<body") {
		text = cleanHTML(raw)
	} else {
		text = strings.TrimSpace(reSpaces.ReplaceAllString(raw, " "))
	}

	if len([]rune(text)) > maxChars {
		runes := []rune(text)
		text = string(runes[:maxChars]) + "…"
	}

	return PageContent{
		URL:   resp.Request.URL.String(),
		Title: title,
		Text:  text,
	}, nil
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

// FormatPageForPrompt formatea el texto extraído de una URL para el modelo.
func FormatPageForPrompt(page PageContent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Contenido extraído de %s", page.URL)
	if page.Title != "" {
		fmt.Fprintf(&b, " (%s)", page.Title)
	}
	b.WriteString(":\n\n")
	b.WriteString(page.Text)
	b.WriteString("\n\nResponde basándote en el contenido anterior sin inventar información que no aparezca.")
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

func cleanHTML(raw string) string {
	s := reComment.ReplaceAllString(raw, " ")
	s = reScript.ReplaceAllString(s, " ")
	s = reStyle.ReplaceAllString(s, " ")
	s = reNoScript.ReplaceAllString(s, " ")
	s = reSvg.ReplaceAllString(s, " ")
	s = reTags.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

func cleanText(raw string) string {
	s := reTags.ReplaceAllString(raw, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}
