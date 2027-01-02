package tools

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
)

type emailModule struct{}

type smtpConfig struct {
	Enabled bool
	Host    string
	Port    int
	User    string
	Pass    string
	From    string
	TLSMode string // "starttls" o "ssl"
}

func loadSMTPConfig() smtpConfig {
	enabled := parseEnvBool(os.Getenv("SMTP_ENABLED"))
	host := strings.TrimSpace(os.Getenv("SMTP_HOST"))
	port := 587
	if rawPort := strings.TrimSpace(os.Getenv("SMTP_PORT")); rawPort != "" {
		if n, err := strconv.Atoi(rawPort); err == nil && n > 0 && n <= 65535 {
			port = n
		}
	}
	user := strings.TrimSpace(os.Getenv("SMTP_USER"))
	pass := os.Getenv("SMTP_PASS")
	from := strings.TrimSpace(os.Getenv("SMTP_FROM"))
	if from == "" {
		from = user
	}
	tlsMode := strings.ToLower(strings.TrimSpace(os.Getenv("SMTP_TLS_MODE")))
	if tlsMode == "" {
		if port == 465 {
			tlsMode = "ssl"
		} else {
			tlsMode = "starttls"
		}
	}
	return smtpConfig{
		Enabled: enabled,
		Host:    host,
		Port:    port,
		User:    user,
		Pass:    pass,
		From:    from,
		TLSMode: tlsMode,
	}
}

func parseEnvBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "si", "sí", "yes", "on":
		return true
	default:
		return false
	}
}

func (c smtpConfig) validateReady() error {
	if !c.Enabled {
		return errors.New("SMTP desactivado. Configura SMTP_ENABLED=true en .env y ejecuta /recargar")
	}
	if c.Host == "" {
		return errors.New("falta SMTP_HOST en .env")
	}
	if c.From == "" {
		return errors.New("falta SMTP_FROM (o SMTP_USER) en .env")
	}
	if _, err := mail.ParseAddress(c.From); err != nil {
		return fmt.Errorf("SMTP_FROM inválido (%q): %w", c.From, err)
	}
	if c.User != "" && c.Pass == "" {
		return errors.New("falta SMTP_PASS en .env para autenticar con SMTP_USER")
	}
	if c.TLSMode != "starttls" && c.TLSMode != "ssl" {
		return fmt.Errorf("SMTP_TLS_MODE inválido (%q): usa 'starttls' o 'ssl'", c.TLSMode)
	}
	return nil
}

func (m *emailModule) ID() string    { return "correos" }
func (m *emailModule) Title() string { return "Plugin de Correos (SMTP)" }
func (m *emailModule) Group() string { return "NÚCLEO, MÓDULOS Y .ENV" }
func (m *emailModule) Description() string {
	return "Borradores locales y envío seguro de correos vía SMTP/TLS configurado en .env, siempre con confirmación [S/N]."
}

func (m *emailModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/correo [estado]",
			Example: "/correo estado",
			Summary: "muestra configuración SMTP cargada desde .env (sin mostrar contraseña)",
		},
		{
			Group:   m.Group(),
			Syntax:  "/correo borrador <para> | <asunto> | <cuerpo>",
			Example: "/correo borrador ana@ejemplo.com | Estado | Todo listo",
			Summary: "guarda un borrador local en data/correo_borradores/ sin enviar",
		},
		{
			Group:   m.Group(),
			Syntax:  "/correo borradores",
			Example: "/correo borradores",
			Summary: "lista los borradores locales guardados",
		},
		{
			Group:   m.Group(),
			Syntax:  "/correo enviar <para> | <asunto> | <cuerpo>",
			Example: "/correo enviar ana@ejemplo.com | Prueba | Hola desde GoLlama",
			Summary: "envía un correo SMTP pidiendo siempre confirmación [S/N]",
		},
		{
			Group:   m.Group(),
			Syntax:  "/correo prueba <para>",
			Example: "/correo prueba yo@ejemplo.com",
			Summary: "envía un correo de prueba para verificar .env (pide [S/N])",
		},
	}
}

