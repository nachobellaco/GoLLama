package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/email"
	"github.com/usuario/gollama/internal/llama"
)

type emailModule struct{}

func (m *emailModule) ID() string    { return "correos" }
func (m *emailModule) Title() string { return "Plugin de Correos (SMTP)" }
func (m *emailModule) Group() string { return "NÚCLEO, MÓDULOS Y .ENV" }
func (m *emailModule) Description() string {
	return "Motor en internal/email/: proveedores modernos y clásicos, verificación paso a paso, borradores y envío SMTP/TLS con [S/N] (F3 #6)."
}

func (m *emailModule) ConfigPanel() core.ConfigAction {
	return core.ConfigAction{Label: "Config", PanelID: "email_config"}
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
		{
			Group:   m.Group(),
			Syntax:  "/correo verificar",
			Example: "/correo verificar",
			Summary: "prueba conexión, cifrado TLS y autenticación SMTP paso a paso",
		},
	}
}

func (m *emailModule) LLMTools() []llama.Tool {
	return llama.EmailTools()
}

func hubDataDir(hub *core.Hub) string {
	if hub != nil && hub.Config != nil && strings.TrimSpace(hub.Config.DataDir) != "" {
		return hub.Config.DataDir
	}
	return "./data"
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
	case lower == "config" || lower == "ajustes" || lower == "menu":
		host.OpenPanel("email_config")
		return true, nil

	case lower == "verificar" || lower == "check":
		cfg := email.LoadConfigFromEnv()
		if !host.RunAsync("Verificando SMTP...", func(workCtx context.Context) {
			steps := email.VerifyConnection(workCtx, cfg)
			var b strings.Builder
			b.WriteString("Verificación SMTP paso a paso:")
			allOK := true
			for _, st := range steps {
				tag := "[OK]"
				if !st.OK {
					tag = "[FAIL]"
					allOK = false
				}
				fmt.Fprintf(&b, "\n  %s %s: %s", tag, st.Name, st.Detail)
			}
			level := "ok"
			if !allOK {
				level = "error"
			}
			host.LogEvent("EMAIL_CHECK", fmt.Sprintf("host=%s:%d ok=%v", cfg.Host, cfg.Port, allOK))
			host.Log(level, b.String())
		}) {
			host.Log("warn", "Espera a que termine la tarea actual antes de verificar SMTP.")
		}
		return true, nil

	case rest == "" || lower == "estado" || lower == "status":
		cfg := email.LoadConfigFromEnv()
		passState := "no"
		if cfg.Pass != "" {
			passState = "sí (oculta)"
		}
		state := "APAGADO"
		if cfg.Enabled {
			state = "ACTIVO"
		}
		msg := fmt.Sprintf("Plugin de Correos [%s] · proveedor: %s\n  · Servidor:   %s:%d (%s / auth %s)\n  · Remitente:  %s\n  · Usuario:    %s\n  · Contraseña: %s\n  · Usa /correo config (o F3 -> [Config]) para el menú clicable y verificación paso a paso.",
			state, firstNonEmpty(cfg.Provider, "custom"), firstNonEmpty(cfg.Host, "(sin configurar)"), cfg.Port, cfg.TLSMode, cfg.AuthMethod,
			firstNonEmpty(cfg.From, "(sin configurar)"), firstNonEmpty(cfg.User, "(sin auth)"), passState)
		host.Log("system", msg)
		return true, nil

	case lower == "borradores" || lower == "drafts":
		dataDir := hubDataDir(hub)
		dir := email.DraftsDir(dataDir)
		drafts, err := email.ListDrafts(dataDir)
		if err != nil {
			host.Log("error", fmt.Sprintf("No se pudo listar %s: %v", dir, err))
			return true, nil
		}
		if len(drafts) == 0 {
			host.Log("system", fmt.Sprintf("No hay borradores guardados todavía (%s).", dir))
			return true, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Borradores en %s (%d):", dir, len(drafts))
		for _, d := range drafts {
			fmt.Fprintf(&b, "\n  · %s (%d bytes)", d.Name, d.Size)
		}
		host.Log("ok", b.String())
		return true, nil

	case strings.HasPrefix(lower, "borrador ") || strings.HasPrefix(lower, "draft "):
		payload := strings.TrimSpace(rest[strings.IndexByte(rest, ' ')+1:])
		to, subject, body, err := email.ParseTriple(payload)
		if err != nil {
			host.Log("warn", "Uso: /correo borrador <para> | <asunto> | <cuerpo>")
			return true, nil
		}
		savedPath, err := email.SaveDraft(hubDataDir(hub), to, subject, body)
		if err != nil {
			host.Log("error", fmt.Sprintf("No se pudo guardar borrador: %v", err))
			return true, nil
		}
		host.LogEvent("EMAIL_DRAFT", fmt.Sprintf("to=%s file=%s", to, filepath.Base(savedPath)))
		host.Log("ok", fmt.Sprintf("Borrador guardado en %s (sin enviar).", savedPath))
		return true, nil

	case strings.HasPrefix(lower, "prueba ") || strings.HasPrefix(lower, "test "):
		toRaw := strings.TrimSpace(rest[strings.IndexByte(rest, ' ')+1:])
		toAddr, err := email.ParseValidAddress(toRaw)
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
		to, subject, body, err := email.ParseTriple(payload)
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
	cfg := email.LoadConfigFromEnv()
	if err := cfg.ValidateReady(); err != nil {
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
		if err := email.SendSMTP(workCtx, cfg, to, subject, body); err != nil {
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
	to, err := email.ParseValidAddress(args.To)
	if err != nil {
		return true, fmt.Sprintf("Dirección inválida: %v", err), nil
	}
	subject := email.SanitizeHeader(args.Subject)
	body := strings.TrimSpace(args.Body)
	if subject == "" || body == "" {
		return true, "Se requieren asunto y cuerpo para el correo.", nil
	}
	if args.DraftOnly {
		path, dErr := email.SaveDraft(hubDataDir(hub), to, subject, body)
		if dErr != nil {
			return true, fmt.Sprintf("No se pudo guardar borrador: %v", dErr), nil
		}
		host.LogEvent("EMAIL_DRAFT", fmt.Sprintf("to=%s file=%s", to, filepath.Base(path)))
		host.Log("ok", fmt.Sprintf("[herramienta preparar_correo] Borrador guardado en %s.", path))
		return true, fmt.Sprintf("Borrador guardado en %s (no enviado).", path), nil
	}
	cfg := email.LoadConfigFromEnv()
	if err := cfg.ValidateReady(); err != nil {
		return true, fmt.Sprintf("No se pudo enviar: %v", err), nil
	}
	preview := fmt.Sprintf("De: %s\nPara: %s\nAsunto: %s\n\n%s", cfg.From, to, subject, previewSnippet(body, 280))
	if !host.Confirm(ctx, "Enviar correo propuesto", preview, "S: Enviar", "N: Cancelar") {
		host.Log("system", "Envío de correo cancelado por el usuario.")
		return true, "El usuario canceló el envío del correo.", nil
	}
	if err := email.SendSMTP(ctx, cfg, to, subject, body); err != nil {
		host.LogEvent("EMAIL_ERROR", fmt.Sprintf("to=%s err=%s", to, truncateOneLine(err.Error(), 80)))
		return true, fmt.Sprintf("Error enviando correo: %v", err), nil
	}
	host.LogEvent("EMAIL_SENT", fmt.Sprintf("to=%s subject=%q", to, truncateOneLine(subject, 50)))
	host.Log("ok", fmt.Sprintf("[herramienta preparar_correo] Correo enviado a %s.", to))
	return true, fmt.Sprintf("Correo enviado correctamente a %s.", to), nil
}
