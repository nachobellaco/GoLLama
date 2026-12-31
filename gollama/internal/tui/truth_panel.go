package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/usuario/gollama/internal/sandbox"
	"github.com/usuario/gollama/internal/truth"
)

func (a *app) truthContextBlock(role, query, notesBlock string, limit int) string {
	if a.truth == nil {
		return ""
	}
	notesFound := strings.TrimSpace(notesBlock) != ""
	return a.truth.FormatContextBlock(role, query, notesFound, limit)
}

func (a *app) refreshTruthEntries() {
	if a.truth == nil {
		a.truthEntries = nil
		a.truthStats = truth.Stats{}
		return
	}
	a.truthStats = a.truth.Stats()
	list, err := a.truth.ListFiltered(truth.QueryFilter{
		Query:             a.truthQuery,
		Role:              a.truthRoleFilter,
		Date:              a.truthDateFilter,
		Kind:              a.truthKindFilter,
		IncludeSuperseded: a.truthShowOld,
	})
	if err != nil {
		a.truthEntries = nil
		return
	}
	a.truthEntries = list
	if a.selectedTruthID != "" {
		found := false
		for _, e := range list {
			if e.ID == a.selectedTruthID {
				found = true
				break
			}
		}
		if !found {
			a.selectedTruthID = ""
		}
	}
	if a.selectedTruthID == "" && len(list) > 0 {
		a.selectedTruthID = list[0].ID
	}
}

func (a *app) selectedTruthEntry() *truth.Entry {
	for i := range a.truthEntries {
		if a.truthEntries[i].ID == a.selectedTruthID {
			return &a.truthEntries[i]
		}
	}
	return nil
}

// saveTruthWithCheck guarda una nota en Verdad verificando primero si hay duplicados o contradicciones.
// Si autoProven es true se guarda como "probado" (solo cuando hubo prueba real ejecutada); si es false, como "opinion_modelo".
// Si askConflicts es true, pide decisión al usuario antes de guardar una nota repetida o contradictoria.
func (a *app) saveTruthWithCheck(ctx context.Context, entry truth.Entry, autoProven, askConflicts bool) (saved truth.Entry, ok bool) {
	if a.truth == nil {
		return truth.Entry{}, false
	}
	saveFn := a.truth.SaveFromModel
	if autoProven {
		saveFn = a.truth.SaveVerified
	}
	check := a.truth.CheckBeforeSave(entry)
	target := check.Contradiction
	if target == nil {
		target = check.Duplicate
	}
	if target != nil && askConflicts {
		kindLabel := "Nota parecida detectada"
		if check.Contradiction != nil {
			kindLabel = "CONTRADICCIÓN detectada en Verdad"
		}
		msg := fmt.Sprintf("%s\n¿Cómo quieres guardarla?", check.Reason)
		choice := a.askTruthChoice(ctx, kindLabel, msg, target.ID)
		switch choice {
		case "replace":
			e, vol, rotated, err := a.truth.ReplaceEntry(target.ID, func() truth.Entry {
				if autoProven {
					entry.Verification = truth.VerifyProven
				} else {
					entry.Verification = truth.VerifyOpinion
				}
				return entry
			}())
			if err != nil {
				a.emitLog(msgError, fmt.Sprintf("No se pudo reemplazar en Verdad: %v", err))
				return truth.Entry{}, false
			}
			a.notifyTruthSaved(e, vol, rotated, "reemplazando "+target.ID)
			return e, true
		case "update":
			cp := *target
			cp.Title = entry.Title
			cp.Result = entry.Result
			if entry.Kind != "" {
				cp.Kind = entry.Kind
			}
			if autoProven {
				cp.Verification = truth.VerifyProven
			}
			if err := a.truth.Update(cp, "actualizar-duplicado"); err != nil {
				a.emitLog(msgError, fmt.Sprintf("No se pudo actualizar en Verdad: %v", err))
				return truth.Entry{}, false
			}
			a.logEvent("TRUTH_UPDATE", fmt.Sprintf("id=%s motivo=duplicado", cp.ID))
			a.emit(uiEvent{kind: evRefreshTruth})
			a.emitLog(msgOK, fmt.Sprintf("Verdad actualizada (%s · versión anterior guardada en Historia).", cp.ID))
			return cp, true
		case "cancel":
			a.emitLog(msgSystem, "Guardado en Verdad cancelado.")
			return truth.Entry{}, false
		}
		// "both": sigue y guarda ambas.
	} else if target != nil && check.Contradiction != nil {
		// En auto-guardado de fallo oculto arreglado, si contradice una vieja, la nueva reemplaza a la vieja sin perder rastro.
		if autoProven {
			entry.SupersedesID = target.ID
		}
	}

	e, vol, rotated, err := saveFn(entry)
	if err != nil {
		a.emitLog(msgError, fmt.Sprintf("No se pudo guardar en Verdad: %v", err))
		return truth.Entry{}, false
	}
	a.notifyTruthSaved(e, vol, rotated, "")
	return e, true
}

