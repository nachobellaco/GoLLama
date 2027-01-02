package email

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Config contiene la configuración SMTP/TLS cargada desde variables de entorno (.env).
type Config struct {
	Enabled    bool
	Provider   string // ID de ProviderPreset (ej. "gmail", "outlook", "classic_starttls")
	Host       string
	Port       int
	User       string
	Pass       string
	From       string
	TLSMode    string // "starttls", "ssl" o "none" (solo LAN/relay clásico)
	AuthMethod string // "plain", "login", "crammd5" o "none"
}

// CheckStep informa el resultado individual de cada etapa al verificar una cuenta SMTP.
type CheckStep struct {
	Name   string
	OK     bool
	Detail string
}

// DraftInfo resume un borrador guardado localmente en disco.
type DraftInfo struct {
	Name    string
	Path    string
	Size    int64
	ModTime time.Time
}

// LoadConfigFromEnv lee la configuración SMTP desde las variables de entorno actuales.
func LoadConfigFromEnv() Config {
	enabled := parseEnvBool(os.Getenv("SMTP_ENABLED"))
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("SMTP_PROVIDER")))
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
	authMethod := strings.ToLower(strings.TrimSpace(os.Getenv("SMTP_AUTH_METHOD")))
	if authMethod == "" {
		if user == "" {
			authMethod = "none"
		} else {
			authMethod = "plain"
		}
	}
	if provider == "" {
		if p, ok := DetectProviderByEmail(from); ok {
			provider = p.ID
		} else {
			provider = "custom"
		}
	}
	return Config{
		Enabled:    enabled,
		Provider:   provider,
		Host:       host,
		Port:       port,
		User:       user,
		Pass:       pass,
		From:       from,
		TLSMode:    tlsMode,
		AuthMethod: authMethod,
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

// ValidateParams comprueba campos de conexión y autenticación (sin exigir Enabled).
func (c Config) ValidateParams() error {
	if strings.TrimSpace(c.Host) == "" {
		return errors.New("falta SMTP_HOST en .env")
	}
	if c.Port <= 0 || c.Port > 65535 {
		return fmt.Errorf("SMTP_PORT inválido (%d): debe estar entre 1 y 65535", c.Port)
	}
	if strings.TrimSpace(c.From) == "" {
		return errors.New("falta SMTP_FROM (o SMTP_USER) en .env")
	}
	if _, err := mail.ParseAddress(SanitizeHeader(c.From)); err != nil {
		return fmt.Errorf("SMTP_FROM inválido (%q): %w", c.From, err)
	}
	switch c.TLSMode {
	case "starttls", "ssl", "none":
	default:
		return fmt.Errorf("SMTP_TLS_MODE inválido (%q): usa 'starttls', 'ssl' o 'none'", c.TLSMode)
	}
	switch c.AuthMethod {
	case "plain", "login", "crammd5", "none":
	default:
		return fmt.Errorf("SMTP_AUTH_METHOD inválido (%q): usa 'plain', 'login', 'crammd5' o 'none'", c.AuthMethod)
	}
	if c.AuthMethod != "none" {
		if strings.TrimSpace(c.User) == "" {
			return fmt.Errorf("falta SMTP_USER para autenticar con %s", strings.ToUpper(c.AuthMethod))
		}
		if c.Pass == "" {
			return errors.New("falta SMTP_PASS en .env para autenticar con SMTP_USER")
		}
	}
	return nil
}

// ValidateReady comprueba que SMTP esté habilitado y correctamente configurado antes de enviar.
func (c Config) ValidateReady() error {
	if !c.Enabled {
		return errors.New("SMTP desactivado. Actívalo en F3 -> Config correo o con SMTP_ENABLED=true en .env")
	}
	return c.ValidateParams()
}

// DraftsDir devuelve la ruta donde se almacenan los borradores de correo locales.
func DraftsDir(dataDir string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = "./data"
	}
	return filepath.Join(dir, "correo_borradores")
}

