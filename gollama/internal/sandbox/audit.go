package sandbox

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// AuditReport resume una revisión exhaustiva de la salida de ejecución o pruebas de un script.
type AuditReport struct {
	Script            string
	ExitCode          int
	PassedCount       int
	FailedCount       int
	SkippedCount      int
	TotalDetected     int
	FailedCases       []string
	ErrorLines        []string
	WarningLines      []string
	HasHiddenFailures bool
	AllNegativeOutput bool
	Unverified        bool
	SummaryLine       string
}

var (
	// pytest: "3 passed, 2 failed, 1 skipped in 0.14s"
	rePytestPassed  = regexp.MustCompile(`(?i)\b(\d+)\s+passed\b`)
	rePytestFailed  = regexp.MustCompile(`(?i)\b(\d+)\s+(?:failed|errors?)\b`)
	rePytestSkipped = regexp.MustCompile(`(?i)\b(\d+)\s+skipped\b`)
	rePytestCase    = regexp.MustCompile(`(?m)^(?:FAILED|ERROR)\s+(\S+.*)$`)

	// python unittest: "Ran 5 tests in 0.01s" / "FAILED (failures=2, errors=1)"
	reUnittestRan  = regexp.MustCompile(`(?i)Ran\s+(\d+)\s+tests?\s+in\b`)
	reUnittestFail = regexp.MustCompile(`(?i)failures=(\d+)`)
	reUnittestErr  = regexp.MustCompile(`(?i)errors=(\d+)`)
	reUnittestSkip = regexp.MustCompile(`(?i)skipped=(\d+)`)
	reUnittestCase = regexp.MustCompile(`(?m)^(?:FAIL|ERROR):\s+(.+)$`)

	// go test: "--- PASS: TestFoo (0.00s)" / "--- FAIL: TestBar (0.01s)"
	reGoPassCase = regexp.MustCompile(`(?m)^---\s+PASS:\s+(\S+)`)
	reGoFailCase = regexp.MustCompile(`(?m)^---\s+FAIL:\s+(\S+)`)
	reGoSkipCase = regexp.MustCompile(`(?m)^---\s+SKIP:\s+(\S+)`)

	// Node / TAP / Jest / Vitest
	reNodeTests = regexp.MustCompile(`(?im)^[ℹi#]\s*tests\s+(\d+)`)
	reNodePass  = regexp.MustCompile(`(?im)^[ℹi#]\s*pass\s+(\d+)`)
	reNodeFail  = regexp.MustCompile(`(?im)^[ℹi#]\s*fail\s+(\d+)`)
	reNodeSkip  = regexp.MustCompile(`(?im)^[ℹi#]\s*skipped\s+(\d+)`)
	reTapNotOk  = regexp.MustCompile(`(?m)^not ok\s+\d+\s*-?\s*(.+)$`)
	reTapOk     = regexp.MustCompile(`(?m)^ok\s+\d+\s*-?\s*(.+)$`)
	reMarkFail  = regexp.MustCompile(`(?m)^[✖✗✕]\s+(.+)$`)
	reMarkPass  = regexp.MustCompile(`(?m)^[✔✓]\s+(.+)$`)

	// Marcadores explícitos por caso ([OK] / [PASS] / [FAIL] / [FALLO])
	reLabelPass = regexp.MustCompile(`(?m)^(?:\[OK\]|\[PASS\]|PASS:)\s+.+$`)
	reLabelFail = regexp.MustCompile(`(?m)^(?:\[FAIL\]|\[FALLO\]|FAIL:|FALLO:)\s+(.+)$`)

	// Indicadores booleanos de validación en salida ("Valido: False", "Valid: False", etc.)
	reNegFlag = regexp.MustCompile(`(?i)\b(?:v[aá]lido|valid|correcto|correct|aprobado|passed|ok|result(?:ado)?|[eé]xito)\s*[:=]\s*false\b`)
	rePosFlag = regexp.MustCompile(`(?i)\b(?:v[aá]lido|valid|correcto|correct|aprobado|passed|ok|result(?:ado)?|[eé]xito)\s*[:=]\s*true\b`)

	// Fallos genéricos (incluso si el script terminó con exit=0)
	reGenericFailLine = regexp.MustCompile(`(?i)\b(traceback \(most recent call last\)|assertionerror|modulenotfounderror|importerror|syntaxerror|typeerror|referenceerror|panic:|fatal error:|fall[oó]\b|failed\b|error:\s+\S+)`)
	reExplicitFalseOK = regexp.MustCompile(`(?i)\b(0\s+failed|0\s+fallos|sin\s+errores|no\s+errors|errors=0|failures=0)\b`)
)

// HasFailures indica si el script falló por código de salida != 0 o por fallos ocultos en la salida.
func (r AuditReport) HasFailures() bool {
	return r.ExitCode != 0 || r.FailedCount > 0 || len(r.FailedCases) > 0 || r.HasHiddenFailures
}

// IsProven indica que terminó con exit=0, sin fallos y CON al menos una prueba/assert real aprobada (ok > 0).
func (r AuditReport) IsProven() bool {
	return r.ExitCode == 0 && !r.HasFailures() && !r.Unverified && r.PassedCount > 0
}

