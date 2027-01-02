package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
)

// infoModule es un módulo desacoplado de ejemplo real que solo usa core.UIHost y core.Hub.
// Expone /modulos y /env sin modificar la lógica de tui.go.
type infoModule struct{}

func (m *infoModule) ID() string    { return "nucleo_info" }
func (m *infoModule) Title() string { return "Inspector del Núcleo y .env" }
func (m *infoModule) Group() string { return "NÚCLEO, MÓDULOS Y .ENV" }
func (m *infoModule) Description() string {
	return "Muestra conexiones exportadas por el núcleo, módulos activos y estado de prompts en .env."
}

func (m *infoModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/modulos",
			Example: "/modulos",
			Summary: "lista módulos conectados al núcleo y sus herramientas",
		},
		{
			Group:   m.Group(),
			Syntax:  "/env",
			Example: "/env",
			Summary: "muestra conexiones exportadas y prompts cargados desde .env",
		},
	}
}

func (m *infoModule) LLMTools() []llama.Tool { return nil }

func (m *infoModule) HandleCommand(_ context.Context, host core.UIHost, hub *core.Hub, prompt string) (bool, error) {
	p := strings.TrimSpace(strings.ToLower(prompt))
	switch p {
	case "/modulos", "/módulos", "/modules", "/plugins":
		var b strings.Builder
		b.WriteString("Módulos desacoplados conectados al núcleo (internal/tools/registry.go):\n")
		b.WriteString("  · nucleo_info  — /modulos, /env (inspector del Hub y .env)\n")
		b.WriteString("  · memoria      — /memoria, /guardar, /olvidar (guardar_error, buscar_errores)\n")
		b.WriteString("  · verdad       — /verdad, /auditar (registros [PROBADO]/[OPINIÓN] y auditoría)\n")
		b.WriteString("  · web          — /buscar, /web, /web temas|ejemplos|guardar (buscar_web, leer_pagina)\n")
		b.WriteString("  · archivos       — /archivo, /leer, /file, /resumir (lectura adaptativa al CTX)\n")
		b.WriteString("  · buscador_local — /buscar_local (/grep), /buscar_archivo (/find)\n")
		b.WriteString("  · correos        — /correo estado|borrador|borradores|prueba|enviar (SMTP/.env)\n")
		b.WriteString("  · sandbox        — /sandbox on|off|ruta|ls|cat|deshacer|env|py|go|revisar|mejorar\n")
		b.WriteString("  · planificador   — /plan, /plan limpiar, /ejecutar (bucle controlado)\n")
		if hub != nil && hub.Config != nil {
			fmt.Fprintf(&b, "\nPara agregar otra herramienta: crea un archivo en internal/tools/ y regístralo en registry.go (no hace falta tocar core ni tui).\nArchivo .env activo: %s (cargado=%v)", hub.Config.EnvFile, hub.Config.EnvLoaded)
		}
		host.LogEvent("CORE_MODULES", "consulta /modulos")
		host.Log("ok", b.String())
		return true, nil

	case "/env", "/prompts":
		if hub == nil || hub.Config == nil {
			host.Log("warn", "El núcleo aún no tiene configuración cargada.")
			return true, nil
		}
		cfg := hub.Config
		slot := host.ActiveSlot()
		eff := host.EffectiveBudget(slot)
		m1 := "no"
		if hub.PrimaryClient != nil {
			m1 = cfg.LlamaURL
		}
		m2 := "apagado"
		if cfg.MultiModelEnabled && hub.CodeClient != nil {
			m2 = cfg.LlamaCodeURL
		}
		emb := "apagado"
		if cfg.EmbedEnabled && hub.EmbedClient != nil {
			emb = fmt.Sprintf("%s (%s)", cfg.EmbedURL, cfg.EmbedModel)
		}
		memState := "no"
		if hub.Memory != nil {
			memState = cfg.DataDir + "/errors_memory.json"
		}
		truthState := "no"
		if hub.Truth != nil {
			truthState = hub.Truth.Engine()
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Núcleo GoLlama — conexiones y variables cargadas desde %s (cargado=%v):\n", cfg.EnvFile, cfg.EnvLoaded)
		fmt.Fprintf(&b, "  · M1 (general): %s | CTX efectivo (%s): %d tok\n", m1, slot, eff)
		fmt.Fprintf(&b, "  · M2 (código):  %s\n", m2)
		fmt.Fprintf(&b, "  · Embeddings:   %s\n", emb)
		fmt.Fprintf(&b, "  · Memoria JSON: %s | Verdad: %s\n", memState, truthState)
		fmt.Fprintf(&b, "  · Sandbox:      activo=%v · dir=%s · ext=%s\n", cfg.SandboxEnabled, cfg.SandboxDir, strings.Join(cfg.SandboxAllowedExt, ","))
		fmt.Fprintf(&b, "  · Prompts externos (.env): CHARLA_SYSTEM(%dc), PROGRAMADOR_SYSTEM(%dc), AGENTE_SYSTEM(%dc), PROMPT_COMPACT_*(%dc), PROMPT_PLANNER_*(%dc), PROMPT_REVIEW_RULES(%dc), PROMPT_VERIFY_RULES(%dc), PROMPT_WEB_INSTRUCTIONS(%dc)\n",
			len(cfg.Profiles["charla"].SystemText),
			len(cfg.Profiles["programador"].SystemText),
			len(cfg.Profiles["agente"].SystemText),
			len(cfg.Prompts.CompactSystem)+len(cfg.Prompts.CompactUser),
			len(cfg.Prompts.PlannerRules)+len(cfg.Prompts.PlannerExhaustive),
			len(cfg.Prompts.ReviewRules),
			len(cfg.Prompts.VerifyRules),
			len(cfg.Prompts.WebInstructions),
		)
		b.WriteString("  · Edita .env (plantilla: .env.example) y ejecuta /recargar para aplicar cambios sin recompilar.")
		host.LogEvent("CORE_ENV", "consulta /env")
		host.Log("ok", b.String())
		return true, nil
	}
	return false, nil
}

func (m *infoModule) ExecuteToolCall(_ context.Context, _ core.UIHost, _ *core.Hub, _ llama.ToolCall) (bool, string, error) {
	return false, "", nil
}
