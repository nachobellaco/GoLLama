package filesearch

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultMaxFileBytes limita el tamaño máximo leído por archivo para búsquedas de texto.
	DefaultMaxFileBytes = 512 * 1024
	// DefaultMaxMatches limita el número de coincidencias devueltas por defecto.
	DefaultMaxMatches = 40
	// DefaultMaxFilesFound limita el número de archivos devueltos al buscar por nombre.
	DefaultMaxFilesFound = 50
	// DefaultMaxLineRunes recorta cada línea de resultado para no inflar el contexto.
	DefaultMaxLineRunes = 160
)

// Hit representa una coincidencia literal de texto dentro de un archivo local.
type Hit struct {
	RelPath string
	Line    int
	Text    string
}

// FoundFile representa un archivo localizado por nombre o patrón glob.
type FoundFile struct {
	RelPath string
	Size    int64
}

// Options configura filtros y límites del motor de búsqueda local.
// Dejar los valores en 0 usa los valores por defecto seguros.
type Options struct {
	MaxFileBytes int64
	MaxLineRunes int
	SkippedDirs  map[string]bool
	SkipHidden   bool
}

// DefaultSkippedDirs devuelve una copia nueva de las carpetas omitidas por defecto.
func DefaultSkippedDirs() map[string]bool {
	return map[string]bool{
		".git":         true,
		"node_modules": true,
		"dist":         true,
		"build":        true,
		".venv":        true,
		"venv":         true,
		"__pycache__":  true,
		"vendor":       true,
		".cache":       true,
	}
}

// DefaultOptions devuelve la configuración base para búsquedas locales rápidas y seguras.
func DefaultOptions() Options {
	return Options{
		MaxFileBytes: DefaultMaxFileBytes,
		MaxLineRunes: DefaultMaxLineRunes,
		SkippedDirs:  DefaultSkippedDirs(),
		SkipHidden:   true,
	}
}

func normalizeOptions(opts Options) Options {
	if opts.MaxFileBytes <= 0 {
		opts.MaxFileBytes = DefaultMaxFileBytes
	}
	if opts.MaxLineRunes <= 0 {
		opts.MaxLineRunes = DefaultMaxLineRunes
	}
	if opts.SkippedDirs == nil {
		opts.SkippedDirs = DefaultSkippedDirs()
	}
	return opts
}

// SearchText busca un texto literal (sin distinguir mayúsculas) dentro de los archivos
// de texto bajo rootDir, omitiendo binarios y carpetas pesadas.
func SearchText(ctx context.Context, rootDir, query string, maxHits int, opts Options) ([]Hit, bool, error) {
	opts = normalizeOptions(opts)
	if maxHits <= 0 {
		maxHits = DefaultMaxMatches
	}
	cleanRoot := filepath.Clean(rootDir)
	info, err := os.Stat(cleanRoot)
	if err != nil {
		return nil, false, err
	}
	if !info.IsDir() {
		return nil, false, fmt.Errorf("%q no es una carpeta", cleanRoot)
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil, false, nil
	}

	var hits []Hit
	truncated := false
	err = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			name := d.Name()
			if path != cleanRoot && (opts.SkippedDirs[name] || (opts.SkipHidden && strings.HasPrefix(name, "."))) {
				return filepath.SkipDir
			}
			return nil
		}
		if len(hits) >= maxHits {
			truncated = true
			return fs.SkipAll
		}
		fi, fErr := d.Info()
		if fErr != nil || fi.Size() == 0 || fi.Size() > opts.MaxFileBytes {
			return nil
		}
		f, oErr := os.Open(path)
		if oErr != nil {
			return nil
		}
		defer f.Close()

		// Descartar binarios rápidamente revisando primeros 1024 bytes.
		var sniff [1024]byte
		n, _ := io.ReadFull(f, sniff[:])
		if n > 0 && bytes.IndexByte(sniff[:n], 0) != -1 {
			return nil
		}
		if _, sErr := f.Seek(0, io.SeekStart); sErr != nil {
			return nil
		}

		rel, rErr := filepath.Rel(cleanRoot, path)
		if rErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)

		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			if strings.Contains(strings.ToLower(line), needle) {
				hits = append(hits, Hit{
					RelPath: rel,
					Line:    lineNo,
					Text:    truncateOneLine(line, opts.MaxLineRunes),
				})
				if len(hits) >= maxHits {
					truncated = true
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil && err != fs.SkipAll && err != context.Canceled {
		return hits, truncated, err
	}
	return hits, truncated, nil
}

// FindFiles localiza archivos bajo rootDir por subcadena de nombre o patrón glob (ej. *.go).
func FindFiles(ctx context.Context, rootDir, pattern string, maxFiles int, opts Options) ([]FoundFile, bool, error) {
	opts = normalizeOptions(opts)
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFilesFound
	}
	cleanRoot := filepath.Clean(rootDir)
	info, err := os.Stat(cleanRoot)
	if err != nil {
		return nil, false, err
	}
	if !info.IsDir() {
		return nil, false, fmt.Errorf("%q no es una carpeta", cleanRoot)
	}
	lowerPat := strings.ToLower(strings.TrimSpace(pattern))
	isGlob := strings.ContainsAny(lowerPat, "*?[")

	var found []FoundFile
	truncated := false
	err = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			name := d.Name()
			if path != cleanRoot && (opts.SkippedDirs[name] || (opts.SkipHidden && strings.HasPrefix(name, "."))) {
				return filepath.SkipDir
			}
			return nil
		}
		nameLower := strings.ToLower(d.Name())
		matched := false
		if isGlob {
			ok, _ := filepath.Match(lowerPat, nameLower)
			matched = ok
		} else {
			matched = strings.Contains(nameLower, lowerPat)
		}
		if !matched {
			return nil
		}
		fi, fErr := d.Info()
		size := int64(0)
		if fErr == nil {
			size = fi.Size()
		}
		rel, rErr := filepath.Rel(cleanRoot, path)
		if rErr != nil {
			rel = path
		}
		found = append(found, FoundFile{RelPath: filepath.ToSlash(rel), Size: size})
		if len(found) >= maxFiles {
			truncated = true
			return fs.SkipAll
		}
		return nil
	})
	if err != nil && err != fs.SkipAll && err != context.Canceled {
		return found, truncated, err
	}
	return found, truncated, nil
}

func truncateOneLine(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-1]) + "…"
}
