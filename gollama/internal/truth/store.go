package truth

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxVolumeBytes fija el tamaño máximo por volumen SQLite/JSON (5 MB) antes de rotar al siguiente archivo.
const MaxVolumeBytes int64 = 5 * 1024 * 1024

const (
	EngineSQLite3 = "sqlite3"
	EngineJSON    = "json"

	KindSuccess    = "exito"
	KindFailure    = "fallo"
	KindHiddenFix  = "fallo_oculto"
	KindNote       = "nota"

	VerifyProven  = "probado"        // Probado de verdad por script/auditoría real o confirmación humana de prueba.
	VerifyOpinion = "opinion_modelo" // Solo lo dijo un modelo (sin prueba ejecutable detrás).
)

// HistoryEntry guarda la versión anterior de una nota cada vez que alguien la edita.
type HistoryEntry struct {
	ID           int64  `json:"id"`
	TruthID      string `json:"truth_id"`
	EditedAt     string `json:"edited_at"`
	EditedBy     string `json:"edited_by"`
	PrevTitle    string `json:"prev_title"`
	PrevResult   string `json:"prev_result"`
	PrevRole     string `json:"prev_role"`
	PrevKind     string `json:"prev_kind"`
	PrevVerify   string `json:"prev_verificacion"`
	PrevTags     string `json:"prev_tags"`
	PrevScript   string `json:"prev_script,omitempty"`
}

// Entry representa una nota de la Memoria de Verdad (éxito probado, fallo aprendido, fallo oculto arreglado u opinión).
type Entry struct {
	ID           string         `json:"id"`
	CreatedAt    string         `json:"created_at"`
	UpdatedAt    string         `json:"updated_at"`
	RoleAccess   string         `json:"rol_acceso"`   // "todos", "agente", "programador", "charla"
	Lang         string         `json:"lenguaje"`     // "py", "go", "js", "sh", "general"
	Kind         string         `json:"tipo"`         // "exito", "fallo", "fallo_oculto", "nota"
	Verification string         `json:"verificacion"` // "probado" | "opinion_modelo"
	Title        string         `json:"titulo"`
	Script       string         `json:"script,omitempty"`
	Result       string         `json:"resultado"`
	Tags         []string       `json:"etiquetas,omitempty"`
	SupersedesID string         `json:"reemplaza_a,omitempty"`
	SupersededBy string         `json:"reemplazada_por,omitempty"`
	VotesUp      int            `json:"votos_util"`
	VotesDown    int            `json:"votos_mal"`
	Reviewed     bool           `json:"revisado"`
	Volume       string         `json:"volumen,omitempty"`
	History      []HistoryEntry `json:"historia,omitempty"` // usado en respaldo JSON
}

// VolumeInfo describe un archivo de volumen (verdad_001.db o verdad_001.json).
type VolumeInfo struct {
	Name        string
	Path        string
	SizeBytes   int64
	RecordCount int
	Engine      string
	Active      bool
}

// Stats resume el estado general de la Memoria de Verdad.
type Stats struct {
	Dir               string
	Engine            string
	VolumeCount       int
	ActiveVolume      string
	ActiveBytes       int64
	TotalBytes        int64
	TotalRecords      int
	ActiveRecords     int
	UnreadCount       int
	EstRemainingNotes int
}

// QueryFilter agrupa filtros combinables (rol, fecha, tipo, texto e inclusión de reemplazadas).
type QueryFilter struct {
	Query             string
	Role              string // "", "todos_filtro", "agente", "programador", "charla"
	Date              string // "", "todas", "hoy", "semana", "mes"
	Kind              string // "", "todos", "exito", "fallo", "fallo_oculto", "nota"
	IncludeSuperseded bool
}

// Store gestiona volúmenes shardeados de 5 MB en data/verdad/ usando sqlite3 nativo si está instalado
// (con respaldo transparente a volúmenes JSON de 5 MB si sqlite3 no existe en el sistema).
type Store struct {
	mu        sync.Mutex
	dir       string
	engine    string
	sqliteBin string
}

var reVolNum = regexp.MustCompile(`^verdad_(\d+)\.(db|json)$`)

// NormalizeRole normaliza un rol de acceso válido.
func NormalizeRole(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "agente", "agent":
		return "agente"
	case "programador", "prog", "code", "coder", "dev":
		return "programador"
	case "charla", "chat":
		return "charla"
	default:
		return "todos"
	}
}

