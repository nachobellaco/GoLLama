package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/sandbox"
)

var reSuggestedLibs = regexp.MustCompile(`(?im)^LIBRER[IÍ]AS?\s*:\s*(.+)$`)

func (a *app) refreshSandboxScripts() {
	scripts, err := sandbox.ListScripts(a.cfg.SandboxDir, a.cfg.SandboxAllowedExt)
	if err != nil {
		a.sandboxFiles = nil
		return
	}
	a.sandboxFiles = scripts
	if a.selectedScript != "" {
		found := false
		for _, s := range scripts {
			if s.RelPath == a.selectedScript {
				found = true
				break
			}
		}
		if !found {
			a.selectedScript = ""
		}
	}
	if a.selectedScript == "" && len(scripts) > 0 {
		a.selectedScript = scripts[0].RelPath
	}
}

func (a *app) renderSandboxPanel(out *strings.Builder, width, height, startRow int, writeLine func(string, string), linesDrawn *int) {
	sbState := "OFF"
	if a.cfg.SandboxEnabled {
		sbState = "ON"
	}
	pyInfo := sandbox.PythonStatus(a.cfg.SandboxDir)
	goInfo := sandbox.GoStatus(a.cfg.SandboxDir)

	modeTitle := "EXPLORADOR"
	if a.sandboxEnvMode {
		modeTitle = "ENTORNO PY/GO"
	} else if a.improvePromptMode {
		modeTitle = "INSTRUCCIÓN DE MEJORA"
	}
	writeLine(ansiBold+ansiFgCyan, fmt.Sprintf("SANDBOX %s [%s] · %s (%d archivos)", modeTitle, sbState, a.cfg.SandboxDir, len(a.sandboxFiles)))

	drawBtnRow := func(btns []struct {
		lbl    string
		bg     string
		action string
	}) {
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

	type sbBtn = struct {
		lbl    string
		bg     string
		action string
	}

	tLbl := " [SB: OFF] "
	tBG := ansiBgBtn
	if a.cfg.SandboxEnabled {
		tLbl = " [SB: ON] "
		tBG = ansiBgBtnYes
	}
	envBG := ansiBgBtn
	if a.sandboxEnvMode {
		envBG = ansiBgBtnAct
	}
	drawBtnRow([]sbBtn{
		{tLbl, tBG, "sandbox_toggle_switch"},
		{" [Archivos] ", ansiBgBtn, "sandbox_mode_files"},
		{" [Entorno Py/Go] ", envBG, "sandbox_mode_env"},
		{" [Actualizar] ", ansiBgBtn, "sandbox_refresh"},
		{" [Esc: Cerrar] ", ansiBgBtn, "close_panel"},
	})

	// Sub-vista 1: Gestión de entornos Python (.venv / pip) y Go (go.mod / go get / vet / test / build).
	if a.sandboxEnvMode {
		pyState := "SIN .venv"
		if pyInfo.HasVenv {
			pyState = ".venv OK"
		}
		reqState := "no"
		if pyInfo.HasReqTxt {
			reqState = "sí"
		}
		writeLine(ansiFgMuted, "")
		pipSummary := sandbox.DescribePipOptions(a.pipOptions())
		writeLine(ansiBold+ansiFgYellow, fmt.Sprintf("PYTHON (%s · req.txt: %s) — todo pide confirmación [S/N]", pyState, reqState))
		writeLine(ansiFgMuted, "pip .env: "+pipSummary)
		drawBtnRow([]sbBtn{
			{" [Crear .venv] ", ansiBgBtnYes, "env_py_venv"},
			{" [pip install texto] ", ansiBgBtnAct, "env_py_install_input"},
			{" [pip list] ", ansiBgBtn, "env_py_list"},
			{" [Guardar req.txt] ", ansiBgBtn, "env_py_freeze"},
		})

		goState := "SIN go.mod"
		if goInfo.HasGoMod {
			goState = "go.mod: " + firstNonEmpty(goInfo.ModName, "OK")
		}
		if !goInfo.HasGoBin {
			goState = "binario 'go' no encontrado"
		}
		writeLine(ansiFgMuted, "")
		goSummary := sandbox.DescribeGoOptions(a.goOptions())
		writeLine(ansiBold+ansiFgYellow, fmt.Sprintf("GO (%s) — escribe el paquete abajo para 'go get'", goState))
		writeLine(ansiFgMuted, "go .env: "+goSummary)
		drawBtnRow([]sbBtn{
			{" [go mod init] ", ansiBgBtnYes, "env_go_init"},
			{" [go get texto] ", ansiBgBtnAct, "env_go_get_input"},
			{" [go mod tidy] ", ansiBgBtn, "env_go_tidy"},
			{" [go vet] ", ansiBgBtn, "env_go_vet"},
			{" [go test] ", ansiBgBtn, "env_go_test"},
			{" [go build] ", ansiBgBtn, "env_go_build"},
		})
		writeLine(ansiFgMuted, "")
		writeLine(ansiFgMuted, "CLI: /sandbox py install <pkg> · /sandbox go get <mod> · /sandbox py venv · /sandbox go init [nombre]")
		writeLine(ansiFgMuted, "Al ejecutar .py dentro del sandbox se usa automáticamente sandbox/.venv si existe.")
		return
	}

	// Sub-vista 2: Pedir instrucción para mejorar el script (presets clicables o texto libre en barra inferior).
	if a.improvePromptMode && a.selectedScript != "" {
		writeLine(ansiFgMuted, "")
		writeLine(ansiBold+ansiFgYellow, "MEJORAR "+a.selectedScript+" — elige qué mejora aplicar o escribe tu orden abajo y pulsa Enter:")
		drawBtnRow([]sbBtn{
			{" [+ Errores y validaciones] ", ansiBgBtnYes, "imp_preset:errors"},
			{" [+ Menú/CLI interactivo] ", ansiBgBtnAct, "imp_preset:cli"},
			{" [+ Pruebas automáticas] ", ansiBgBtnAct, "imp_preset:tests"},
		})
		drawBtnRow([]sbBtn{
			{" [+ Optimizar y modularizar] ", ansiBgBtnAct, "imp_preset:opt"},
			{" [+ Permitir librerías ext.] ", ansiBgBtnYes, "imp_preset:libs"},
			{" [Cancelar] ", ansiBgBtnNo, "sandbox_mode_files"},
		})
		writeLine(ansiFgMuted, "")
		writeLine(ansiFgMuted, "Si necesitas instalar librerías (Python o Go), el asistente te pedirá confirmación antes de ejecutar pip/go get.")
		writeLine(ansiFgMuted, "También puedes escribir directo: /sandbox mejorar "+a.selectedScript+" agrega menú y usa colorama")
		return
	}

	// Sub-vista 3: Explorador de scripts.
	if *linesDrawn < height && a.selectedScript != "" {
		drawBtnRow([]sbBtn{
			{" [Ejecutar] ", ansiBgBtnAct, "sb_run:" + a.selectedScript},
			{" [Revisar] ", ansiBgBtnAct, "sb_review:" + a.selectedScript},
			{" [Mejorar+Diff] ", ansiBgBtnYes, "sb_improve:" + a.selectedScript},
			{" [Ver] ", ansiBgBtn, "sb_view:" + a.selectedScript},
			{" [Deshacer .bak] ", ansiBgBtnNo, "sb_undo:" + a.selectedScript},
		})
	}

	if *linesDrawn < height {
		if a.selectedScript != "" {
			pyTag := "py:sistema"
			if pyInfo.HasVenv {
				pyTag = "py:.venv"
			}
			goTag := "go:sin-mod"
			if goInfo.HasGoMod {
				goTag = "go:mod"
			}
			writeLine(ansiFgYellow, fmt.Sprintf(" Seleccionado: %s  |  %s · %s  (escribe mejora abajo o clic [Mejorar+Diff])", a.selectedScript, pyTag, goTag))
		} else {
			writeLine(ansiFgMuted, " Sin scripts aún en "+a.cfg.SandboxDir+" ("+strings.Join(a.cfg.SandboxAllowedExt, ", ")+")")
		}
	}

	avail := max(1, height-*linesDrawn)
	if a.panelScroll > max(0, len(a.sandboxFiles)-avail) {
		a.panelScroll = max(0, len(a.sandboxFiles)-avail)
	}
	end := min(len(a.sandboxFiles), a.panelScroll+avail)
	for i := a.panelScroll; i < end && *linesDrawn < height; i++ {
		f := a.sandboxFiles[i]
		rowNum := startRow + *linesDrawn
		bak := ""
		if f.HasBackup {
			bak = " [.bak]"
		}
		mark := "  "
		bg := ansiBgBtn
		if f.RelPath == a.selectedScript {
			mark = "> "
			bg = ansiBgBtnAct
		}
		label := padOrTrim(fmt.Sprintf("%s%s (%d B · %s)%s", mark, f.RelPath, f.Size, f.ModTime.Format("02/01 15:04"), bak), max(20, width-2))
		out.WriteString(ansiBgPanel + " ")
		out.WriteString(bg + ansiFgWhite + label + ansiReset + ansiBgPanel)
		a.buttons = append(a.buttons, btnRect{x1: 2, x2: 2 + utf8.RuneCountInString(label) - 1, y: rowNum, action: "sb_select:" + f.RelPath})
		out.WriteString(strings.Repeat(" ", max(0, width-utf8.RuneCountInString(label)-1)) + ansiReset + "\r\n")
		(*linesDrawn)++
	}
}

func (a *app) handleSandboxView(relPath string) {
	_, content, err := sandbox.ReadSafeScript(a.cfg.SandboxDir, relPath, a.cfg.SandboxAllowedExt)
	if err != nil {
		a.addLog(msgError, fmt.Sprintf("No se pudo leer %s: %v", relPath, err))
		return
	}
	a.panel = panelNone
	a.scrollLines = 0
	a.logEvent("SANDBOX_VIEW", fmt.Sprintf("script=%s bytes=%d", relPath, len(content)))
	a.addLog(msgSystem, fmt.Sprintf("=== %s (%d bytes) ===\n%s", relPath, len(content), truncateOneBlock(content, 4000)))
}

func (a *app) handleSandboxUndo(relPath string) {
	restored, err := sandbox.UndoSafeScript(a.cfg.SandboxDir, relPath, a.cfg.SandboxAllowedExt)
	if err != nil {
		a.logEvent("SANDBOX_ERROR", err.Error())
		a.addLog(msgError, err.Error())
		return
	}
	a.logEvent("SANDBOX_UNDO", fmt.Sprintf("restaurado=%s", restored))
	a.refreshSandboxScripts()
	a.panel = panelNone
	a.scrollLines = 0
	a.addLog(msgOK, fmt.Sprintf("Script restaurado desde respaldo .bak: %s", restored))
}

func parseSuggestedLibs(text string) [][2]string {
	var out [][2]string
	matches := reSuggestedLibs.FindAllStringSubmatch(text, -1)
	seen := make(map[string]bool)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		for _, raw := range strings.Split(m[1], ",") {
			tok := strings.TrimSpace(raw)
			if tok == "" || strings.EqualFold(tok, "ninguna") || tok == "-" {
				continue
			}
			lang, pkg := "", ""
			if idx := strings.Index(tok, ":"); idx != -1 {
				lang = strings.ToLower(strings.TrimSpace(tok[:idx]))
				pkg = strings.TrimSpace(tok[idx+1:])
			}
			switch lang {
			case "python":
				lang = "py"
			case "node", "npm", "ts":
				lang = "js"
			}
			if (lang != "py" && lang != "go" && lang != "js") || pkg == "" {
				continue
			}
			key := lang + ":" + pkg
			if !seen[key] {
				seen[key] = true
				out = append(out, [2]string{lang, pkg})
			}
		}
	}
	return out
}