func (a *app) notifyTruthSaved(e truth.Entry, vol string, rotated bool, extra string) {
	if rotated {
		a.logEvent("TRUTH_ROTATE", fmt.Sprintf("nuevo_volumen=%s limite=5MB", vol))
		a.emitLog(msgWarn, fmt.Sprintf("Volumen de Verdad lleno (5 MB) — creado automáticamente %s sin perder datos.", vol))
	}
	suffix := ""
	if extra != "" {
		suffix = " · " + extra
	}
	a.logEvent("TRUTH_SAVE", fmt.Sprintf("id=%s vol=%s tipo=%s verif=%s rol=%s%s", e.ID, vol, e.Kind, e.Verification, e.RoleAccess, suffix))
	a.emit(uiEvent{kind: evRefreshTruth})
	a.emitLog(msgOK, fmt.Sprintf("Guardado en Verdad [%s · %s] (%s en %s%s).", truth.VerifyBadge(e.Verification), truth.KindBadge(e.Kind), e.ID, vol, suffix))
}

func (a *app) askTruthChoice(ctx context.Context, title, summary, oldID string) string {
	// Usa confirmaciones claras y rápidas sin congelar el hilo de UI.
	reply := make(chan string, 1)
	a.emit(uiEvent{
		kind: evTruthChoice,
		truthChoice: &truthChoiceRequest{
			title:   title,
			summary: summary,
			oldID:   oldID,
			replyCh: reply,
		},
	})
	select {
	case ans := <-reply:
		return ans
	case <-ctx.Done():
		return "cancel"
	}
}

func (a *app) resolveTruthChoice(choice string) {
	if a.pendingTruthChoice == nil {
		return
	}
	req := a.pendingTruthChoice
	a.pendingTruthChoice = nil
	a.logEvent("TRUTH_CHOICE", choice+" old="+req.oldID)
	select {
	case req.replyCh <- choice:
	default:
	}
}

