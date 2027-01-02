package email

import "strings"

// ProviderPreset describe los parámetros SMTP/TLS y pasos de autenticación
// para proveedores modernos y servidores clásicos.
type ProviderPreset struct {
	ID           string
	Name         string
	Host         string
	Port         int
	TLSMode      string // "starttls", "ssl" o "none"
	AuthMethod   string // "plain", "login", "crammd5" o "none"
	NeedsAppPass bool
	Domains      []string
	Hint         string
	AuthSteps    []string
}

// Providers devuelve todos los presets de correo soportados (modernos y clásicos).
func Providers() []ProviderPreset {
	return []ProviderPreset{
		{
			ID:           "gmail",
			Name:         "Gmail / Google Workspace",
			Host:         "smtp.gmail.com",
			Port:         587,
			TLSMode:      "starttls",
			AuthMethod:   "plain",
			NeedsAppPass: true,
			Domains:      []string{"gmail.com", "googlemail.com"},
			Hint:         "Requiere verificación en 2 pasos y Contraseña de aplicación (16 caracteres).",
			AuthSteps: []string{
				"1. Abre tu Cuenta de Google -> Seguridad -> Verificación en 2 pasos (actívala).",
				"2. Busca 'Contraseñas de aplicaciones', crea una llamada 'GoLlama'.",
				"3. Pega esa clave de 16 caracteres (sin espacios) en el campo Contraseña.",
			},
		},
		{
			ID:           "outlook",
			Name:         "Outlook / Hotmail / Live / Office 365",
			Host:         "smtp.office365.com",
			Port:         587,
			TLSMode:      "starttls",
			AuthMethod:   "login",
			NeedsAppPass: true,
			Domains:      []string{"outlook.com", "hotmail.com", "live.com", "msn.com", "outlook.es", "hotmail.es"},
			Hint:         "Usa STARTTLS en puerto 587 con AUTH LOGIN.",
			AuthSteps: []string{
				"1. En Microsoft 365/Outlook habilita 'SMTP autenticado' en la configuración de correo.",
				"2. Si tienes 2FA activo, genera una Contraseña de aplicación en account.microsoft.com/security.",
				"3. Usa tu dirección completa como Usuario y la clave generada como Contraseña.",
			},
		},
		{
			ID:           "yahoo",
			Name:         "Yahoo Mail",
			Host:         "smtp.mail.yahoo.com",
			Port:         465,
			TLSMode:      "ssl",
			AuthMethod:   "plain",
			NeedsAppPass: true,
			Domains:      []string{"yahoo.com", "yahoo.es", "ymail.com", "rocketmail.com"},
			Hint:         "Usa SSL directo en puerto 465 con Contraseña de aplicación.",
			AuthSteps: []string{
				"1. Ve a Seguridad de tu cuenta Yahoo -> Generar contraseña de aplicación.",
				"2. Selecciona 'Otra app', escribe 'GoLlama' y copia la contraseña.",
				"3. Usa tu correo completo como Usuario.",
			},
		},
		{
			ID:           "icloud",
			Name:         "iCloud Mail (Apple)",
			Host:         "smtp.mail.me.com",
			Port:         587,
			TLSMode:      "starttls",
			AuthMethod:   "plain",
			NeedsAppPass: true,
			Domains:      []string{"icloud.com", "me.com", "mac.com"},
			Hint:         "Requiere contraseña específica para la app desde appleid.apple.com.",
			AuthSteps: []string{
				"1. Entra a appleid.apple.com -> Inicio de sesión y seguridad.",
				"2. Selecciona 'Contraseñas específicas de la app' y crea una para GoLlama.",
				"3. Usa tu Apple ID (@icloud.com) como Usuario.",
			},
		},
		{
			ID:           "zoho",
			Name:         "Zoho Mail",
			Host:         "smtp.zoho.com",
			Port:         587,
			TLSMode:      "starttls",
			AuthMethod:   "plain",
			NeedsAppPass: true,
			Domains:      []string{"zoho.com", "zohomail.com"},
			Hint:         "En cuentas europeas usa smtp.zoho.eu; en India smtp.zoho.in.",
			AuthSteps: []string{
				"1. En Zoho Mail -> Mi cuenta -> Seguridad -> Contraseñas de aplicación.",
				"2. Genera una clave específica para GoLlama si usas 2FA.",
				"3. Ajusta el Host si tu región es .eu o .in.",
			},
		},
		{
			ID:           "proton_bridge",
			Name:         "Proton Mail (Bridge local)",
			Host:         "127.0.0.1",
			Port:         1025,
			TLSMode:      "starttls",
			AuthMethod:   "plain",
			NeedsAppPass: true,
			Domains:      []string{"proton.me", "protonmail.com", "pm.me"},
			Hint:         "Requiere Proton Mail Bridge abierto en tu equipo (127.0.0.1:1025).",
			AuthSteps: []string{
				"1. Abre la app Proton Mail Bridge e inicia sesión.",
				"2. Copia la contraseña de Bridge (distinta a tu clave de Proton).",
				"3. Verifica que Host sea 127.0.0.1 y Puerto 1025.",
			},
		},
		{
			ID:           "fastmail",
			Name:         "Fastmail",
			Host:         "smtp.fastmail.com",
			Port:         465,
			TLSMode:      "ssl",
			AuthMethod:   "plain",
			NeedsAppPass: true,
			Domains:      []string{"fastmail.com", "fastmail.fm"},
			Hint:         "SSL directo en puerto 465 con App Password con permiso SMTP.",
			AuthSteps: []string{
				"1. Ajustes -> Privacidad y seguridad -> Contraseñas de aplicaciones.",
				"2. Crea una clave con acceso 'SMTP' y pégala en Contraseña.",
			},
		},
		{
			ID:           "gmx",
			Name:         "GMX / Mail.com",
			Host:         "mail.gmx.com",
			Port:         587,
			TLSMode:      "starttls",
			AuthMethod:   "plain",
			NeedsAppPass: false,
			Domains:      []string{"gmx.com", "gmx.es", "gmx.net", "mail.com"},
			Hint:         "Activa 'POP3/IMAP/SMTP' en la configuración web de GMX.",
			AuthSteps: []string{
				"1. En GMX webmail ve a Configuración -> POP3 e IMAP.",
				"2. Marca 'Permitir acceso mediante programas de correo' y guarda.",
				"3. Para mail.com cambia el Host a smtp.mail.com.",
			},
		},
		{
			ID:           "aol",
			Name:         "AOL Mail",
			Host:         "smtp.aol.com",
			Port:         465,
			TLSMode:      "ssl",
			AuthMethod:   "plain",
			NeedsAppPass: true,
			Domains:      []string{"aol.com"},
			Hint:         "SSL directo en puerto 465 con contraseña de aplicación.",
			AuthSteps: []string{
				"1. Entra a Seguridad de cuenta AOL -> Generar contraseña de aplicación.",
				"2. Usa tu correo AOL completo como Usuario.",
			},
		},
		{
			ID:           "classic_starttls",
			Name:         "SMTP Clásico (STARTTLS :587)",
			Host:         "",
			Port:         587,
			TLSMode:      "starttls",
			AuthMethod:   "login",
			NeedsAppPass: false,
			Hint:         "Para dominios propios, cPanel, Postfix, Exim o Exchange clásico.",
			AuthSteps: []string{
				"1. Introduce el servidor SMTP de tu hosting (ej. mail.tudominio.com).",
				"2. Prueba AUTH LOGIN (por defecto) o cambia a PLAIN / CRAM-MD5 según el servidor.",
				"3. Usa 'Probar conexión' para verificar cada paso.",
			},
		},
		{
			ID:           "classic_ssl",
			Name:         "SMTP Clásico (SSL directo :465)",
			Host:         "",
			Port:         465,
			TLSMode:      "ssl",
			AuthMethod:   "plain",
			NeedsAppPass: false,
			Hint:         "Servidores clásicos que cifran desde el inicio en el puerto 465.",
			AuthSteps: []string{
				"1. Introduce Host, Usuario y Contraseña de tu cuenta SMTP.",
				"2. Verifica que el certificado TLS del servidor coincida con el Host.",
			},
		},
		{
			ID:           "classic_cram",
			Name:         "SMTP Clásico (CRAM-MD5 :587)",
			Host:         "",
			Port:         587,
			TLSMode:      "starttls",
			AuthMethod:   "crammd5",
			NeedsAppPass: false,
			Hint:         "Autenticación por desafío CRAM-MD5 usada por servidores clásicos/ISP.",
			AuthSteps: []string{
				"1. Introduce el Host, Usuario y Contraseña del servidor SMTP.",
				"2. Si el servidor responde que no anuncia CRAM-MD5, cambia a LOGIN o PLAIN.",
			},
		},
		{
			ID:           "classic_plain",
			Name:         "SMTP Clásico LAN / Relay (:25 sin TLS)",
			Host:         "127.0.0.1",
			Port:         25,
			TLSMode:      "none",
			AuthMethod:   "none",
			NeedsAppPass: false,
			Hint:         "Solo para redes internas o relay local (MailHog, Postfix local). NO usar en internet público.",
			AuthSteps: []string{
				"1. Asegúrate de usar un relay local o red privada segura (sin contraseña viaja en claro).",
				"2. Introduce el Host/IP local y puerto (ej. 25, 1025 o 2525).",
				"3. Deja Usuario y Contraseña vacíos si el relay no pide auth.",
			},
		},
		{
			ID:           "custom",
			Name:         "Personalizado (manual)",
			Host:         "",
			Port:         587,
			TLSMode:      "starttls",
			AuthMethod:   "plain",
			NeedsAppPass: false,
			Hint:         "Configura manualmente Host, Puerto, modo TLS y método de autenticación.",
			AuthSteps: []string{
				"1. Edita Host, Puerto, TLS (starttls/ssl/none) y Auth (plain/login/crammd5/none).",
				"2. Pulsa 'Probar conexión' para diagnosticar cada paso.",
			},
		},
	}
}

