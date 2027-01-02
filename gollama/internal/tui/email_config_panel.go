package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/email"
)

func (a *app) openEmailConfigPanel() {
	a.emailCfg = email.LoadConfigFromEnv()
	if strings.TrimSpace(a.emailCfgTestTo) == "" {
		a.emailCfgTestTo = a.emailCfg.From
	}
	a.emailCfgEditField = ""
	a.emailCfgShowProviders = false
	a.panelScroll = 0
	a.panel = panelEmailConfig
}

func (a *app) handleEmailConfigSubmit(rawLine string) bool {
	if a.panel != panelEmailConfig || a.emailCfgEditField == "" {
		return false
	}
	field := a.emailCfgEditField
	a.emailCfgEditField = ""
	val := strings.TrimSpace(rawLine)

	switch field {
	case "from":
		if val != "" {
			if parsed, err := email.ParseValidAddress(val); err == nil {
				a.emailCfg.From = parsed
				if strings.TrimSpace(a.emailCfg.User) == "" {
					a.emailCfg.User = parsed
				}
				if strings.TrimSpace(a.emailCfgTestTo) == "" {
					a.emailCfgTestTo = parsed
				}
				if preset, ok := email.DetectProviderByEmail(parsed); ok {
					a.emailCfg.ApplyProvider(preset)
					a.addLog(msgOK, fmt.Sprintf("Proveedor detectado automáticamente: %s (%s:%d, %s / %s).", preset.Name, preset.Host, preset.Port, preset.TLSMode, preset.AuthMethod))
				}
			} else {
				a.addLog(msgWarn, fmt.Sprintf("Correo inválido: %v", err))
			}
		} else {
			a.emailCfg.From = ""
		}
	case "user":
		a.emailCfg.User = val
	case "pass":
		a.emailCfg.Pass = rawLine
		if rawLine == "" {
			a.addLog(msgSystem, "Contraseña SMTP vaciada en memoria (pulsa [Guardar en .env] para aplicar).")
		} else {
			a.addLog(msgOK, "Contraseña SMTP actualizada en memoria (oculta). Pulsa [Guardar en .env] para persistir.")
		}
	case "host":
		a.emailCfg.Host = val
	case "port":
		if n, err := strconv.Atoi(val); err == nil && n > 0 && n <= 65535 {
			a.emailCfg.Port = n
		} else {
			a.addLog(msgWarn, "Puerto inválido (usa un número entre 1 y 65535).")
		}
	case "test_to":
		if val == "" {
			a.emailCfgTestTo = ""
		} else if parsed, err := email.ParseValidAddress(val); err == nil {
			a.emailCfgTestTo = parsed
		} else {
			a.addLog(msgWarn, fmt.Sprintf("Destinatario de prueba inválido: %v", err))
		}
	}
	return true
}

