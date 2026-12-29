package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const maxCapturedBytes = 64 * 1024 // 64 KB máx. capturados de stdout+stderr

// RunOptions define los parámetros de ejecución segura dentro del directorio sandbox.
type RunOptions struct {
	SafeRoot       string
	ScriptPath     string
	Args           []string
	AllowedExts    []string
	Timeout        time.Duration
	MaxOutputChars int
}

// Result contiene el resultado de ejecutar un script dentro del sandbox.
type Result struct {
	Script   string
	Command  string
	ExitCode int
	Output   string
	Duration time.Duration
	TimedOut bool
	Err      error
}

// ResolveSafeRoot valida y normaliza el directorio raíz permitido para ejecutar scripts.
func ResolveSafeRoot(rawDir string) (string, error) {
	dir := strings.TrimSpace(rawDir)
	if dir == "" {
		return "", errors.New("la ruta segura (SANDBOX_DIR) no puede estar vacía")
	}
	if strings.ContainsRune(dir, 0) {
		return "", errors.New("ruta segura inválida")
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			if dir == "~" {
				dir = home
			} else {
				dir = filepath.Join(home, dir[2:])
			}
		}
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("no se pudo resolver la ruta segura: %w", err)
	}
	clean := filepath.Clean(abs)
	if isFilesystemRoot(clean) {
		return "", errors.New("por seguridad no se permite usar la raíz del sistema como sandbox")
	}
	if err := os.MkdirAll(clean, 0o755); err != nil {
		return "", fmt.Errorf("no se pudo crear la carpeta segura %q: %w", clean, err)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("no se pudo verificar la carpeta segura %q: %w", clean, err)
	}
	if isFilesystemRoot(resolved) {
		return "", errors.New("por seguridad no se permite usar la raíz del sistema como sandbox")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("la ruta segura %q no es una carpeta válida", resolved)
	}
	return resolved, nil
}

