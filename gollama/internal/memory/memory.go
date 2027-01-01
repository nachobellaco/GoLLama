package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Embedder define un cliente opcional de embeddings (p. ej. nomic-embed-text) para búsqueda semántica.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float64, error)
}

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
	mu         sync.RWMutex
	filePath   string
	items      []Entry
	embedCache map[string][]float64
}

// New crea o carga el archivo de memoria de errores.
func New(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{
		filePath:   filepath.Join(dataDir, "errors_memory.json"),
		items:      []Entry{},
		embedCache: make(map[string][]float64),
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
		// No inyectamos recuerdos sin relación (evita que diga "Pluto" al saludar con "hola").
		return nil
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

// SearchSemantic usa nomic-embed-text (con respaldo automático a búsqueda por palabras) para recuperar errores similares.
func (s *Store) SearchSemantic(ctx context.Context, embedder Embedder, query string, limit int) []Entry {
	query = strings.TrimSpace(query)
	if embedder == nil || query == "" || limit <= 0 {
		return s.Search(query, limit)
	}

	s.mu.RLock()
	if len(s.items) == 0 {
		s.mu.RUnlock()
		return nil
	}
	snapshot := make([]Entry, len(s.items))
	copy(snapshot, s.items)
	var missingKeys []string
	var missingTexts []string
	vectors := make([][]float64, len(snapshot))
	for i, e := range snapshot {
		key := entryCacheKey(e)
		if vec, ok := s.embedCache[key]; ok {
			vectors[i] = vec
		} else {
			missingKeys = append(missingKeys, key)
			missingTexts = append(missingTexts, "search_document: "+entryEmbedText(e))
		}
	}
	s.mu.RUnlock()

	batch := make([]string, 0, 1+len(missingTexts))
	batch = append(batch, "search_query: "+query)
	batch = append(batch, missingTexts...)

	embedded, err := embedder.Embed(ctx, batch)
	if err != nil || len(embedded) != len(batch) || len(embedded[0]) == 0 {
		return s.Search(query, limit)
	}
	queryVec := embedded[0]

	if len(missingKeys) > 0 {
		s.mu.Lock()
		if s.embedCache == nil {
			s.embedCache = make(map[string][]float64)
		}
		for i, key := range missingKeys {
			s.embedCache[key] = embedded[i+1]
		}
		for i, e := range snapshot {
			if vectors[i] == nil {
				vectors[i] = s.embedCache[entryCacheKey(e)]
			}
		}
		s.mu.Unlock()
	}

	terms := tokenize(query)
	type scored struct {
		entry Entry
		score float64
	}
	var matches []scored
	for i, e := range snapshot {
		sim := cosineSimilarity(queryVec, vectors[i])
		lex := 0.0
		if len(terms) > 0 {
			hay := tokenize(entryEmbedText(e))
			hits := 0
			for w := range terms {
				if hay[w] {
					hits++
				}
			}
			lex = float64(hits) / float64(len(terms))
		}
		combined := sim + 0.12*lex
		if sim >= 0.52 || lex > 0 {
			matches = append(matches, scored{entry: e, score: combined})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].entry.Hits > matches[j].entry.Hits
	})

	if len(matches) == 0 {
		return nil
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
	return formatEntriesBlock(s.Search(query, limit))
}

// FormatSystemBlockWithEmbedder usa embeddings semánticos cuando están disponibles (con respaldo léxico).
func (s *Store) FormatSystemBlockWithEmbedder(ctx context.Context, embedder Embedder, query string, limit int) string {
	return formatEntriesBlock(s.SearchSemantic(ctx, embedder, query, limit))
}

func formatEntriesBlock(entries []Entry) string {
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
		b.WriteString("\n\nHechos confirmados del usuario (si la pregunta los pide, respóndelos exactamente así sin inventar otros; no los menciones si no vienen al caso):\n")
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

func entryCacheKey(e Entry) string {
	return fmt.Sprintf("%s|%d", e.ID, e.UpdatedAt.UnixNano())
}

func entryEmbedText(e Entry) string {
	return strings.TrimSpace(e.Context + " " + e.Error + " " + e.Solution + " " + strings.Join(e.Tags, " "))
}

func cosineSimilarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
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

func (s *Store) FilePath() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.filePath
}

// ImportJSON importa o actualiza entradas desde un archivo JSON (array de Entry o exportación de memoria).
func (s *Store) ImportJSON(srcPath string) (imported, updated int, err error) {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return 0, 0, err
	}
	var incoming []Entry
	if err := json.Unmarshal(raw, &incoming); err != nil {
		var single Entry
		if errSingle := json.Unmarshal(raw, &single); errSingle == nil && (single.Solution != "" || single.Error != "") {
			incoming = []Entry{single}
		} else {
			return 0, 0, fmt.Errorf("JSON inválido: %w", err)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()

	for _, in := range incoming {
		inErr := strings.TrimSpace(in.Error)
		inSol := strings.TrimSpace(in.Solution)
		if inSol == "" && inErr != "" {
			inSol = inErr
		} else if inErr == "" && inSol != "" {
			inErr = inSol
		}
		if inErr == "" && inSol == "" {
			continue
		}

		found := false
		for i := range s.items {
			if strings.EqualFold(s.items[i].Error, inErr) {
				s.items[i].Solution = inSol
				if in.Context != "" {
					s.items[i].Context = in.Context
				}
				if len(in.Tags) > 0 {
					s.items[i].Tags = in.Tags
				}
				s.items[i].Hits++
				s.items[i].UpdatedAt = now
				updated++
				found = true
				break
			}
		}

		if !found {
			id := in.ID
			if id == "" {
				id = fmt.Sprintf("err-%d", now.UnixNano()+int64(imported))
			}
			s.items = append(s.items, Entry{
				ID:        id,
				Context:   in.Context,
				Error:     inErr,
				Solution:  inSol,
				Tags:      in.Tags,
				Hits:      max(1, in.Hits),
				CreatedAt: now,
				UpdatedAt: now,
			})
			imported++
		}
	}

	if imported > 0 || updated > 0 {
		_ = s.saveLocked()
	}
	return imported, updated, nil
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