func (a *app) renderTruthPanel(out *strings.Builder, width, height, startRow int, writeLine func(string, string), linesDrawn *int) {
	if a.truth == nil {
		writeLine(ansiFgRed, "Memoria de Verdad no disponible.")
		return
	}
	st := a.truthStats
	mbAct := float64(st.ActiveBytes) / (1024 * 1024)
	mbMax := float64(truth.MaxVolumeBytes) / (1024 * 1024)
	engLabel := st.Engine
	if st.Engine == truth.EngineJSON {
		engLabel = "json (instala sqlite3 para .db)"
	}
	writeLine(ansiBold+ansiFgCyan, fmt.Sprintf("VERDAD [%s] · %d reg. (%d sin leer) · %d vol. · %s %.2f/%.0fMB (~%d rest.)",
		engLabel, st.TotalRecords, st.UnreadCount, st.VolumeCount, firstNonEmpty(st.ActiveVolume, "-"), mbAct, mbMax, st.EstRemainingNotes))

	type tBtn = struct {
		lbl    string
		bg     string
		action string
	}
	drawBtnRow := func(btns []tBtn) {
		if *linesDrawn >= height {
			return
		}
		rowNum := startRow + *linesDrawn
		out.WriteString(ansiBgPanel + " ")
		x := 2
		for _, b := range btns {
			l := utf8.RuneCountInString(b.lbl)
			if x+l >= width {
				break
			}
			out.WriteString(b.bg + ansiFgWhite + b.lbl + ansiReset + ansiBgPanel + " ")
			if b.action != "" {
				a.buttons = append(a.buttons, btnRect{x1: x, x2: x + l - 1, y: rowNum, action: b.action})
			}
			x += l + 1
		}
		out.WriteString(strings.Repeat(" ", max(0, width-x+1)) + ansiReset + "\r\n")
		(*linesDrawn)++
	}

	roleLbl := "todos"
	if a.truthRoleFilter != "" && a.truthRoleFilter != "todos_filtro" {
		roleLbl = a.truthRoleFilter
	}
	dateLbl := firstNonEmpty(a.truthDateFilter, "todas")
	kindLbl := firstNonEmpty(a.truthKindFilter, "todos")
	volBG := ansiBgBtn
	if a.truthVolumesView {
		volBG = ansiBgBtnAct
	}
	histBG := ansiBgBtn
	if a.truthHistoryView {
		histBG = ansiBgBtnAct
	}
	drawBtnRow([]tBtn{
		{fmt.Sprintf(" [Rol:%s] ", roleLbl), ansiBgBtnAct, "truth_cycle_filter"},
		{fmt.Sprintf(" [Fecha:%s] ", dateLbl), ansiBgBtnAct, "truth_cycle_date"},
		{fmt.Sprintf(" [Tipo:%s] ", kindLbl), ansiBgBtn, "truth_cycle_kind"},
		{" [Volúmenes] ", volBG, "truth_toggle_volumes"},
		{" [Marcar vistas] ", ansiBgBtnYes, "truth_mark_all_read"},
		{" [Esc] ", ansiBgBtn, "close_panel"},
	})
	drawBtnRow([]tBtn{
		{" [Buscar] ", ansiBgBtn, "truth_mode_search"},
		{" [Nuevo] ", ansiBgBtnYes, "truth_mode_new"},
		{" [Exportar .txt] ", ansiBgBtn, "truth_export_txt"},
		{" [Importar .txt] ", ansiBgBtn, "truth_mode_import"},
		{" [Limpiar filtro] ", ansiBgBtn, "truth_clear_filter"},
	})

	if a.truthInputMode != "" {
		hint := ""
		switch a.truthInputMode {
		case "search":
			hint = "Escribe texto a buscar y pulsa Enter:"
		case "new":
			hint = "Escribe: titulo | explicacion (nota manual -> queda como OPINIÓN hasta probarse con script):"
		case "import_txt":
			hint = "Ruta del archivo .txt (vacío = data/exports/ultima_verdad.txt) y pulsa Enter:"
		case "edit_title":
			hint = "Escribe el nuevo TÍTULO y pulsa Enter (guarda la versión previa en Historia):"
		case "edit_result":
			hint = "Escribe el nuevo RESULTADO y pulsa Enter (guarda la versión previa en Historia):"
		case "edit_tags":
			hint = "Escribe etiquetas separadas por coma y pulsa Enter:"
		}
		writeLine(ansiBold+ansiFgYellow, " "+hint)
	}

	// Sub-vista 1: Volúmenes de 5 MB
	if a.truthVolumesView {
		vols := a.truth.Volumes()
		writeLine(ansiFgMuted, fmt.Sprintf(" Carpeta: %s (rotación automática al llegar a %.0f MB)", a.truth.Dir(), mbMax))
		for _, v := range vols {
			if *linesDrawn >= height {
				break
			}
			mark := "  "
			if v.Active {
				mark = "* "
			}
			mb := float64(v.SizeBytes) / (1024 * 1024)
			writeLine(ansiFgWhite, fmt.Sprintf("%s%s · %s · %d reg. · %.2f/%.0f MB", mark, v.Name, v.Engine, v.RecordCount, mb, mbMax))
		}
		writeLine(ansiFgMuted, fmt.Sprintf(" Quedan ~%d notas antes de crear el siguiente archivo. Todos se consultan juntos.", st.EstRemainingNotes))
		return
	}

	// Sub-vista 2: Historia de ediciones del registro seleccionado + botón Restaurar
	if a.truthHistoryView && a.selectedTruthID != "" {
		drawBtnRow([]tBtn{
			{" [Volver a lista] ", ansiBgBtnAct, "truth_toggle_history"},
		})
		writeLine(ansiBold+ansiFgYellow, " HISTORIA DE "+a.selectedTruthID+" (versiones previas — clic para restaurar):")
		if len(a.truthHistoryItems) == 0 {
			writeLine(ansiFgMuted, " Este registro aún no ha sido editado.")
			return
		}
		for idx, h := range a.truthHistoryItems {
			if *linesDrawn >= height {
				break
			}
			rowNum := startRow + *linesDrawn
			lbl := padOrTrim(fmt.Sprintf(" [Restaurar] %s (%s) · %s · %s", h.EditedAt, h.EditedBy, h.PrevTitle, truncateOneLine(h.PrevResult, 40)), max(20, width-2))
			out.WriteString(ansiBgPanel + " ")
			out.WriteString(ansiBgBtn + ansiFgWhite + lbl + ansiReset + ansiBgPanel)
			a.buttons = append(a.buttons, btnRect{x1: 2, x2: 2 + utf8.RuneCountInString(lbl) - 1, y: rowNum, action: fmt.Sprintf("truth_restore_hist:%d", idx)})
			out.WriteString(strings.Repeat(" ", max(0, width-utf8.RuneCountInString(lbl)-1)) + ansiReset + "\r\n")
			(*linesDrawn)++
		}
		return
	}

	// Acciones sobre el registro seleccionado
	if sel := a.selectedTruthEntry(); sel != nil && *linesDrawn < height {
		drawBtnRow([]tBtn{
			{" [Ver] ", ansiBgBtnAct, "truth_view:" + sel.ID},
			{fmt.Sprintf(" [+Sirvió %d] ", sel.VotesUp), ansiBgBtnYes, "truth_vote_up:" + sel.ID},
			{fmt.Sprintf(" [-Mal %d] ", sel.VotesDown), ansiBgBtnNo, "truth_vote_down:" + sel.ID},
			{" [Historia] ", histBG, "truth_toggle_history"},
			{fmt.Sprintf(" [Rol:%s] ", sel.RoleAccess), ansiBgBtn, "truth_cycle_role:" + sel.ID},
			{" [Editar] ", ansiBgBtn, "truth_edit_result:" + sel.ID},
			{" [Título] ", ansiBgBtn, "truth_edit_title:" + sel.ID},
			{" [Tags] ", ansiBgBtn, "truth_edit_tags:" + sel.ID},
			{" [Borrar] ", ansiBgBtnNo, "truth_del:" + sel.ID},
		})
	}

	if a.truthQuery != "" && *linesDrawn < height {
		writeLine(ansiFgYellow, " Búsqueda: "+a.truthQuery)
	}
	if len(a.truthEntries) == 0 {
		writeLine(ansiFgMuted, " Sin notas con estos filtros. Las pruebas/fallos ocultos se registran en /ejecutar o desde [Nuevo].")
		return
	}

	avail := max(1, height-*linesDrawn)
	if a.panelScroll > max(0, len(a.truthEntries)-avail) {
		a.panelScroll = max(0, len(a.truthEntries)-avail)
	}
	end := min(len(a.truthEntries), a.panelScroll+avail)
	for i := a.panelScroll; i < end && *linesDrawn < height; i++ {
		e := a.truthEntries[i]
		rowNum := startRow + *linesDrawn
		mark := "  "
		bg := ansiBgBtn
		if e.ID == a.selectedTruthID {
			mark = "> "
			bg = ansiBgBtnAct
		}
		unread := ""
		if !e.Reviewed {
			unread = "*NUEVA "
		}
		sup := ""
		if e.SupersededBy != "" {
			sup = " [REEMPLAZADA]"
		}
		vBadge := "OP"
		if e.Verification == truth.VerifyProven {
			vBadge = "PROBADO"
		}
		label := padOrTrim(fmt.Sprintf("%s%s[%s·%s·%s +%d/-%d] %s%s",
			mark, unread, vBadge, truth.KindBadge(e.Kind), e.RoleAccess, e.VotesUp, e.VotesDown, e.Title, sup), max(20, width-2))
		out.WriteString(ansiBgPanel + " ")
		out.WriteString(bg + ansiFgWhite + label + ansiReset + ansiBgPanel)
		a.buttons = append(a.buttons, btnRect{x1: 2, x2: 2 + utf8.RuneCountInString(label) - 1, y: rowNum, action: "truth_select:" + e.ID})
		out.WriteString(strings.Repeat(" ", max(0, width-utf8.RuneCountInString(label)-1)) + ansiReset + "\r\n")
		(*linesDrawn)++
	}
}

