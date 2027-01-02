package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ToolConfig permite activar o desactivar cada herramienta de forma independiente para ahorrar tokens.
type ToolConfig struct {
	SaveError    bool `json:"guardar_error"`
	SearchMemory bool `json:"buscar_errores"`
	WebSearch    bool `json:"buscar_web"`
	FetchURL     bool `json:"leer_pagina"`
	FileSearch   bool `json:"buscar_en_archivos"`
	Email        bool `json:"preparar_correo"`
}

// SyncFlags mantiene coherentes los indicadores generales EnableTools y EnableWeb.
func (p *Profile) SyncFlags() {
	p.EnableTools = p.Tools.SaveError || p.Tools.SearchMemory
	p.EnableWeb = p.Tools.WebSearch || p.Tools.FetchURL
}

// Profile define los ajustes independientes para cada modo: charla, programador o agente.
type Profile struct {
	Name          string     `json:"name"`
	Label         string     `json:"label"`
	URL           string     `json:"url,omitempty"`
	Model         string     `json:"model"`
	SystemText    string     `json:"system"`
	Temperature   float64    `json:"temperature"`
	TopP          float64    `json:"top_p"`
	MaxTokens     int        `json:"max_tokens"`
	RepeatPenalty float64    `json:"repeat_penalty"`
	EnableTools   bool       `json:"enable_tools"`
	EnableWeb     bool       `json:"enable_web"`
	Tools         ToolConfig `json:"tools"`
}

// Config almacena los parámetros de ejecución de GoLlama y los perfiles cargados desde .env.
type Config struct {
	EnvFile               string             `json:"env_file"`
	EnvLoaded             bool               `json:"env_loaded"`
	Mode                  string             `json:"mode"`
	ServerAddr            string             `json:"server_addr"`
	LlamaURL              string             `json:"llama_url"`
	LlamaCodeURL          string             `json:"llama_code_url"`
	MultiModelEnabled     bool               `json:"multi_model_enabled"`
	EmbedEnabled          bool               `json:"embed_enabled"`
	EmbedURL              string             `json:"embed_url"`
	EmbedModel            string             `json:"embed_model"`
	APIKey                string             `json:"-"`
	DataDir               string             `json:"data_dir"`
	WebMaxResults         int                `json:"web_max_results"`
	SandboxEnabled        bool               `json:"sandbox_enabled"`
	SandboxDir            string             `json:"sandbox_dir"`
	SandboxTimeoutSec     int                `json:"sandbox_timeout_sec"`
	SandboxMaxOutputChars int                `json:"sandbox_max_output_chars"`
	SandboxAllowedExt     []string           `json:"sandbox_allowed_ext"`
	PythonPipIndexURL     string             `json:"python_pip_index_url"`
	PythonPipTrustedHosts []string           `json:"python_pip_trusted_hosts"`
	PythonPipAllowHTTP    bool               `json:"python_pip_allow_http"`
	GoProxy               string             `json:"go_proxy"`
	GoPrivate             []string           `json:"go_private"`
	GoInsecure            []string           `json:"go_insecure"`
	GoAllowHTTP           bool               `json:"go_allow_http"`
	AgentMaxLoops         int                `json:"agent_max_loops"`
	AgentSleepSec         int                `json:"agent_sleep_sec"`
	Profile               string             `json:"profile"`
	Profiles              map[string]Profile `json:"profiles"`
	Prompts               PromptsConfig      `json:"prompts"`
}

// PromptsConfig almacena las instrucciones y plantillas de prompts configurables desde .env.
type PromptsConfig struct {
	CompactSystem     string `json:"compact_system"`
	CompactUser       string `json:"compact_user"`
	PlannerRules      string `json:"planner_rules"`
	PlannerExhaustive string `json:"planner_exhaustive"`
	ReviewRules       string `json:"review_rules"`
	VerifyRules       string `json:"verify_rules"`
	WebInstructions   string `json:"web_instructions"`
	QuickResume       string `json:"quick_resume"`
	QuickError        string `json:"quick_error"`
	QuickOptimize     string `json:"quick_optimize"`
}

