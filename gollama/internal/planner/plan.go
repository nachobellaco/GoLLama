package planner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Task representa un paso concreto dentro del plan de ejecución del modo agente.
type Task struct {
	ID       int    `json:"id"`
	Title    string `json:"titulo"`
	Role     string `json:"rol"`              // "agente" (plan/análisis) o "programador" (código/scripts)
	Script   string `json:"script,omitempty"` // ruta relativa opcional dentro del sandbox
	Status   string `json:"estado"`           // "pendiente", "en_curso", "ok", "error"
	Attempts int    `json:"intentos"`
	Result   string `json:"resultado,omitempty"`
}

// Plan almacena el objetivo y la lista ordenada de tareas persistidas en data/current_plan.json.
type Plan struct {
	Goal      string    `json:"objetivo"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Tasks     []Task    `json:"tareas"`
}

// Store persiste el plan activo en disco.
type Store struct {
	filePath string
}

// New crea un almacén para data/current_plan.json.
func New(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	return &Store{filePath: filepath.Join(dataDir, "current_plan.json")}, nil
}

// Load lee el plan actual o devuelve nil si no existe aún.
func (s *Store) Load() (*Plan, error) {
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// Save guarda el plan de forma atómica.
func (s *Store) Save(p *Plan) error {
	p.UpdatedAt = time.Now()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = p.UpdatedAt
	}
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

// Clear elimina el plan guardado.
func (s *Store) Clear() error {
	err := os.Remove(s.filePath)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

var (
	reJSONBlock    = regexp.MustCompile("(?s)```(?:json)?\\s*(\\{.*?\\}|\\[.*?\\])\\s*```")
	reNumberedRow  = regexp.MustCompile(`^\s*(\d+)[\.\)\-:]\s+(.+)$`)
	rePipeTask     = regexp.MustCompile(`(?i)^\s*(?:tarea\s*\d+\s*\|\s*)?(agente|programador|codigo|código|code|script)\s*\|\s*([^|]*?)\s*\|\s*(.+)$`)
	reScriptInGoal = regexp.MustCompile(`\b([\w.-]+\.(?:py|sh|go|js|ts))\b`)
	reValidScript  = regexp.MustCompile(`^[\w./-]+\.(?:py|sh|go|js|ts)$`)
)

// ParseTasksFromLLM extrae tareas reales (pipe, JSON o lista numerada), filtra placeholders
// y genera un plan ejecutable automático si un modelo pequeño no respeta el formato.
func ParseTasksFromLLM(goal, raw string) *Plan {
	now := time.Now()
	plan := &Plan{
		Goal:      strings.TrimSpace(goal),
		CreatedAt: now,
		UpdatedAt: now,
	}

	// 1. Intentar formato con separador "|" (muy fiable en modelos locales pequeños).
	var pipeTasks []Task
	for _, line := range strings.Split(raw, "\n") {
		if m := rePipeTask.FindStringSubmatch(line); len(m) == 4 {
			script := cleanScriptField(m[2])
			title := strings.TrimSpace(m[3])
			if isPlaceholderText(title) {
				continue
			}
			pipeTasks = append(pipeTasks, Task{
				ID:     len(pipeTasks) + 1,
				Title:  title,
				Role:   m[1],
				Script: script,
				Status: "pendiente",
			})
		}
	}
	if len(pipeTasks) > 0 {
		plan.Tasks = normalizeTasks(pipeTasks, goal)
		if !isWeakPlan(plan.Tasks) {
			return plan
		}
	}

	// 2. Intentar JSON estricto.
	candidates := []string{}
	if m := reJSONBlock.FindStringSubmatch(raw); len(m) >= 2 {
		candidates = append(candidates, strings.TrimSpace(m[1]))
	}
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		candidates = append(candidates, trimmed)
	}
	if start := strings.Index(raw, "{"); start != -1 {
		if end := strings.LastIndex(raw, "}"); end > start {
			candidates = append(candidates, raw[start:end+1])
		}
	}

	for _, cand := range candidates {
		var wrapped struct {
			Tareas []Task `json:"tareas"`
			Tasks  []Task `json:"tasks"`
		}
		if err := json.Unmarshal([]byte(cand), &wrapped); err == nil {
			items := wrapped.Tareas
			if len(items) == 0 {
				items = wrapped.Tasks
			}
			if len(items) > 0 {
				normalized := normalizeTasks(items, goal)
				if len(normalized) > 0 && !isWeakPlan(normalized) {
					plan.Tasks = normalized
					return plan
				}
			}
		}
		var list []Task
		if err := json.Unmarshal([]byte(cand), &list); err == nil && len(list) > 0 {
			normalized := normalizeTasks(list, goal)
			if len(normalized) > 0 && !isWeakPlan(normalized) {
				plan.Tasks = normalized
				return plan
			}
		}
	}

	// 3. Respaldo: lista numerada en texto plano ("1. Crear script...", "2. Probar...").
	var parsed []Task
	for _, line := range strings.Split(raw, "\n") {
		m := reNumberedRow.FindStringSubmatch(line)
		if len(m) < 3 {
			continue
		}
		title := strings.TrimSpace(m[2])
		if isPlaceholderText(title) || isJunkTaskTitle(title) {
			continue
		}
		parsed = append(parsed, Task{
			ID:     len(parsed) + 1,
			Title:  title,
			Role:   inferRole(title),
			Script: extractGoalScript(title),
			Status: "pendiente",
		})
	}
	if len(parsed) >= 2 {
		plan.Tasks = normalizeTasks(parsed, goal)
		if len(plan.Tasks) >= 2 && !isWeakPlan(plan.Tasks) {
			return plan
		}
	}

	// 4. Respaldo inteligente: si el modelo devolvió texto vacío, placeholders o fragmentos de código,
	// armamos un plan real directamente desde el objetivo del usuario.
	plan.Tasks = buildFallbackPlan(goal)
	return plan
}

// buildFallbackPlan construye un plan concreto cuando el modelo no devuelve tareas válidas.
func buildFallbackPlan(goal string) []Task {
	goal = strings.TrimSpace(goal)
	script := extractGoalScript(goal)
	if script != "" {
		return []Task{
			{
				ID:     1,
				Title:  fmt.Sprintf("Escribir el código completo de %s para cumplir: %s", script, goal),
				Role:   "programador",
				Script: script,
				Status: "pendiente",
			},
			{
				ID:     2,
				Title:  fmt.Sprintf("Ejecutar y probar %s dentro del sandbox", script),
				Role:   "programador",
				Script: script,
				Status: "pendiente",
			},
			{
				ID:     3,
				Title:  fmt.Sprintf("Revisar el resultado de %s y confirmar si hace falta corregir algo", script),
				Role:   "agente",
				Status: "pendiente",
			},
		}
	}
	return []Task{
		{
			ID:     1,
			Title:  goal,
			Role:   inferRole(goal),
			Status: "pendiente",
		},
	}
}

func normalizeTasks(items []Task, goal string) []Task {
	singleGoalScript := ExtractSingleGoalScript(goal)
	out := make([]Task, 0, len(items))
	for _, t := range items {
		title := strings.TrimSpace(t.Title)
		if title == "" || isPlaceholderText(title) || isJunkTaskTitle(title) {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(t.Role))
		switch role {
		case "programador", "codigo", "código", "code", "coder", "script":
			role = "programador"
		case "agente", "plan", "analisis", "análisis", "charla":
			role = "agente"
		default:
			role = inferRole(title + " " + t.Script)
		}
		script := cleanScriptField(t.Script)
		if script == "" {
			script = extractGoalScript(title)
		}
		// Si el usuario pidió EXACTAMENTE un nombre de script (ej. test.py), no permitir que el modelo lo cambie.
		if singleGoalScript != "" {
			if script != "" && script != singleGoalScript {
				title = replaceScriptMentions(title, script, singleGoalScript)
				script = singleGoalScript
			}
			// También corregir menciones a otro script inventado en el título aunque la columna Script viniera vacía.
			for _, mentioned := range extractAllGoalScripts(title) {
				if mentioned != singleGoalScript {
					title = replaceScriptMentions(title, mentioned, singleGoalScript)
					if script == "" && role == "programador" {
						script = singleGoalScript
					}
				}
			}
			if script == "" && role == "programador" && isWriteOrRunTask(title) {
				script = singleGoalScript
			}
		}
		status := strings.ToLower(strings.TrimSpace(t.Status))
		if status != "en_curso" && status != "ok" && status != "error" {
			status = "pendiente"
		}
		out = append(out, Task{
			ID:       len(out) + 1,
			Title:    title,
			Role:     role,
			Script:   script,
			Status:   status,
			Attempts: t.Attempts,
			Result:   strings.TrimSpace(t.Result),
		})
	}
	return out
}

func isWeakPlan(tasks []Task) bool {
	if len(tasks) == 0 {
		return true
	}
	for _, t := range tasks {
		if !isPlaceholderText(t.Title) && !isJunkTaskTitle(t.Title) {
			return false
		}
	}
	return true
}

func isJunkTaskTitle(s string) bool {
	trimmed := strings.TrimSpace(s)
	// Quitar comillas invertidas envolventes si el modelo devolvió solo un fragmento de código.
	unwrapped := strings.TrimSpace(strings.Trim(trimmed, "`"))
	lower := strings.ToLower(unwrapped)
	if len([]rune(unwrapped)) < 12 {
		return true
	}
	// Nombres de herramientas internas no son tareas válidas.
	for _, toolName := range []string{"guardar_error", "buscar_errores", "buscar_web", "leer_pagina"} {
		if lower == toolName {
			return true
		}
	}
	// Fragmentos literales de código (Python/Go/JS) en vez de descripción de tarea.
	for _, codePrefix := range []string{"def ", "return ", "print(", "import ", "from ", "class ", "func ", "const ", "let ", "var ", "try:", "except ", "if __name__"} {
		if strings.HasPrefix(lower, codePrefix) {
			return true
		}
	}
	// Si toda la línea está envuelta entre backticks y contiene paréntesis, casi seguro es código literal.
	if strings.HasPrefix(trimmed, "`") && strings.HasSuffix(trimmed, "`") && (strings.Contains(unwrapped, "(") || strings.Contains(unwrapped, ":")) {
		return true
	}
	return false
}