// NextRole rota el rol de acceso al siguiente valor.
func NextRole(cur string) string {
	switch NormalizeRole(cur) {
	case "todos":
		return "programador"
	case "programador":
		return "agente"
	case "agente":
		return "charla"
	default:
		return "todos"
	}
}

// NormalizeKind normaliza el tipo de nota.
func NormalizeKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "fallo", "error", "fail":
		return KindFailure
	case "fallo_oculto", "oculto", "hidden":
		return KindHiddenFix
	case "nota", "opinion", "opinión":
		return KindNote
	default:
		return KindSuccess
	}
}

// NormalizeVerification normaliza el nivel de prueba.
func NormalizeVerification(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "probado", "probada", "verificado", "verificada", "tested":
		return VerifyProven
	default:
		return VerifyOpinion
	}
}

// VerifyBadge devuelve la etiqueta corta visible en TUI y prompts.
func VerifyBadge(v string) string {
	if NormalizeVerification(v) == VerifyProven {
		return "PROBADO"
	}
	return "OPINIÓN MODELO"
}

// KindBadge devuelve la etiqueta corta del tipo de nota.
func KindBadge(k string) string {
	switch NormalizeKind(k) {
	case KindFailure:
		return "FALLO"
	case KindHiddenFix:
		return "FALLO OCULTO"
	case KindNote:
		return "NOTA"
	default:
		return "ÉXITO"
	}
}

// RoleCanRead decide si un rol de modelo puede consultar un registro de verdad.
func RoleCanRead(modelRole, entryRole string) bool {
	mr := NormalizeRole(modelRole)
	er := NormalizeRole(entryRole)
	if er == "todos" || mr == "agente" {
		return true
	}
	return mr == er
}

// Open inicializa data/verdad/ y prepara el primer volumen.
func Open(dataDir string) (*Store, error) {
	dir := filepath.Join(dataDir, "verdad")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("no se pudo crear %s: %w", dir, err)
	}
	bin, _ := exec.LookPath("sqlite3")
	engine := EngineJSON
	if bin != "" {
		engine = EngineSQLite3
	}
	s := &Store{
		dir:       dir,
		engine:    engine,
		sqliteBin: bin,
	}
	if _, err := s.ensureActiveVolumeLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

// Engine devuelve "sqlite3" o "json".
func (s *Store) Engine() string {
	if s == nil {
		return EngineJSON
	}
	return s.engine
}

// Dir devuelve la ruta del directorio donde viven los volúmenes.
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// Stats devuelve el resumen completo de volúmenes, espacio, sin leer y notas estimadas restantes.
func (s *Store) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	vols := s.listVolumesLocked()
	st := Stats{
		Dir:         s.dir,
		Engine:      s.engine,
		VolumeCount: len(vols),
	}
	for _, v := range vols {
		st.TotalBytes += v.SizeBytes
		st.TotalRecords += v.RecordCount
		if v.Active {
			st.ActiveVolume = v.Name
			st.ActiveBytes = v.SizeBytes
		}
		if entries, err := s.readVolumeLocked(v.Path); err == nil {
			for _, e := range entries {
				if !e.Reviewed {
					st.UnreadCount++
				}
				if e.SupersededBy == "" {
					st.ActiveRecords++
				}
			}
		}
	}
	avgBytes := int64(900)
	if st.TotalRecords > 0 && st.TotalBytes > 0 {
		if calc := st.TotalBytes / int64(st.TotalRecords); calc > 200 {
			avgBytes = calc
		}
	}
	remainingBytes := MaxVolumeBytes - st.ActiveBytes
	if remainingBytes < 0 {
		remainingBytes = 0
	}
	st.EstRemainingNotes = int(remainingBytes / avgBytes)
	return st
}

// Volumes lista todos los volúmenes ordenados.
func (s *Store) Volumes() []VolumeInfo {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listVolumesLocked()
}

// SaveVerified guarda una nota verificada por prueba real (solo usar desde flujos de ejecución/auditoría real o aprobación humana explícita).
// Devuelve (entry, nombreVolumen, rotóANuevoVolumen, err).
func (s *Store) SaveVerified(e Entry) (Entry, string, bool, error) {
	e.Verification = VerifyProven
	return s.saveEntry(e)
}

// SaveFromModel garantiza por diseño que un modelo NUNCA pueda marcar una nota como "probado" sin prueba real.
func (s *Store) SaveFromModel(e Entry) (Entry, string, bool, error) {
	e.Verification = VerifyOpinion
	e.Reviewed = false
	if e.Kind == "" {
		e.Kind = KindNote
	}
	return s.saveEntry(e)
}