// SaveDraft guarda un correo como archivo .txt local con permisos 0600 sin enviarlo.
func SaveDraft(dataDir, to, subject, body string) (string, error) {
	dir := DraftsDir(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	fileName := fmt.Sprintf("borrador_%s.txt", time.Now().Format("20060102_150405"))
	fullPath := filepath.Join(dir, fileName)
	content := fmt.Sprintf("Para: %s\nAsunto: %s\nFecha: %s\n\n%s\n",
		to, SanitizeHeader(subject), time.Now().Format(time.RFC3339), body)
	if err := os.WriteFile(fullPath, []byte(content), 0o600); err != nil {
		return "", err
	}
	return fullPath, nil
}

// ListDrafts devuelve los borradores .txt guardados ordenados del más reciente al más antiguo.
func ListDrafts(dataDir string) ([]DraftInfo, error) {
	dir := DraftsDir(dataDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []DraftInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".txt") {
			continue
		}
		var size int64
		var modTime time.Time
		if info, iErr := e.Info(); iErr == nil {
			size = info.Size()
			modTime = info.ModTime()
		}
		out = append(out, DraftInfo{
			Name:    e.Name(),
			Path:    filepath.Join(dir, e.Name()),
			Size:    size,
			ModTime: modTime,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ModTime.After(out[j].ModTime)
	})
	return out, nil
}

// ParseTriple parsea "<para> | <asunto> | <cuerpo>" validando destinatario y campos obligatorios.
func ParseTriple(raw string) (to, subject, body string, err error) {
	parts := strings.SplitN(raw, "|", 3)
	if len(parts) < 3 {
		return "", "", "", errors.New("formato esperado: <para> | <asunto> | <cuerpo>")
	}
	toAddr, err := ParseValidAddress(parts[0])
	if err != nil {
		return "", "", "", err
	}
	subject = SanitizeHeader(parts[1])
	body = strings.TrimSpace(parts[2])
	if subject == "" || body == "" {
		return "", "", "", errors.New("el asunto y el cuerpo no pueden estar vacíos")
	}
	return toAddr, subject, body, nil
}

// ParseValidAddress limpia saltos de línea y valida la sintaxis RFC 5322 de un correo.
func ParseValidAddress(raw string) (string, error) {
	clean := SanitizeHeader(raw)
	addr, err := mail.ParseAddress(clean)
	if err != nil {
		return "", err
	}
	return addr.Address, nil
}

// SanitizeHeader elimina CR, LF y bytes nulos para impedir inyección de cabeceras SMTP.
func SanitizeHeader(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.TrimSpace(s)
}

// loginAuth implementa el método clásico RFC/Microsoft AUTH LOGIN en Go puro.
type loginAuth struct {
	username string
	password string
}

func (a *loginAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	prompt := strings.ToLower(strings.TrimSpace(string(fromServer)))
	switch {
	case strings.Contains(prompt, "user"):
		return []byte(a.username), nil
	case strings.Contains(prompt, "pass"):
		return []byte(a.password), nil
	default:
		return nil, fmt.Errorf("desafío AUTH LOGIN inesperado: %q", prompt)
	}
}

func buildAuth(cfg Config) smtp.Auth {
	switch cfg.AuthMethod {
	case "plain":
		return smtp.PlainAuth("", cfg.User, cfg.Pass, cfg.Host)
	case "login":
		return &loginAuth{username: cfg.User, password: cfg.Pass}
	case "crammd5":
		return smtp.CRAMMD5Auth(cfg.User, cfg.Pass)
	default:
		return nil
	}
}

func dialAndAuth(ctx context.Context, cfg Config, onStep func(CheckStep)) (*smtp.Client, error) {
	report := func(name string, ok bool, detail string) {
		if onStep != nil {
			onStep(CheckStep{Name: name, OK: ok, Detail: detail})
		}
	}

	if err := cfg.ValidateParams(); err != nil {
		report("Parámetros", false, err.Error())
		return nil, err
	}
	report("Parámetros", true, fmt.Sprintf("%s:%d (%s / auth %s)", cfg.Host, cfg.Port, strings.ToUpper(cfg.TLSMode), strings.ToUpper(cfg.AuthMethod)))

	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	tlsCfg := &tls.Config{
		ServerName: cfg.Host,
		MinVersion: tls.VersionTLS12,
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if cfg.TLSMode == "ssl" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		msg := fmt.Sprintf("no se pudo conectar a %s: %v", addr, err)
		report("Conexión", false, msg)
		return nil, errors.New(msg)
	}
	if cfg.TLSMode == "ssl" {
		report("Conexión", true, fmt.Sprintf("SSL/TLS >= 1.2 conectado a %s", addr))
	} else {
		report("Conexión", true, fmt.Sprintf("TCP conectado a %s", addr))
	}

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		report("Saludo SMTP", false, err.Error())
		return nil, err
	}

	if cfg.TLSMode == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				_ = client.Close()
				msg := fmt.Sprintf("falló STARTTLS: %v", err)
				report("Cifrado TLS", false, msg)
				return nil, errors.New(msg)
			}
			report("Cifrado TLS", true, "STARTTLS negociado (TLS >= 1.2)")
		} else {
			_ = client.Close()
			msg := "el servidor SMTP no anuncia soporte STARTTLS"
			report("Cifrado TLS", false, msg)
			return nil, errors.New(msg)
		}
	} else if cfg.TLSMode == "none" {
		report("Cifrado TLS", true, "Sin cifrado (modo clásico LAN/relay)")
	} else {
		report("Cifrado TLS", true, "SSL/TLS activo desde el inicio")
	}

	if cfg.AuthMethod != "none" {
		auth := buildAuth(cfg)
		if err := client.Auth(auth); err != nil {
			_ = client.Close()
			msg := fmt.Sprintf("autenticación %s fallida: %v", strings.ToUpper(cfg.AuthMethod), err)
			report("Autenticación", false, msg)
			return nil, errors.New(msg)
		}
		report("Autenticación", true, fmt.Sprintf("AUTH %s aceptado para %s", strings.ToUpper(cfg.AuthMethod), cfg.User))
	} else {
		report("Autenticación", true, "Omitida (relay sin auth)")
	}

	return client, nil
}