// ValidateScriptPath garantiza que el script exista, esté dentro de safeRoot y tenga extensión permitida.
func ValidateScriptPath(safeRoot, rawScript string, allowedExts []string) (string, error) {
	script := strings.TrimSpace(rawScript)
	if script == "" {
		return "", errors.New("la ruta del script no puede estar vacía")
	}
	if strings.ContainsRune(script, 0) {
		return "", errors.New("ruta de script inválida")
	}

	var candidate string
	if filepath.IsAbs(script) {
		candidate = filepath.Clean(script)
	} else {
		candidate = filepath.Join(safeRoot, script)
	}
	absCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("no se pudo resolver el script: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(absCandidate)
	if err != nil {
		return "", fmt.Errorf("no se encontró el script %q dentro del sandbox: %w", script, err)
	}
	if !isStrictlyInside(safeRoot, resolved) {
		return "", fmt.Errorf("bloqueado por seguridad: %q está fuera de la ruta segura %q", script, safeRoot)
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%q es una carpeta, no un script", script)
	}
	if !isAllowedExt(resolved, allowedExts) {
		return "", fmt.Errorf("extensión %q no permitida (permitidas: %s)", filepath.Ext(resolved), strings.Join(allowedExts, ", "))
	}
	return resolved, nil
}

// WriteSafeScript guarda texto de script de forma segura estrictamente dentro de safeRoot.
func WriteSafeScript(safeRoot, relName, content string, allowedExts []string) (string, error) {
	name := strings.TrimSpace(relName)
	if name == "" || strings.ContainsRune(name, 0) {
		return "", errors.New("nombre de script inválido")
	}
	if filepath.IsAbs(name) {
		return "", errors.New("usa una ruta relativa dentro del sandbox")
	}
	target := filepath.Clean(filepath.Join(safeRoot, name))
	if !isStrictlyInside(safeRoot, target) {
		return "", errors.New("bloqueado por seguridad: la ruta intenta salir del sandbox")
	}
	if !isAllowedExt(target, allowedExts) {
		return "", fmt.Errorf("extensión %q no permitida (permitidas: %s)", filepath.Ext(target), strings.Join(allowedExts, ", "))
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	resolvedParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	if resolvedParent != safeRoot && !isStrictlyInside(safeRoot, resolvedParent) {
		return "", errors.New("bloqueado por seguridad: enlace simbólico fuera del sandbox")
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		return "", err
	}
	return target, nil
}

// RunScript ejecuta un script permitido dentro de safeRoot usando exec.CommandContext (sin shell arbitrario).
func RunScript(ctx context.Context, opts RunOptions) Result {
	start := time.Now()
	safeRoot, err := ResolveSafeRoot(opts.SafeRoot)
	if err != nil {
		return Result{ExitCode: -1, Err: err}
	}
	resolvedScript, err := ValidateScriptPath(safeRoot, opts.ScriptPath, opts.AllowedExts)
	if err != nil {
		return Result{ExitCode: -1, Err: err}
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	maxChars := opts.MaxOutputChars
	if maxChars <= 0 || maxChars > 12000 {
		maxChars = 4000
	}

	bin, cmdArgs, err := buildCommand(resolvedScript, opts.Args)
	if err != nil {
		return Result{Script: resolvedScript, ExitCode: -1, Err: err}
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, bin, cmdArgs...)
	cmd.Dir = safeRoot

	buf := &limitedBuffer{limit: maxCapturedBytes}
	cmd.Stdout = buf
	cmd.Stderr = buf

	runErr := cmd.Run()
	elapsed := time.Since(start)
	timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded)

	output := strings.TrimSpace(buf.String())
	if runes := []rune(output); len(runes) > maxChars {
		output = string(runes[:maxChars]) + "…"
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	if timedOut {
		runErr = fmt.Errorf("tiempo máximo agotado (%s)", timeout.Round(time.Millisecond))
	}

	relScript, relErr := filepath.Rel(safeRoot, resolvedScript)
	if relErr != nil {
		relScript = resolvedScript
	}

	return Result{
		Script:   relScript,
		Command:  bin + " " + strings.Join(cmdArgs, " "),
		ExitCode: exitCode,
		Output:   output,
		Duration: elapsed,
		TimedOut: timedOut,
		Err:      runErr,
	}
}

func buildCommand(script string, extraArgs []string) (string, []string, error) {
	ext := strings.ToLower(filepath.Ext(script))
	switch ext {
	case ".sh":
		bin := findFirst("bash", "sh")
		if bin == "" {
			return "", nil, errors.New("no se encontró bash ni sh en el sistema")
		}
		return bin, append([]string{script}, extraArgs...), nil
	case ".py":
		bin := findFirst("python3", "python")
		if bin == "" {
			return "", nil, errors.New("no se encontró python3 ni python en el sistema")
		}
		return bin, append([]string{script}, extraArgs...), nil
	case ".go":
		bin := findFirst("go")
		if bin == "" {
			return "", nil, errors.New("no se encontró el binario go en el sistema")
		}
		return bin, append([]string{"run", script}, extraArgs...), nil
	case ".js":
		bin := findFirst("node")
		if bin == "" {
			return "", nil, errors.New("no se encontró node en el sistema")
		}
		return bin, append([]string{script}, extraArgs...), nil
	case ".ts":
		if npx := findFirst("npx"); npx != "" {
			return npx, append([]string{"tsx", script}, extraArgs...), nil
		}
		return "", nil, errors.New("no se encontró npx para ejecutar archivos .ts")
	default:
		return "", nil, fmt.Errorf("no hay intérprete seguro configurado para %q", ext)
	}
}

func findFirst(names ...string) string {
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func isAllowedExt(path string, allowedExts []string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		return false
	}
	for _, a := range allowedExts {
		norm := strings.ToLower(strings.TrimSpace(a))
		if norm == "" {
			continue
		}
		if !strings.HasPrefix(norm, ".") {
			norm = "." + norm
		}
		if ext == norm {
			return true
		}
	}
	return false
}

func isStrictlyInside(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func isFilesystemRoot(cleanPath string) bool {
	return filepath.Dir(cleanPath) == cleanPath
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	remaining := l.limit - l.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = l.buf.Write(p)
	}
	return origLen, nil
}

func (l *limitedBuffer) String() string {
	return l.buf.String()
}