func (a *app) pipOptions() sandbox.PipOptions {
	var hosts []string
	if len(a.cfg.PythonPipTrustedHosts) > 0 {
		hosts = append([]string(nil), a.cfg.PythonPipTrustedHosts...)
	}
	return sandbox.PipOptions{
		IndexURL:     a.cfg.PythonPipIndexURL,
		TrustedHosts: hosts,
		AllowHTTP:    a.cfg.PythonPipAllowHTTP,
	}
}

func (a *app) goOptions() sandbox.GoEnvOptions {
	var priv, insec []string
	if len(a.cfg.GoPrivate) > 0 {
		priv = append([]string(nil), a.cfg.GoPrivate...)
	}
	if len(a.cfg.GoInsecure) > 0 {
		insec = append([]string(nil), a.cfg.GoInsecure...)
	}
	return sandbox.GoEnvOptions{
		Proxy:     a.cfg.GoProxy,
		Private:   priv,
		Insecure:  insec,
		AllowHTTP: a.cfg.GoAllowHTTP,
	}
}

// startSandboxEnvAction ejecuta acciones sobre Python (.venv/pip) o Go (go.mod/get/tidy/vet/test/build)
// pidiendo confirmación explícita antes de cualquier comando que modifique el entorno.
func (a *app) startSandboxEnvAction(lang, op, arg string) {
	if a.busy {
		a.addLog(msgWarn, "Espera a que termine la tarea actual o pulsa Ctrl+C.")
		return
	}
	a.panel = panelNone
	a.sandboxEnvMode = false
	a.scrollLines = 0
	a.busy = true
	a.busyStatus = fmt.Sprintf("Entorno %s (%s)...", lang, op)
	workCtx, cancel := context.WithCancel(a.ctx)
	a.taskCancel = cancel
	sbDir := a.cfg.SandboxDir
	pipOpts := a.pipOptions()
	goOpts := a.goOptions()

	go func() {
		defer cancel()
		a.runSandboxEnvActionSync(workCtx, sbDir, pipOpts, goOpts, lang, op, arg)
		a.emit(uiEvent{kind: evDone})
	}()
}