// FindProvider busca un preset por ID (insensible a mayúsculas).
func FindProvider(id string) (ProviderPreset, bool) {
	key := strings.ToLower(strings.TrimSpace(id))
	if key == "" {
		return ProviderPreset{}, false
	}
	for _, p := range Providers() {
		if p.ID == key {
			return p, true
		}
	}
	return ProviderPreset{}, false
}

// DetectProviderByEmail detecta automáticamente el preset recomendado según el dominio del correo.
func DetectProviderByEmail(addr string) (ProviderPreset, bool) {
	clean, err := ParseValidAddress(addr)
	if err != nil {
		return ProviderPreset{}, false
	}
	at := strings.LastIndexByte(clean, '@')
	if at < 0 || at+1 >= len(clean) {
		return ProviderPreset{}, false
	}
	domain := strings.ToLower(clean[at+1:])
	for _, p := range Providers() {
		for _, d := range p.Domains {
			if domain == d {
				return p, true
			}
		}
	}
	return ProviderPreset{}, false
}

// ApplyProvider rellena Host, Puerto, TLSMode y AuthMethod de c con el preset indicado.
func (c *Config) ApplyProvider(p ProviderPreset) {
	c.Provider = p.ID
	if p.Host != "" {
		c.Host = p.Host
	}
	if p.Port > 0 {
		c.Port = p.Port
	}
	if p.TLSMode != "" {
		c.TLSMode = p.TLSMode
	}
	if p.AuthMethod != "" {
		c.AuthMethod = p.AuthMethod
	}
}
