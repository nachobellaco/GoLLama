package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/filesearch"
	"github.com/usuario/gollama/internal/llama"
)

type grepModule struct{}

func (m *grepModule) ID() string    { return "buscador_local" }
func (m *grepModule) Title() string { return "Buscador Local de Archivos y Texto" }
func (m *grepModule) Group() string { return "WEB Y ARCHIVOS" }
func (m *grepModule) Description() string {
	return "Motor en internal/filesearch/search.go: búsqueda rápida por nombre (/buscar_archivo) o texto (/buscar_local), activable en F3 (#5)."
}

func (m *grepModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/buscar_local <texto> [carpeta]",
			Example: "/buscar_local HandleCommand internal/tools",
			Summary: "busca texto dentro de archivos locales (alias: /grep, /encontrar)",
		},
		{
			Group:   m.Group(),
			Syntax:  "/buscar_archivo <nombre> [carpeta]",
			Example: "/buscar_archivo .lua sandbox",
			Summary: "localiza archivos por nombre o patrón glob (alias: /find)",
		},
	}
}

func (m *grepModule) LLMTools() []llama.Tool {
	return llama.FileSearchTools()
}

func (m *grepModule) HandleCommand(_ context.Context, host core.UIHost, hub *core.Hub, prompt string) (bool, error) {
	p := strings.TrimSpace(prompt)
	switch {
	case p == "/buscar_local" || p == "/grep" || p == "/encontrar":
		host.Log("system", "Uso: /buscar_local <texto> [carpeta]  (ej: /grep HandleCommand internal/tools · alias: /encontrar)")
		return true, nil

	case strings.HasPrefix(p, "/buscar_local ") || strings.HasPrefix(p, "/grep ") || strings.HasPrefix(p, "/encontrar "):
		raw := p[strings.IndexByte(p, ' ')+1:]
		query, dir := parseSearchQueryAndDir(hub, raw)
		if query == "" {
			host.Log("warn", "Indica el texto a buscar. Ej: /buscar_local main.go .")
			return true, nil
		}
		if !host.RunAsync("Buscando en archivos...", func(workCtx context.Context) {
			matches, truncated, err := filesearch.SearchText(workCtx, dir, query, filesearch.DefaultMaxMatches, filesearch.DefaultOptions())
			if err != nil {
				host.Log("error", fmt.Sprintf("Error buscando en %s: %v", dir, err))
				return
			}
			host.LogEvent("LOCAL_GREP", fmt.Sprintf("dir=%s q=%q hits=%d trunc=%v", dir, truncateOneLine(query, 40), len(matches), truncated))
			if len(matches) == 0 {
				host.Log("system", fmt.Sprintf("Sin coincidencias para %q en %s.", query, dir))
				return
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Coincidencias para %q en %s (%d", query, dir, len(matches))
			if truncated {
				fmt.Fprintf(&b, "+, limitado a %d", filesearch.DefaultMaxMatches)
			}
			b.WriteString("):")
			for _, hit := range matches {
				fmt.Fprintf(&b, "\n  %s:%d  %s", hit.RelPath, hit.Line, hit.Text)
			}
			host.Log("ok", b.String())
		}) {
			host.Log("warn", "Espera a que termine la operación actual antes de buscar.")
		}
		return true, nil

	case p == "/buscar_archivo" || p == "/find":
		host.Log("system", "Uso: /buscar_archivo <nombre|patrón> [carpeta]  (ej: /find *.go internal/tools)")
		return true, nil

	case strings.HasPrefix(p, "/buscar_archivo ") || strings.HasPrefix(p, "/find "):
		raw := p[strings.IndexByte(p, ' ')+1:]
		pattern, dir := parseSearchQueryAndDir(hub, raw)
		if pattern == "" {
			host.Log("warn", "Indica un nombre o patrón. Ej: /find *.lua sandbox")
			return true, nil
		}
		if !host.RunAsync("Buscando archivos...", func(workCtx context.Context) {
			found, truncated, err := filesearch.FindFiles(workCtx, dir, pattern, filesearch.DefaultMaxFilesFound, filesearch.DefaultOptions())
			if err != nil {
				host.Log("error", fmt.Sprintf("Error buscando archivos en %s: %v", dir, err))
				return
			}
			host.LogEvent("LOCAL_FIND", fmt.Sprintf("dir=%s pat=%q hits=%d trunc=%v", dir, truncateOneLine(pattern, 40), len(found), truncated))
			if len(found) == 0 {
				host.Log("system", fmt.Sprintf("No se encontraron archivos que coincidan con %q en %s.", pattern, dir))
				return
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Archivos encontrados para %q en %s (%d", pattern, dir, len(found))
			if truncated {
				fmt.Fprintf(&b, "+, limitado a %d", filesearch.DefaultMaxFilesFound)
			}
			b.WriteString("):")
			for _, f := range found {
				fmt.Fprintf(&b, "\n  · %s (%d bytes)", f.RelPath, f.Size)
			}
			host.Log("ok", b.String())
		}) {
			host.Log("warn", "Espera a que termine la operación actual antes de buscar.")
		}
		return true, nil
	}
	return false, nil
}

type localGrepArgs struct {
	Query string `json:"consulta"`
	Dir   string `json:"carpeta"`
}

func (m *grepModule) ExecuteToolCall(ctx context.Context, host core.UIHost, hub *core.Hub, call llama.ToolCall) (bool, string, error) {
	if call.Function.Name != "buscar_en_archivos" {
		return false, "", nil
	}
	var args localGrepArgs
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil || strings.TrimSpace(args.Query) == "" {
		return true, "Argumentos inválidos para buscar_en_archivos (se requiere 'consulta').", nil
	}
	dir := resolveSearchDir(hub, args.Dir)
	matches, truncated, err := filesearch.SearchText(ctx, dir, args.Query, 20, filesearch.DefaultOptions())
	if err != nil {
		return true, fmt.Sprintf("Error buscando en %s: %v", dir, err), nil
	}
	host.Log("system", fmt.Sprintf("[herramienta buscar_en_archivos: %q en %s · %d res.]", args.Query, dir, len(matches)))
	if len(matches) == 0 {
		return true, fmt.Sprintf("Sin coincidencias para %q en %s.", args.Query, dir), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Resultados para %q en %s:\n", args.Query, dir)
	for _, hit := range matches {
		fmt.Fprintf(&b, "%s:%d: %s\n", hit.RelPath, hit.Line, hit.Text)
	}
	if truncated {
		b.WriteString("(lista truncada a 20 resultados)")
	}
	return true, b.String(), nil
}

func parseSearchQueryAndDir(hub *core.Hub, raw string) (query string, dir string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "."
	}
	// Soporta texto entre comillas: /grep "mi texto" carpeta
	if s[0] == '"' || s[0] == '\'' {
		quote := s[0]
		end := strings.IndexByte(s[1:], quote)
		if end >= 0 {
			q := strings.TrimSpace(s[1 : end+1])
			rest := strings.TrimSpace(s[end+2:])
			return q, resolveSearchDir(hub, rest)
		}
	}
	parts := strings.Fields(s)
	if len(parts) == 1 {
		return parts[0], "."
	}
	last := parts[len(parts)-1]
	candidate := resolveSearchDirCandidate(hub, last)
	if info, err := os.Stat(candidate); err == nil && info.IsDir() {
		return strings.Join(parts[:len(parts)-1], " "), candidate
	}
	return s, "."
}

func resolveSearchDirCandidate(hub *core.Hub, raw string) string {
	dir := expandHomePath(strings.TrimSpace(raw))
	if strings.EqualFold(dir, "sandbox") && hub != nil && hub.Config != nil && strings.TrimSpace(hub.Config.SandboxDir) != "" {
		return hub.Config.SandboxDir
	}
	return dir
}

func resolveSearchDir(hub *core.Hub, raw string) string {
	dir := strings.TrimSpace(raw)
	if dir == "" {
		return "."
	}
	return resolveSearchDirCandidate(hub, dir)
}