func (a *app) runSandboxEnvActionSync(workCtx context.Context, sbDir string, pipOpts sandbox.PipOptions, goOpts sandbox.GoEnvOptions, lang, op, arg string) bool {
	confirmCmd := func(title, cmdDesc string) bool {
		return a.askConfirm(workCtx, title, cmdDesc, "S: Ejecutar", "N: Cancelar")
	}
	reportRes := func(tag string, res sandbox.EnvResult) bool {
		a.logEvent("SANDBOX_ENV", fmt.Sprintf("%s cmd=%q exit=%d dur=%s", tag, res.Command, res.ExitCode, res.Duration.Round(time.Millisecond)))
		if res.ExitCode == 0 && res.Err == nil {
			out := res.Output
			if out == "" {
				out = "(sin salida)"
			}
			a.emitLog(msgOK, fmt.Sprintf("[%s OK · %s]\n%s", res.Command, res.Duration.Round(time.Millisecond), truncateOneBlock(out, 1800)))
			return true
		}
		errMsg := ""
		if res.Err != nil {
			errMsg = res.Err.Error()
		}
		a.emitLog(msgError, fmt.Sprintf("[%s FAIL exit=%d] %s\n%s", res.Command, res.ExitCode, errMsg, truncateOneBlock(res.Output, 1800)))
		return false
	}

	switch lang {
	case "py":
		switch op {
		case "venv":
			if !confirmCmd("Crear entorno Python", fmt.Sprintf("python3 -m venv .venv en %s", sbDir)) {
				a.emitLog(msgSystem, "Creación de .venv cancelada.")
				return false
			}
			a.emit(uiEvent{kind: evStatus, status: "Creando sandbox/.venv..."})
			return reportRes("py_venv", sandbox.CreatePythonVenv(workCtx, sbDir))
		case "install":
			pkg, err := sandbox.ValidatePySpec(arg, pipOpts.AllowHTTP)
			if err != nil {
				a.emitLog(msgError, err.Error())
				return false
			}
			extra := ""
			if pipOpts.IndexURL != "" {
				extra += " --index-url " + pipOpts.IndexURL
			}
			if strings.HasPrefix(strings.ToLower(pkg), "http://") || strings.HasPrefix(strings.ToLower(pkg), "git+http://") || strings.HasPrefix(strings.ToLower(pipOpts.IndexURL), "http://") {
				extra += " [AVISO: HTTP sin TLS]"
			}
			if !sandbox.PythonStatus(sbDir).HasVenv {
				if !confirmCmd("Crear .venv e instalar paquete", fmt.Sprintf("1) python3 -m venv .venv   2) pip install %s%s (en %s)", pkg, extra, sbDir)) {
					a.emitLog(msgSystem, "Instalación cancelada.")
					return false
				}
				a.emit(uiEvent{kind: evStatus, status: "Creando sandbox/.venv..."})
				vRes := sandbox.CreatePythonVenv(workCtx, sbDir)
				if !reportRes("py_venv", vRes) {
					return false
				}
			} else if !confirmCmd("Instalar librería Python", fmt.Sprintf("pip install %s%s (sandbox/.venv)", pkg, extra)) {
				a.emitLog(msgSystem, "Instalación cancelada.")
				return false
			}
			a.emit(uiEvent{kind: evStatus, status: "pip install " + pkg + "..."})
			return reportRes("py_pip_install", sandbox.PipInstallWithOptions(workCtx, sbDir, pkg, pipOpts))
		case "list":
			return reportRes("py_pip_list", sandbox.PipList(workCtx, sbDir))
		case "freeze":
			if !confirmCmd("Guardar requirements.txt", fmt.Sprintf("pip freeze > %s/requirements.txt", sbDir)) {
				a.emitLog(msgSystem, "Cancelado.")
				return false
			}
			res, reqPath := sandbox.PipFreezeSave(workCtx, sbDir)
			ok := reportRes("py_freeze", res)
			if reqPath != "" && res.Err == nil {
				a.emitLog(msgOK, "Guardado en: "+reqPath)
			}
			return ok
		}
	case "go":
		switch op {
		case "init":
			mod := strings.TrimSpace(arg)
			if mod == "" {
				mod = "sandbox"
			}
			if !confirmCmd("Inicializar go.mod", fmt.Sprintf("go mod init %s (en %s)", mod, sbDir)) {
				a.emitLog(msgSystem, "go mod init cancelado.")
				return false
			}
			return reportRes("go_mod_init", sandbox.GoModInit(workCtx, sbDir, mod))
		case "get":
			pkg, err := sandbox.ValidateGoModule(arg)
			if err != nil {
				a.emitLog(msgError, err.Error())
				return false
			}
			extra := ""
			if strings.TrimSpace(goOpts.Proxy) != "" {
				extra += " GOPROXY=" + strings.TrimSpace(goOpts.Proxy)
			}
			if sandbox.GoOptionsUsesHTTP(goOpts) {
				extra += " [AVISO: HTTP sin TLS]"
			}
			if !sandbox.GoStatus(sbDir).HasGoMod {
				if !confirmCmd("Inicializar go.mod + go get", fmt.Sprintf("1) go mod init sandbox   2) go get %s%s (en %s)", pkg, extra, sbDir)) {
					a.emitLog(msgSystem, "go get cancelado.")
					return false
				}
				initRes := sandbox.GoModInit(workCtx, sbDir, "sandbox")
				if !reportRes("go_mod_init", initRes) {
					return false
				}
			} else if !confirmCmd("Instalar librería Go", fmt.Sprintf("go get %s%s (en %s)", pkg, extra, sbDir)) {
				a.emitLog(msgSystem, "go get cancelado.")
				return false
			}
			a.emit(uiEvent{kind: evStatus, status: "go get " + pkg + "..."})
			return reportRes("go_get", sandbox.GoGetWithOptions(workCtx, sbDir, pkg, goOpts))
		case "tidy", "build":
			extra := ""
			if op == "tidy" && strings.TrimSpace(goOpts.Proxy) != "" {
				extra += " GOPROXY=" + strings.TrimSpace(goOpts.Proxy)
			}
			if op == "tidy" && sandbox.GoOptionsUsesHTTP(goOpts) {
				extra += " [AVISO: HTTP sin TLS]"
			}
			if !confirmCmd("Ejecutar go "+op, fmt.Sprintf("go %s%s (en %s)", op, extra, sbDir)) {
				a.emitLog(msgSystem, "Cancelado.")
				return false
			}
			return reportRes("go_"+op, sandbox.GoSandboxCmdWithOptions(workCtx, sbDir, op, goOpts))
		case "vet", "test":
			return reportRes("go_"+op, sandbox.GoSandboxCmdWithOptions(workCtx, sbDir, op, goOpts))
		}
	case "js":
		if op == "install" {
			pkg, err := sandbox.ValidateNpmPackage(arg)
			if err != nil {
				a.emitLog(msgError, err.Error())
				return false
			}
			if !confirmCmd("Instalar paquete npm (JS/TS)", fmt.Sprintf("npm install --no-audit --no-fund %s (en %s)", pkg, sbDir)) {
				a.emitLog(msgSystem, "npm install cancelado.")
				return false
			}
			a.emit(uiEvent{kind: evStatus, status: "npm install " + pkg + "..."})
			return reportRes("npm_install", sandbox.NpmInstall(workCtx, sbDir, pkg))
		}
	}
	return false
}

