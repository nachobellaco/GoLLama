package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var (
	rePyPkgName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-\[\]=<>!~]*$`)
	reGoModPath    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-/@]*$`)
	rePyMissingMod = regexp.MustCompile(`ModuleNotFoundError:\s*No module named\s*['"]([A-Za-z0-9_.-]+)['"]`)
	reGoMissingPkg = regexp.MustCompile(`no required module provides package\s+([A-Za-z0-9._\-/]+)`)
	reGoFindErr    = regexp.MustCompile(`cannot find package\s+"([^"]+)"`)
)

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
	pkg := strings.TrimSpace(raw)
	if pkg == "" || strings.HasPrefix(pkg, "-") || !rePyPkgName.MatchString(pkg) {
		return "", fmt.Errorf("nombre de paquete Python inválido: %q (ejemplo: requests o numpy==1.26.4)", raw)
	}
	return pkg, nil
}

// ValidateGoModule verifica que la ruta de módulo/paquete Go sea segura (sin flags ni shell).
func ValidateGoModule(raw string) (string, error) {
	mod := strings.TrimSpace(raw)
	if mod == "" || strings.HasPrefix(mod, "-") || !reGoModPath.MatchString(mod) {
		return "", fmt.Errorf("módulo Go inválido: %q (ejemplo: github.com/fatih/color)", raw)
	}
	return mod, nil
}

// DetectMissingDependency intenta detectar un módulo faltante en la salida de error de Python o Go.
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
	return "", ""
}

func runEnvCmd(ctx context.Context, dir string, timeout time.Duration, bin string, args ...string) EnvResult {
	start := time.Now()
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	rCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(rCtx, bin, args...)
	cmd.Dir = dir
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

// PipInstall instala un paquete validado dentro de sandbox/.venv (si no existe, pide crearlo primero).
func PipInstall(ctx context.Context, safeRoot, rawPkg string) EnvResult {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	pkg, err := ValidatePyPackage(rawPkg)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	info := PythonStatus(root)
	if !info.HasVenv {
		return EnvResult{ExitCode: -1, Err: errors.New("no existe sandbox/.venv todavía; crea el entorno primero")}
	}
	return runEnvCmd(ctx, root, 120*time.Second, info.PythonBin, "-m", "pip", "install", pkg)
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
	if !GoStatus(root).HasGoMod {
		return EnvResult{ExitCode: -1, Err: errors.New("no existe go.mod en el sandbox; ejecuta 'go mod init' primero")}
	}
	return runEnvCmd(ctx, root, 120*time.Second, goBin, "get", pkg)
}

// GoSandboxCmd ejecuta un subcomando seguro de Go (tidy, vet, test, build) dentro del sandbox.
func GoSandboxCmd(ctx context.Context, safeRoot, sub string) EnvResult {
	root, err := ResolveSafeRoot(safeRoot)
	if err != nil {
		return EnvResult{ExitCode: -1, Err: err}
	}
	goBin := findFirst("go")
	if goBin == "" {
		return EnvResult{ExitCode: -1, Err: errors.New("no se encontró el binario go en el sistema")}
	}
	switch sub {
	case "tidy":
		return runEnvCmd(ctx, root, 90*time.Second, goBin, "mod", "tidy")
	case "vet":
		return runEnvCmd(ctx, root, 60*time.Second, goBin, "vet", "./...")
	case "test":
		return runEnvCmd(ctx, root, 90*time.Second, goBin, "test", "./...")
	case "build":
		return runEnvCmd(ctx, root, 90*time.Second, goBin, "build", "./...")
	default:
		return EnvResult{ExitCode: -1, Err: fmt.Errorf("subcomando Go no permitido: %q", sub)}
	}
}