// VerifyConnection ejecuta los pasos de diagnóstico (parámetros, conexión, TLS y auth)
// sin enviar ningún correo real.
func VerifyConnection(ctx context.Context, cfg Config) []CheckStep {
	var steps []CheckStep
	client, err := dialAndAuth(ctx, cfg, func(s CheckStep) {
		steps = append(steps, s)
	})
	if err == nil && client != nil {
		_ = client.Quit()
	}
	return steps
}

// SendSMTP envía un correo de texto plano usando el modo TLS y autenticación configurados.
func SendSMTP(ctx context.Context, cfg Config, to, subject, body string) error {
	fromParsed, err := mail.ParseAddress(SanitizeHeader(cfg.From))
	if err != nil {
		return err
	}
	toParsed, err := mail.ParseAddress(SanitizeHeader(to))
	if err != nil {
		return err
	}
	client, err := dialAndAuth(ctx, cfg, nil)
	if err != nil {
		return err
	}
	defer client.Quit()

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
	msg := BuildRFC5322Message(fromParsed.Address, toParsed.Address, SanitizeHeader(subject), body)
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return err
	}
	return w.Close()
}

// BuildRFC5322Message construye un mensaje de texto plano UTF-8 compatible con RFC 5322.
func BuildRFC5322Message(from, to, subject, body string) string {
	normBody := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", SanitizeHeader(from))
	fmt.Fprintf(&b, "To: %s\r\n", SanitizeHeader(to))
	fmt.Fprintf(&b, "Subject: %s\r\n", SanitizeHeader(subject))
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("\r\n")
	b.WriteString(normBody)
	b.WriteString("\r\n")
	return b.String()
}
