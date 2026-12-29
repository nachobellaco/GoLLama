package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Profile define los ajustes independientes para cada modo: charla, programador o agente.
type Profile struct {
	Name          string  `json:"name"`
	Label         string  `json:"label"`
	Model         string  `json:"model"`
	SystemText    string  `json:"system"`
	Temperature   float64 `json:"temperature"`
	TopP          float64 `json:"top_p"`
	MaxTokens     int     `json:"max_tokens"`
	RepeatPenalty float64 `json:"repeat_penalty"`
	EnableTools   bool    `json:"enable_tools"`
}

// Config almacena los parámetros de ejecución de GoLlama y los perfiles cargados desde .env.
type Config struct {
	EnvFile    string             `json:"env_file"`
	EnvLoaded  bool               `json:"env_loaded"`
	Mode       string             `json:"mode"`
	ServerAddr string             `json:"server_addr"`
	LlamaURL   string             `json:"llama_url"`
	APIKey     string             `json:"-"`
	DataDir    string             `json:"data_dir"`
	Profile    string             `json:"profile"`
	Profiles   map[string]Profile `json:"profiles"`
}

// DefaultProfiles devuelve los valores iniciales de fábrica para cada perfil.
func DefaultProfiles() map[string]Profile {
	return map[string]Profile{
		"charla": {
			Name:          "charla",
			Label:         "Charla",
			Model:         "",
			SystemText:    "Eres un asistente local amable, claro y directo. Responde siempre en español. Si hay hechos confirmados del usuario en memoria, úsalos exactamente sin inventar datos distintos.",
			Temperature:   0.55,
			TopP:          0.85,
			MaxTokens:     1024,
			RepeatPenalty: 1.1,
			EnableTools:   true,
		},
		"programador": {
			Name:          "programador",
			Label:         "Programador",
			Model:         "",
			SystemText:    "Eres un ingeniero de software senior experto en Go, llama.cpp y arquitectura limpia. Responde en español con código completo, idiomático, seguro y sin rodeos. Explica solo lo esencial y evita repetir errores guardados en memoria.",
			Temperature:   0.2,
			TopP:          0.9,
			MaxTokens:     2048,
			RepeatPenalty: 1.05,
			EnableTools:   true,
		},
		"agente": {
			Name:          "agente",
			Label:         "Agente",
			Model:         "",
			SystemText:    "Eres un agente técnico preciso y metódico. Responde en español en pasos breves y accionables. Verifica siempre la memoria antes de responder, propón guardar errores con solución usando guardar_error cuando corresponda (nunca sin confirmación del usuario) y jamás inventes hechos ni resultados.",
			Temperature:   0.15,
			TopP:          0.8,
			MaxTokens:     2048,
			RepeatPenalty: 1.1,
			EnableTools:   true,
		},
	}
}

// NormalizeProfileName normaliza un alias a "charla", "programador" o "agente".
func NormalizeProfileName(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "charla", "chat", "default":
		return "charla", true
	case "programador", "prog", "code", "dev", "coder":
		return "programador", true
	case "agente", "agent":
		return "agente", true
	default:
		return "", false
	}
}

// Load carga variables desde envFile (.env por defecto) y construye los perfiles.
func Load(envFile string) (Config, error) {
	if envFile == "" {
		envFile = ".env"
	}
	loaded, err := loadDotEnv(envFile, false)
	if err != nil {
		return Config{}, fmt.Errorf("error leyendo %s: %w", envFile, err)
	}
	return buildFromEnv(envFile, loaded), nil
}

// Reload relee el archivo .env sobrescribiendo valores para probar cambios sin reiniciar.
func (c *Config) Reload() error {
	loaded, err := loadDotEnv(c.EnvFile, true)
	if err != nil {
		return fmt.Errorf("error recargando %s: %w", c.EnvFile, err)
	}
	*c = buildFromEnv(c.EnvFile, loaded)
	return nil
}

// ResetToCharlaDefaults restablece todos los perfiles y activa el perfil inicial "charla".
func (c *Config) ResetToCharlaDefaults() {
	c.Profiles = DefaultProfiles()
	c.Profile = "charla"
}

// ActiveProfile devuelve el perfil activo (o "charla" si no existe).
func (c *Config) ActiveProfile() Profile {
	if p, ok := c.Profiles[c.Profile]; ok {
		return p
	}
	return DefaultProfiles()["charla"]
}

// SetProfile cambia el perfil activo si el nombre es válido.
func (c *Config) SetProfile(name string) bool {
	norm, ok := NormalizeProfileName(name)
	if !ok {
		return false
	}
	c.Profile = norm
	return true
}

func buildFromEnv(envFile string, loaded bool) Config {
	defaults := DefaultProfiles()
	profiles := make(map[string]Profile, len(defaults))
	for name, base := range defaults {
		prefix := strings.ToUpper(name) + "_"
		profiles[name] = Profile{
			Name:          base.Name,
			Label:         base.Label,
			Model:         envOr(prefix+"MODEL", envOr("LLAMA_MODEL", base.Model)),
			SystemText:    envOr(prefix+"SYSTEM", envOr("GOLLAMA_SYSTEM", base.SystemText)),
			Temperature:   envFloat(prefix+"TEMPERATURE", base.Temperature),
			TopP:          envFloat(prefix+"TOP_P", base.TopP),
			MaxTokens:     envInt(prefix+"MAX_TOKENS", base.MaxTokens),
			RepeatPenalty: envFloat(prefix+"REPEAT_PENALTY", base.RepeatPenalty),
			EnableTools:   envBool(prefix+"TOOLS", base.EnableTools),
		}
	}

	rawProfile := envOr("GOLLAMA_PROFILE", "charla")
	activeProfile, ok := NormalizeProfileName(rawProfile)
	if !ok {
		activeProfile = "charla"
	}

	return Config{
		EnvFile:    envFile,
		EnvLoaded:  loaded,
		Mode:       envOr("GOLLAMA_MODE", "both"),
		ServerAddr: envOr("GOLLAMA_ADDR", ":8081"),
		LlamaURL:   envOr("LLAMA_URL", "http://127.0.0.1:8080"),
		APIKey:     os.Getenv("LLAMA_API_KEY"),
		DataDir:    envOr("GOLLAMA_DATA_DIR", "./data"),
		Profile:    activeProfile,
		Profiles:   profiles,
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func envFloat(key string, fallback float64) float64 {
	if v := os.Getenv(key); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "si", "sí", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	return fallback
}