func (m *emailModule) LLMTools() []llama.Tool {
	return []llama.Tool{
		{
			Type: "function",
			Function: llama.ToolFunction{
				Name:        "preparar_correo",
				Description: "Prepara y propone enviar un correo electrónico SMTP (siempre pide confirmación explícita [S/N] al usuario antes de enviarlo).",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"para": map[string]any{
							"type":        "string",
							"description": "Dirección de correo del destinatario.",
						},
						"asunto": map[string]any{
							"type":        "string",
							"description": "Asunto del correo.",
						},
						"cuerpo": map[string]any{
							"type":        "string",
							"description": "Texto del mensaje en plano.",
						},
						"solo_borrador": map[string]any{
							"type":        "boolean",
							"description": "Si es true, guarda como borrador local sin enviar.",
						},
					},
					"required": []string{"para", "asunto", "cuerpo"},
				},
			},
		},
	}
}

func (m *emailModule) HandleCommand(_ context.Context, host core.UIHost, hub *core.Hub, prompt string) (bool, error) {
	p := strings.TrimSpace(prompt)
	if p != "/correo" && !strings.HasPrefix(p, "/correo ") && p != "/email" && !strings.HasPrefix(p, "/email ") {
		return false, nil
	}
	rest := ""
	if idx := strings.IndexByte(p, ' '); idx != -1 {
		rest = strings.TrimSpace(p[idx+1:])
	}
	lower := strings.ToLower(rest)

	switch {
	case rest == "" || lower == "estado" || lower == "status" || lower == "config":
		cfg := loadSMTPConfig()
		passState := "no"
		if cfg.Pass != "" {
			passState = "sí (oculta)"
		}
		state := "APAGADO"
		if cfg.Enabled {
			state = "ACTIVO"
		}
		msg := fmt.Sprintf("Plugin de Correos [%s]:\n  · Servidor:   %s:%d (%s)\n  · Remitente:  %s\n  · Usuario:    %s\n  · Contraseña: %s\n  · Variables en .env: SMTP_ENABLED, SMTP_HOST, SMTP_PORT, SMTP_USER, SMTP_PASS, SMTP_FROM, SMTP_TLS_MODE\n  · Tip: tras editar .env ejecuta /recargar. Comandos: borrador, borradores, prueba, enviar.",
			state, firstNonEmpty(cfg.Host, "(sin configurar)"), cfg.Port, cfg.TLSMode,
			firstNonEmpty(cfg.From, "(sin configurar)"), firstNonEmpty(cfg.User, "(sin auth)"), passState)
		host.Log("system", msg)
		return true, nil

	case lower == "borradores" || lower == "drafts":
		dir := draftsDir(hub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				host.Log("system", fmt.Sprintf("No hay borradores guardados todavía (%s).", dir))
				return true, nil
			}
			host.Log("error", fmt.Sprintf("No se pudo listar %s: %v", dir, err))
			return true, nil
		}
		var names []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".txt") {
				names = append(names, e.Name())
			}
		}
		if len(names) == 0 {
			host.Log("system", fmt.Sprintf("No hay borradores .txt en %s.", dir))
			return true, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Borradores en %s (%d):", dir, len(names))
		for _, name := range names {
			fmt.Fprintf(&b, "\n  · %s", name)
		}
		host.Log("ok", b.String())
		return true, nil

	case strings.HasPrefix(lower, "borrador ") || strings.HasPrefix(lower, "draft "):
		payload := strings.TrimSpace(rest[strings.IndexByte(rest, ' ')+1:])
		to, subject, body, err := parseEmailTriple(payload)
		if err != nil {
			host.Log("warn", "Uso: /correo borrador <para> | <asunto> | <cuerpo>")
			return true, nil
		}
		savedPath, err := saveEmailDraft(hub, to, subject, body)
		if err != nil {
			host.Log("error", fmt.Sprintf("No se pudo guardar borrador: %v", err))
			return true, nil
		}
		host.LogEvent("EMAIL_DRAFT", fmt.Sprintf("to=%s file=%s", to, filepath.Base(savedPath)))
		host.Log("ok", fmt.Sprintf("Borrador guardado en %s (sin enviar).", savedPath))
		return true, nil

	case strings.HasPrefix(lower, "prueba ") || strings.HasPrefix(lower, "test "):
		toRaw := strings.TrimSpace(rest[strings.IndexByte(rest, ' ')+1:])
		toAddr, err := parseValidEmail(toRaw)
		if err != nil {
			host.Log("warn", fmt.Sprintf("Destinatario inválido: %v", err))
			return true, nil
		}
		subject := "Prueba de correo desde GoLlama"
		body := "Si recibes este mensaje, la configuración SMTP de .env funciona correctamente."
		m.dispatchSendAsync(host, toAddr, subject, body)
		return true, nil

	case strings.HasPrefix(lower, "enviar ") || strings.HasPrefix(lower, "send "):
		payload := strings.TrimSpace(rest[strings.IndexByte(rest, ' ')+1:])
		to, subject, body, err := parseEmailTriple(payload)
		if err != nil {
			host.Log("warn", "Uso: /correo enviar <para> | <asunto> | <cuerpo>")
			return true, nil
		}
		m.dispatchSendAsync(host, to, subject, body)
		return true, nil

	default:
		host.Log("system", "Uso:\n  /correo estado\n  /correo borrador <para> | <asunto> | <cuerpo>\n  /correo borradores\n  /correo prueba <para>\n  /correo enviar <para> | <asunto> | <cuerpo>")
		return true, nil
	}
}

