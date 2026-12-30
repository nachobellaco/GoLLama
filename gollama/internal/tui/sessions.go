package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/usuario/gollama/internal/llama"
)

type savedMessage struct {
	Kind   msgKind `json:"kind"`
	Prefix string  `json:"prefix"`
	Text   string  `json:"text"`
}

type savedSession struct {
	ID            string          `json:"id"`
	Title         string          `json:"title"`
	UpdatedAt     time.Time       `json:"updated_at"`
	Profile       string          `json:"profile"`
	M1Used        int             `json:"m1_used"`
	M2Used        int             `json:"m2_used"`
	SessionTokens int             `json:"session_tokens"`
	Messages      []savedMessage  `json:"messages"`
	History       []llama.Message `json:"history"`
}

type sessionMeta struct {
	ID        string
	Title     string
	UpdatedAt time.Time
	Profile   string
	MsgCount  int
	Path      string
}

func (a *app) sessionsDir() string {
	d := strings.TrimSpace(a.cfg.DataDir)
	if d == "" {
		d = "data"
	}
	return filepath.Join(d, "sessions")
}

func (a *app) deriveSessionTitle() string {
	for _, m := range a.messages {
		if m.kind == msgUser && strings.TrimSpace(m.text) != "" {
			return truncateOneLine(m.text, 48)
		}
	}
	if len(a.messages) > 0 {
		return truncateOneLine(a.messages[len(a.messages)-1].text, 48)
	}
	return "Sesión sin título"
}

func (a *app) saveCurrentSession(quiet bool) (string, error) {
	dir := a.sessionsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	now := time.Now()
	id := a.currentSessionID
	if id == "" {
		id = "ses-" + now.Format("20060102-150405")
		a.currentSessionID = id
	}

	msgs := make([]savedMessage, 0, len(a.messages))
	for _, m := range a.messages {
		msgs = append(msgs, savedMessage{
			Kind:   m.kind,
			Prefix: m.prefix,
			Text:   m.text,
		})
	}
	snap := savedSession{
		ID:            id,
		Title:         a.deriveSessionTitle(),
		UpdatedAt:     now,
		Profile:       a.cfg.ActiveProfile().Name,
		M1Used:        a.ctxM1.used,
		M2Used:        a.ctxM2.used,
		SessionTokens: a.sessionTokens,
		Messages:      msgs,
		History:       a.history,
	}
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, id+".json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return "", err
	}
	a.logEvent("SESSION_SAVE", fmt.Sprintf("id=%s msgs=%d path=%s", id, len(msgs), path))
	if !quiet {
		a.addLog(msgOK, fmt.Sprintf("Sesión guardada (%s): %s", id, snap.Title))
	}
	return path, nil
}

