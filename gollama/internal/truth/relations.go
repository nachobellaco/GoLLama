package truth

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ConflictCheck resume duplicados y contradicciones detectados antes de guardar una nota nueva.
type ConflictCheck struct {
	Duplicate     *Entry
	Contradiction *Entry
	Similarity    float64
	Reason        string
}

// CheckBeforeSave busca entre notas activas si ya existe una igual/muy parecida o que diga lo contrario.
func (s *Store) CheckBeforeSave(candidate Entry) ConflictCheck {
	if s == nil {
		return ConflictCheck{}
	}
	existing, err := s.ListFiltered(QueryFilter{IncludeSuperseded: false})
	if err != nil || len(existing) == 0 {
		return ConflictCheck{}
	}
	candTitle := strings.ToLower(strings.TrimSpace(candidate.Title))
	candScript := strings.ToLower(strings.TrimSpace(candidate.Script))
	candTokens := tokenSet(candidate.Title + " " + candidate.Script + " " + candidate.Result)
	candPol := polarityOf(candidate)

	var bestDup *Entry
	bestSim := 0.0
	var conflict *Entry
	conflictReason := ""

	for i := range existing {
		e := &existing[i]
		if candidate.ID != "" && e.ID == candidate.ID {
			continue
		}
		eTitle := strings.ToLower(strings.TrimSpace(e.Title))
		eScript := strings.ToLower(strings.TrimSpace(e.Script))
		sim := jaccard(candTokens, tokenSet(e.Title+" "+e.Script+" "+e.Result))
		if candTitle != "" && candTitle == eTitle {
			sim = 1.0
		}
		sameScript := candScript != "" && candScript == eScript

		if sim >= 0.55 && sim > bestSim {
			bestSim = sim
			cp := *e
			bestDup = &cp
		}

		// Contradicción: mismo script o tema muy cercano con polaridad/resultado opuesto.
		if conflict == nil && (sameScript || sim >= 0.42) {
			ePol := polarityOf(*e)
			if candPol != 0 && ePol != 0 && candPol != ePol {
				cp := *e
				conflict = &cp
				conflictReason = fmt.Sprintf("Contradice a %s (%s · %s): %q", e.ID, KindBadge(e.Kind), VerifyBadge(e.Verification), e.Title)
			}
		}
	}

	out := ConflictCheck{
		Duplicate:     bestDup,
		Contradiction: conflict,
		Similarity:    bestSim,
		Reason:        conflictReason,
	}
	if out.Reason == "" && bestDup != nil {
		out.Reason = fmt.Sprintf("Parecida (%.0f%%) a %s: %q", bestSim*100, bestDup.ID, bestDup.Title)
	}
	return out
}

// FormatContextBlock devuelve notas autorizadas para el rol priorizando:
// 1) "probado" sobre "opinion_modelo", 2) valoración del usuario (+útil / -mal),
// 3) coincidencia de búsqueda. Excluye notas reemplazadas por otra más nueva.
func (s *Store) FormatContextBlock(role, query string, notesFound bool, limit int) string {
	if s == nil {
		return ""
	}
	if limit <= 0 {
		limit = 4
	}
	if notesFound && limit > 3 {
		limit = 3
	}
	role = NormalizeRole(role)
	entries, err := s.ListFiltered(QueryFilter{Role: role, IncludeSuperseded: false})
	if err != nil || len(entries) == 0 {
		return ""
	}
	qTerms := tokenize(query)

	type scored struct {
		e     Entry
		score int
	}
	var matches []scored
	for _, e := range entries {
		// Descartar opiniones de modelo muy mal valoradas por el usuario.
		if NormalizeVerification(e.Verification) != VerifyProven && (e.VotesDown-e.VotesUp) >= 3 {
			continue
		}
		lex := 1
		if len(qTerms) > 0 {
			lex = scoreEntry(e, qTerms)
		}
		if lex == 0 {
			continue
		}
		rank := lex * 3
		if NormalizeVerification(e.Verification) == VerifyProven {
			rank += 6
		}
		rank += (e.VotesUp - e.VotesDown) * 2
		if strings.Contains(strings.ToLower(query), "error") || strings.Contains(strings.ToLower(query), "fall") {
			if e.Kind == KindFailure || e.Kind == KindHiddenFix {
				rank += 3
			}
		}
		matches = append(matches, scored{e: e, score: rank})
	}
	if len(matches) == 0 {
		return ""
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].e.UpdatedAt > matches[j].e.UpdatedAt
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}

	var b strings.Builder
	b.WriteString("\n\n=== MEMORIA DE VERDAD (rol=")
	b.WriteString(role)
	if !notesFound {
		b.WriteString(" · prioridad porque las notas no cubren esta consulta")
	}
	b.WriteString(") ===\n")
	b.WriteString("Regla: confía primero en [PROBADO]; trata [OPINIÓN MODELO] solo como pista sin confirmar.\n")
	for _, m := range matches {
		e := m.e
		res := e.Result
		if r := []rune(res); len(r) > 280 {
			res = string(r[:280]) + "…"
		}
		fmt.Fprintf(&b, "- [%s | %s | %s | %s | +%d/-%d] %s => %s\n",
			VerifyBadge(e.Verification), KindBadge(e.Kind), e.RoleAccess, e.Lang, e.VotesUp, e.VotesDown, e.Title, res)
	}
	return b.String()
}