func (m *emailModule) dispatchSendAsync(host core.UIHost, to, subject, body string) {
	cfg := loadSMTPConfig()
	if err := cfg.validateReady(); err != nil {
		host.Log("warn", err.Error())
		return
	}
	if !host.RunAsync("Confirmando correo...", func(workCtx context.Context) {
		preview := fmt.Sprintf("De: %s\nPara: %s\nAsunto: %s\nServidor: %s:%d (%s)\n\n%s",
			cfg.From, to, subject, cfg.Host, cfg.Port, cfg.TLSMode, previewSnippet(body, 280))
		if !host.Confirm(workCtx, "Confirmar envío de correo", preview, "S: Enviar", "N: Cancelar") {
			host.Log("system", "Envío de correo cancelado.")
			return
		}
		host.SetStatus("Enviando correo...")
		if err := sendSMTPEmail(workCtx, cfg, to, subject, body); err != nil {
			host.LogEvent("EMAIL_ERROR", fmt.Sprintf("to=%s err=%s", to, truncateOneLine(err.Error(), 80)))
			host.Log("error", fmt.Sprintf("Error enviando correo: %v", err))
			return
		}
		host.LogEvent("EMAIL_SENT", fmt.Sprintf("to=%s subject=%q", to, truncateOneLine(subject, 50)))
		host.Log("ok", fmt.Sprintf("Correo enviado a %s.", to))
	}) {
		host.Log("warn", "Espera a que termine la tarea actual antes de enviar el correo.")
	}
}

type prepareEmailArgs struct {
	To        string `json:"para"`
	Subject   string `json:"asunto"`
	Body      string `json:"cuerpo"`
	DraftOnly bool   `json:"solo_borrador"`
}

func (m *emailModule) ExecuteToolCall(ctx context.Context, host core.UIHost, hub *core.Hub, call llama.ToolCall) (bool, string, error) {
	if call.Function.Name != "preparar_correo" {
		return false, "", nil
	}
	var args prepareEmailArgs
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		return true, "Argumentos inválidos para preparar_correo.", nil
	}
	to, err := parseValidEmail(args.To)
	if err != nil {
		return true, fmt.Sprintf("Dirección inválida: %v", err), nil
	}
	subject := sanitizeHeader(args.Subject)
	body := strings.TrimSpace(args.Body)
	if subject == "" || body == "" {
		return true, "Se requieren asunto y cuerpo para el correo.", nil
	}
	if args.DraftOnly {
		path, dErr := saveEmailDraft(hub, to, subject, body)
		if dErr != nil {
			return true, fmt.Sprintf("No se pudo guardar borrador: %v", dErr), nil
		}
		host.LogEvent("EMAIL_DRAFT", fmt.Sprintf("to=%s file=%s", to, filepath.Base(path)))
		host.Log("ok", fmt.Sprintf("[herramienta preparar_correo] Borrador guardado en %s.", path))
		return true, fmt.Sprintf("Borrador guardado en %s (no enviado).", path), nil
	}
	cfg := loadSMTPConfig()
	if err := cfg.validateReady(); err != nil {
		return true, fmt.Sprintf("No se pudo enviar: %v", err), nil
	}
	preview := fmt.Sprintf("De: %s\nPara: %s\nAsunto: %s\n\n%s", cfg.From, to, subject, previewSnippet(body, 280))
	if !host.Confirm(ctx, "Enviar correo propuesto", preview, "S: Enviar", "N: Cancelar") {
		host.Log("system", "Envío de correo cancelado por el usuario.")
		return true, "El usuario canceló el envío del correo.", nil
	}
	if err := sendSMTPEmail(ctx, cfg, to, subject, body); err != nil {
		host.LogEvent("EMAIL_ERROR", fmt.Sprintf("to=%s err=%s", to, truncateOneLine(err.Error(), 80)))
		return true, fmt.Sprintf("Error enviando correo: %v", err), nil
	}
	host.LogEvent("EMAIL_SENT", fmt.Sprintf("to=%s subject=%q", to, truncateOneLine(subject, 50)))
	host.Log("ok", fmt.Sprintf("[herramienta preparar_correo] Correo enviado a %s.", to))
	return true, fmt.Sprintf("Correo enviado correctamente a %s.", to), nil
}

