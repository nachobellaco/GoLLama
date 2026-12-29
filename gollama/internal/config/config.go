package config

import (
	"os"
	"strconv"
)

// Config almacena los parámetros de ejecución de GoLlama.
type Config struct {
	Mode       string // "web", "cli" o "both"
	ServerAddr string // Dirección HTTP del servidor Go
	LlamaURL   string // URL base de llama-server (compatible con OpenAI)
	APIKey     string // Opcional: clave Bearer si llama-server usa --api-key
	DataDir    string // Directorio donde se guarda el historial JSON
	SystemText string // Instrucción inicial del sistema
}

// Load lee las variables de entorno o aplica los valores por defecto.
func Load() Config {
	return Config{
		Mode:       envOr("GOLLAMA_MODE", "both"),
		ServerAddr: envOr("GOLLAMA_ADDR", ":8081"),
		LlamaURL:   envOr("LLAMA_URL", "http://127.0.0.1:8080"),
		APIKey:     os.Getenv("LLAMA_API_KEY"),
		DataDir:    envOr("GOLLAMA_DATA_DIR", "./data"),
		SystemText: envOr("GOLLAMA_SYSTEM", "Eres un asistente local útil y conciso. Responde en español."),
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// EnvInt ayuda a leer parámetros numéricos desde el entorno.
func EnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}
