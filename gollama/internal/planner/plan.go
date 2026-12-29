package planner

import (
	"encoding/json"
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
	reJSONBlock   = regexp.MustCompile("(?s)```(?:json)?\\s*(\\{.*?\\}|\\[.*?\\])\\s*```")
	reNumberedRow = regexp.MustCompile(`^\s*(\d+)[\.\)\-:]\s+(.+)$`)
)

// ParseTasksFromLLM extrae tareas desde JSON estricto o, si el modelo responde texto simple, desde lista numerada.
func ParseTasksFromLLM(goal, raw string) *Plan {
	now := time.Now()
	plan := &Plan{
		Goal:      strings.TrimSpace(goal),
		CreatedAt: now,
		UpdatedAt: now,
	}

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
				plan.Tasks = normalizeTasks(items)
				return plan
			}
		}
		var list []Task
		if err := json.Unmarshal([]byte(cand), &list); err == nil && len(list) > 0 {
			plan.Tasks = normalizeTasks(list)
			return plan
		}
	}

	// Respaldo: lista numerada en texto plano ("1. Crear script...", "2. Probar...")
	var parsed []Task
	for _, line := range strings.Split(raw, "\n") {
		m := reNumberedRow.FindStringSubmatch(line)
		if len(m) < 3 {
			continue
		}
		title := strings.TrimSpace(m[2])
		if title == "" {
			continue
		}
		role := inferRole(title)
		parsed = append(parsed, Task{
			ID:     len(parsed) + 1,
			Title:  title,
			Role:   role,
			Status: "pendiente",
		})
	}
	if len(parsed) == 0 {
		parsed = []Task{
			{
				ID:     1,
				Title:  strings.TrimSpace(goal),
				Role:   inferRole(goal),
				Status: "pendiente",
			},
		}
	}
	plan.Tasks = normalizeTasks(parsed)
	return plan
}

func normalizeTasks(items []Task) []Task {
	out := make([]Task, 0, len(items))
	for i, t := range items {
		title := strings.TrimSpace(t.Title)
		if title == "" {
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
		status := strings.ToLower(strings.TrimSpace(t.Status))
		if status != "en_curso" && status != "ok" && status != "error" {
			status = "pendiente"
		}
		id := t.ID
		if id <= 0 {
			id = i + 1
		}
		out = append(out, Task{
			ID:       id,
			Title:    title,
			Role:     role,
			Script:   strings.TrimSpace(t.Script),
			Status:   status,
			Attempts: t.Attempts,
			Result:   strings.TrimSpace(t.Result),
		})
	}
	return out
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
