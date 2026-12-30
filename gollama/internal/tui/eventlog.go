package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxInMemoryLogs = 300

// eventLogger registra cada evento del programa en memoria (para /log) y en data/events.log.
type eventLogger struct {
	mu       sync.Mutex
	filePath string
	file     *os.File
	entries  []string
}

func newEventLogger(dataDir string) *eventLogger {
	if dataDir == "" {
		dataDir = "./data"
	}
	_ = os.MkdirAll(dataDir, 0o755)
	p := filepath.Join(dataDir, "events.log")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		f = nil
	}
	return &eventLogger{
		filePath: p,
		file:     f,
		entries:  make([]string, 0, 64),
	}
}

func (l *eventLogger) Path() string {
	if l == nil {
		return "data/events.log"
	}
	return l.filePath
}

func (l *eventLogger) Log(category, detail string) {
	if l == nil {
		return
	}
	ts := time.Now().Format("2006-01-02 15:04:05")
	line := fmt.Sprintf("[%s] [%-14s] %s", ts, category, detail)

	l.mu.Lock()
	defer l.mu.Unlock()

	l.entries = append(l.entries, line)
	if len(l.entries) > maxInMemoryLogs {
		l.entries = l.entries[len(l.entries)-maxInMemoryLogs:]
	}
	if l.file != nil {
		_, _ = l.file.WriteString(line + "\n")
	}
}

func (l *eventLogger) Entries() []string {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.entries))
	copy(out, l.entries)
	return out
}

func (l *eventLogger) Clear() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = nil
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	f, err := os.OpenFile(l.filePath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	l.file = f
	return nil
}

func (l *eventLogger) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}
