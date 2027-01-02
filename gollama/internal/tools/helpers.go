package tools

import (
	"strings"
	"unicode/utf8"

	"github.com/usuario/gollama/internal/filesearch"
)

const (
	maxToolFileReadBytes   = filesearch.DefaultReadMaxBytes
	maxToolFilePromptChars = filesearch.DefaultPromptMaxChars
)

func expandHomePath(p string) string {
	return filesearch.ExpandHomePath(p)
}

func parsePathAndInstruction(input string) (string, string) {
	return filesearch.ParsePathAndInstruction(input)
}

func readLocalTextFile(rawPath string, maxChars int) (content string, totalRunes int, truncated bool, err error) {
	return filesearch.ReadTextFile(rawPath, maxChars)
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
