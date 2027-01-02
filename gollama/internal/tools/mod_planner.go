package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/planner"
)

type plannerModule struct{}

func (m *plannerModule) ID() string    { return "planificador" }
func (m *plannerModule) Title() string { return "Planificador y Ejecución Controlada" }
func (m *plannerModule) Group() string { return "3 MODELOS, SANDBOX Y PLANIFICACIÓN" }
func (m *plannerModule) Description() string {
	return "Generación de planes por tareas en modo agente, limpieza y disparo del bucle controlado de ejecución."
}

func (m *plannerModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/plan <objetivo>",
			Example: "/plan crear calc.py y probar",
			Summary: "crea un plan de tareas en perfil agente y lo guarda en disco",
		},
		{
			Group:   m.Group(),
			Syntax:  "/plan exhaustivo <objetivo>",
			Example: "/plan exhaustivo probar calc.py",
			Summary: "crea plan exigiendo conteo real OK/FALLOS",
		},
		{
			Group:   m.Group(),
			Syntax:  "/plan | /plan limpiar",
			Example: "/plan limpiar",
			Summary: "abre el panel del plan actual o lo borra",
		},
		{
			Group:   m.Group(),
			Syntax:  "/ejecutar [script]",
			Example: "/ejecutar --pasos 4 probar.py",
			Summary: "bucle controlado de ejecución y reparación con confirmación [S/N]",
		},
	}
}

func (m *plannerModule) LLMTools() []llama.Tool { return nil }

func (m *plannerModule) HandleCommand(_ context.Context, host core.UIHost, hub *core.Hub, prompt string) (bool, error) {
	p := strings.TrimSpace(prompt)
	switch {
	case p == "/plan":
		host.RefreshPanel("plan")
		host.OpenPanel("plan")
		return true, nil

	case p == "/plan limpiar" || p == "/plan clear" || p == "/plan borrar":
		if hub != nil && hub.Planner != nil {
			_ = hub.Planner.Clear()
		}
		host.RefreshPanel("plan")
		host.LogEvent("PLAN_CLEAR", "plan actual eliminado")
		host.Log("ok", "Plan actual eliminado.")
		return true, nil

	case strings.HasPrefix(p, "/plan "):
		goal := strings.TrimSpace(strings.TrimPrefix(p, "/plan "))
		if goal == "" {
			host.Log("warn", "Uso: /plan <objetivo>")
			return true, nil
		}
		if hub == nil || hub.Config == nil || hub.PrimaryClient == nil {
			host.Log("error", "El núcleo no tiene cliente LLM configurado para planificar.")
			return true, nil
		}
		hub.Config.SetProfile("agente")
		host.OpenPanel("none")
		if !host.RunAsync("Organizando plan (agente)...", func(workCtx context.Context) {
			runPlanCreation(workCtx, host, hub, goal)
		}) {
			host.Log("warn", "Espera a que termine la tarea actual o pulsa Ctrl+C.")
		}
		return true, nil

	case p == "/ejecutar" || strings.HasPrefix(p, "/ejecutar "):
		rawArgs := strings.TrimSpace(strings.TrimPrefix(p, "/ejecutar"))
		host.TriggerUI("exec_loop", rawArgs)
		return true, nil
	}
	return false, nil
}

func runPlanCreation(ctx context.Context, host core.UIHost, hub *core.Hub, goal string) {
	active := hub.Config.ActiveProfile()
	activeClient, targetLabel, modelSlot := hub.ClientForRole(ctx, "agente", func(msg string) {
		host.Log("warn", msg)
	})
	host.Log("system", fmt.Sprintf("[Planificador agente @ %s] Organizando: %s", shortHostPort(targetLabel), goal))

	var memBlock string
	if hub.Memory != nil {
		memBlock = hub.Memory.FormatSystemBlockWithEmbedder(ctx, hub.Embedder(), goal, 6)
	}
	memBlock += hub.FormatTruthBlock("agente", goal, memBlock, 4)

	exhaustive := strings.HasPrefix(strings.ToLower(strings.TrimSpace(goal)), "exhaustivo ")
	cleanGoal := strings.TrimSpace(goal)
	extraPlanRule := ""
	if exhaustive {
		cleanGoal = strings.TrimSpace(goal[len("exhaustivo "):])
		extraPlanRule = "\n" + hub.Config.Prompts.PlannerExhaustive
	}
	if lockedScript := planner.ExtractSingleGoalScript(cleanGoal); lockedScript != "" {
		extraPlanRule += fmt.Sprintf("\nARCHIVO OBLIGATORIO: el usuario pidió EXACTAMENTE '%s'. Usa '%s' en la tercera columna y en los títulos; NO lo renombres ni inventes otro archivo.", lockedScript, lockedScript)
	}

	sysPrompt := active.SystemText + memBlock + "\n\n" + hub.Config.Prompts.PlannerRules + extraPlanRule
	planMsgs := []llama.Message{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: cleanGoal},
	}

	res, err := activeClient.ChatStream(ctx, llama.ChatRequest{
		Model:         active.Model,
		Messages:      planMsgs,
		Stream:        true,
		Temperature:   0.15,
		TopP:          0.8,
		MaxTokens:     900,
		RepeatPenalty: 1.05,
	}, func(_ string, _ llama.StreamChunk) error {
		return nil
	})
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		host.Log("error", fmt.Sprintf("Error generando plan: %v", err))
		return
	}

	var pTok, gTok int
	approx := false
	if res.Timings != nil && res.Timings.PromptN > 0 {
		pTok = res.Timings.PromptN
	} else {
		pTok = estimateTokens(sysPrompt) + estimateTokens(cleanGoal) + 8
		approx = true
	}
	if res.Timings != nil && res.Timings.PredictedN > 0 {
		gTok = res.Timings.PredictedN
	} else {
		gTok = estimateTokens(res.Text)
		approx = true
	}
	totTok := pTok + gTok
	tilde := ""
	if approx {
		tilde = "~"
	}
	host.AddTokens(modelSlot, totTok)

	plan := planner.ParseTasksFromLLM(goal, res.Text)
	if hub.Planner != nil {
		if err := hub.Planner.Save(plan); err != nil {
			host.Log("warn", fmt.Sprintf("No se pudo guardar el plan en disco: %v", err))
		}
	}
	host.LogEvent("PLAN_CREATE", fmt.Sprintf("tareas=%d tok=%s%d goal=%q", len(plan.Tasks), tilde, totTok, truncateOneLine(goal, 80)))
	host.Log("ok", fmt.Sprintf("Plan guardado con %d tareas (ent: %s%d · sal: %s%d · total: %s%d tok). Pulsa [F5 Plan] o [F6 Ejecutar].",
		len(plan.Tasks), tilde, pTok, tilde, gTok, tilde, totTok))
	for _, t := range plan.Tasks {
		sc := ""
		if t.Script != "" {
			sc = " · " + t.Script
		}
		host.Log("system", fmt.Sprintf("  #%d (%s%s) %s", t.ID, t.Role, sc, t.Title))
	}
	host.RefreshPanel("plan")
}

func (m *plannerModule) ExecuteToolCall(_ context.Context, _ core.UIHost, _ *core.Hub, _ llama.ToolCall) (bool, string, error) {
	return false, "", nil
}