// DefaultPrompts devuelve los prompts base usados si no se sobreescriben en .env.
func DefaultPrompts() PromptsConfig {
	return PromptsConfig{
		CompactSystem: "Eres un sintetizador preciso de conversaciones. Conserva rutas, nombres, errores resueltos y decisiones.",
		CompactUser:   "Resume en español (máximo 8 viñetas muy concretas) los hechos clave, decisiones técnicas, archivos mencionados y resultados de esta conversación previa. No inventes datos:",
		PlannerRules: "Divide el objetivo del usuario en 2 a 4 tareas reales y concretas (NO uses frases genéricas ni copies ejemplos)." +
			"\nResponde solo con una línea por tarea usando el separador | (sin saludos ni explicaciones):" +
			"\nTAREA 1 | programador | nombre.ext | redactar el código concreto" +
			"\nReglas: en la segunda columna escribe exactamente 'programador' (código/scripts) o 'agente' (análisis/revisión)." +
			" En la tercera columna escribe el nombre real exacto del archivo si aplica (o '-' si no aplica). En la cuarta columna escribe la acción específica.",
		PlannerExhaustive: "Este es un PLAN DE REVISIÓN EXHAUSTIVO: incluye un paso de ejecución/auditoría que cuente cuántos casos pasaron y cuántos fallaron, liste cada caso fallido exacto, y un paso final de verificación limpia.",
		ReviewRules: "Instrucciones OBLIGATORIAS de revisión:\n" +
			"- Empieza EXACTAMENTE con 'VEREDICTO: OK' (solo si cada caso en la salida real coincide exactamente con el objetivo) o 'VEREDICTO: FALLO' (si algún caso está mal, falta o no hubo asserts reales).\n" +
			"- Compara línea por línea la salida real con cada caso pedido en el objetivo.\n" +
			"- NO inventes código nuevo ni supongas resultados que no aparezcan en la salida real.",
		VerifyRules: "Requisito de verificación automática:\n" +
			"- Incluye comprobaciones reales con el resultado esperado de cada caso (assert / unittest / testing / node:assert).\n" +
			"- Imprime '[OK] <caso>' por cada caso correcto y '[FAIL] <caso>' si alguno no coincide, terminando con exit != 0 si hay algún fallo.\n" +
			"- Revisa cuidadosamente las condiciones booleanas (no encadenes 'elif not isinstance(...)' mutuamente excluyentes).",
		WebInstructions: "INSTRUCCIONES PARA RESPONDER CON EXACTITUD:" +
			"\n1. Si el usuario pregunta qué temas aborda la página, enumera de forma ordenada los temas listados arriba." +
			"\n2. Si el usuario pide citar los ejemplos encontrados en cada tema, reproduce con fidelidad los bloques de código exactos indicando su número de ejemplo y sección." +
			"\n3. Si el usuario indica guardar un ejemplo, sugiérele el comando para guardarlo citando esta URL de procedencia (ej: /web guardar <#ejemplo> o /guardar archivo sandbox/<nombre>)." +
			"\n4. Basa todas tus explicaciones estrictamente en esta fuente fiable.",
		QuickResume:   "Resume en español los puntos clave y acuerdos de esta conversación en máximo 5 viñetas.",
		QuickError:    "Revisa el último error o aviso de esta conversación y dime la causa exacta y la solución paso a paso.",
		QuickOptimize: "Analiza el último código que vimos y propón cómo optimizarlo en claridad, seguridad y rendimiento.",
	}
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
			EnableWeb:     false,
			Tools: ToolConfig{
				SaveError:    true,
				SearchMemory: true,
				WebSearch:    false,
				FetchURL:     false,
				FileSearch:   false,
				Email:        false,
			},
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
			EnableWeb:     true,
			Tools: ToolConfig{
				SaveError:    true,
				SearchMemory: true,
				WebSearch:    true,
				FetchURL:     true,
				FileSearch:   true,
				Email:        false,
			},
		},
		"agente": {
			Name:          "agente",
			Label:         "Agente",
			Model:         "",
			SystemText:    "Eres un agente técnico preciso y metódico. Responde en español en pasos breves y accionables. Verifica la memoria cuando corresponda, usa buscar_web o leer_pagina si el usuario pide datos externos o una URL, propón guardar errores con solución usando guardar_error (nunca sin confirmación del usuario) y jamás inventes hechos ni resultados.",
			Temperature:   0.15,
			TopP:          0.8,
			MaxTokens:     2048,
			RepeatPenalty: 1.1,
			EnableTools:   true,
			EnableWeb:     true,
			Tools: ToolConfig{
				SaveError:    true,
				SearchMemory: true,
				WebSearch:    true,
				FetchURL:     true,
				FileSearch:   true,
				Email:        false,
			},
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

// ResolveProfileURL devuelve el puerto/URL de llama-server correspondiente al perfil o rol.
// Con MULTI_MODEL_ENABLED=true, "programador" usa LLAMA_CODE_URL y los demás usan LLAMA_URL
// (salvo que el perfil defina explícitamente CHARLA_URL/PROGRAMADOR_URL/AGENTE_URL).
func (c *Config) ResolveProfileURL(profileName string) string {
	norm, ok := NormalizeProfileName(profileName)
	if !ok {
		norm = c.Profile
	}
	if p, exists := c.Profiles[norm]; exists && strings.TrimSpace(p.URL) != "" {
		return strings.TrimRight(strings.TrimSpace(p.URL), "/")
	}
	if c.MultiModelEnabled && norm == "programador" && strings.TrimSpace(c.LlamaCodeURL) != "" {
		return strings.TrimRight(strings.TrimSpace(c.LlamaCodeURL), "/")
	}
	return strings.TrimRight(strings.TrimSpace(c.LlamaURL), "/")
}

// NormalizeToolName normaliza un número o alias al identificador interno de la herramienta.
func NormalizeToolName(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "guardar_error", "guardar", "save":
		return "guardar_error", true
	case "2", "buscar_errores", "memoria", "memory":
		return "buscar_errores", true
	case "3", "buscar_web", "web", "search":
		return "buscar_web", true
	case "4", "leer_pagina", "pagina", "url", "fetch":
		return "leer_pagina", true
	case "5", "buscar_en_archivos", "buscar_local", "grep", "encontrar", "archivos", "filesearch", "comparar_archivos", "comparar", "diff", "comparador", "stat":
		return "buscar_en_archivos", true
	case "6", "preparar_correo", "correo", "correos", "email", "mail":
		return "preparar_correo", true
	default:
		return "", false
	}
}