// ExportToText exporta toda la Memoria de Verdad (incluyendo reemplazadas) a un archivo de texto plano legible.
func (s *Store) ExportToText(destPath string) (int, error) {
	if s == nil {
		return 0, fmt.Errorf("memoria de verdad no inicializada")
	}
	entries, err := s.ListFiltered(QueryFilter{IncludeSuperseded: true})
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return 0, err
	}
	var b strings.Builder
	b.WriteString("# EXPORTACIÓN MEMORIA DE VERDAD - GOLLAMA\n")
	fmt.Fprintf(&b, "# Total registros: %d · Motor: %s\n\n", len(entries), s.Engine())
	for _, e := range entries {
		b.WriteString("=== VERDAD ===\n")
		fmt.Fprintf(&b, "ID: %s\n", e.ID)
		fmt.Fprintf(&b, "FECHA: %s\n", e.UpdatedAt)
		fmt.Fprintf(&b, "TIPO: %s\n", e.Kind)
		fmt.Fprintf(&b, "VERIFICACION: %s\n", e.Verification)
		fmt.Fprintf(&b, "ROL: %s\n", e.RoleAccess)
		fmt.Fprintf(&b, "LENGUAJE: %s\n", e.Lang)
		fmt.Fprintf(&b, "TITULO: %s\n", strings.ReplaceAll(e.Title, "\n", " "))
		fmt.Fprintf(&b, "SCRIPT: %s\n", e.Script)
		fmt.Fprintf(&b, "TAGS: %s\n", strings.Join(e.Tags, ","))
		fmt.Fprintf(&b, "REEMPLAZA_A: %s\n", e.SupersedesID)
		fmt.Fprintf(&b, "REEMPLAZADA_POR: %s\n", e.SupersededBy)
		fmt.Fprintf(&b, "VOTOS_UTIL: %d\n", e.VotesUp)
		fmt.Fprintf(&b, "VOTOS_MAL: %d\n", e.VotesDown)
		fmt.Fprintf(&b, "REVISADO: %v\n", e.Reviewed)
		b.WriteString("RESULTADO:\n")
		b.WriteString(strings.ReplaceAll(e.Result, "\r\n", "\n"))
		b.WriteString("\n---FIN---\n\n")
	}
	if err := os.WriteFile(destPath, []byte(b.String()), 0o644); err != nil {
		return 0, err
	}
	return len(entries), nil
}

