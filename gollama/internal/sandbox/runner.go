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

// ScriptInfo describe un archivo permitido dentro del sandbox.
type ScriptInfo struct {
	RelPath   string
	Size      int64
	ModTime   time.Time
	HasBackup bool
}

// ListScripts lista los scripts con extensión permitida dentro de safeRoot (ignora archivos .bak y carpetas ocultas).
func ListScripts(safeRoot string, allowedExts []string) ([]ScriptInfo, error) {
	resolvedRoot, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return nil, err
	}
	var out []ScriptInfo
	walkErr := filepath.WalkDir(resolvedRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != resolvedRoot && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".bak") {
			return nil
		}
		if !isAllowedExt(path, allowedExts) {
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil {
			return nil
		}
		rel, rErr := filepath.Rel(resolvedRoot, path)
		if rErr != nil {
			return nil
		}
		_, bakErr := os.Stat(path + ".bak")
		out = append(out, ScriptInfo{
			RelPath:   filepath.ToSlash(rel),
			Size:      info.Size(),
			ModTime:   info.ModTime(),
			HasBackup: bakErr == nil,
		})
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	return out, nil
}

// ReadSafeScript lee el contenido de un script validado dentro de safeRoot (máx 128 KB).
func ReadSafeScript(safeRoot, rawScript string, allowedExts []string) (string, string, error) {
	resolvedRoot, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return "", "", err
	}
	resolved, err := ValidateScriptPath(resolvedRoot, rawScript, allowedExts)
	if err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return "", "", err
	}
	if len(data) > 128*1024 {
		data = data[:128*1024]
	}
	rel, err := filepath.Rel(resolvedRoot, resolved)
	if err != nil {
		rel = rawScript
	}
	return filepath.ToSlash(rel), string(data), nil
}

// WriteSafeScriptWithBackup guarda un respaldo .bak si el script ya existe antes de sobrescribirlo.
func WriteSafeScriptWithBackup(safeRoot, relName, content string, allowedExts []string) (writtenPath, backupPath string, err error) {
	resolvedRoot, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return "", "", err
	}
	name := strings.TrimSpace(relName)
	if name == "" || strings.ContainsRune(name, 0) || filepath.IsAbs(name) {
		return "", "", errors.New("nombre de script inválido (usa ruta relativa)")
	}
	target := filepath.Clean(filepath.Join(resolvedRoot, name))
	if !isStrictlyInside(resolvedRoot, target) {
		return "", "", errors.New("bloqueado por seguridad: la ruta intenta salir del sandbox")
	}
	if !isAllowedExt(target, allowedExts) {
		return "", "", fmt.Errorf("extensión %q no permitida", filepath.Ext(target))
	}
	if prev, rErr := os.ReadFile(target); rErr == nil {
		bak := target + ".bak"
		if bErr := os.WriteFile(bak, prev, 0o644); bErr == nil {
			backupPath = bak
		}
	}
	writtenPath, err = WriteSafeScript(resolvedRoot, relName, content, allowedExts)
	if err != nil {
		return "", backupPath, err
	}
	return writtenPath, backupPath, nil
}

// UndoSafeScript restaura el script desde su respaldo .bak dentro del sandbox.
func UndoSafeScript(safeRoot, relName string, allowedExts []string) (string, error) {
	resolvedRoot, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return "", err
	}
	resolved, err := ValidateScriptPath(resolvedRoot, relName, allowedExts)
	if err != nil {
		return "", err
	}
	bakPath := resolved + ".bak"
	prev, err := os.ReadFile(bakPath)
	if err != nil {
		return "", fmt.Errorf("no hay respaldo .bak disponible para %q", relName)
	}
	if err := os.WriteFile(resolved, prev, 0o644); err != nil {
		return "", err
	}
	rel, rErr := filepath.Rel(resolvedRoot, resolved)
	if rErr != nil {
		rel = relName
	}
	return filepath.ToSlash(rel), nil
}

// BuildDiffSummary genera una vista compacta línea a línea (+ / -) y conteo de cambios.
func BuildDiffSummary(oldText, newText string, maxLines int) (summary string, added, removed int) {
	oldLines := splitNormLines(oldText)
	newLines := splitNormLines(newText)
	if maxLines <= 0 {
		maxLines = 18
	}
	var diffLines []string
	maxLen := len(oldLines)
	if len(newLines) > maxLen {
		maxLen = len(newLines)
	}
	// Mostrar líneas distintas por posición + contexto mínimo (suficiente y rápido en Go puro).
	for i := 0; i < maxLen; i++ {
		var o, n string
		hasO := i < len(oldLines)
		hasN := i < len(newLines)
		if hasO {
			o = oldLines[i]
		}
		if hasN {
			n = newLines[i]
		}
		if hasO && hasN && o == n {
			continue
		}
		if hasO {
			removed++
			if len(diffLines) < maxLines {
				diffLines = append(diffLines, fmt.Sprintf("- L%d: %s", i+1, o))
			}
		}
		if hasN {
			added++
			if len(diffLines) < maxLines {
				diffLines = append(diffLines, fmt.Sprintf("+ L%d: %s", i+1, n))
			}
		}
	}
	if added == 0 && removed == 0 {
		return "(sin cambios en el contenido)", 0, 0
	}
	extra := (added + removed) - len(diffLines)
	if extra > 0 {
		diffLines = append(diffLines, fmt.Sprintf("... (%d líneas cambiadas más)", extra))
	}
	return strings.Join(diffLines, "\n"), added, removed
}

func splitNormLines(s string) []string {
	cleaned := strings.ReplaceAll(s, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	cleaned = strings.TrimRight(cleaned, "\n")
	if cleaned == "" {
		return nil
	}
	return strings.Split(cleaned, "\n")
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

	bin, cmdArgs, err := buildCommand(safeRoot, resolvedScript, opts.Args)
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

func buildCommand(safeRoot, script string, extraArgs []string) (string, []string, error) {
	ext := strings.ToLower(filepath.Ext(script))
	switch ext {
	case ".sh":
		bin := findFirst("bash", "sh")
		if bin == "" {
			return "", nil, errors.New("no se encontró bash ni sh en el sistema")
		}
		return bin, append([]string{script}, extraArgs...), nil
	case ".py":
		bin := FindPythonBin(safeRoot)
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
	case ".lua":
		bin := findFirst("lua", "luajit")
		if bin == "" {
			return "", nil, errors.New("no se encontró lua ni luajit en el sistema")
		}
		return bin, append([]string{script}, extraArgs...), nil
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