// SetTool activa o desactiva una herramienta concreta en el perfil activo.
func (c *Config) SetTool(name string, enabled bool) bool {
	norm, ok := NormalizeToolName(name)
	if !ok {
		return false
	}
	p := c.ActiveProfile()
	switch norm {
	case "guardar_error":
		p.Tools.SaveError = enabled
	case "buscar_errores":
		p.Tools.SearchMemory = enabled
	case "buscar_web":
		p.Tools.WebSearch = enabled
	case "leer_pagina":
		p.Tools.FetchURL = enabled
	case "buscar_en_archivos":
		p.Tools.FileSearch = enabled
	case "preparar_correo":
		p.Tools.Email = enabled
	}
	p.SyncFlags()
	if c.Profiles == nil {
		c.Profiles = DefaultProfiles()
	}
	c.Profiles[p.Name] = p
	return true
}

// SetAllTools activa o desactiva todas las herramientas del perfil activo de una vez.
func (c *Config) SetAllTools(enabled bool) {
	p := c.ActiveProfile()
	p.Tools = ToolConfig{
		SaveError:    enabled,
		SearchMemory: enabled,
		WebSearch:    enabled,
		FetchURL:     enabled,
		FileSearch:   enabled,
		Email:        enabled,
	}
	p.SyncFlags()
	if c.Profiles == nil {
		c.Profiles = DefaultProfiles()
	}
	c.Profiles[p.Name] = p
}