func (a *app) handleTruthInputSubmit(line string) bool {
	if a.panel != panelTruth || a.truthInputMode == "" || strings.HasPrefix(line, "/") {
		return false
	}
	mode := a.truthInputMode
	a.truthInputMode = ""
	switch mode {
	case "search":
		a.truthQuery = strings.TrimSpace(line)
		a.panelScroll = 0
		a.refreshTruthEntries()
		return true
	case "import_txt":
		path := strings.TrimSpace(line)
		if path == "" {
			path = filepath.Join(a.cfg.DataDir, "exports", "ultima_verdad.txt")
		}
		imp, upd, skip, err := a.truth.ImportFromText(path)
		if err != nil {
			a.addLog(msgError, fmt.Sprintf("No se pudo importar %s: %v", path, err))
			return true
		}
		a.logEvent("TRUTH_IMPORT", fmt.Sprintf("path=%s imp=%d upd=%d skip=%d", path, imp, upd, skip))
		a.refreshTruthEntries()
		a.addLog(msgOK, fmt.Sprintf("Importación completa desde %s: %d nuevas, %d actualizadas, %d omitidas.", path, imp, upd, skip))
		return true
	case "new":
		parts := strings.SplitN(line, "|", 2)
		if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			a.addLog(msgWarn, "Formato: titulo | explicacion o resultado")
			return true
		}
		role := "todos"
		if a.truthRoleFilter != "" && a.truthRoleFilter != "todos_filtro" {
			role = a.truthRoleFilter
		}
		entry := truth.Entry{
			RoleAccess: role,
			Lang:       "general",
			Kind:       truth.KindNote,
			Title:      strings.TrimSpace(parts[0]),
			Result:     strings.TrimSpace(parts[1]),
			Tags:       []string{"manual"},
			Reviewed:   true,
		}
		// Las notas escritas a mano sin prueba ejecutada entran como "opinion_modelo" para no disfrazar opiniones de hechos.
		go func() {
			_, _ = a.saveTruthWithCheck(a.ctx, entry, false, true)
		}()
		return true
	case "edit_title", "edit_result", "edit_tags":
		sel := a.selectedTruthEntry()
		if sel == nil {
			a.addLog(msgWarn, "Selecciona un registro primero.")
			return true
		}
		cp := *sel
		cp.Reviewed = true
		switch mode {
		case "edit_title":
			cp.Title = strings.TrimSpace(line)
		case "edit_result":
			cp.Result = strings.TrimSpace(line)
		case "edit_tags":
			var tags []string
			for _, t := range strings.Split(line, ",") {
				if tt := strings.TrimSpace(t); tt != "" {
					tags = append(tags, tt)
				}
			}
			cp.Tags = tags
		}
		if err := a.truth.Update(cp, "usuario"); err != nil {
			a.addLog(msgError, fmt.Sprintf("No se pudo actualizar: %v", err))
			return true
		}
		a.logEvent("TRUTH_EDIT", fmt.Sprintf("id=%s campo=%s", cp.ID, mode))
		a.refreshTruthEntries()
		a.addLog(msgOK, fmt.Sprintf("Registro %s actualizado (versión previa guardada en Historia).", cp.ID))
		return true
	}
	return false
}

