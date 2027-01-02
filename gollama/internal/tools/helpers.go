package tools

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	maxToolFileReadBytes   = 256 * 1024
	maxToolFilePromptChars = 12000
)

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

	data, err := io.ReadAll(io.LimitReader(f, maxToolFileReadBytes))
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
	text := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n", "\n"), "\r", "\n"))
	if text == "" {
		return "", 0, false, fmt.Errorf("el archivo %q no contiene texto legible", cleanPath)
	}
	totalRunes = utf8.RuneCountInString(text)
	if info.Size() > maxToolFileReadBytes {
		truncated = true
	}
	if maxChars > 0 && totalRunes > maxChars {
		runes := []rune(text)
		text = string(runes[:maxChars])
		truncated = true
	}
	return text, totalRunes, truncated, nil
}

func estimateTokens(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	bytesLen := len(text)
	runes := utf8.RuneCountInString(text)
	est := max(bytesLen/3, runes/3)
	if est < 1 {
		return 1
	}
	return est
}

func truncateBlock(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "\n… (truncado)"
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func shortHostPort(rawURL string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(rawURL, "https://"), "http://")
	if idx := strings.Index(s, "/"); idx != -1 {
		s = s[:idx]
	}
	if s == "" {
		return rawURL
	}
	return s
}

func previewSnippet(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes]) + "\n... (contenido restante disponible en memoria) ..."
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
