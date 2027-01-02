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

func (m *grepModule) ID() string    { return "archivos_locales" }
func (m *grepModule) Title() string { return "Herramientas de Archivos Locales (fuera del sandbox)" }
func (m *grepModule) Group() string { return "WEB Y ARCHIVOS" }
func (m *grepModule) Description() string {
	return "Motor unificado en internal/filesearch/: búsqueda de texto/archivos, comparador diff/SHA-256, lectura e inspección (F3 #5)."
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
		{
			Group:   m.Group(),
			Syntax:  "/comparar <archivoA> <archivoB>",
			Example: "/comparar .env .env.example",
			Summary: "compara dos archivos con SHA-256 y diff unificado (alias: /diff, /cmp)",
		},
		{
			Group:   m.Group(),
			Syntax:  "/archivo_info <ruta>",
			Example: "/archivo_info ./go.mod",
			Summary: "muestra tamaño, fecha, líneas, tipo (texto/binario) y SHA-256 (alias: /stat, /info_archivo)",
		},
		{
			Group:   m.Group(),
			Syntax:  "/listar_dir [carpeta]",
			Example: "/listar_dir internal/filesearch",
			Summary: "lista archivos y carpetas locales fuera del sandbox (alias: /dir)",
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

	case p == "/comparar" || p == "/diff" || p == "/cmp":
		host.Log("system", "Uso: /comparar <archivoA> <archivoB>  (ej: /diff a.txt b.txt · admite comillas)")
		return true, nil

	case strings.HasPrefix(p, "/comparar ") || strings.HasPrefix(p, "/diff ") || strings.HasPrefix(p, "/cmp "):
		raw := p[strings.IndexByte(p, ' ')+1:]
		pathA, pathB, err := filesearch.ParseTwoPaths(raw)
		if err != nil {
			host.Log("warn", "Uso: /comparar <archivoA> <archivoB>  (usa comillas si hay espacios).")
			return true, nil
		}
		if !host.RunAsync("Comparando archivos...", func(_ context.Context) {
			res, cmpErr := filesearch.CompareFiles(pathA, pathB, filesearch.DefaultDiffOptions())
			if cmpErr != nil {
				host.Log("error", fmt.Sprintf("Error comparando archivos: %v", cmpErr))
				return
			}
			host.LogEvent("FILE_DIFF", fmt.Sprintf("a=%s b=%s eq=%v bin=%v +%d -%d", res.PathA, res.PathB, res.Identical, res.Binary, res.Added, res.Removed))
			host.Log("ok", formatDiffReport(res))
		}) {
			host.Log("warn", "Espera a que termine la operación actual antes de comparar.")
		}
		return true, nil

	case p == "/archivo_info" || p == "/stat" || p == "/info_archivo":
		host.Log("system", "Uso: /archivo_info <ruta>  (ej: /stat ./go.mod)")
		return true, nil

	case strings.HasPrefix(p, "/archivo_info ") || strings.HasPrefix(p, "/stat ") || strings.HasPrefix(p, "/info_archivo "):
		raw := p[strings.IndexByte(p, ' ')+1:]
		target, _ := filesearch.ParsePathAndInstruction(raw)
		if target == "" {
			host.Log("warn", "Indica una ruta válida. Ej: /archivo_info ./go.mod")
			return true, nil
		}
		info, err := filesearch.InspectFile(target)
		if err != nil {
			host.Log("error", fmt.Sprintf("No se pudo inspeccionar %s: %v", target, err))
			return true, nil
		}
		host.LogEvent("FILE_STAT", fmt.Sprintf("path=%s size=%d dir=%v bin=%v", info.Name, info.Size, info.IsDir, info.IsBinary))
		if info.IsDir {
			host.Log("ok", fmt.Sprintf("Carpeta: %s\n  · Modificada: %s", info.Path, info.ModTime.Format("2006-01-02 15:04:05")))
			return true, nil
		}
		kind := "texto"
		linesStr := fmt.Sprintf("%d", info.Lines)
		if info.IsBinary {
			kind = "binario"
			linesStr = "n/a"
		}
		hashNote := ""
		if info.TruncatedHash {
			hashNote = " (primeros 16 MB)"
		}
		host.Log("ok", fmt.Sprintf("Archivo: %s\n  · Tamaño:     %d bytes\n  · Tipo:       %s\n  · Líneas:     %s\n  · Modificado: %s\n  · SHA-256:    %s%s",
			info.Path, info.Size, kind, linesStr, info.ModTime.Format("2006-01-02 15:04:05"), info.SHA256, hashNote))
		return true, nil

	case p == "/listar_dir" || p == "/dir" || strings.HasPrefix(p, "/listar_dir ") || strings.HasPrefix(p, "/dir "):
		dir := "."
		if idx := strings.IndexByte(p, ' '); idx != -1 {
			cand, _ := filesearch.ParsePathAndInstruction(p[idx+1:])
			if cand != "" {
				dir = resolveSearchDir(hub, cand)
			}
		}
		entries, truncated, err := filesearch.ListDirectory(dir, filesearch.DefaultMaxListEntries)
		if err != nil {
			host.Log("error", fmt.Sprintf("No se pudo listar %s: %v", dir, err))
			return true, nil
		}
		if len(entries) == 0 {
			host.Log("system", fmt.Sprintf("La carpeta %s está vacía.", dir))
			return true, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Contenido de %s (%d", dir, len(entries))
		if truncated {
			fmt.Fprintf(&b, "+, limitado a %d", filesearch.DefaultMaxListEntries)
		}
		b.WriteString("):")
		for _, e := range entries {
			if e.IsDir {
				fmt.Fprintf(&b, "\n  [DIR] %s/", e.Name)
			} else {
				fmt.Fprintf(&b, "\n  ·     %s (%d bytes)", e.Name, e.Size)
			}
		}
		host.Log("ok", b.String())
		return true, nil
	}
	return false, nil
}

type localGrepArgs struct {
	Query string `json:"consulta"`
	Dir   string `json:"carpeta"`
}

type compareFilesArgs struct {
	PathA string `json:"archivo_a"`
	PathB string `json:"archivo_b"`
}

func (m *grepModule) ExecuteToolCall(ctx context.Context, host core.UIHost, hub *core.Hub, call llama.ToolCall) (bool, string, error) {
	switch call.Function.Name {
	case "buscar_en_archivos":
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

	case "comparar_archivos":
		var args compareFilesArgs
		if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil || strings.TrimSpace(args.PathA) == "" || strings.TrimSpace(args.PathB) == "" {
			return true, "Argumentos inválidos para comparar_archivos (se requieren 'archivo_a' y 'archivo_b').", nil
		}
		opts := filesearch.DefaultDiffOptions()
		opts.MaxOutputLines = 120
		res, err := filesearch.CompareFiles(args.PathA, args.PathB, opts)
		if err != nil {
			return true, fmt.Sprintf("Error comparando archivos: %v", err), nil
		}
		host.Log("system", fmt.Sprintf("[herramienta comparar_archivos: %s vs %s · +%d/-%d]", res.PathA, res.PathB, res.Added, res.Removed))
		return true, formatDiffReport(res), nil
	}
	return false, "", nil
}

func formatDiffReport(res filesearch.DiffResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Comparación: %s vs %s\n", res.PathA, res.PathB)
	fmt.Fprintf(&b, "  · Tamaños: %d vs %d bytes", res.SizeA, res.SizeB)
	if !res.Binary {
		fmt.Fprintf(&b, " · Líneas: %d vs %d", res.TotalLinesA, res.TotalLinesB)
	}
	b.WriteByte('\n')
	if res.HashA != "" && res.HashB != "" {
		shortA, shortB := res.HashA, res.HashB
		if len(shortA) > 12 {
			shortA = shortA[:12]
		}
		if len(shortB) > 12 {
			shortB = shortB[:12]
		}
		fmt.Fprintf(&b, "  · SHA-256: %s vs %s\n", shortA, shortB)
	}
	if res.Identical {
		b.WriteString("  · Resultado: IDÉNTICOS\n")
		if res.Note != "" {
			fmt.Fprintf(&b, "  · Nota: %s", res.Note)
		}
		return strings.TrimRight(b.String(), "\n")
	}
	if res.Note != "" {
		fmt.Fprintf(&b, "  · Nota: %s\n", res.Note)
	}
	if res.Unified != "" {
		fmt.Fprintf(&b, "  · Cambios: +%d líneas agregadas / -%d líneas eliminadas\n\n%s", res.Added, res.Removed, res.Unified)
	}
	return strings.TrimRight(b.String(), "\n")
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