func (a *app) exportTruthToText() {
	if a.truth == nil {
		return
	}
	dir := filepath.Join(a.cfg.DataDir, "exports")
	stamp := time.Now().Format("20060102-150405")
	dated := filepath.Join(dir, "verdad-"+stamp+".txt")
	latest := filepath.Join(dir, "ultima_verdad.txt")
	n, err := a.truth.ExportToText(dated)
	if err != nil {
		a.addLog(msgError, fmt.Sprintf("Error exportando Verdad: %v", err))
		return
	}
	_, _ = a.truth.ExportToText(latest)
	a.logEvent("TRUTH_EXPORT", fmt.Sprintf("reg=%d path=%s", n, dated))
	a.addLog(msgOK, fmt.Sprintf("Verdad exportada (%d registros) en %s (copia rápida: %s).", n, dated, latest))
}

func (a *app) handleTruthAction(action string) bool {
	switch {
	case action == "truth_choice_replace":
		a.resolveTruthChoice("replace")
		return true
	case action == "truth_choice_update":
		a.resolveTruthChoice("update")
		return true
	case action == "truth_choice_both":
		a.resolveTruthChoice("both")
		return true
	case action == "truth_choice_cancel":
		a.resolveTruthChoice("cancel")
		return true
	case action == "toggle_truth":
		a.panelScroll = 0
		a.truthInputMode = ""
		a.truthHistoryView = false
		if a.panel == panelTruth {
			a.panel = panelNone
		} else {
			a.truthVolumesView = false
			a.refreshTruthEntries()
			a.panel = panelTruth
		}
		return true
	case action == "truth_toggle_volumes":
		a.truthVolumesView = !a.truthVolumesView
		a.truthHistoryView = false
		a.truthInputMode = ""
		return true
	case action == "truth_toggle_history":
		a.truthVolumesView = false
		a.truthHistoryView = !a.truthHistoryView
		if a.truthHistoryView && a.selectedTruthID != "" {
			a.truthHistoryItems, _ = a.truth.GetHistory(a.selectedTruthID)
		}
		return true
	case action == "truth_cycle_filter":
		switch a.truthRoleFilter {
		case "", "todos_filtro":
			a.truthRoleFilter = "programador"
		case "programador":
			a.truthRoleFilter = "agente"
		case "agente":
			a.truthRoleFilter = "charla"
		default:
			a.truthRoleFilter = "todos_filtro"
		}
		a.panelScroll = 0
		a.refreshTruthEntries()
		return true
	case action == "truth_cycle_date":
		switch a.truthDateFilter {
		case "", "todas":
			a.truthDateFilter = "hoy"
		case "hoy":
			a.truthDateFilter = "semana"
		case "semana":
			a.truthDateFilter = "mes"
		default:
			a.truthDateFilter = "todas"
		}
		a.panelScroll = 0
		a.refreshTruthEntries()
		return true
	case action == "truth_cycle_kind":
		switch a.truthKindFilter {
		case "", "todos":
			a.truthKindFilter = truth.KindSuccess
		case truth.KindSuccess:
			a.truthKindFilter = truth.KindFailure
		case truth.KindFailure:
			a.truthKindFilter = truth.KindHiddenFix
		case truth.KindHiddenFix:
			a.truthKindFilter = truth.KindNote
		default:
			a.truthKindFilter = "todos"
		}
		a.panelScroll = 0
		a.refreshTruthEntries()
		return true
	case action == "truth_clear_filter":
		a.truthQuery = ""
		a.truthRoleFilter = "todos_filtro"
		a.truthDateFilter = "todas"
		a.truthKindFilter = "todos"
		a.truthInputMode = ""
		a.truthHistoryView = false
		a.refreshTruthEntries()
		return true
	case action == "truth_mark_all_read":
		_ = a.truth.MarkReviewed("")
		a.refreshTruthEntries()
		a.addLog(msgOK, "Todas las notas de Verdad marcadas como revisadas.")
		return true
	case action == "truth_export_txt":
		a.exportTruthToText()
		return true
	case action == "truth_mode_import":
		a.truthVolumesView = false
		a.truthHistoryView = false
		a.truthInputMode = "import_txt"
		return true
	case action == "truth_mode_search":
		a.truthVolumesView = false
		a.truthHistoryView = false
		a.truthInputMode = "search"
		return true
	case action == "truth_mode_new":
		a.truthVolumesView = false
		a.truthHistoryView = false
		a.truthInputMode = "new"
		return true
	case strings.HasPrefix(action, "truth_select:"):
		a.selectedTruthID = strings.TrimPrefix(action, "truth_select:")
		return true
	case strings.HasPrefix(action, "truth_vote_up:"):
		id := strings.TrimPrefix(action, "truth_vote_up:")
		if err := a.truth.Vote(id, true); err != nil {
			a.addLog(msgError, err.Error())
		} else {
			a.logEvent("TRUTH_VOTE", "up id="+id)
			a.refreshTruthEntries()
			a.addLog(msgOK, "Marcado: esta nota te sirvió (+1).")
		}
		return true
	case strings.HasPrefix(action, "truth_vote_down:"):
		id := strings.TrimPrefix(action, "truth_vote_down:")
		if err := a.truth.Vote(id, false); err != nil {
			a.addLog(msgError, err.Error())
		} else {
			a.logEvent("TRUTH_VOTE", "down id="+id)
			a.refreshTruthEntries()
			a.addLog(msgWarn, "Marcado: esta nota estaba mal (-1).")
		}
		return true
	case strings.HasPrefix(action, "truth_restore_hist:"):
		var idx int
		if _, err := fmt.Sscanf(strings.TrimPrefix(action, "truth_restore_hist:"), "%d", &idx); err == nil {
			if idx >= 0 && idx < len(a.truthHistoryItems) && a.selectedTruthID != "" {
				if err := a.truth.RevertToHistory(a.selectedTruthID, a.truthHistoryItems[idx]); err != nil {
					a.addLog(msgError, err.Error())
				} else {
					a.logEvent("TRUTH_REVERT", "id="+a.selectedTruthID)
					a.truthHistoryView = false
					a.refreshTruthEntries()
					a.addLog(msgOK, fmt.Sprintf("Nota %s restaurada a la versión anterior.", a.selectedTruthID))
				}
			}
		}
		return true
	case strings.HasPrefix(action, "truth_view:"):
		id := strings.TrimPrefix(action, "truth_view:")
		a.selectedTruthID = id
		if e := a.selectedTruthEntry(); e != nil {
			_ = a.truth.MarkReviewed(id)
			a.refreshTruthEntries()
			a.panel = panelNone
			a.scrollLines = 0
			tags := strings.Join(e.Tags, ", ")
			rel := ""
			if e.SupersedesID != "" {
				rel += "\nReemplaza a: " + e.SupersedesID
			}
			if e.SupersededBy != "" {
				rel += "\nREEMPLAZADA por: " + e.SupersededBy
			}
			a.addLog(msgSystem, fmt.Sprintf("=== VERDAD %s [%s · %s] (%s · rol=%s · lang=%s · +%d/-%d) ===\nTítulo: %s\nScript: %s\nTags: %s\nActualizado: %s%s\nDetalle:\n%s",
				e.ID, truth.VerifyBadge(e.Verification), truth.KindBadge(e.Kind), e.Volume, e.RoleAccess, e.Lang, e.VotesUp, e.VotesDown,
				e.Title, firstNonEmpty(e.Script, "-"), firstNonEmpty(tags, "-"), e.UpdatedAt, rel, e.Result))
		}
		return true
	case strings.HasPrefix(action, "truth_edit_title:"):
		a.selectedTruthID = strings.TrimPrefix(action, "truth_edit_title:")
		a.truthInputMode = "edit_title"
		return true
	case strings.HasPrefix(action, "truth_edit_result:"):
		a.selectedTruthID = strings.TrimPrefix(action, "truth_edit_result:")
		a.truthInputMode = "edit_result"
		return true
	case strings.HasPrefix(action, "truth_edit_tags:"):
		a.selectedTruthID = strings.TrimPrefix(action, "truth_edit_tags:")
		a.truthInputMode = "edit_tags"
		return true
	case strings.HasPrefix(action, "truth_cycle_role:"):
		id := strings.TrimPrefix(action, "truth_cycle_role:")
		a.selectedTruthID = id
		if e := a.selectedTruthEntry(); e != nil {
			cp := *e
			cp.RoleAccess = truth.NextRole(e.RoleAccess)
			cp.Reviewed = true
			if err := a.truth.Update(cp, "usuario"); err != nil {
				a.addLog(msgError, fmt.Sprintf("No se pudo cambiar rol: %v", err))
			} else {
				a.logEvent("TRUTH_EDIT", fmt.Sprintf("id=%s rol=%s", cp.ID, cp.RoleAccess))
				a.refreshTruthEntries()
				a.addLog(msgOK, fmt.Sprintf("Rol de %s cambiado a %s.", cp.ID, cp.RoleAccess))
			}
		}
		return true
	case strings.HasPrefix(action, "truth_del:"):
		id := strings.TrimPrefix(action, "truth_del:")
		a.selectedTruthID = id
		e := a.selectedTruthEntry()
		if e == nil {
			return true
		}
		title := e.Title
		go func() {
			if a.askConfirm(a.ctx, "Borrar registro de Verdad", fmt.Sprintf("%s · %s", id, truncateOneLine(title, 100)), "S: Borrar", "N: Cancelar") {
				if err := a.truth.Delete(id); err != nil {
					a.emitLog(msgError, fmt.Sprintf("No se pudo borrar: %v", err))
				} else {
					a.logEvent("TRUTH_DELETE", "id="+id)
					a.emit(uiEvent{kind: evRefreshTruth})
					a.emitLog(msgOK, fmt.Sprintf("Registro %s eliminado de la Memoria de Verdad.", id))
				}
			}
		}()
		return true
	}
	return false
}