func (a *app) handleEmailConfigAction(action string) bool {
	switch {
	case action == "open_email_config":
		a.openEmailConfigPanel()
		return true

	case action == "email_back_tools":
		a.emailCfgEditField = ""
		a.emailCfgShowProviders = false
		a.panelScroll = 0
		a.panel = panelTools
		return true

	case action == "email_toggle_enabled":
		a.emailCfg.Enabled = !a.emailCfg.Enabled
		return true

	case action == "email_toggle_providers":
		a.emailCfgShowProviders = !a.emailCfgShowProviders
		a.panelScroll = 0
		return true

	case strings.HasPrefix(action, "email_prov:"):
		id := strings.TrimPrefix(action, "email_prov:")
		if preset, ok := email.FindProvider(id); ok {
			a.emailCfg.ApplyProvider(preset)
			a.emailCfgShowProviders = false
			a.emailCfgSteps = nil
			a.addLog(msgOK, fmt.Sprintf("Preset aplicado: %s (%s:%d, %s / auth %s).", preset.Name, firstNonEmpty(a.emailCfg.Host, "manual"), a.emailCfg.Port, a.emailCfg.TLSMode, a.emailCfg.AuthMethod))
		}
		return true

	case strings.HasPrefix(action, "email_edit:"):
		field := strings.TrimPrefix(action, "email_edit:")
		a.emailCfgEditField = field
		a.inputRunes = nil
		a.cursor = 0
		label := emailFieldLabel(field)
		if field == "pass" {
			a.addLog(msgSystem, fmt.Sprintf("Escribe %s (se ocultará con •) y pulsa Enter. Esc para cancelar.", label))
		} else {
			a.addLog(msgSystem, fmt.Sprintf("Escribe %s en la barra inferior y pulsa Enter. Esc para cancelar.", label))
		}
		return true

	case action == "email_cycle_tls":
		switch a.emailCfg.TLSMode {
		case "starttls":
			a.emailCfg.TLSMode = "ssl"
			if a.emailCfg.Port == 587 {
				a.emailCfg.Port = 465
			}
		case "ssl":
			a.emailCfg.TLSMode = "none"
			if a.emailCfg.Port == 465 || a.emailCfg.Port == 587 {
				a.emailCfg.Port = 25
			}
		default:
			a.emailCfg.TLSMode = "starttls"
			if a.emailCfg.Port == 25 || a.emailCfg.Port == 465 {
				a.emailCfg.Port = 587
			}
		}
		return true

	case action == "email_cycle_auth":
		switch a.emailCfg.AuthMethod {
		case "plain":
			a.emailCfg.AuthMethod = "login"
		case "login":
			a.emailCfg.AuthMethod = "crammd5"
		case "crammd5":
			a.emailCfg.AuthMethod = "none"
		default:
			a.emailCfg.AuthMethod = "plain"
		}
		return true

	case action == "email_save_env":
		a.saveEmailConfigToEnv()
		return true

	case action == "email_verify":
		a.verifyEmailConfigAsync()
		return true

	case action == "email_send_test":
		a.sendEmailTestAsync()
		return true
	}
	return false
}

func emailFieldLabel(field string) string {
	switch field {
	case "from":
		return "la cuenta/remitente (From)"
	case "user":
		return "el usuario SMTP"
	case "pass":
		return "la contraseña / App Password"
	case "host":
		return "el servidor SMTP (Host)"
	case "port":
		return "el puerto SMTP"
	case "test_to":
		return "el correo destino de prueba"
	default:
		return field
	}
}

func (a *app) saveEmailConfigToEnv() {
	envFile := ".env"
	if a.cfg != nil && strings.TrimSpace(a.cfg.EnvFile) != "" {
		envFile = a.cfg.EnvFile
	}
	enabledStr := "false"
	if a.emailCfg.Enabled {
		enabledStr = "true"
	}
	updates := map[string]string{
		"SMTP_ENABLED":     enabledStr,
		"SMTP_PROVIDER":    firstNonEmpty(a.emailCfg.Provider, "custom"),
		"SMTP_HOST":        strings.TrimSpace(a.emailCfg.Host),
		"SMTP_PORT":        strconv.Itoa(a.emailCfg.Port),
		"SMTP_USER":        strings.TrimSpace(a.emailCfg.User),
		"SMTP_PASS":        a.emailCfg.Pass,
		"SMTP_FROM":        strings.TrimSpace(a.emailCfg.From),
		"SMTP_TLS_MODE":    firstNonEmpty(a.emailCfg.TLSMode, "starttls"),
		"SMTP_AUTH_METHOD": firstNonEmpty(a.emailCfg.AuthMethod, "plain"),
	}
	if err := config.UpsertEnvKeys(envFile, updates); err != nil {
		a.addLog(msgError, fmt.Sprintf("No se pudo guardar en %s: %v", envFile, err))
		return
	}
	a.logEvent("EMAIL_CFG_SAVE", fmt.Sprintf("file=%s enabled=%s prov=%s host=%s:%d tls=%s auth=%s",
		envFile, enabledStr, updates["SMTP_PROVIDER"], updates["SMTP_HOST"], a.emailCfg.Port, updates["SMTP_TLS_MODE"], updates["SMTP_AUTH_METHOD"]))
	a.addLog(msgOK, fmt.Sprintf("Configuración SMTP guardada en %s (permisos 0600, contraseña protegida).", envFile))
}