// ActiveToolsCount devuelve cuántas herramientas están activas (0 a 6).
func (p Profile) ActiveToolsCount() int {
	n := 0
	if p.Tools.SaveError {
		n++
	}
	if p.Tools.SearchMemory {
		n++
	}
	if p.Tools.WebSearch {
		n++
	}
	if p.Tools.FetchURL {
		n++
	}
	if p.Tools.FileSearch {
		n++
	}
	if p.Tools.Email {
		n++
	}
	return n
}

func buildFromEnv(envFile string, loaded bool) Config {
	defaults := DefaultProfiles()
	profiles := make(map[string]Profile, len(defaults))
	for name, base := range defaults {
		prefix := strings.ToUpper(name) + "_"
		enableTools := envBool(prefix+"TOOLS", base.EnableTools)
		enableWeb := envBool(prefix+"WEB", base.EnableWeb)
		p := Profile{
			Name:          base.Name,
			Label:         base.Label,
			URL:           strings.TrimSpace(os.Getenv(prefix + "URL")),
			Model:         envOr(prefix+"MODEL", envOr("LLAMA_MODEL", base.Model)),
			SystemText:    envOr(prefix+"SYSTEM", envOr("GOLLAMA_SYSTEM", base.SystemText)),
			Temperature:   envFloat(prefix+"TEMPERATURE", base.Temperature),
			TopP:          envFloat(prefix+"TOP_P", base.TopP),
			MaxTokens:     envInt(prefix+"MAX_TOKENS", base.MaxTokens),
			RepeatPenalty: envFloat(prefix+"REPEAT_PENALTY", base.RepeatPenalty),
			Tools: ToolConfig{
				SaveError:    envBool(prefix+"TOOL_GUARDAR_ERROR", enableTools),
				SearchMemory: envBool(prefix+"TOOL_BUSCAR_ERRORES", enableTools),
				WebSearch:    envBool(prefix+"TOOL_BUSCAR_WEB", enableWeb),
				FetchURL:     envBool(prefix+"TOOL_LEER_PAGINA", enableWeb),
				FileSearch:   envBool(prefix+"TOOL_BUSCAR_ARCHIVOS", base.Tools.FileSearch),
				Email:        envBool(prefix+"TOOL_CORREOS", base.Tools.Email),
			},
		}
		p.SyncFlags()
		profiles[name] = p
	}

	rawProfile := envOr("GOLLAMA_PROFILE", "charla")
	activeProfile, ok := NormalizeProfileName(rawProfile)
	if !ok {
		activeProfile = "charla"
	}

	maxResults := envInt("GOLLAMA_WEB_MAX_RESULTS", 5)
	if maxResults <= 0 || maxResults > 10 {
		maxResults = 5
	}

	sandboxTimeout := envInt("SANDBOX_TIMEOUT_SEC", 20)
	if sandboxTimeout <= 0 || sandboxTimeout > 300 {
		sandboxTimeout = 20
	}
	sandboxMaxOut := envInt("SANDBOX_MAX_OUTPUT_CHARS", 4000)
	if sandboxMaxOut < 500 || sandboxMaxOut > 12000 {
		sandboxMaxOut = 4000
	}
	agentMaxLoops := envInt("AGENT_MAX_LOOPS", 5)
	if agentMaxLoops <= 0 || agentMaxLoops > 30 {
		agentMaxLoops = 5
	}
	agentSleepSec := envInt("AGENT_SLEEP_SEC", 3)
	if agentSleepSec < 0 || agentSleepSec > 120 {
		agentSleepSec = 3
	}

	return Config{
		EnvFile:               envFile,
		EnvLoaded:             loaded,
		Mode:                  envOr("GOLLAMA_MODE", "tui"),
		ServerAddr:            envOr("GOLLAMA_ADDR", ":8081"),
		LlamaURL:              strings.TrimRight(envOr("LLAMA_URL", "http://127.0.0.1:8080"), "/"),
		LlamaCodeURL:          strings.TrimRight(envOr("LLAMA_CODE_URL", "http://127.0.0.1:8082"), "/"),
		MultiModelEnabled:     envBool("MULTI_MODEL_ENABLED", false),
		EmbedEnabled:          envBool("EMBED_ENABLED", true),
		EmbedURL:              strings.TrimRight(envOr("EMBED_URL", "http://127.0.0.1:8083"), "/"),
		EmbedModel:            envOr("EMBED_MODEL", "nomic-embed-text"),
		APIKey:                os.Getenv("LLAMA_API_KEY"),
		DataDir:               envOr("GOLLAMA_DATA_DIR", "./data"),
		WebMaxResults:         maxResults,
		SandboxEnabled:        envBool("SANDBOX_ENABLED", false),
		SandboxDir:            envOr("SANDBOX_DIR", "./sandbox"),
		SandboxTimeoutSec:     sandboxTimeout,
		SandboxMaxOutputChars: sandboxMaxOut,
		SandboxAllowedExt:     envCSV("SANDBOX_ALLOWED_EXT", []string{".sh", ".py", ".go", ".js", ".ts", ".lua"}),
		PythonPipIndexURL:     strings.TrimSpace(os.Getenv("PYTHON_PIP_INDEX_URL")),
		PythonPipTrustedHosts: envRawCSV("PYTHON_PIP_TRUSTED_HOSTS"),
		PythonPipAllowHTTP:    envBool("PYTHON_PIP_ALLOW_HTTP", false),
		GoProxy:               strings.TrimSpace(os.Getenv("GO_PROXY")),
		GoPrivate:             envRawCSV("GO_PRIVATE"),
		GoInsecure:            envRawCSV("GO_INSECURE"),
		GoAllowHTTP:           envBool("GO_ALLOW_HTTP", false),
		AgentMaxLoops:         agentMaxLoops,
		AgentSleepSec:         agentSleepSec,
		Profile:               activeProfile,
		Profiles:              profiles,
		Prompts:               loadPromptsFromEnv(),
	}
}

