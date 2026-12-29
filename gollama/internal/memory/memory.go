package memory

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Entry representa un error resuelto guardado en disco para no repetirlo.
type Entry struct {
	ID        string    `json:"id"`
	Context   string    `json:"contexto"`
	Error     string    `json:"error"`
	Solution  string    `json:"solucion"`
	Tags      []string  `json:"etiquetas"`
	Hits      int       `json:"veces"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Store gestiona la memoria local de errores en data/errors_memory.json.
type Store struct {
	mu       sync.RWMutex
	filePath string
	items    []Entry
}

// New crea o carga el archivo de memoria de errores.
func New(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{
		filePath: filepath.Join(dataDir, "errors_memory.json"),
		items:    []Entry{},
	}
	_ = s.load()
	return s, nil
}

// List devuelve una copia ordenada de todas las reglas guardadas.
func (s *Store) List() []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]Entry, len(s.items))
	copy(out, s.items)
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

// Save guarda un error confirmado por el usuario (o incrementa el contador si ya existe).
func (s *Store) Save(context, errText, solution string, tags []string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	errText = strings.TrimSpace(errText)
	solution = strings.TrimSpace(solution)
	context = strings.TrimSpace(context)
	if errText == "" || solution == "" {
		return Entry{}, fmt.Errorf("error y solucion son obligatorios")
	}

	now := time.Now()
	for i := range s.items {
		if strings.EqualFold(s.items[i].Error, errText) {
			if context != "" {
				s.items[i].Context = context
			}
			s.items[i].Solution = solution
			if len(tags) > 0 {
				s.items[i].Tags = tags
			}
			s.items[i].Hits++
			s.items[i].UpdatedAt = now
			if err := s.saveLocked(); err != nil {
				return Entry{}, err
			}
			return s.items[i], nil
		}
	}

	entry := Entry{
		ID:        fmt.Sprintf("err-%d", now.UnixNano()),
		Context:   context,
		Error:     errText,
		Solution:  solution,
		Tags:      tags,
		Hits:      1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	s.items = append(s.items, entry)
	if err := s.saveLocked(); err != nil {
		return Entry{}, err
	}
	return entry, nil
}

// Delete elimina una regla por ID.
func (s *Store) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, e := range s.items {
		if e.ID == id {
			s.items = append(s.items[:i], s.items[i+1:]...)
			_ = s.saveLocked()
			return true
		}
	}
	return false
}

// Search devuelve los errores más parecidos a la consulta usando coincidencia de palabras.
func (s *Store) Search(query string, limit int) []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.items) == 0 || limit <= 0 {
		return nil
	}

	terms := tokenize(query)
	type scored struct {
		entry Entry
		score int
	}
	var matches []scored
	for _, e := range s.items {
		if len(terms) == 0 {
			matches = append(matches, scored{entry: e, score: 1})
			continue
		}
		hay := tokenize(e.Context + " " + e.Error + " " + e.Solution + " " + strings.Join(e.Tags, " "))
		score := 0
		for w := range terms {
			if hay[w] {
				score++
			}
		}
		if score > 0 {
			matches = append(matches, scored{entry: e, score: score})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].entry.Hits > matches[j].entry.Hits
	})

	if len(matches) == 0 {
		// Si no hay coincidencia exacta, devolvemos hasta 3 recuerdos recientes.
		all := make([]Entry, len(s.items))
		copy(all, s.items)
		sort.Slice(all, func(i, j int) bool {
			return all[i].UpdatedAt.After(all[j].UpdatedAt)
		})
		if len(all) > 3 {
			all = all[:3]
		}
		if len(all) > limit {
			all = all[:limit]
		}
		return all
	}

	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]Entry, len(matches))
	for i, m := range matches {
		out[i] = m.entry
	}
	return out
}

// FormatSystemBlock arma bloques separados e inequívocos para hechos confirmados y errores resueltos.
func (s *Store) FormatSystemBlock(query string, limit int) string {
	entries := s.Search(query, limit)
	if len(entries) == 0 {
		return ""
	}

	var notes []Entry
	var errs []Entry
	for _, e := range entries {
		if e.Context == "nota" || e.Error == e.Solution {
			notes = append(notes, e)
		} else {
			errs = append(errs, e)
		}
	}

	var b strings.Builder
	if len(notes) > 0 {
		b.WriteString("\n\nHechos confirmados del usuario (respóndelos SIEMPRE exactamente así, sin inventar nombres ni datos distintos):\n")
		for i, e := range notes {
			fmt.Fprintf(&b, "%d. %s\n", i+1, e.Solution)
		}
	}
	if len(errs) > 0 {
		b.WriteString("\n\nErrores previos resueltos (evita repetir estos fallos):\n")
		for i, e := range errs {
			if e.Context != "" {
				fmt.Fprintf(&b, "%d. Error: %q (contexto: %s) -> Solución: %s\n", i+1, e.Error, e.Context, e.Solution)
			} else {
				fmt.Fprintf(&b, "%d. Error: %q -> Solución: %s\n", i+1, e.Error, e.Solution)
			}
		}
	}
	return b.String()
}

func tokenize(s string) map[string]bool {
	out := make(map[string]bool)
	s = strings.ToLower(s)
	words := strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	for _, w := range words {
		if len([]rune(w)) >= 3 {
			out[w] = true
		}
	}
	return out
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		return err
	}
	var list []Entry
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	s.items = list
	return nil
}

func (s *Store) saveLocked() error {
	raw, err := json.MarshalIndent(s.items, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}