func (a *app) handleTruthCommand(raw string) {
	if a.truth == nil {
		a.addLog(msgError, "Memoria de Verdad no inicializada.")
		return
	}
	raw = strings.TrimSpace(raw)
	switch {
	case raw == "":
		a.handleTruthAction("toggle_truth")
	case raw == "volumenes" || raw == "volúmenes" || raw == "vols":
		a.truthVolumesView = true
		a.truthHistoryView = false
		a.refreshTruthEntries()
		a.panel = panelTruth
	case raw == "exportar" || raw == "export":
		a.exportTruthToText()
	case raw == "importar" || strings.HasPrefix(raw, "importar "):
		arg := strings.TrimSpace(strings.TrimPrefix(raw, "importar"))
		a.panel = panelTruth
		a.truthInputMode = "import_txt"
		a.handleTruthInputSubmit(arg)
	case strings.HasPrefix(raw, "buscar "):
		a.truthQuery = strings.TrimSpace(strings.TrimPrefix(raw, "buscar "))
		a.truthVolumesView = false
		a.truthHistoryView = false
		a.refreshTruthEntries()
		a.panel = panelTruth
	case strings.HasPrefix(raw, "rol "):
		r := strings.TrimSpace(strings.TrimPrefix(raw, "rol "))
		if r == "todos" {
			a.truthRoleFilter = "todos_filtro"
		} else {
			a.truthRoleFilter = truth.NormalizeRole(r)
		}
		a.truthVolumesView = false
		a.refreshTruthEntries()
		a.panel = panelTruth
	case strings.HasPrefix(raw, "fecha "):
		a.truthDateFilter = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(raw, "fecha ")))
		a.truthVolumesView = false
		a.refreshTruthEntries()
		a.panel = panelTruth
	case strings.HasPrefix(raw, "tipo "):
		a.truthKindFilter = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(raw, "tipo ")))
		a.truthVolumesView = false
		a.refreshTruthEntries()
		a.panel = panelTruth
	case strings.HasPrefix(raw, "nuevo "):
		a.panel = panelTruth
		a.truthInputMode = "new"
		a.handleTruthInputSubmit(strings.TrimSpace(strings.TrimPrefix(raw, "nuevo ")))
	case strings.HasPrefix(raw, "borrar "):
		id := strings.TrimSpace(strings.TrimPrefix(raw, "borrar "))
		if err := a.truth.Delete(id); err != nil {
			a.addLog(msgError, err.Error())
		} else {
			a.logEvent("TRUTH_DELETE", "id="+id)
			a.refreshTruthEntries()
			a.addLog(msgOK, fmt.Sprintf("Registro %s eliminado.", id))
		}
	default:
		a.addLog(msgSystem, "Uso: /verdad | /verdad volumenes | /verdad exportar | /verdad importar [ruta] | /verdad fecha <hoy|semana|mes|todas> | /verdad rol <...> | /verdad tipo <...> | /verdad buscar <q> | /verdad nuevo <titulo> | <detalle>")
	}
}

