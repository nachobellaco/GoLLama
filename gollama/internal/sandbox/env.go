package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var (
	rePyPkgName     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-\[\]=<>!~]*$`)
	reTrustedHost   = regexp.MustCompile(`^[A-Za-z0-9.\-:\[\]]+$`)
	reGoHostPattern = regexp.MustCompile(`^[A-Za-z0-9.\-:\[\]/*_]+$`)
	reGoModPath    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-/@]*$`)
	reNpmPkgName   = regexp.MustCompile(`^(@[A-Za-z0-9._-]+/)?[A-Za-z0-9][A-Za-z0-9._\-@]*$`)
	rePyMissingMod = regexp.MustCompile(`ModuleNotFoundError:\s*No module named\s*['"]([A-Za-z0-9_.-]+)['"]`)
	reGoMissingPkg = regexp.MustCompile(`no required module provides package\s+([A-Za-z0-9._\-/]+)`)
	reGoFindErr    = regexp.MustCompile(`cannot find package\s+"([^"]+)"`)
	reJsMissingMod = regexp.MustCompile(`Cannot find (?:module|package)\s+['"]([^'"]+)['"]`)
)

// PipOptions configura el repositorio Python opcional leído desde .env.
type PipOptions struct {
	IndexURL     string
	TrustedHosts []string
	AllowHTTP    bool
}

// GoEnvOptions configura el proxy/repositorio Go opcional leído desde .env.
type GoEnvOptions struct {
	Proxy     string
	Private   []string
	Insecure  []string
	AllowHTTP bool
}

// EnvResult contiene la salida de un comando de entorno (venv/pip o go).
type EnvResult struct {
	Command  string
	ExitCode int
	Output   string
	Duration time.Duration
	Err      error
}

// PythonEnvInfo resume el estado del entorno virtual de Python dentro del sandbox.
type PythonEnvInfo struct {
	HasVenv   bool
	VenvDir   string
	PythonBin string
	PipBin    string
	HasReqTxt bool
}

// GoEnvInfo resume el estado del módulo Go dentro del sandbox.
type GoEnvInfo struct {
	HasGoBin bool
	GoBin    string
	HasGoMod bool
	ModName  string
}

func venvPaths(safeRoot string) (venvDir, pyBin, pipBin string) {
	venvDir = filepath.Join(safeRoot, ".venv")
	if runtime.GOOS == "windows" {
		pyBin = filepath.Join(venvDir, "Scripts", "python.exe")
		pipBin = filepath.Join(venvDir, "Scripts", "pip.exe")
	} else {
		pyBin = filepath.Join(venvDir, "bin", "python")
		pipBin = filepath.Join(venvDir, "bin", "pip")
	}
	return venvDir, pyBin, pipBin
}

// FindPythonBin devuelve el ejecutable Python del .venv del sandbox si existe, o el del sistema.
func FindPythonBin(safeRoot string) string {
	if strings.TrimSpace(safeRoot) != "" {
		_, pyBin, _ := venvPaths(safeRoot)
		if info, err := os.Stat(pyBin); err == nil && !info.IsDir() {
			return pyBin
		}
	}
	return findFirst("python3", "python")
}

// PythonStatus inspecciona si existe un .venv y requirements.txt en el sandbox.
func PythonStatus(safeRoot string) PythonEnvInfo {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return PythonEnvInfo{}
	}
	venvDir, pyBin, pipBin := venvPaths(root)
	_, pyErr := os.Stat(pyBin)
	_, reqErr := os.Stat(filepath.Join(root, "requirements.txt"))
	return PythonEnvInfo{
		HasVenv:   pyErr == nil,
		VenvDir:   venvDir,
		PythonBin: pyBin,
		PipBin:    pipBin,
		HasReqTxt: reqErr == nil,
	}
}

// GoStatus inspecciona el binario go y si existe go.mod dentro del sandbox.
func GoStatus(safeRoot string) GoEnvInfo {
	goBin := findFirst("go")
	out := GoEnvInfo{
		HasGoBin: goBin != "",
		GoBin:    goBin,
	}
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return out
	}
	modPath := filepath.Join(root, "go.mod")
	if raw, err := os.ReadFile(modPath); err == nil {
		out.HasGoMod = true
		for _, line := range strings.Split(string(raw), "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "module ") {
				out.ModName = strings.TrimSpace(strings.TrimPrefix(t, "module "))
				break
			}
		}
	}
	return out
}

// ValidatePyPackage verifica que el nombre de paquete pip sea seguro (sin flags ni shell).
func ValidatePyPackage(raw string) (string, error) {
	return ValidatePySpec(raw, false)
}

// ValidatePySpec valida un paquete PyPI o una URL (https://, git+https://, o http:///git+http:// solo si allowHTTP=true).
func ValidatePySpec(raw string, allowHTTP bool) (string, error) {
	pkg := strings.TrimSpace(raw)
	if pkg == "" || strings.HasPrefix(pkg, "-") || strings.ContainsAny(pkg, " \t\r\n") {
		return "", fmt.Errorf("nombre de paquete Python inválido: %q (ejemplo: requests o numpy==1.26.4)", raw)
	}
	lower := strings.ToLower(pkg)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "git+http://") {
		if !allowHTTP {
			return "", errors.New("repositorio HTTP sin TLS bloqueado por seguridad; pon PYTHON_PIP_ALLOW_HTTP=true en .env y ejecuta /recargar")
		}
		rawURL := strings.TrimPrefix(pkg, "git+")
		rawURL = strings.TrimPrefix(rawURL, "GIT+")
		u, err := url.Parse(rawURL)
		if err != nil || u.Scheme != "http" || u.Hostname() == "" {
			return "", fmt.Errorf("URL HTTP inválida: %q", raw)
		}
		return pkg, nil
	}
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "git+https://") {
		rawURL := strings.TrimPrefix(pkg, "git+")
		rawURL = strings.TrimPrefix(rawURL, "GIT+")
		u, err := url.Parse(rawURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" {
			return "", fmt.Errorf("URL HTTPS inválida: %q", raw)
		}
		return pkg, nil
	}
	if !rePyPkgName.MatchString(pkg) {
		return "", fmt.Errorf("nombre de paquete Python inválido: %q (ejemplo: requests o numpy==1.26.4)", raw)
	}
	return pkg, nil
}

// DescribePipOptions resume en una línea la configuración pip activa de .env.
func DescribePipOptions(opts PipOptions) string {
	var parts []string
	if strings.TrimSpace(opts.IndexURL) != "" {
		parts = append(parts, "index="+strings.TrimSpace(opts.IndexURL))
	}
	if opts.AllowHTTP {
		parts = append(parts, "HTTP=ON (sin TLS)")
	} else {
		parts = append(parts, "HTTP=OFF")
	}
	if len(opts.TrustedHosts) > 0 {
		parts = append(parts, "trusted="+strings.Join(opts.TrustedHosts, ","))
	}
	return strings.Join(parts, " · ")
}

func buildPipInstallArgs(pkg string, opts PipOptions) ([]string, error) {
	args := []string{"-m", "pip", "install"}
	trusted := make([]string, 0, len(opts.TrustedHosts)+2)
	seen := make(map[string]bool)
	addHost := func(raw string) error {
		h := strings.TrimSpace(raw)
		if h == "" {
			return nil
		}
		// Aceptar host simple o host:puerto; si viene como URL extraer el hostname.
		if strings.Contains(h, "://") {
			if u, err := url.Parse(h); err == nil && u.Hostname() != "" {
				h = u.Hostname()
			}
		}
		if strings.HasPrefix(h, "-") || !reTrustedHost.MatchString(h) {
			return fmt.Errorf("trusted-host inválido en .env: %q", raw)
		}
		key := strings.ToLower(h)
		if !seen[key] {
			seen[key] = true
			trusted = append(trusted, h)
		}
		return nil
	}

	if idxURL := strings.TrimSpace(opts.IndexURL); idxURL != "" {
		u, err := url.Parse(idxURL)
		if err != nil || u.Hostname() == "" || strings.ContainsAny(idxURL, " \t\r\n") {
			return nil, fmt.Errorf("PYTHON_PIP_INDEX_URL inválida: %q", idxURL)
		}
		switch strings.ToLower(u.Scheme) {
		case "https":
		case "http":
			if !opts.AllowHTTP {
				return nil, errors.New("PYTHON_PIP_INDEX_URL usa http:// sin TLS; pon PYTHON_PIP_ALLOW_HTTP=true en .env y ejecuta /recargar")
			}
			if err := addHost(u.Hostname()); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("esquema no permitido en PYTHON_PIP_INDEX_URL: %q (usa https:// o http://)", u.Scheme)
		}
		args = append(args, "--index-url", idxURL)
	}

	lowerPkg := strings.ToLower(pkg)
	if opts.AllowHTTP && (strings.HasPrefix(lowerPkg, "http://") || strings.HasPrefix(lowerPkg, "git+http://")) {
		rawURL := strings.TrimPrefix(pkg, "git+")
		rawURL = strings.TrimPrefix(rawURL, "GIT+")
		if u, err := url.Parse(rawURL); err == nil && u.Hostname() != "" {
			if err := addHost(u.Hostname()); err != nil {
				return nil, err
			}
		}
	}

	for _, h := range opts.TrustedHosts {
		if err := addHost(h); err != nil {
			return nil, err
		}
	}
	for _, h := range trusted {
		args = append(args, "--trusted-host", h)
	}
	args = append(args, pkg)
	return args, nil
}

// DescribeGoOptions resume en una línea la configuración Go de descarga activa de .env.
func DescribeGoOptions(opts GoEnvOptions) string {
	var parts []string
	if strings.TrimSpace(opts.Proxy) != "" {
		parts = append(parts, "proxy="+strings.TrimSpace(opts.Proxy))
	}
	if opts.AllowHTTP {
		parts = append(parts, "HTTP=ON (sin TLS)")
	} else {
		parts = append(parts, "HTTP=OFF")
	}
	if len(opts.Private) > 0 {
		parts = append(parts, "private="+strings.Join(opts.Private, ","))
	}
	if len(opts.Insecure) > 0 {
		parts = append(parts, "insecure="+strings.Join(opts.Insecure, ","))
	}
	return strings.Join(parts, " · ")
}

// GoOptionsUsesHTTP indica si la configuración de Go requiere tráfico HTTP sin TLS.
func GoOptionsUsesHTTP(opts GoEnvOptions) bool {
	if len(opts.Insecure) > 0 {
		return true
	}
	for _, tok := range splitGoProxyTokens(opts.Proxy) {
		if strings.HasPrefix(strings.ToLower(tok), "http://") {
			return true
		}
	}
	return false
}

func splitGoProxyTokens(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '|'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func buildGoEnvVars(opts GoEnvOptions) ([]string, error) {
	var overrides []string
	insecure := make([]string, 0, len(opts.Insecure)+2)
	seenInsecure := make(map[string]bool)

	addInsecure := func(raw string) error {
		h := strings.TrimSpace(raw)
		if h == "" {
			return nil
		}
		if strings.Contains(h, "://") {
			if u, err := url.Parse(h); err == nil && u.Hostname() != "" {
				h = u.Hostname()
			}
		}
		if strings.HasPrefix(h, "-") || strings.ContainsAny(h, " \t\r\n") || !reGoHostPattern.MatchString(h) {
			return fmt.Errorf("GO_INSECURE inválido en .env: %q", raw)
		}
		key := strings.ToLower(h)
		if !seenInsecure[key] {
			seenInsecure[key] = true
			insecure = append(insecure, h)
		}
		return nil
	}

	if proxy := strings.TrimSpace(opts.Proxy); proxy != "" {
		if strings.ContainsAny(proxy, " \t\r\n") {
			return nil, fmt.Errorf("GO_PROXY inválido (sin espacios): %q", proxy)
		}
		tokens := splitGoProxyTokens(proxy)
		if len(tokens) == 0 {
			return nil, fmt.Errorf("GO_PROXY inválido: %q", proxy)
		}
		for _, tok := range tokens {
			low := strings.ToLower(tok)
			if low == "direct" || low == "off" {
				continue
			}
			u, err := url.Parse(tok)
			if err != nil || u.Hostname() == "" {
				return nil, fmt.Errorf("GO_PROXY contiene una entrada inválida: %q (ejemplo: http://127.0.0.1:8086,direct)", tok)
			}
			switch strings.ToLower(u.Scheme) {
			case "https":
			case "http":
				if !opts.AllowHTTP {
					return nil, errors.New("GO_PROXY usa http:// sin TLS; pon GO_ALLOW_HTTP=true en .env y ejecuta /recargar")
				}
				if err := addInsecure(u.Hostname()); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("esquema no permitido en GO_PROXY: %q (usa https://, http://, direct u off)", u.Scheme)
			}
		}
		overrides = append(overrides, "GOPROXY="+proxy)
	}

	if len(opts.Private) > 0 {
		priv := make([]string, 0, len(opts.Private))
		seenPriv := make(map[string]bool)
		for _, raw := range opts.Private {
			p := strings.TrimSpace(raw)
			if p == "" {
				continue
			}
			if strings.HasPrefix(p, "-") || strings.ContainsAny(p, " \t\r\n") || !reGoHostPattern.MatchString(p) {
				return nil, fmt.Errorf("GO_PRIVATE inválido en .env: %q (ejemplo: 192.168.1.50/*,git.local/*)", raw)
			}
			key := strings.ToLower(p)
			if !seenPriv[key] {
				seenPriv[key] = true
				priv = append(priv, p)
			}
		}
		if len(priv) > 0 {
			overrides = append(overrides, "GOPRIVATE="+strings.Join(priv, ","))
		}
	}

	if len(opts.Insecure) > 0 {
		if !opts.AllowHTTP {
			return nil, errors.New("GO_INSECURE usa conexiones sin TLS; pon GO_ALLOW_HTTP=true en .env y ejecuta /recargar")
		}
		for _, h := range opts.Insecure {
			if err := addInsecure(h); err != nil {
				return nil, err
			}
		}
	}
	if len(insecure) > 0 {
		overrides = append(overrides, "GOINSECURE="+strings.Join(insecure, ","))
	}
	return overrides, nil
}

func mergeEnv(base, overrides []string) []string {
	if len(overrides) == 0 {
		return nil
	}
	skip := make(map[string]bool, len(overrides))
	for _, kv := range overrides {
		if eq := strings.IndexByte(kv, '='); eq > 0 {
			skip[strings.ToUpper(kv[:eq])] = true
		}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if eq := strings.IndexByte(kv, '='); eq > 0 && skip[strings.ToUpper(kv[:eq])] {
			continue
		}
		out = append(out, kv)
	}
	return append(out, overrides...)
}

// ValidateGoModule verifica que la ruta de módulo/paquete Go sea segura (sin flags ni shell).
func ValidateGoModule(raw string) (string, error) {
	mod := strings.TrimSpace(raw)
	if mod == "" || strings.HasPrefix(mod, "-") || !reGoModPath.MatchString(mod) {
		return "", fmt.Errorf("módulo Go inválido: %q (ejemplo: github.com/fatih/color)", raw)
	}
	return mod, nil
}

// ScriptLang devuelve el identificador corto del lenguaje según la extensión del script.
func ScriptLang(scriptPath string) string {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(scriptPath))) {
	case ".py":
		return "py"
	case ".go":
		return "go"
	case ".js", ".mjs", ".cjs", ".ts", ".mts":
		return "js"
	case ".sh":
		return "sh"
	default:
		return ""
	}
}

// ValidateNpmPackage verifica que el nombre de paquete npm sea seguro (sin flags ni shell).
func ValidateNpmPackage(raw string) (string, error) {
	pkg := strings.TrimSpace(raw)
	if pkg == "" || strings.HasPrefix(pkg, "-") || strings.ContainsAny(pkg, " \t\r\n") || !reNpmPkgName.MatchString(pkg) {
		return "", fmt.Errorf("paquete npm inválido: %q (ejemplo: axios o @types/node)", raw)
	}
	return pkg, nil
}

// DetectMissingDependency intenta detectar un módulo faltante en la salida de error de Python, Go o JS/TS.
func DetectMissingDependency(output string) (lang, pkg string) {
	if m := rePyMissingMod.FindStringSubmatch(output); len(m) >= 2 {
		return "py", strings.TrimSpace(m[1])
	}
	if m := reGoMissingPkg.FindStringSubmatch(output); len(m) >= 2 {
		return "go", strings.TrimSpace(m[1])
	}
	if m := reGoFindErr.FindStringSubmatch(output); len(m) >= 2 {
		return "go", strings.TrimSpace(m[1])
	}
	if m := reJsMissingMod.FindStringSubmatch(output); len(m) >= 2 {
		mod := strings.TrimSpace(m[1])
		if strings.HasPrefix(mod, ".") || strings.HasPrefix(mod, "/") || strings.HasPrefix(mod, "node:") {
			return "", ""
		}
		if strings.HasPrefix(mod, "@") {
			parts := strings.SplitN(mod, "/", 3)
			if len(parts) >= 2 {
				return "js", parts[0] + "/" + parts[1]
			}
			return "js", mod
		}
		if idx := strings.IndexByte(mod, '/'); idx > 0 {
			mod = mod[:idx]
		}
		return "js", mod
	}
	return "", ""
}

func runEnvCmd(ctx context.Context, dir string, timeout time.Duration, bin string, args ...string) EnvResult {
	return runEnvCmdWithEnv(ctx, dir, timeout, nil, bin, args...)
}

func runEnvCmdWithEnv(ctx context.Context, dir string, timeout time.Duration, extraEnv []string, bin string, args ...string) EnvResult {
	start := time.Now()
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	rCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(rCtx, bin, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), extraEnv)
	}
	buf := &limitedBuffer{limit: maxCapturedBytes}
	cmd.Stdout = buf
	cmd.Stderr = buf

	err := cmd.Run()
	elapsed := time.Since(start)
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	if errors.Is(rCtx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("tiempo agotado (%s)", timeout.Round(time.Millisecond))
	}
	out := strings.TrimSpace(buf.String())
	if runes := []rune(out); len(runes) > 3500 {
		out = string(runes[:3500]) + "…"
	}
	return EnvResult{
		Command:  filepath.Base(bin) + " " + strings.Join(args, " "),
		ExitCode: exitCode,
		Output:   out,
		Duration: elapsed,
		Err:      err,
	}
}

// CreatePythonVenv crea sandbox/.venv usando python3 -m venv .venv.
func CreatePythonVenv(ctx context.Context, safeRoot string) EnvResult {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	py := findFirst("python3", "python")
	if py == "" {
		return EnvResult{ExitCode: -1, Err: errors.New("no se encontró python3 ni python en el sistema")}
	}
	return runEnvCmd(ctx, root, 90*time.Second, py, "-m", "venv", ".venv")
}

// PipInstall instala un paquete PyPI estándar dentro de sandbox/.venv.
func PipInstall(ctx context.Context, safeRoot, rawPkg string) EnvResult {
	return PipInstallWithOptions(ctx, safeRoot, rawPkg, PipOptions{})
}

// PipInstallWithOptions instala un paquete o URL respetando el repositorio y permiso HTTP de .env.
func PipInstallWithOptions(ctx context.Context, safeRoot, rawPkg string, opts PipOptions) EnvResult {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	pkg, err := ValidatePySpec(rawPkg, opts.AllowHTTP)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	args, err := buildPipInstallArgs(pkg, opts)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	info := PythonStatus(root)
	if !info.HasVenv {
		return EnvResult{ExitCode: -1, Err: errors.New("no existe sandbox/.venv todavía; crea el entorno primero")}
	}
	return runEnvCmd(ctx, root, 120*time.Second, info.PythonBin, args...)
}

// PipList lista los paquetes instalados dentro de sandbox/.venv.
func PipList(ctx context.Context, safeRoot string) EnvResult {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	info := PythonStatus(root)
	if !info.HasVenv {
		return EnvResult{ExitCode: -1, Err: errors.New("no existe sandbox/.venv todavía")}
	}
	return runEnvCmd(ctx, root, 30*time.Second, info.PythonBin, "-m", "pip", "list")
}

// PipFreezeSave guarda pip freeze en sandbox/requirements.txt.
func PipFreezeSave(ctx context.Context, safeRoot string) (EnvResult, string) {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}, ""
	}
	info := PythonStatus(root)
	if !info.HasVenv {
		return EnvResult{ExitCode: -1, Err: errors.New("no existe sandbox/.venv todavía")}, ""
	}
	res := runEnvCmd(ctx, root, 30*time.Second, info.PythonBin, "-m", "pip", "freeze")
	if res.ExitCode != 0 || res.Err != nil {
		return res, ""
	}
	reqPath := filepath.Join(root, "requirements.txt")
	if wErr := os.WriteFile(reqPath, []byte(res.Output+"\n"), 0o644); wErr != nil {
		res.Err = wErr
		res.ExitCode = -1
		return res, ""
	}
	return res, reqPath
}

// GoModInit ejecuta go mod init <mod> dentro del sandbox.
func GoModInit(ctx context.Context, safeRoot, rawMod string) EnvResult {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	goBin := findFirst("go")
	if goBin == "" {
		return EnvResult{ExitCode: -1, Err: errors.New("no se encontró el binario go en el sistema")}
	}
	mod := strings.TrimSpace(rawMod)
	if mod == "" {
		mod = "sandbox"
	}
	mod, err = ValidateGoModule(mod)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	return runEnvCmd(ctx, root, 30*time.Second, goBin, "mod", "init", mod)
}

// GoGet descarga e instala una librería Go validada dentro de sandbox/go.mod.
func GoGet(ctx context.Context, safeRoot, rawPkg string) EnvResult {
	return GoGetWithOptions(ctx, safeRoot, rawPkg, GoEnvOptions{})
}

// GoGetWithOptions descarga e instala un módulo Go respetando GOPROXY/GOPRIVATE/GOINSECURE de .env.
func GoGetWithOptions(ctx context.Context, safeRoot, rawPkg string, opts GoEnvOptions) EnvResult {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	goBin := findFirst("go")
	if goBin == "" {
		return EnvResult{ExitCode: -1, Err: errors.New("no se encontró el binario go en el sistema")}
	}
	pkg, err := ValidateGoModule(rawPkg)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	extraEnv, err := buildGoEnvVars(opts)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	if !GoStatus(root).HasGoMod {
		return EnvResult{ExitCode: -1, Err: errors.New("no existe go.mod en el sandbox; ejecuta 'go mod init' primero")}
	}
	return runEnvCmdWithEnv(ctx, root, 120*time.Second, extraEnv, goBin, "get", pkg)
}

// GoSandboxCmd ejecuta un subcomando seguro de Go (tidy, vet, test, build) dentro del sandbox.
func GoSandboxCmd(ctx context.Context, safeRoot, sub string) EnvResult {
	return GoSandboxCmdWithOptions(ctx, safeRoot, sub, GoEnvOptions{})
}

// GoSandboxCmdWithOptions ejecuta tidy/vet/test/build aplicando las variables de repo Go de .env.
func GoSandboxCmdWithOptions(ctx context.Context, safeRoot, sub string, opts GoEnvOptions) EnvResult {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	goBin := findFirst("go")
	if goBin == "" {
		return EnvResult{ExitCode: -1, Err: errors.New("no se encontró el binario go en el sistema")}
	}
	extraEnv, err := buildGoEnvVars(opts)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	switch sub {
	case "tidy":
		return runEnvCmdWithEnv(ctx, root, 90*time.Second, extraEnv, goBin, "mod", "tidy")
	case "vet":
		return runEnvCmdWithEnv(ctx, root, 60*time.Second, extraEnv, goBin, "vet", "./...")
	case "test":
		return runEnvCmdWithEnv(ctx, root, 90*time.Second, extraEnv, goBin, "test", "./...")
	case "build":
		return runEnvCmdWithEnv(ctx, root, 90*time.Second, extraEnv, goBin, "build", "./...")
	default:
		return EnvResult{ExitCode: -1, Err: fmt.Errorf("subcomando Go no permitido: %q", sub)}
	}
}

// NpmInstall instala un paquete JS/TS validado dentro del directorio del sandbox (sin shell).
func NpmInstall(ctx context.Context, safeRoot, rawPkg string) EnvResult {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	npmBin := findFirst("npm")
	if npmBin == "" {
		return EnvResult{ExitCode: -1, Err: errors.New("no se encontró el binario npm en el sistema")}
	}
	pkg, err := ValidateNpmPackage(rawPkg)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	return runEnvCmd(ctx, root, 120*time.Second, npmBin, "install", "--no-audit", "--no-fund", pkg)
}