// startSandboxReviewOrImprove ejecuta el script (opcional), acepta instrucción personalizada para mejorar,
// detecta librerías sugeridas o faltantes (pidiendo confirmación para pip/go get), muestra diff compacto
// y guarda respaldo .bak antes de sobrescribir.
func (a *app) startSandboxReviewOrImprove(relPath string, improve bool, instruction string) {
	if a.busy {
		a.addLog(msgWarn, "Espera a que termine la tarea actual o pulsa Ctrl+C.")
		return
	}
	rel, content, err := sandbox.ReadSafeScript(a.cfg.SandboxDir, relPath, a.cfg.SandboxAllowedExt)
	if err != nil {
		a.addLog(msgError, fmt.Sprintf("No se pudo leer %s: %v", relPath, err))
		return
	}
	a.panel = panelNone
	a.improvePromptMode = false
	a.sandboxEnvMode = false
	a.scrollLines = 0
	a.busy = true
	if improve {
		a.busyStatus = "Mejorando " + filepath.Base(rel) + "..."
	} else {
		a.busyStatus = "Revisando " + filepath.Base(rel) + "..."
	}
	workCtx, cancel := context.WithCancel(a.ctx)
	a.taskCancel = cancel
	cfgSnapshot := cloneConfig(a.cfg)
	codeProfile := cfgSnapshot.Profiles["programador"]
	if codeProfile.Name == "" {
		codeProfile = cfgSnapshot.ActiveProfile()
	}
	cleanInstr := strings.TrimSpace(instruction)

	pipOpts := a.pipOptions()
	goOpts := a.goOptions()

	go func() {
		defer cancel()
		roleClient, targetLabel, slot := a.router.forRoleWithSlot(workCtx, &cfgSnapshot, "programador", a.emitLog)
		a.logEvent("SANDBOX_REVIEW", fmt.Sprintf("script=%s improve=%v slot=%s host=%s instr=%q", rel, improve, slot, shortHostPort(targetLabel), truncateOneLine(cleanInstr, 80)))
		if cleanInstr != "" {
			a.emitLog(msgUser, fmt.Sprintf("[mejora %s] %s", rel, cleanInstr))
		}

		execReport := "(sandbox desactivado; no se ejecutó el script)"
		if cfgSnapshot.SandboxEnabled {
			a.emit(uiEvent{kind: evStatus, status: "Probando " + filepath.Base(rel) + "..."})
			runRes := sandbox.RunScript(workCtx, sandbox.RunOptions{
				SafeRoot:       cfgSnapshot.SandboxDir,
				ScriptPath:     rel,
				AllowedExts:    cfgSnapshot.SandboxAllowedExt,
				Timeout:        time.Duration(cfgSnapshot.SandboxTimeoutSec) * time.Second,
				MaxOutputChars: cfgSnapshot.SandboxMaxOutputChars,
			})
			a.logEvent("SANDBOX_RUN", fmt.Sprintf("script=%s exit=%d dur=%s", rel, runRes.ExitCode, runRes.Duration.Round(time.Millisecond)))
			errTxt := ""
			if runRes.Err != nil {
				errTxt = " | error: " + runRes.Err.Error()
			}
			auditRep := sandbox.AnalyzeOutput(rel, runRes.ExitCode, runRes.Output, errTxt)
			execReport = fmt.Sprintf("%s\nCódigo salida: %d · %s%s\nSalida:\n%s", sandbox.FormatAuditReport(auditRep), runRes.ExitCode, runRes.Duration.Round(time.Millisecond), errTxt, runRes.Output)
			a.emitLog(msgSystem, fmt.Sprintf("[prueba %s] exit=%d · %s · %s", rel, runRes.ExitCode, runRes.Duration.Round(time.Millisecond), auditRep.SummaryLine))
		}

		pyInfo := sandbox.PythonStatus(cfgSnapshot.SandboxDir)
		goInfo := sandbox.GoStatus(cfgSnapshot.SandboxDir)
		envNote := fmt.Sprintf("Entorno sandbox actual: Python .venv=%v, Go go.mod=%v (%s).", pyInfo.HasVenv, goInfo.HasGoMod, firstNonEmpty(goInfo.ModName, "sin módulo"))

		qText := rel + " " + cleanInstr + " " + content[:min(len(content), 200)]
		memBlock := a.mem.FormatSystemBlockWithEmbedder(workCtx, a.router.embedder(&cfgSnapshot), qText, 5)
		memBlock += a.truthContextBlock("programador", qText, memBlock, 4)
		var prompt string
		if improve {
			orderBlock := "Aplica mejoras reales y concretas (no devuelvas el código idéntico): valida casos borde, mejora estructura/claridad y manejo de errores."
			if cleanInstr != "" {
				orderBlock = "INSTRUCCIÓN DEL USUARIO (cúmplela directamente en el código):\n" + cleanInstr
			}
			prompt = fmt.Sprintf(
				"Vas a modificar y mejorar el archivo %q.\n%s\n%s\n\n"+
					"Formato de respuesta:\n"+
					"1) Si el nuevo código necesita librerías externas nuevas, escribe una línea exacta así: LIBRERIAS: py:paquete (o go:modulo), separadas por coma.\n"+
					"2) Resume en máximo 4 viñetas los cambios aplicados.\n"+
					"3) Entrega el archivo COMPLETO modificado dentro de un único bloque ``` ... ``` sin omitir código.\n\n"+
					"Resultado de ejecución actual:\n%s\n\nCódigo actual:\n```\n%s\n```",
				rel, orderBlock, envNote, execReport, content,
			)
		} else {
			extraQ := ""
			if cleanInstr != "" {
				extraQ = "\nEnfócate en: " + cleanInstr
			}
			prompt = fmt.Sprintf(
				"Haz una revisión técnica breve y accionable en español del script %q.%s\n%s\n"+
					"Indica: 1) Errores o riesgos reales, 2) Mejoras concretas recomendadas (y si ayudaría alguna librería), 3) Cómo verificarlo.\n\n"+
					"Resultado de ejecución actual:\n%s\n\nCódigo actual:\n```\n%s\n```",
				rel, extraQ, envNote, execReport, content,
			)
		}

		msgs := []llama.Message{
			{Role: "system", Content: codeProfile.SystemText + memBlock},
			{Role: "user", Content: prompt},
		}
		prefix := "IA (revisión) > "
		if improve {
			prefix = "IA (mejora) > "
		}
		a.emit(uiEvent{kind: evStartStream, prefix: prefix})
		res, chatErr := roleClient.ChatStream(workCtx, llama.ChatRequest{
			Model:         codeProfile.Model,
			Messages:      msgs,
			Stream:        true,
			Temperature:   0.2,
			TopP:          0.85,
			MaxTokens:     codeProfile.MaxTokens,
			RepeatPenalty: 1.05,
		}, func(delta string, _ llama.StreamChunk) error {
			a.emit(uiEvent{kind: evDelta, text: delta})
			return nil
		})
		if chatErr != nil {
			if workCtx.Err() != nil {
				a.emit(uiEvent{kind: evDone})
				return
			}
			a.emit(uiEvent{kind: evDone, err: fmt.Errorf("error analizando script: %w", chatErr)})
			return
		}

		pTok, gTok, totTok, approx := responseTokenStats(res, msgs, nil)
		tilde := ""
		if approx {
			tilde = "~"
		}
		// Sumar al acumulado de sesión sin sobrescribir el uso de chat del modelo (evita delta negativo).
		a.emit(uiEvent{kind: evAddTokens, modelSlot: slot, tokens: totTok})
		a.emit(uiEvent{kind: evEndStream, text: fmt.Sprintf("[%s · %s · ent: %s%d · sal: %s%d · total: %s%d tok]", slot, shortHostPort(targetLabel), tilde, pTok, tilde, gTok, tilde, totTok)})

		if improve {
			// Si el modelo sugirió librerías externas, ofrecer instalarlas con confirmación antes de verificar.
			for _, lib := range parseSuggestedLibs(res.Text) {
				op := "install"
				if lib[0] == "go" {
					op = "get"
				}
				a.runSandboxEnvActionSync(workCtx, cfgSnapshot.SandboxDir, pipOpts, goOpts, lib[0], op, lib[1])
			}

			improved := extractBestScriptBlock(res.Text)
			if improved == "" {
				a.emitLog(msgWarn, "El modelo no devolvió un bloque ``` con código completo; no se modificó el archivo.")
				a.emit(uiEvent{kind: evDone})
				return
			}
			diffText, added, removed := sandbox.BuildDiffSummary(content, improved, 16)
			a.emitLog(msgSystem, fmt.Sprintf("=== DIFF %s (+%d / -%d líneas) ===\n%s", rel, added, removed, diffText))
			if added == 0 && removed == 0 {
				a.emitLog(msgOK, "El código propuesto es idéntico al actual; prueba indicar qué cambio exacto quieres.")
				a.emit(uiEvent{kind: evDone})
				return
			}
			summary := fmt.Sprintf("%s (+%d / -%d líneas, guarda respaldo .bak)", rel, added, removed)
			if a.askConfirm(workCtx, "Aplicar mejora en sandbox", summary, "S: Guardar (.bak)", "N: Cancelar") {
				written, bak, wErr := sandbox.WriteSafeScriptWithBackup(cfgSnapshot.SandboxDir, rel, improved, cfgSnapshot.SandboxAllowedExt)
				if wErr != nil {
					a.logEvent("SANDBOX_ERROR", wErr.Error())
					a.emitLog(msgError, fmt.Sprintf("No se pudo guardar mejora: %v", wErr))
				} else {
					a.logEvent("SANDBOX_IMPROVE", fmt.Sprintf("script=%s bak=%s +%d -%d", written, bak, added, removed))
					a.emitLog(msgOK, fmt.Sprintf("Mejora aplicada en %s (respaldo: %s). Usa [Deshacer .bak] si quieres revertir.", written, filepath.Base(bak)))
					if cfgSnapshot.SandboxEnabled {
						verRes := sandbox.RunScript(workCtx, sandbox.RunOptions{
							SafeRoot:       cfgSnapshot.SandboxDir,
							ScriptPath:     rel,
							AllowedExts:    cfgSnapshot.SandboxAllowedExt,
							Timeout:        time.Duration(cfgSnapshot.SandboxTimeoutSec) * time.Second,
							MaxOutputChars: cfgSnapshot.SandboxMaxOutputChars,
						})
						a.logEvent("SANDBOX_VERIFY", fmt.Sprintf("script=%s exit=%d dur=%s", rel, verRes.ExitCode, verRes.Duration.Round(time.Millisecond)))
						if verRes.ExitCode == 0 && verRes.Err == nil {
							a.emitLog(msgOK, fmt.Sprintf("Verificación tras mejora OK (%s): %s", verRes.Duration.Round(time.Millisecond), truncateOneLine(verRes.Output, 160)))
						} else {
							a.emitLog(msgWarn, fmt.Sprintf("Verificación tras mejora falló (exit=%d): %s", verRes.ExitCode, truncateOneLine(verRes.Output, 160)))
							if missLang, missPkg := sandbox.DetectMissingDependency(verRes.Output); missPkg != "" {
								op := "install"
								if missLang == "go" {
									op = "get"
								}
								a.runSandboxEnvActionSync(workCtx, cfgSnapshot.SandboxDir, pipOpts, goOpts, missLang, op, missPkg)
							}
						}
					}
				}
			} else {
				a.emitLog(msgSystem, "Mejora cancelada; archivo original intacto.")
			}
		}

		a.emit(uiEvent{kind: evDone})
	}()
}

func truncateOneBlock(s string, maxChars int) string {
	r := []rune(strings.ReplaceAll(s, "\r\n", "\n"))
	if len(r) <= maxChars {
		return string(r)
	}
	return string(r[:maxChars]) + "\n…(truncado)"
}