func isWriteOrRunTask(title string) bool {
	lower := strings.ToLower(title)
	for _, kw := range []string{"escrib", "crear", "crea ", "generar", "genera ", "ejecut", "probar", "prueba", "correr", "run", "test", "implement", "correg"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isPlaceholderText(s string) bool {
	norm := strings.ToLower(strings.TrimSpace(s))
	if norm == "" {
		return true
	}
	for _, bad := range []string{
		"descripción breve",
		"descripcion breve",
		"agente o programador",
		"archivo.py opcional",
		"archivo_o_ninguno",
		"acción concreta",
		"accion concreta",
		"redactar el código concreto",
		"redactar el codigo concreto",
		"<titulo>",
		"<título>",
	} {
		if strings.Contains(norm, bad) {
			return true
		}
	}
	return false
}

func cleanScriptField(raw string) string {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	if s == "" || lower == "-" || lower == "ninguno" || lower == "none" || lower == "n/a" || strings.Contains(lower, "opcional") || strings.Contains(s, " ") {
		return ""
	}
	s = strings.Trim(s, "`\"'")
	switch strings.ToLower(s) {
	case "nombre.ext", "archivo.ext", "script.ext", "archivo.py", "ejemplo.py", "mi_script.py", "example.py":
		return ""
	}
	if !reValidScript.MatchString(s) {
		return ""
	}
	return s
}

func extractGoalScript(text string) string {
	m := reScriptInGoal.FindStringSubmatch(text)
	if len(m) < 2 {
		return ""
	}
	return cleanScriptField(m[1])
}

func extractAllGoalScripts(text string) []string {
	matches := reScriptInGoal.FindAllStringSubmatch(text, -1)
	seen := make(map[string]bool)
	var out []string
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		sc := cleanScriptField(m[1])
		if sc == "" || seen[sc] {
			continue
		}
		seen[sc] = true
		out = append(out, sc)
	}
	return out
}

// ExtractSingleGoalScript devuelve el nombre de script exacto SOLO cuando el objetivo nombra un único archivo.
func ExtractSingleGoalScript(text string) string {
	all := extractAllGoalScripts(text)
	if len(all) == 1 {
		return all[0]
	}
	return ""
}

func replaceScriptMentions(title, wrong, target string) string {
	if wrong == "" || target == "" || wrong == target {
		return title
	}
	return strings.ReplaceAll(title, wrong, target)
}

func inferRole(text string) string {
	lower := strings.ToLower(text)
	for _, kw := range []string{"script", "codigo", "código", "archivo", ".py", ".sh", ".go", ".js", ".ts", "funcion", "función", "test", "ejecut", "probar", "correg", "bug"} {
		if strings.Contains(lower, kw) {
			return "programador"
		}
	}
	return "agente"
}
