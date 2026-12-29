package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/usuario/gollama/internal/llama"
)

// Conversation representa un hilo completo de chat.
type Conversation struct {
	ID        string          `json:"id"`
	Title     string          `json:"title"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	Messages  []llama.Message `json:"messages"`
}

// Store guarda conversaciones en memoria y las persiste en disco en formato JSON.
type Store struct {
	mu       sync.RWMutex
	filePath string
	items    map[string]*Conversation
}

// New crea el almacén de historial y carga datos previos si existen.
func New(dataDir string) (*Store, error) {
	s := &Store{
		filePath: filepath.Join(dataDir, "conversations.json"),
		items:    make(map[string]*Conversation),
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	_ = s.load()
	return s, nil
}

func (s *Store) List() []*Conversation {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*Conversation, 0, len(s.items))
	for _, c := range s.items {
		cp := *c
		cp.Messages = append([]llama.Message(nil), c.Messages...)
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

func (s *Store) GetOrCreate(id, firstPrompt string) *Conversation {
	s.mu.Lock()
	defer s.mu.Unlock()

	if id != "" {
		if c, ok := s.items[id]; ok {
			return c
		}
	}
	if id == "" {
		id = fmt.Sprintf("conv-%d", time.Now().UnixNano())
	}
	title := firstPrompt
	if len(title) > 48 {
		title = title[:48] + "..."
	}
	if title == "" {
		title = "Nueva conversación"
	}
	now := time.Now()
	c := &Conversation{
		ID:        id,
		Title:     title,
		CreatedAt: now,
		UpdatedAt: now,
		Messages:  []llama.Message{},
	}
	s.items[id] = c
	_ = s.saveLocked()
	return c
}

func (s *Store) Append(id string, msg llama.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := s.items[id]
	if !ok {
		return fmt.Errorf("conversación %s no encontrada", id)
	}
	c.Messages = append(c.Messages, msg)
	c.UpdatedAt = time.Now()
	return s.saveLocked()
}

func (s *Store) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.items[id]; !ok {
		return false
	}
	delete(s.items, id)
	_ = s.saveLocked()
	return true
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		return err
	}
	var list []*Conversation
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	for _, c := range list {
		s.items[c.ID] = c
	}
	return nil
}

func (s *Store) saveLocked() error {
	list := make([]*Conversation, 0, len(s.items))
	for _, c := range s.items {
		list = append(list, c)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}