func (a *app) verifyEmailConfigAsync() {
	cfg := a.emailCfg
	host := tuiUIHost{app: a}
	if !host.RunAsync("Verificando SMTP...", func(workCtx context.Context) {
		steps := email.VerifyConnection(workCtx, cfg)
		a.emit(uiEvent{kind: evSetEmailSteps, emailSteps: steps})
		allOK := len(steps) > 0
		var b strings.Builder
		b.WriteString("Resultado verificación SMTP:")
		for _, st := range steps {
			tag := "[OK]"
			if !st.OK {
				tag = "[FAIL]"
				allOK = false
			}
			fmt.Fprintf(&b, "\n  %s %s: %s", tag, st.Name, st.Detail)
		}
		if allOK {
			host.LogEvent("EMAIL_VERIFY", fmt.Sprintf("ok=true host=%s:%d", cfg.Host, cfg.Port))
			host.Log("ok", b.String())
		} else {
			host.LogEvent("EMAIL_VERIFY", fmt.Sprintf("ok=false host=%s:%d", cfg.Host, cfg.Port))
			host.Log("error", b.String())
		}
	}) {
		a.addLog(msgWarn, "Espera a que termine la tarea actual antes de verificar SMTP.")
	}
}

func (a *app) sendEmailTestAsync() {
	cfg := a.emailCfg
	if err := cfg.ValidateParams(); err != nil {
		a.addLog(msgWarn, err.Error())
		return
	}
	toRaw := firstNonEmpty(strings.TrimSpace(a.emailCfgTestTo), cfg.From)
	toAddr, err := email.ParseValidAddress(toRaw)
	if err != nil {
		a.addLog(msgWarn, fmt.Sprintf("Correo destino inválido: %v", err))
		return
	}
	host := tuiUIHost{app: a}
	if !host.RunAsync("Confirmando prueba SMTP...", func(workCtx context.Context) {
		preview := fmt.Sprintf("De: %s\nPara: %s\nServidor: %s:%d (%s / auth %s)\nAsunto: Prueba de correo desde GoLlama",
			cfg.From, toAddr, cfg.Host, cfg.Port, cfg.TLSMode, cfg.AuthMethod)
		if !host.Confirm(workCtx, "Enviar correo de prueba", preview, "S: Enviar", "N: Cancelar") {
			host.Log("system", "Prueba SMTP cancelada.")
			return
		}
		host.SetStatus("Enviando prueba SMTP...")
		if sendErr := email.SendSMTP(workCtx, cfg, toAddr, "Prueba de correo desde GoLlama",
			"Si recibes este mensaje, tu cuenta y autenticación SMTP están configuradas correctamente."); sendErr != nil {
			host.LogEvent("EMAIL_TEST_ERR", truncateOneLine(sendErr.Error(), 80))
			host.Log("error", fmt.Sprintf("Error enviando prueba: %v", sendErr))
			return
		}
		host.LogEvent("EMAIL_TEST_OK", "to="+toAddr)
		host.Log("ok", fmt.Sprintf("Correo de prueba enviado a %s.", toAddr))
	}) {
		a.addLog(msgWarn, "Espera a que termine la tarea actual antes de enviar la prueba.")
	}
}