// ImportFromText importa notas desde un archivo de texto exportado por GoLlama (o líneas simples "titulo | resultado").
// Devuelve (importadas, actualizadas, omitidas, err).
func (s *Store) ImportFromText(srcPath string) (imported, updated, skipped int, err error) {
	if s == nil {
		return 0, 0, 0, fmt.Errorf("memoria de verdad no inicializada")
	}
	raw, err := os.ReadFile(strings.TrimSpace(srcPath))
	if err != nil {
		return 0, 0, 0, err
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")

	existingList, _ := s.ListFiltered(QueryFilter{IncludeSuperseded: true})
	byID := make(map[string]Entry, len(existingList))
	for _, e := range existingList {
		byID[e.ID] = e
	}

	if strings.Contains(text, "=== VERDAD ===") {
		blocks := strings.Split(text, "=== VERDAD ===")
		for _, blk := range blocks[1:] {
			if end := strings.Index(blk, "---FIN---"); end != -1 {
				blk = blk[:end]
			}
			e := parseTextBlock(blk)
			if e.Title == "" || e.Result == "" {
				skipped++
				continue
			}
			if old, exists := byID[e.ID]; exists && e.ID != "" {
				if old.Result == e.Result && old.Title == e.Title && old.RoleAccess == e.RoleAccess {
					skipped++
					continue
				}
				if uErr := s.Update(e, "importar-txt"); uErr == nil {
					updated++
				} else {
					skipped++
				}
				continue
			}
			e.Reviewed = false
			if _, _, _, sErr := s.saveEntry(e); sErr == nil {
				imported++
			} else {
				skipped++
			}
		}
		return imported, updated, skipped, nil
	}

	// Respaldo: líneas simples "titulo | resultado" (siempre marcadas como opinión hasta probarlas).
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		parts := strings.SplitN(t, "|", 2)
		if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			skipped++
			continue
		}
		_, _, _, sErr := s.SaveFromModel(Entry{
			RoleAccess: "todos",
			Lang:       "general",
			Kind:       KindNote,
			Title:      strings.TrimSpace(parts[0]),
			Result:     strings.TrimSpace(parts[1]),
			Tags:       []string{"importado"},
		})
		if sErr == nil {
			imported++
		} else {
			skipped++
		}
	}
	return imported, updated, skipped, nil
}

func parseTextBlock(blk string) Entry {
	var e Entry
	lines := strings.Split(blk, "\n")
	inRes := false
	var resLines []string
	for _, line := range lines {
		if inRes {
			resLines = append(resLines, line)
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if trimmed == "RESULTADO:" {
			inRes = true
			continue
		}
		eq := strings.IndexByte(trimmed, ':')
		if eq <= 0 {
			continue
		}
		k := strings.ToUpper(strings.TrimSpace(trimmed[:eq]))
		v := strings.TrimSpace(trimmed[eq+1:])
		switch k {
		case "ID":
			e.ID = v
		case "FECHA":
			e.UpdatedAt = v
		case "TIPO":
			e.Kind = NormalizeKind(v)
		case "VERIFICACION":
			e.Verification = NormalizeVerification(v)
		case "ROL":
			e.RoleAccess = NormalizeRole(v)
		case "LENGUAJE":
			e.Lang = v
		case "TITULO":
			e.Title = v
		case "SCRIPT":
			e.Script = v
		case "TAGS":
			for _, t := range strings.Split(v, ",") {
				if tt := strings.TrimSpace(t); tt != "" {
					e.Tags = append(e.Tags, tt)
				}
			}
		case "REEMPLAZA_A":
			e.SupersedesID = v
		case "REEMPLAZADA_POR":
			e.SupersededBy = v
		case "VOTOS_UTIL":
			e.VotesUp, _ = strconv.Atoi(v)
		case "VOTOS_MAL":
			e.VotesDown, _ = strconv.Atoi(v)
		case "REVISADO":
			e.Reviewed = strings.EqualFold(v, "true") || v == "1"
		}
	}
	e.Result = strings.TrimSpace(strings.Join(resLines, "\n"))
	if e.Kind == "" {
		e.Kind = KindNote
	}
	if e.Verification == "" {
		e.Verification = VerifyOpinion
	}
	return e
}

func tokenSet(s string) map[string]bool {
	out := make(map[string]bool)
	for _, t := range tokenize(s) {
		out[t] = true
	}
	return out
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func polarityOf(e Entry) int {
	low := strings.ToLower(e.Title + " " + e.Result)
	if e.Kind == KindSuccess {
		if strings.Contains(low, "no funciona") || strings.Contains(low, "falla") || strings.Contains(low, "inválid") {
			return -1
		}
		return 1
	}
	if e.Kind == KindFailure {
		if strings.Contains(low, "resuelto") || strings.Contains(low, "verificado ok") || strings.Contains(low, "corregido") {
			return 0
		}
		return -1
	}
	pos := strings.Contains(low, "funciona") || strings.Contains(low, "sin fallos") || strings.Contains(low, "correcto") || strings.Contains(low, " exit=0") || strings.Contains(low, "aprobado")
	neg := strings.Contains(low, "no funciona") || strings.Contains(low, "falla") || strings.Contains(low, "error") || strings.Contains(low, "roto") || strings.Contains(low, "contradic")
	if pos && !neg {
		return 1
	}
	if neg && !pos {
		return -1
	}
	return 0
}
