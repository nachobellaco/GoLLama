package config

import (
	"bufio"
	"os"
	"strings"
)

// loadDotEnv lee un archivo .env simple usando solo la biblioteca estándar.
// Si override es false, respeta las variables ya definidas en el entorno del sistema.
func loadDotEnv(path string, override bool) (bool, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if key == "" {
			continue
		}

		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				quote := val[0]
				val = val[1 : len(val)-1]
				if quote == '"' {
					val = strings.ReplaceAll(val, `\n`, "\n")
					val = strings.ReplaceAll(val, `\t`, "\t")
					val = strings.ReplaceAll(val, `\"`, `"`)
				}
			}
		}

		if !override {
			if _, exists := os.LookupEnv(key); exists {
				continue
			}
		}
		_ = os.Setenv(key, val)
	}
	return true, scanner.Err()
}

// UpsertEnvKeys actualiza o añade claves en el archivo .env preservando comentarios y
// guardando con permisos 0600 para proteger contraseñas. También actualiza os.Setenv en vivo.
func UpsertEnvKeys(path string, updates map[string]string) error {
	if strings.TrimSpace(path) == "" {
		path = ".env"
	}
	var lines []string
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
	} else {
		norm := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
		lines = strings.Split(norm, "\n")
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
	}

	seen := make(map[string]bool, len(updates))
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		candidate := trimmed
		if strings.HasPrefix(candidate, "#") {
			candidate = strings.TrimSpace(strings.TrimPrefix(candidate, "#"))
		}
		if strings.HasPrefix(candidate, "export ") {
			candidate = strings.TrimSpace(strings.TrimPrefix(candidate, "export "))
		}
		eq := strings.IndexByte(candidate, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(candidate[:eq])
		if val, ok := updates[key]; ok {
			lines[i] = key + "=" + formatEnvValue(val)
			seen[key] = true
		}
	}

	// Añadir claves faltantes en orden estable (las claves SMTP se agrupan juntas).
	var missing []string
	for k := range updates {
		if !seen[k] {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		// Ordenamiento sencillo sin importar "sort".
		for i := 0; i < len(missing); i++ {
			for j := i + 1; j < len(missing); j++ {
				if missing[j] < missing[i] {
					missing[i], missing[j] = missing[j], missing[i]
				}
			}
		}
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "")
		}
		for _, k := range missing {
			lines = append(lines, k+"="+formatEnvValue(updates[k]))
		}
	}

	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return err
	}
	for k, v := range updates {
		_ = os.Setenv(k, v)
	}
	return nil
}

func formatEnvValue(v string) string {
	v = strings.ReplaceAll(strings.ReplaceAll(v, "\r", ""), "\n", `\n`)
	if v == "" {
		return ""
	}
	if strings.ContainsAny(v, " \t#\"'\\") {
		escaped := strings.ReplaceAll(v, `"`, `\"`)
		return `"` + escaped + `"`
	}
	return v
}