func (s *Store) saveEntry(e Entry) (Entry, string, bool, error) {
	if s == nil {
		return Entry{}, "", false, errors.New("memoria de verdad no inicializada")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveEntryLocked(e)
}

func (s *Store) saveEntryLocked(e Entry) (Entry, string, bool, error) {
	now := time.Now().Format("2006-01-02 15:04:05")
	if strings.TrimSpace(e.ID) == "" {
		e.ID = fmt.Sprintf("ver-%d", time.Now().UnixNano())
	}
	if strings.TrimSpace(e.CreatedAt) == "" {
		e.CreatedAt = now
	}
	e.UpdatedAt = now
	e.RoleAccess = NormalizeRole(e.RoleAccess)
	e.Lang = firstNonEmpty(strings.ToLower(strings.TrimSpace(e.Lang)), "general")
	e.Kind = NormalizeKind(e.Kind)
	e.Verification = NormalizeVerification(e.Verification)
	e.Title = strings.TrimSpace(e.Title)
	e.Script = strings.TrimSpace(e.Script)
	e.Result = strings.TrimSpace(e.Result)
	if e.Title == "" {
		return Entry{}, "", false, errors.New("el título no puede estar vacío")
	}
	if e.Result == "" {
		return Entry{}, "", false, errors.New("el resultado no puede estar vacío")
	}

	activePath, err := s.ensureActiveVolumeLocked()
	if err != nil {
		return Entry{}, "", false, err
	}
	rotated := false
	estBytes := int64(len(e.Title) + len(e.Result) + len(e.Script) + 320)
	if fi, stErr := os.Stat(activePath); stErr == nil && fi.Size()+estBytes >= MaxVolumeBytes {
		activePath, err = s.createNextVolumeLocked()
		if err != nil {
			return Entry{}, "", false, err
		}
		rotated = true
	}

	e.Volume = filepath.Base(activePath)
	if s.engine == EngineSQLite3 && strings.HasSuffix(activePath, ".db") {
		if err := s.sqliteInsert(activePath, e); err != nil {
			return Entry{}, "", rotated, err
		}
	} else {
		if err := s.jsonUpsert(activePath, e); err != nil {
			return Entry{}, "", rotated, err
		}
	}

	// Si la nueva nota reemplaza a una vieja, marcar la vieja como reemplazada.
	if e.SupersedesID != "" && e.SupersedesID != e.ID {
		_ = s.markSupersededLocked(e.SupersedesID, e.ID)
	}
	return e, e.Volume, rotated, nil
}

// ReplaceEntry guarda una nueva nota marcando la nota `oldID` como reemplazada por la nueva.
func (s *Store) ReplaceEntry(oldID string, newEntry Entry) (Entry, string, bool, error) {
	newEntry.SupersedesID = strings.TrimSpace(oldID)
	return s.saveEntry(newEntry)
}

func (s *Store) markSupersededLocked(oldID, newID string) error {
	for _, v := range s.listVolumesLocked() {
		entries, err := s.readVolumeLocked(v.Path)
		if err != nil {
			continue
		}
		for _, old := range entries {
			if old.ID != oldID {
				continue
			}
			old.SupersededBy = newID
			old.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
			if s.engine == EngineSQLite3 && strings.HasSuffix(v.Path, ".db") {
				return s.sqliteUpdate(v.Path, old)
			}
			return s.jsonUpsert(v.Path, old)
		}
	}
	return nil
}

// ListAll consulta registros a través de TODOS los volúmenes (compatibilidad directa).
func (s *Store) ListAll(query, roleFilter string) ([]Entry, error) {
	return s.ListFiltered(QueryFilter{Query: query, Role: roleFilter, IncludeSuperseded: true})
}

// ListFiltered consulta registros aplicando filtros de rol, fecha, tipo, texto y estado de reemplazo.
func (s *Store) ListFiltered(f QueryFilter) ([]Entry, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listFilteredLocked(f), nil
}

func (s *Store) listFilteredLocked(f QueryFilter) []Entry {
	var all []Entry
	for _, v := range s.listVolumesLocked() {
		entries, err := s.readVolumeLocked(v.Path)
		if err != nil {
			continue
		}
		for i := range entries {
			entries[i].Volume = v.Name
			all = append(all, entries[i])
		}
	}

	rf := strings.ToLower(strings.TrimSpace(f.Role))
	kf := strings.ToLower(strings.TrimSpace(f.Kind))
	cutoff := dateCutoff(f.Date)
	qTerms := tokenize(f.Query)

	var out []Entry
	for _, e := range all {
		if !f.IncludeSuperseded && e.SupersededBy != "" {
			continue
		}
		if rf == "agente" || rf == "programador" || rf == "charla" {
			if !RoleCanRead(rf, e.RoleAccess) {
				continue
			}
		}
		if kf != "" && kf != "todos" && NormalizeKind(e.Kind) != NormalizeKind(kf) {
			continue
		}
		if !cutoff.IsZero() {
			if ts, err := parseEntryTime(e.UpdatedAt); err == nil && ts.Before(cutoff) {
				continue
			}
		}
		if len(qTerms) > 0 && scoreEntry(e, qTerms) == 0 {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out
}

// Update actualiza un registro guardando automáticamente la versión anterior en historia.
func (s *Store) Update(e Entry, editedBy string) error {
	if s == nil {
		return errors.New("memoria de verdad no inicializada")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	id := strings.TrimSpace(e.ID)
	if id == "" {
		return errors.New("id de registro vacío")
	}
	editedBy = firstNonEmpty(strings.TrimSpace(editedBy), "usuario")
	now := time.Now().Format("2006-01-02 15:04:05")

	for _, v := range s.listVolumesLocked() {
		entries, err := s.readVolumeLocked(v.Path)
		if err != nil {
			continue
		}
		for _, old := range entries {
			if old.ID != id {
				continue
			}
			hist := HistoryEntry{
				TruthID:    old.ID,
				EditedAt:   now,
				EditedBy:   editedBy,
				PrevTitle:  old.Title,
				PrevResult: old.Result,
				PrevRole:   old.RoleAccess,
				PrevKind:   old.Kind,
				PrevVerify: old.Verification,
				PrevTags:   strings.Join(old.Tags, ","),
				PrevScript: old.Script,
			}
			// Preservar campos no reescritos explícitamente.
			e.CreatedAt = old.CreatedAt
			e.UpdatedAt = now
			e.RoleAccess = NormalizeRole(firstNonEmpty(e.RoleAccess, old.RoleAccess))
			e.Lang = firstNonEmpty(strings.ToLower(strings.TrimSpace(e.Lang)), old.Lang)
			e.Kind = NormalizeKind(firstNonEmpty(e.Kind, old.Kind))
			e.Verification = NormalizeVerification(firstNonEmpty(e.Verification, old.Verification))
			e.Title = strings.TrimSpace(firstNonEmpty(e.Title, old.Title))
			e.Result = strings.TrimSpace(firstNonEmpty(e.Result, old.Result))
			if e.Script == "" {
				e.Script = old.Script
			}
			if e.SupersedesID == "" {
				e.SupersedesID = old.SupersedesID
			}
			if e.SupersededBy == "" {
				e.SupersededBy = old.SupersededBy
			}
			e.Volume = v.Name

			if s.engine == EngineSQLite3 && strings.HasSuffix(v.Path, ".db") {
				_ = s.sqliteInsertHistory(v.Path, hist)
				return s.sqliteUpdate(v.Path, e)
			}
			hist.ID = time.Now().UnixNano()
			e.History = append(old.History, hist)
			return s.jsonUpsert(v.Path, e)
		}
	}
	return fmt.Errorf("no se encontró el registro %s en ningún volumen", id)
}

// Vote suma un voto útil (+1) o un voto malo (-1) y marca la nota como revisada.
func (s *Store) Vote(id string, helpful bool) error {
	if s == nil {
		return errors.New("memoria de verdad no inicializada")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, v := range s.listVolumesLocked() {
		entries, err := s.readVolumeLocked(v.Path)
		if err != nil {
			continue
		}
		for _, old := range entries {
			if old.ID != id {
				continue
			}
			if helpful {
				old.VotesUp++
			} else {
				old.VotesDown++
			}
			old.Reviewed = true
			if s.engine == EngineSQLite3 && strings.HasSuffix(v.Path, ".db") {
				return s.sqliteUpdate(v.Path, old)
			}
			return s.jsonUpsert(v.Path, old)
		}
	}
	return fmt.Errorf("no se encontró el registro %s", id)
}

// MarkReviewed marca una nota (o todas si id == "") como revisada por el usuario.
func (s *Store) MarkReviewed(id string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, v := range s.listVolumesLocked() {
		entries, err := s.readVolumeLocked(v.Path)
		if err != nil {
			continue
		}
		changed := false
		for i := range entries {
			if id == "" || entries[i].ID == id {
				if !entries[i].Reviewed {
					entries[i].Reviewed = true
					changed = true
					if s.engine == EngineSQLite3 && strings.HasSuffix(v.Path, ".db") {
						_ = s.sqliteUpdate(v.Path, entries[i])
					}
				}
			}
		}
		if changed && !(s.engine == EngineSQLite3 && strings.HasSuffix(v.Path, ".db")) {
			_ = s.writeJSONVolume(v.Path, entries)
		}
		if id != "" && changed {
			return nil
		}
	}
	return nil
}

// GetHistory devuelve el historial de versiones previas de un registro (del más reciente al más antiguo).
func (s *Store) GetHistory(id string) ([]HistoryEntry, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, v := range s.listVolumesLocked() {
		if s.engine == EngineSQLite3 && strings.HasSuffix(v.Path, ".db") {
			rows, err := s.sqliteListHistory(v.Path, id)
			if err == nil && len(rows) > 0 {
				return rows, nil
			}
			continue
		}
		entries, err := s.readVolumeLocked(v.Path)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.ID == id {
				out := make([]HistoryEntry, len(e.History))
				for i := range e.History {
					out[len(e.History)-1-i] = e.History[i]
				}
				return out, nil
			}
		}
	}
	return nil, nil
}

// RevertToHistory restaura una nota a una versión anterior (guardando el estado actual en historia antes).
func (s *Store) RevertToHistory(id string, h HistoryEntry) error {
	var tags []string
	for _, t := range strings.Split(h.PrevTags, ",") {
		if tt := strings.TrimSpace(t); tt != "" {
			tags = append(tags, tt)
		}
	}
	return s.Update(Entry{
		ID:           id,
		Title:        h.PrevTitle,
		Result:       h.PrevResult,
		RoleAccess:   h.PrevRole,
		Kind:         h.PrevKind,
		Verification: h.PrevVerify,
		Tags:         tags,
		Script:       h.PrevScript,
		Reviewed:     true,
	}, "restaurar-historia")
}

// Delete elimina un registro del volumen que lo contiene.
func (s *Store) Delete(id string) error {
	if s == nil {
		return errors.New("memoria de verdad no inicializada")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("id vacío")
	}
	for _, v := range s.listVolumesLocked() {
		entries, err := s.readVolumeLocked(v.Path)
		if err != nil {
			continue
		}
		found := false
		for _, old := range entries {
			if old.ID == id {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		if s.engine == EngineSQLite3 && strings.HasSuffix(v.Path, ".db") {
			sql := fmt.Sprintf("DELETE FROM verdades WHERE id = %s;", sqlHex(id))
			_, err := s.runSQLite(v.Path, sql, false)
			return err
		}
		var kept []Entry
		for _, old := range entries {
			if old.ID != id {
				kept = append(kept, old)
			}
		}
		return s.writeJSONVolume(v.Path, kept)
	}
	return fmt.Errorf("no se encontró el registro %s", id)
}

// --- Gestión interna de volúmenes de 5 MB ---

func (s *Store) listVolumesLocked() []VolumeInfo {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	type numbered struct {
		num  int
		info VolumeInfo
	}
	var items []numbered
	for _, de := range des {
		if de.IsDir() {
			continue
		}
		m := reVolNum.FindStringSubmatch(de.Name())
		if len(m) < 3 {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		p := filepath.Join(s.dir, de.Name())
		fi, err := de.Info()
		size := int64(0)
		if err == nil {
			size = fi.Size()
		}
		eng := EngineJSON
		if m[2] == "db" {
			eng = EngineSQLite3
		}
		count := 0
		if entries, rErr := s.readVolumeLocked(p); rErr == nil {
			count = len(entries)
		}
		items = append(items, numbered{
			num: n,
			info: VolumeInfo{
				Name:        de.Name(),
				Path:        p,
				SizeBytes:   size,
				RecordCount: count,
				Engine:      eng,
			},
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].num < items[j].num
	})
	out := make([]VolumeInfo, len(items))
	for i := range items {
		out[i] = items[i].info
	}
	for i := len(out) - 1; i >= 0; i-- {
		if out[i].Engine == s.engine {
			out[i].Active = true
			break
		}
	}
	return out
}

func (s *Store) ensureActiveVolumeLocked() (string, error) {
	for _, v := range s.listVolumesLocked() {
		if v.Active {
			if v.SizeBytes >= MaxVolumeBytes {
				return s.createNextVolumeLocked()
			}
			return v.Path, nil
		}
	}
	return s.createNextVolumeLocked()
}

func (s *Store) createNextVolumeLocked() (string, error) {
	maxNum := 0
	for _, v := range s.listVolumesLocked() {
		if m := reVolNum.FindStringSubmatch(v.Name); len(m) >= 2 {
			if n, _ := strconv.Atoi(m[1]); n > maxNum {
				maxNum = n
			}
		}
	}
	ext := "json"
	if s.engine == EngineSQLite3 {
		ext = "db"
	}
	name := fmt.Sprintf("verdad_%03d.%s", maxNum+1, ext)
	path := filepath.Join(s.dir, name)
	if s.engine == EngineSQLite3 {
		if err := s.initSQLiteSchema(path); err != nil {
			return "", err
		}
	} else {
		if err := s.writeJSONVolume(path, nil); err != nil {
			return "", err
		}
	}
	return path, nil
}

func (s *Store) readVolumeLocked(path string) ([]Entry, error) {
	if strings.HasSuffix(path, ".db") {
		if s.sqliteBin == "" {
			return nil, errors.New("sqlite3 no disponible para leer " + filepath.Base(path))
		}
		return s.sqliteList(path)
	}
	return s.readJSONVolume(path)
}

// --- Backend SQLite3 CLI (sin CGO, inyección-segura con CAST(X'...' AS TEXT)) ---

func sqlHex(val string) string {
	if val == "" {
		return "''"
	}
	return "CAST(X'" + hex.EncodeToString([]byte(val)) + "' AS TEXT)"
}

func (s *Store) runSQLite(dbPath, sql string, wantJSON bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := []string{"-batch"}
	if wantJSON {
		args = append(args, "-json")
	}
	args = append(args, dbPath)
	cmd := exec.CommandContext(ctx, s.sqliteBin, args...)
	cmd.Stdin = strings.NewReader(sql + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("sqlite3 error: %s", msg)
	}
	return stdout.Bytes(), nil
}

func (s *Store) initSQLiteSchema(dbPath string) error {
	schema := `CREATE TABLE IF NOT EXISTS verdades (
		id TEXT PRIMARY KEY,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		rol_acceso TEXT NOT NULL,
		lenguaje TEXT NOT NULL,
		tipo TEXT NOT NULL DEFAULT 'exito',
		verificacion TEXT NOT NULL DEFAULT 'probado',
		titulo TEXT NOT NULL,
		script TEXT NOT NULL,
		resultado TEXT NOT NULL,
		etiquetas TEXT NOT NULL,
		reemplaza_a TEXT NOT NULL DEFAULT '',
		reemplazada_por TEXT NOT NULL DEFAULT '',
		votos_util INTEGER NOT NULL DEFAULT 0,
		votos_mal INTEGER NOT NULL DEFAULT 0,
		revisado INTEGER NOT NULL DEFAULT 0,
		confirmado INTEGER NOT NULL DEFAULT 1
	);
	CREATE INDEX IF NOT EXISTS idx_verdades_rol ON verdades(rol_acceso);
	CREATE TABLE IF NOT EXISTS verdad_historia (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		truth_id TEXT NOT NULL,
		edited_at TEXT NOT NULL,
		edited_by TEXT NOT NULL,
		prev_title TEXT NOT NULL,
		prev_result TEXT NOT NULL,
		prev_role TEXT NOT NULL,
		prev_kind TEXT NOT NULL,
		prev_verificacion TEXT NOT NULL,
		prev_tags TEXT NOT NULL,
		prev_script TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX IF NOT EXISTS idx_historia_tid ON verdad_historia(truth_id);`
	if _, err := s.runSQLite(dbPath, schema, false); err != nil {
		return err
	}
	// Migración segura para bases verdades antiguas creadas antes de añadir columnas nuevas.
	raw, err := s.runSQLite(dbPath, "PRAGMA table_info(verdades);", true)
	if err != nil {
		return nil
	}
	existing := make(map[string]bool)
	var cols []struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(bytes.TrimSpace(raw), &cols) == nil {
		for _, c := range cols {
			existing[strings.ToLower(c.Name)] = true
		}
	}
	migrations := []struct {
		col string
		sql string
	}{
		{"tipo", "ALTER TABLE verdades ADD COLUMN tipo TEXT NOT NULL DEFAULT 'exito';"},
		{"verificacion", "ALTER TABLE verdades ADD COLUMN verificacion TEXT NOT NULL DEFAULT 'probado';"},
		{"reemplaza_a", "ALTER TABLE verdades ADD COLUMN reemplaza_a TEXT NOT NULL DEFAULT '';"},
		{"reemplazada_por", "ALTER TABLE verdades ADD COLUMN reemplazada_por TEXT NOT NULL DEFAULT '';"},
		{"votos_util", "ALTER TABLE verdades ADD COLUMN votos_util INTEGER NOT NULL DEFAULT 0;"},
		{"votos_mal", "ALTER TABLE verdades ADD COLUMN votos_mal INTEGER NOT NULL DEFAULT 0;"},
		{"revisado", "ALTER TABLE verdades ADD COLUMN revisado INTEGER NOT NULL DEFAULT 0;"},
	}
	for _, m := range migrations {
		if !existing[m.col] {
			_, _ = s.runSQLite(dbPath, m.sql, false)
		}
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) sqliteInsert(dbPath string, e Entry) error {
	if err := s.initSQLiteSchema(dbPath); err != nil {
		return err
	}
	tags := strings.Join(e.Tags, ",")
	sql := fmt.Sprintf(
		`INSERT OR REPLACE INTO verdades (id,created_at,updated_at,rol_acceso,lenguaje,tipo,verificacion,titulo,script,resultado,etiquetas,reemplaza_a,reemplazada_por,votos_util,votos_mal,revisado,confirmado) VALUES (%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%d,%d,%d,1);`,
		sqlHex(e.ID), sqlHex(e.CreatedAt), sqlHex(e.UpdatedAt), sqlHex(e.RoleAccess),
		sqlHex(e.Lang), sqlHex(e.Kind), sqlHex(e.Verification), sqlHex(e.Title),
		sqlHex(e.Script), sqlHex(e.Result), sqlHex(tags), sqlHex(e.SupersedesID), sqlHex(e.SupersededBy),
		e.VotesUp, e.VotesDown, boolToInt(e.Reviewed),
	)
	_, err := s.runSQLite(dbPath, sql, false)
	return err
}

func (s *Store) sqliteUpdate(dbPath string, e Entry) error {
	if err := s.initSQLiteSchema(dbPath); err != nil {
		return err
	}
	tags := strings.Join(e.Tags, ",")
	sql := fmt.Sprintf(
		`UPDATE verdades SET updated_at=%s, rol_acceso=%s, lenguaje=%s, tipo=%s, verificacion=%s, titulo=%s, script=%s, resultado=%s, etiquetas=%s, reemplaza_a=%s, reemplazada_por=%s, votos_util=%d, votos_mal=%d, revisado=%d WHERE id=%s;`,
		sqlHex(e.UpdatedAt), sqlHex(e.RoleAccess), sqlHex(e.Lang), sqlHex(e.Kind), sqlHex(e.Verification),
		sqlHex(e.Title), sqlHex(e.Script), sqlHex(e.Result), sqlHex(tags), sqlHex(e.SupersedesID), sqlHex(e.SupersededBy),
		e.VotesUp, e.VotesDown, boolToInt(e.Reviewed), sqlHex(e.ID),
	)
	_, err := s.runSQLite(dbPath, sql, false)
	return err
}

func (s *Store) sqliteInsertHistory(dbPath string, h HistoryEntry) error {
	if err := s.initSQLiteSchema(dbPath); err != nil {
		return err
	}
	sql := fmt.Sprintf(
		`INSERT INTO verdad_historia (truth_id,edited_at,edited_by,prev_title,prev_result,prev_role,prev_kind,prev_verificacion,prev_tags,prev_script) VALUES (%s,%s,%s,%s,%s,%s,%s,%s,%s,%s);`,
		sqlHex(h.TruthID), sqlHex(h.EditedAt), sqlHex(h.EditedBy), sqlHex(h.PrevTitle),
		sqlHex(h.PrevResult), sqlHex(h.PrevRole), sqlHex(h.PrevKind), sqlHex(h.PrevVerify),
		sqlHex(h.PrevTags), sqlHex(h.PrevScript),
	)
	_, err := s.runSQLite(dbPath, sql, false)
	return err
}

func (s *Store) sqliteListHistory(dbPath, truthID string) ([]HistoryEntry, error) {
	if err := s.initSQLiteSchema(dbPath); err != nil {
		return nil, err
	}
	sql := fmt.Sprintf("SELECT id,truth_id,edited_at,edited_by,prev_title,prev_result,prev_role,prev_kind,prev_verificacion,prev_tags,prev_script FROM verdad_historia WHERE truth_id=%s ORDER BY id DESC;", sqlHex(truthID))
	raw, err := s.runSQLite(dbPath, sql, true)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var out []HistoryEntry
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) sqliteList(dbPath string) ([]Entry, error) {
	_ = s.initSQLiteSchema(dbPath)
	raw, err := s.runSQLite(dbPath, "SELECT id,created_at,updated_at,rol_acceso,lenguaje,tipo,verificacion,titulo,script,resultado,etiquetas,reemplaza_a,reemplazada_por,votos_util,votos_mal,revisado FROM verdades ORDER BY updated_at DESC;", true)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var rows []struct {
		ID           string `json:"id"`
		CreatedAt    string `json:"created_at"`
		UpdatedAt    string `json:"updated_at"`
		RoleAccess   string `json:"rol_acceso"`
		Lang         string `json:"lenguaje"`
		Kind         string `json:"tipo"`
		Verification string `json:"verificacion"`
		Title        string `json:"titulo"`
		Script       string `json:"script"`
		Result       string `json:"resultado"`
		Tags         string `json:"etiquetas"`
		SupersedesID string `json:"reemplaza_a"`
		SupersededBy string `json:"reemplazada_por"`
		VotesUp      int    `json:"votos_util"`
		VotesDown    int    `json:"votos_mal"`
		Reviewed     int    `json:"revisado"`
	}
	if err := json.Unmarshal(trimmed, &rows); err != nil {
		return nil, err
	}
	out := make([]Entry, len(rows))
	for i, r := range rows {
		var tags []string
		for _, t := range strings.Split(r.Tags, ",") {
			if tt := strings.TrimSpace(t); tt != "" {
				tags = append(tags, tt)
			}
		}
		out[i] = Entry{
			ID:           r.ID,
			CreatedAt:    r.CreatedAt,
			UpdatedAt:    r.UpdatedAt,
			RoleAccess:   NormalizeRole(r.RoleAccess),
			Lang:         r.Lang,
			Kind:         NormalizeKind(firstNonEmpty(r.Kind, KindSuccess)),
			Verification: NormalizeVerification(firstNonEmpty(r.Verification, VerifyProven)),
			Title:        r.Title,
			Script:       r.Script,
			Result:       r.Result,
			Tags:         tags,
			SupersedesID: r.SupersedesID,
			SupersededBy: r.SupersededBy,
			VotesUp:      r.VotesUp,
			VotesDown:    r.VotesDown,
			Reviewed:     r.Reviewed != 0,
		}
	}
	return out, nil
}

// --- Respaldo JSON shardeado de 5 MB (solo si sqlite3 no está instalado) ---

func (s *Store) readJSONVolume(path string) ([]Entry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var entries []Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	for i := range entries {
		if entries[i].Kind == "" {
			entries[i].Kind = KindSuccess
		}
		if entries[i].Verification == "" {
			entries[i].Verification = VerifyProven
		}
	}
	return entries, nil
}

func (s *Store) writeJSONVolume(path string, entries []Entry) error {
	if entries == nil {
		entries = []Entry{}
	}
	raw, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Store) jsonUpsert(path string, e Entry) error {
	entries, _ := s.readJSONVolume(path)
	replaced := false
	for i := range entries {
		if entries[i].ID == e.ID {
			entries[i] = e
			replaced = true
			break
		}
	}
	if !replaced {
		entries = append(entries, e)
	}
	return s.writeJSONVolume(path, entries)
}

// --- Utilidades de fecha y búsqueda ---

func dateCutoff(dateFilter string) time.Time {
	now := time.Now()
	switch strings.ToLower(strings.TrimSpace(dateFilter)) {
	case "hoy", "today":
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	case "semana", "week":
		return now.AddDate(0, 0, -7)
	case "mes", "month":
		return now.AddDate(0, -1, 0)
	default:
		return time.Time{}
	}
}

func parseEntryTime(s string) (time.Time, error) {
	return time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(s), time.Local)
}

func tokenize(s string) []string {
	low := strings.ToLower(s)
	fields := strings.FieldsFunc(low, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r >= 0x00c0)
	})
	var out []string
	for _, f := range fields {
		if len([]rune(f)) >= 3 {
			out = append(out, f)
		}
	}
	return out
}

func scoreEntry(e Entry, terms []string) int {
	hay := strings.ToLower(e.Title + " " + e.Script + " " + e.Result + " " + e.Lang + " " + e.Kind + " " + strings.Join(e.Tags, " "))
	score := 0
	for _, t := range terms {
		if strings.Contains(hay, t) {
			score++
			if strings.Contains(strings.ToLower(e.Title), t) || strings.Contains(strings.ToLower(e.Script), t) {
				score++
			}
		}
	}
	return score
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