func (a *app) listSavedSessions() []sessionMeta {
	dir := a.sessionsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []sessionMeta
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var s savedSession
		if err := json.Unmarshal(raw, &s); err != nil {
			continue
		}
		id := s.ID
		if id == "" {
			id = strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		}
		out = append(out, sessionMeta{
			ID:        id,
			Title:     firstNonEmpty(s.Title, "Sesión sin título"),
			UpdatedAt: s.UpdatedAt,
			Profile:   firstNonEmpty(s.Profile, "charla"),
			MsgCount:  len(s.Messages),
			Path:      p,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

func (a *app) loadSavedSession(id string) error {
	cleanID := filepath.Base(strings.TrimSpace(id))
	if cleanID == "" || cleanID == "." {
		return fmt.Errorf("id de sesión inválido")
	}
	if !strings.HasSuffix(cleanID, ".json") {
		cleanID += ".json"
	}
	path := filepath.Join(a.sessionsDir(), cleanID)
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var s savedSession
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	msgs := make([]chatLine, 0, len(s.Messages))
	for _, m := range s.Messages {
		msgs = append(msgs, chatLine{kind: m.Kind, prefix: m.Prefix, text: m.Text})
	}
	a.currentSessionID = s.ID
	a.messages = msgs
	a.history = s.History
	a.ctxM1.used = s.M1Used
	a.ctxM2.used = s.M2Used
	a.sessionTokens = s.SessionTokens
	a.scrollLines = 0
	if s.Profile != "" {
		a.cfg.SetProfile(s.Profile)
	}
	a.panel = panelNone
	a.logEvent("SESSION_LOAD", fmt.Sprintf("id=%s msgs=%d perfil=%s", s.ID, len(msgs), s.Profile))
	a.addLog(msgOK, fmt.Sprintf("Sesión reanudada: %s (%d mensajes).", s.Title, len(msgs)))
	return nil
}

func (a *app) deleteSavedSession(id string) error {
	cleanID := filepath.Base(strings.TrimSpace(id))
	if cleanID == "" || cleanID == "." {
		return fmt.Errorf("id inválido")
	}
	if !strings.HasSuffix(cleanID, ".json") {
		cleanID += ".json"
	}
	path := filepath.Join(a.sessionsDir(), cleanID)
	if err := os.Remove(path); err != nil {
		return err
	}
	if a.currentSessionID == strings.TrimSuffix(cleanID, ".json") {
		a.currentSessionID = ""
	}
	a.logEvent("SESSION_DELETE", fmt.Sprintf("id=%s", cleanID))
	return nil
}

func (a *app) renderSessionsPanel(out *strings.Builder, width, height, startRow int, writeLine func(string, string), linesDrawn *int) {
	sessions := a.listSavedSessions()
	writeLine(ansiBold+ansiFgCyan, fmt.Sprintf("SESIONES GUARDADAS (%d) · clic para reanudar · data/sessions/ — [Esc] volver", len(sessions)))

	if *linesDrawn < height {
		rowNum := startRow + *linesDrawn
		out.WriteString(ansiBgPanel + " ")
		bSave := " [Guardar actual] "
		bNew := " [Nueva sesión] "
		bClose := " [Esc: Cerrar] "
		x := 2
		out.WriteString(ansiBgBtnYes + ansiFgWhite + bSave + ansiReset + ansiBgPanel + " ")
		a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(bSave) - 1, y: rowNum, action: "session_save"})
		x += utf8.RuneCountInString(bSave) + 1
		out.WriteString(ansiBgBtnAct + ansiFgWhite + bNew + ansiReset + ansiBgPanel + " ")
		a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(bNew) - 1, y: rowNum, action: "session_new"})
		x += utf8.RuneCountInString(bNew) + 1
		out.WriteString(ansiBgBtn + ansiFgWhite + bClose + ansiReset + ansiBgPanel)
		a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(bClose) - 1, y: rowNum, action: "close_panel"})
		x += utf8.RuneCountInString(bClose)
		out.WriteString(strings.Repeat(" ", max(0, width-x+1)) + ansiReset + "\r\n")
		(*linesDrawn)++
	}

	writeLine(ansiFgMuted, "")
	if len(sessions) == 0 {
		writeLine(ansiFgMuted, "Aún no hay sesiones guardadas. Pulsa [Guardar actual] o escribe /sesiones guardar.")
		return
	}

	avail := max(1, height-*linesDrawn)
	if a.panelScroll > max(0, len(sessions)-avail) {
		a.panelScroll = max(0, len(sessions)-avail)
	}
	end := min(len(sessions), a.panelScroll+avail)
	for i := a.panelScroll; i < end && *linesDrawn < height; i++ {
		s := sessions[i]
		rowNum := startRow + *linesDrawn
		marker := "  "
		if s.ID == a.currentSessionID {
			marker = "* "
		}
		openLbl := fmt.Sprintf(" %s[%s] %s (%d msg · %s) ", marker, s.UpdatedAt.Format("02/01 15:04"), truncateOneLine(s.Title, max(16, width-42)), s.MsgCount, s.Profile)
		delLbl := " [Borrar] "
		openW := max(10, width-utf8.RuneCountInString(delLbl)-3)
		openText := padOrTrim(openLbl, openW)

		out.WriteString(ansiBgPanel + " ")
		x := 2
		rowBG := ansiBgBtn
		if s.ID == a.currentSessionID {
			rowBG = ansiBgBtnAct
		}
		out.WriteString(rowBG + ansiFgWhite + openText + ansiReset + ansiBgPanel + " ")
		a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(openText) - 1, y: rowNum, action: "session_load:" + s.ID})
		x += utf8.RuneCountInString(openText) + 1
		out.WriteString(ansiBgBtnNo + ansiFgWhite + delLbl + ansiReset + ansiBgPanel)
		a.buttons = append(a.buttons, btnRect{x1: x, x2: x + utf8.RuneCountInString(delLbl) - 1, y: rowNum, action: "session_del:" + s.ID})
		x += utf8.RuneCountInString(delLbl)
		out.WriteString(strings.Repeat(" ", max(0, width-x+1)) + ansiReset + "\r\n")
		(*linesDrawn)++
	}
}