func (a *app) renderEmailConfigPanel(out *strings.Builder, width, height, startRow int) {
	linesDrawn := 0
	writeLine := func(color, text string) {
		if linesDrawn >= height {
			return
		}
		out.WriteString(ansiBgPanel + color + padOrTrim(" "+text, width) + ansiReset + "\r\n")
		linesDrawn++
	}
	writeClickLine := func(color, text, action string) {
		if linesDrawn >= height {
			return
		}
		rowNum := startRow + linesDrawn
		out.WriteString(ansiBgPanel + color + padOrTrim(" "+text, width) + ansiReset + "\r\n")
		a.buttons = append(a.buttons, btnRect{x1: 1, x2: width, y: rowNum, action: action})
		linesDrawn++
	}

	type rowEntry struct {
		color  string
		text   string
		action string
	}
	var rows []rowEntry

	preset, hasPreset := email.FindProvider(a.emailCfg.Provider)
	provName := "Personalizado (manual)"
	if hasPreset {
		provName = preset.Name
	}

	enLabel := "OFF (desactivado)"
	enColor := ansiFgMuted
	if a.emailCfg.Enabled {
		enLabel = "ON (activo)"
		enColor = ansiFgGreen
	}
	rows = append(rows, rowEntry{enColor, fmt.Sprintf("[Estado SMTP]     %s  (clic para alternar)", enLabel), "email_toggle_enabled"})

	provArrow := "v ver todos (14)"
	if a.emailCfgShowProviders {
		provArrow = "^ ocultar lista"
	}
	rows = append(rows, rowEntry{ansiFgCyan, fmt.Sprintf("[Proveedor]       %s   [%s]", provName, provArrow), "email_toggle_providers"})

	if a.emailCfgShowProviders {
		for _, p := range email.Providers() {
			mark := "  "
			col := ansiFgWhite
			if p.ID == a.emailCfg.Provider {
				mark = "> "
				col = ansiFgGreen
			}
			hostInfo := p.Host
			if hostInfo == "" {
				hostInfo = "host manual"
			}
			rows = append(rows, rowEntry{col, fmt.Sprintf("  %s%-38s %s:%d (%s/%s)", mark, p.Name, hostInfo, p.Port, p.TLSMode, p.AuthMethod), "email_prov:" + p.ID})
		}
	} else {
		passDisp := "(vacía)"
		passCol := ansiFgYellow
		if a.emailCfg.Pass != "" {
			passDisp = "•••••••• (configurada, oculta)"
			passCol = ansiFgGreen
		}
		editMark := func(f string) string {
			if a.emailCfgEditField == f {
				return " <-- editando abajo"
			}
			return ""
		}
		rows = append(rows, rowEntry{ansiFgWhite, fmt.Sprintf("[Cuenta / From]   %s%s", firstNonEmpty(a.emailCfg.From, "(clic para escribir tu correo)"), editMark("from")), "email_edit:from"})
		rows = append(rows, rowEntry{ansiFgWhite, fmt.Sprintf("[Usuario SMTP]    %s%s", firstNonEmpty(a.emailCfg.User, "(clic para editar usuario)"), editMark("user")), "email_edit:user"})
		rows = append(rows, rowEntry{passCol, fmt.Sprintf("[Contraseña]      %s%s", passDisp, editMark("pass")), "email_edit:pass"})
		rows = append(rows, rowEntry{ansiFgWhite, fmt.Sprintf("[Servidor Host]   %s%s", firstNonEmpty(a.emailCfg.Host, "(clic para escribir host)"), editMark("host")), "email_edit:host"})
		rows = append(rows, rowEntry{ansiFgWhite, fmt.Sprintf("[Puerto]          %d%s", a.emailCfg.Port, editMark("port")), "email_edit:port"})

		tlsNote := ""
		tlsCol := ansiFgCyan
		if a.emailCfg.TLSMode == "none" {
			tlsNote = "  (AVISO: sin cifrar, solo LAN/relay)"
			tlsCol = ansiFgRed
		}
		rows = append(rows, rowEntry{tlsCol, fmt.Sprintf("[Cifrado TLS]     %s  (clic: starttls/ssl/none)%s", strings.ToUpper(a.emailCfg.TLSMode), tlsNote), "email_cycle_tls"})
		rows = append(rows, rowEntry{ansiFgCyan, fmt.Sprintf("[Autenticación]   %s  (clic: plain/login/crammd5/none)", strings.ToUpper(a.emailCfg.AuthMethod)), "email_cycle_auth"})
		rows = append(rows, rowEntry{ansiFgWhite, fmt.Sprintf("[Prueba Para]     %s%s", firstNonEmpty(a.emailCfgTestTo, firstNonEmpty(a.emailCfg.From, "(clic para indicar destino)")), editMark("test_to")), "email_edit:test_to"})

		if hasPreset && len(preset.AuthSteps) > 0 {
			rows = append(rows, rowEntry{ansiFgMuted, "", ""})
			rows = append(rows, rowEntry{ansiBold + ansiFgYellow, "PASOS DE AUTENTICACIÓN (" + preset.Name + "):", ""})
			for _, step := range preset.AuthSteps {
				rows = append(rows, rowEntry{ansiFgMuted, "  " + step, ""})
			}
		}

		if len(a.emailCfgSteps) > 0 {
			rows = append(rows, rowEntry{ansiFgMuted, "", ""})
			rows = append(rows, rowEntry{ansiBold + ansiFgCyan, "ÚLTIMA VERIFICACIÓN EN VIVO:", ""})
			for _, st := range a.emailCfgSteps {
				if st.OK {
					rows = append(rows, rowEntry{ansiFgGreen, fmt.Sprintf("  [OK]   %s: %s", st.Name, st.Detail), ""})
				} else {
					rows = append(rows, rowEntry{ansiFgRed, fmt.Sprintf("  [FAIL] %s: %s", st.Name, st.Detail), ""})
				}
			}
		}
	}

	writeLine(ansiBold+ansiFgCyan, "CONFIGURACIÓN DE CORREO SMTP (F3 #6) — clic en cada campo · [Esc] volver")
	availRows := max(1, height-2)
	maxScroll := max(0, len(rows)-availRows)
	if a.panelScroll > maxScroll {
		a.panelScroll = maxScroll
	}
	endIdx := min(len(rows), a.panelScroll+availRows)
	for i := a.panelScroll; i < endIdx; i++ {
		if rows[i].action != "" {
			writeClickLine(rows[i].color, rows[i].text, rows[i].action)
		} else {
			writeLine(rows[i].color, rows[i].text)
		}
	}

	for linesDrawn < height-1 {
		out.WriteString(ansiBgPanel + strings.Repeat(" ", width) + ansiReset + "\r\n")
		linesDrawn++
	}

	if linesDrawn < height {
		rowNum := startRow + linesDrawn
		out.WriteString(ansiBgPanel + " ")
		btns := []struct {
			lbl    string
			color  string
			action string
		}{
			{" [Guardar en .env] ", ansiBgBtnYes + ansiBold + ansiFgWhite, "email_save_env"},
			{" [Verificar conexión] ", ansiBgBtn + ansiBold + ansiFgCyan, "email_verify"},
			{" [Enviar prueba] ", ansiBgBtn + ansiFgWhite, "email_send_test"},
			{" [Volver F3] ", ansiBgBtnNo + ansiFgWhite, "email_back_tools"},
		}
		x := 2
		for _, b := range btns {
			bl := utf8.RuneCountInString(b.lbl)
			out.WriteString(b.color + b.lbl + ansiReset + ansiBgPanel + " ")
			a.buttons = append(a.buttons, btnRect{x1: x, x2: x + bl - 1, y: rowNum, action: b.action})
			x += bl + 1
		}
		out.WriteString(strings.Repeat(" ", max(0, width-x+1)) + ansiReset + "\r\n")
		linesDrawn++
	}
}