// startAuditScript ejecuta un script del sandbox y emite un informe exhaustivo con conteo real
// de casos OK/FALLOS y lista exacta de fallos (detecta errores ocultos incluso con exit=0).
func (a *app) startAuditScript(rawScript string) {
	if a.busy {
		a.addLog(msgWarn, "Espera a que termine la tarea actual o pulsa Ctrl+C.")
		return
	}
	script := strings.TrimSpace(rawScript)
	if script == "" {
		script = a.selectedScript
	}
	if script == "" {
		a.addLog(msgWarn, "Uso: /auditar <script>  (ej: /auditar probar.py)")
		return
	}
	if !a.cfg.SandboxEnabled {
		a.cfg.SandboxEnabled = true
	}
	a.panel = panelNone
	a.scrollLines = 0
	a.busy = true
	a.busyStatus = "Auditando " + script + "..."
	workCtx, cancel := context.WithCancel(a.ctx)
	a.taskCancel = cancel
	cfgSnapshot := cloneConfig(a.cfg)

	go func() {
		defer cancel()
		runRes := sandbox.RunScript(workCtx, sandbox.RunOptions{
			SafeRoot:       cfgSnapshot.SandboxDir,
			ScriptPath:     script,
			AllowedExts:    cfgSnapshot.SandboxAllowedExt,
			Timeout:        time.Duration(cfgSnapshot.SandboxTimeoutSec) * time.Second,
			MaxOutputChars: cfgSnapshot.SandboxMaxOutputChars,
		})
		errTxt := ""
		if runRes.Err != nil {
			errTxt = runRes.Err.Error()
		}
		rep := sandbox.AnalyzeOutput(script, runRes.ExitCode, runRes.Output, errTxt)
		a.logEvent("SANDBOX_AUDIT", fmt.Sprintf("script=%s exit=%d ok=%d fail=%d hidden=%v unverified=%v", script, runRes.ExitCode, rep.PassedCount, rep.FailedCount, rep.HasHiddenFailures, rep.Unverified))
		formatted := sandbox.FormatAuditReport(rep)
		outPreview := truncateOneBlock(strings.TrimSpace(runRes.Output), 1200)
		if outPreview == "" {
			outPreview = "(sin salida)"
		}
		lang := firstNonEmpty(sandbox.ScriptLang(script), "general")
		if rep.HasFailures() {
			a.emitLog(msgError, formatted+"\nSalida real:\n"+outPreview)
			kind := truth.KindFailure
			title := "Fallo en auditoría: " + script
			if rep.HasHiddenFailures {
				kind = truth.KindHiddenFix
				title = "Fallo oculto detectado: " + script
			}
			if a.truth != nil && a.askConfirm(workCtx, "Guardar fallo en Verdad", fmt.Sprintf("%s · %s", script, rep.SummaryLine), "S: Guardar", "N: Omitir") {
				a.saveTruthWithCheck(workCtx, truth.Entry{
					RoleAccess: "todos",
					Lang:       lang,
					Kind:       kind,
					Title:      title,
					Script:     script,
					Result:     "Qué pasó: " + formatted + "\nSalida real:\n" + outPreview + "\nEstado: pendiente de corrección.",
					Tags:       []string{"auditoria", "fallo", lang},
					Reviewed:   true,
				}, true, true)
			}
		} else if rep.IsProven() {
			a.emitLog(msgOK, formatted+"\nSalida real:\n"+outPreview)
			if a.truth != nil && a.askConfirm(workCtx, "Guardar éxito probado en Verdad", fmt.Sprintf("%s · %s", script, rep.SummaryLine), "S: Guardar", "N: Omitir") {
				a.saveTruthWithCheck(workCtx, truth.Entry{
					RoleAccess: "todos",
					Lang:       lang,
					Kind:       truth.KindSuccess,
					Title:      "Auditoría OK: " + script,
					Script:     script,
					Result:     rep.SummaryLine + "\n" + truncateOneBlock(runRes.Output, 800),
					Tags:       []string{"auditoria", "probado", lang},
					Reviewed:   true,
				}, true, true)
			}
		} else {
			a.emitLog(msgWarn, formatted+"\nSalida real:\n"+outPreview)
			a.emitLog(msgWarn, "No se ofrece guardar como [PROBADO] porque no se detectaron asserts ni tests reales (ok=0).")
		}
		a.emit(uiEvent{kind: evDone})
	}()
}