func draftsDir(hub *core.Hub) string {
	dataDir := "./data"
	if hub != nil && hub.Config != nil && strings.TrimSpace(hub.Config.DataDir) != "" {
		dataDir = hub.Config.DataDir
	}
	return filepath.Join(dataDir, "correo_borradores")
}

func saveEmailDraft(hub *core.Hub, to, subject, body string) (string, error) {
	dir := draftsDir(hub)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	fileName := fmt.Sprintf("borrador_%s.txt", time.Now().Format("20060102_150405"))
	fullPath := filepath.Join(dir, fileName)
	content := fmt.Sprintf("Para: %s\nAsunto: %s\nFecha: %s\n\n%s\n",
		to, subject, time.Now().Format(time.RFC3339), body)
	if err := os.WriteFile(fullPath, []byte(content), 0o600); err != nil {
		return "", err
	}
	return fullPath, nil
}

func parseEmailTriple(raw string) (to, subject, body string, err error) {
	parts := strings.SplitN(raw, "|", 3)
	if len(parts) < 3 {
		return "", "", "", errors.New("formato esperado: <para> | <asunto> | <cuerpo>")
	}
	toAddr, err := parseValidEmail(parts[0])
	if err != nil {
		return "", "", "", err
	}
	subject = sanitizeHeader(parts[1])
	body = strings.TrimSpace(parts[2])
	if subject == "" || body == "" {
		return "", "", "", errors.New("el asunto y el cuerpo no pueden estar vacíos")
	}
	return toAddr, subject, body, nil
}

func parseValidEmail(raw string) (string, error) {
	clean := sanitizeHeader(raw)
	addr, err := mail.ParseAddress(clean)
	if err != nil {
		return "", err
	}
	return addr.Address, nil
}

func sanitizeHeader(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.TrimSpace(s)
}

func sendSMTPEmail(ctx context.Context, cfg smtpConfig, to, subject, body string) error {
	fromParsed, err := mail.ParseAddress(sanitizeHeader(cfg.From))
	if err != nil {
		return err
	}
	toParsed, err := mail.ParseAddress(sanitizeHeader(to))
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	tlsCfg := &tls.Config{
		ServerName: cfg.Host,
		MinVersion: tls.VersionTLS12,
	}

	dialer := &net.Dialer{Timeout: 20 * time.Second}
	var conn net.Conn
	if cfg.TLSMode == "ssl" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("no se pudo conectar a %s: %w", addr, err)
	}
	defer conn.Close()

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return err
	}
	defer client.Quit()

	if cfg.TLSMode == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("falló STARTTLS: %w", err)
			}
		} else {
			return errors.New("el servidor SMTP no anuncia soporte STARTTLS")
		}
	}

	if cfg.User != "" {
		auth := smtp.PlainAuth("", cfg.User, cfg.Pass, cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("autenticación SMTP fallida: %w", err)
		}
	}

	if err := client.Mail(fromParsed.Address); err != nil {
		return err
	}
	if err := client.Rcpt(toParsed.Address); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	msg := buildRFC5322Message(fromParsed.Address, toParsed.Address, sanitizeHeader(subject), body)
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return err
	}
	return w.Close()
}

func buildRFC5322Message(from, to, subject, body string) string {
	normBody := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", to)
	fmt.Fprintf(&b, "Subject: %s\r\n", subject)
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("\r\n")
	b.WriteString(normBody)
	b.WriteString("\r\n")
	return b.String()
}
