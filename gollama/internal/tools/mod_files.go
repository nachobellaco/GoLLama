package tools

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
)

type filesModule struct{}

func (m *filesModule) ID() string    { return "archivos" }
func (m *filesModule) Title() string { return "Lectura de Archivos Locales" }
func (m *filesModule) Group() string { return "WEB Y ARCHIVOS" }
func (m *filesModule) Description() string {
	return "Lectura segura de archivos de texto locales con recorte adaptativo al contexto (/archivo, /leer, /file, /resumir)."
}

func (m *filesModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/archivo <ruta> [orden]",
			Example: "/archivo ./guia.txt resume",
			Summary: "lee un archivo de texto local adaptado al CTX activo (alias: /leer, /file)",
		},
		{
			Group:   m.Group(),
			Syntax:  "/resumir <ruta>",
			Example: "/resumir ./nota.md",
			Summary: "resumen rápido de un archivo local (alias: /resume)",
		},
	}
}

func (m *filesModule) LLMTools() []llama.Tool { return nil }

func (m *filesModule) HandleCommand(_ context.Context, host core.UIHost, _ *core.Hub, prompt string) (bool, error) {
	p := strings.TrimSpace(prompt)
	if p == "/archivo" || p == "/leer" || p == "/file" || p == "/resumir" || p == "/resume" {
		host.Log("system", "Uso: /archivo <ruta> [orden]  (alias: /leer, /file, /resumir, /resume)")
		return true, nil
	}
	return false, nil
}

func (m *filesModule) PreparePrompt(_ context.Context, host core.UIHost, hub *core.Hub, prompt string, budget int) core.PromptResult {
	if !hasFileCommandPrefix(prompt) {
		return core.PromptResult{}
	}
	rest, isSummarizeAlias := stripFileCommandPrefix(prompt)
	filePath, instruction := parsePathAndInstruction(rest)
	if filePath == "" {
		host.Log("warn", "Uso: /archivo <ruta> [orden]")
		return core.PromptResult{Matched: true, Abort: true}
	}
	if instruction == "" {
		if isSummarizeAlias {
			instruction = "Resume este archivo de forma clara y concisa en español."
		} else {
			instruction = "Resume los puntos principales de este archivo en español."
		}
	}
	maxOut := 1024
	if hub != nil && hub.Config != nil {
		if mOut := hub.Config.ActiveProfile().MaxTokens; mOut > 0 {
			maxOut = mOut
		}
	}
	_, webPromptChars := computeWebCharBudgets(budget, maxOut)
	fileLimit := min(maxToolFilePromptChars, webPromptChars+1500)
	content, totalRunes, truncated, err := readLocalTextFile(filePath, fileLimit)
	if err != nil {
		return core.PromptResult{Matched: true, Abort: true, Err: err}
	}
	fileTok := estimateTokens(content)
	host.LogEvent("FILE_READ", fmt.Sprintf("file=%s runes=%d trunc=%v tok~%d", filepath.Base(filePath), totalRunes, truncated, fileTok))
	host.AddTokens(host.ActiveSlot(), fileTok)
	if truncated {
		host.Log("system", fmt.Sprintf("Archivo cargado: %s (%d de %d car., truncado · ~%d tok).", filepath.Base(filePath), fileLimit, totalRunes, fileTok))
	} else {
		host.Log("system", fmt.Sprintf("Archivo cargado: %s (%d car. · ~%d tok).", filepath.Base(filePath), totalRunes, fileTok))
	}
	userPrompt := fmt.Sprintf(
		"Indicación del usuario: %s\n\nContenido del archivo %q (%s):\n---\n%s\n---\n\nResponde a la indicación del usuario basándote en el contenido del archivo anterior sin inventar datos que no aparezcan.",
		instruction, filepath.Base(filePath), filePath, content,
	)
	return core.PromptResult{
		Matched:      true,
		UserPrompt:   userPrompt,
		ForceNoTools: true,
	}
}

func (m *filesModule) ExecuteToolCall(_ context.Context, _ core.UIHost, _ *core.Hub, _ llama.ToolCall) (bool, string, error) {
	return false, "", nil
}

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