func loadPromptsFromEnv() PromptsConfig {
	d := DefaultPrompts()
	return PromptsConfig{
		CompactSystem:     envOr("PROMPT_COMPACT_SYSTEM", d.CompactSystem),
		CompactUser:       envOr("PROMPT_COMPACT_USER", d.CompactUser),
		PlannerRules:      envOr("PROMPT_PLANNER_RULES", d.PlannerRules),
		PlannerExhaustive: envOr("PROMPT_PLANNER_EXHAUSTIVE", d.PlannerExhaustive),
		ReviewRules:       envOr("PROMPT_REVIEW_RULES", d.ReviewRules),
		VerifyRules:       envOr("PROMPT_VERIFY_RULES", d.VerifyRules),
		WebInstructions:   envOr("PROMPT_WEB_INSTRUCTIONS", d.WebInstructions),
		QuickResume:       envOr("PROMPT_QUICK_RESUME", d.QuickResume),
		QuickError:        envOr("PROMPT_QUICK_ERROR", d.QuickError),
		QuickOptimize:     envOr("PROMPT_QUICK_OPTIMIZE", d.QuickOptimize),
	}
}

func envRawCSV(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		v := strings.TrimSpace(part)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func envCSV(key string, fallback []string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		v := strings.ToLower(strings.TrimSpace(part))
		if v == "" {
			continue
		}
		if !strings.HasPrefix(v, ".") {
			v = "." + v
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return fallback
	}
	return out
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