// AnalyzeOutput inspecciona exhaustivamente la salida de un script/prueba para contar casos
// aprobados y fallados y listar cada caso fallido (detecta fallos aunque exit == 0).
func AnalyzeOutput(script string, exitCode int, output, errText string) AuditReport {
	combined := strings.TrimSpace(output)
	if strings.TrimSpace(errText) != "" && !strings.Contains(combined, errText) {
		if combined != "" {
			combined += "\n"
		}
		combined += strings.TrimSpace(errText)
	}
	rep := AuditReport{
		Script:   script,
		ExitCode: exitCode,
	}

	seenFailed := make(map[string]bool)
	addFailedCase := func(s string) {
		t := strings.TrimSpace(s)
		if t == "" || seenFailed[t] {
			return
		}
		seenFailed[t] = true
		rep.FailedCases = append(rep.FailedCases, t)
	}

	// 1. pytest / unittest
	if m := rePytestPassed.FindAllStringSubmatch(combined, -1); len(m) > 0 {
		rep.PassedCount = maxInt(rep.PassedCount, atoiSafe(m[len(m)-1][1]))
	}
	if m := rePytestFailed.FindAllStringSubmatch(combined, -1); len(m) > 0 {
		rep.FailedCount = maxInt(rep.FailedCount, atoiSafe(m[len(m)-1][1]))
	}
	if m := rePytestSkipped.FindAllStringSubmatch(combined, -1); len(m) > 0 {
		rep.SkippedCount = maxInt(rep.SkippedCount, atoiSafe(m[len(m)-1][1]))
	}
	for _, m := range rePytestCase.FindAllStringSubmatch(combined, -1) {
		addFailedCase(m[1])
	}

	if m := reUnittestRan.FindStringSubmatch(combined); len(m) >= 2 {
		ran := atoiSafe(m[1])
		f := 0
		e := 0
		sk := 0
		if fm := reUnittestFail.FindStringSubmatch(combined); len(fm) >= 2 {
			f = atoiSafe(fm[1])
		}
		if em := reUnittestErr.FindStringSubmatch(combined); len(em) >= 2 {
			e = atoiSafe(em[1])
		}
		if sm := reUnittestSkip.FindStringSubmatch(combined); len(sm) >= 2 {
			sk = atoiSafe(sm[1])
		}
		if f+e > rep.FailedCount {
			rep.FailedCount = f + e
		}
		if sk > rep.SkippedCount {
			rep.SkippedCount = sk
		}
		if ran-(f+e+sk) > rep.PassedCount {
			rep.PassedCount = maxInt(0, ran-(f+e+sk))
		}
		rep.TotalDetected = maxInt(rep.TotalDetected, ran)
	}
	for _, m := range reUnittestCase.FindAllStringSubmatch(combined, -1) {
		addFailedCase(m[1])
	}

	// 2. go test
	goPass := len(reGoPassCase.FindAllStringSubmatch(combined, -1))
	goSkip := len(reGoSkipCase.FindAllStringSubmatch(combined, -1))
	goFailMatches := reGoFailCase.FindAllStringSubmatch(combined, -1)
	if goPass > rep.PassedCount {
		rep.PassedCount = goPass
	}
	if goSkip > rep.SkippedCount {
		rep.SkippedCount = goSkip
	}
	for _, m := range goFailMatches {
		addFailedCase(m[1])
	}
	if len(goFailMatches) > rep.FailedCount {
		rep.FailedCount = len(goFailMatches)
	}

	// 3. Node / TAP / Jest / Vitest
	if m := reNodeTests.FindStringSubmatch(combined); len(m) >= 2 {
		rep.TotalDetected = maxInt(rep.TotalDetected, atoiSafe(m[1]))
	}
	if m := reNodePass.FindStringSubmatch(combined); len(m) >= 2 {
		rep.PassedCount = maxInt(rep.PassedCount, atoiSafe(m[1]))
	}
	if m := reNodeFail.FindStringSubmatch(combined); len(m) >= 2 {
		rep.FailedCount = maxInt(rep.FailedCount, atoiSafe(m[1]))
	}
	if m := reNodeSkip.FindStringSubmatch(combined); len(m) >= 2 {
		rep.SkippedCount = maxInt(rep.SkippedCount, atoiSafe(m[1]))
	}
	tapOk := len(reTapOk.FindAllStringSubmatch(combined, -1))
	if tapOk > rep.PassedCount {
		rep.PassedCount = tapOk
	}
	for _, m := range reTapNotOk.FindAllStringSubmatch(combined, -1) {
		addFailedCase(m[1])
	}
	markPass := len(reMarkPass.FindAllStringSubmatch(combined, -1))
	if markPass > rep.PassedCount {
		rep.PassedCount = markPass
	}
	for _, m := range reMarkFail.FindAllStringSubmatch(combined, -1) {
		addFailedCase(m[1])
	}
	labelPass := len(reLabelPass.FindAllStringSubmatch(combined, -1))
	if labelPass > rep.PassedCount {
		rep.PassedCount = labelPass
	}
	for _, m := range reLabelFail.FindAllStringSubmatch(combined, -1) {
		addFailedCase(m[1])
	}

	if len(rep.FailedCases) > rep.FailedCount {
		rep.FailedCount = len(rep.FailedCases)
	}
	sumCases := rep.PassedCount + rep.FailedCount + rep.SkippedCount
	if sumCases > rep.TotalDetected {
		rep.TotalDetected = sumCases
	}

	// 4. Líneas de error reales y banderas booleanas sospechosas (incluso si exit == 0)
	seenErr := make(map[string]bool)
	seenWarn := make(map[string]bool)
	positiveFlags := 0
	for _, rawLine := range strings.Split(combined, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if rePosFlag.MatchString(line) {
			positiveFlags++
		}
		if reNegFlag.MatchString(line) {
			w := line
			if len(w) > 220 {
				w = w[:220] + "…"
			}
			if !seenWarn[w] {
				seenWarn[w] = true
				rep.WarningLines = append(rep.WarningLines, w)
			}
		}
		if reExplicitFalseOK.MatchString(line) && !strings.Contains(strings.ToLower(line), "traceback") {
			continue
		}
		if reGenericFailLine.MatchString(line) {
			if len(line) > 220 {
				line = line[:220] + "…"
			}
			if !seenErr[line] {
				seenErr[line] = true
				rep.ErrorLines = append(rep.ErrorLines, line)
				if len(rep.ErrorLines) >= 25 {
					break
				}
			}
		}
	}

	// Si imprimió resultados booleanos (ej. "Valido: False") y TODOS fueron False sin ningún True ni tests,
	// casi seguro hay un fallo lógico oculto en el código.
	if exitCode == 0 && len(rep.WarningLines) > 0 && positiveFlags == 0 && rep.PassedCount == 0 {
		rep.AllNegativeOutput = true
		rep.HasHiddenFailures = true
	}

	if exitCode == 0 && (rep.FailedCount > 0 || len(rep.FailedCases) > 0 || len(rep.ErrorLines) > 0) {
		rep.HasHiddenFailures = true
	}

	if exitCode == 0 && !rep.HasHiddenFailures && rep.PassedCount == 0 && rep.FailedCount == 0 {
		rep.Unverified = true
	}

	switch {
	case rep.TotalDetected > 0:
		rep.SummaryLine = fmt.Sprintf("Casos: %d OK · %d FALLOS · %d omitidos (total %d, exit=%d)",
			rep.PassedCount, rep.FailedCount, rep.SkippedCount, rep.TotalDetected, rep.ExitCode)
	case rep.AllNegativeOutput:
		rep.SummaryLine = fmt.Sprintf("FALLO OCULTO: exit=0 pero todas las validaciones devolvieron False (%d líneas, 0 True)", len(rep.WarningLines))
	case rep.HasHiddenFailures:
		rep.SummaryLine = fmt.Sprintf("AVISO: exit=0 pero se detectaron %d líneas de error/fallo", len(rep.ErrorLines))
	case rep.ExitCode != 0:
		rep.SummaryLine = fmt.Sprintf("Ejecución fallida (exit=%d, líneas de error: %d)", rep.ExitCode, len(rep.ErrorLines))
	case rep.Unverified:
		if len(rep.WarningLines) > 0 {
			rep.SummaryLine = fmt.Sprintf("SIN PRUEBAS (exit=0, ok=0, %d avisos False) — NO verificado", len(rep.WarningLines))
		} else {
			rep.SummaryLine = "SIN PRUEBAS (exit=0, ok=0) — no se detectaron asserts ni tests automáticos"
		}
	default:
		rep.SummaryLine = "OK (exit=0)"
	}
	return rep
}

// FormatAuditReport genera un informe completo sin recortar la lista de casos fallidos.
func FormatAuditReport(rep AuditReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "=== AUDITORÍA %s ===\n%s", rep.Script, rep.SummaryLine)
	if len(rep.FailedCases) > 0 {
		fmt.Fprintf(&b, "\nCasos que fallaron (%d):", len(rep.FailedCases))
		for i, c := range rep.FailedCases {
			fmt.Fprintf(&b, "\n  %d) %s", i+1, c)
		}
	}
	if len(rep.ErrorLines) > 0 {
		fmt.Fprintf(&b, "\nLíneas de error detectadas (%d):", len(rep.ErrorLines))
		for _, l := range rep.ErrorLines {
			fmt.Fprintf(&b, "\n  - %s", l)
		}
	}
	if len(rep.WarningLines) > 0 {
		fmt.Fprintf(&b, "\nValidaciones en False detectadas (%d):", len(rep.WarningLines))
		for _, l := range rep.WarningLines {
			fmt.Fprintf(&b, "\n  ! %s", l)
		}
	}
	if rep.Unverified {
		b.WriteString("\nNota: no puede marcarse como [PROBADO] sin asserts/tests reales que pasen (ok > 0).")
	}
	return b.String()
}

func atoiSafe(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
