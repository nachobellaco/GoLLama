package filesearch

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultMaxDiffFileBytes limita el tamaño máximo por archivo para generar diff de texto en memoria.
	DefaultMaxDiffFileBytes = 512 * 1024
	// DefaultMaxDiffLines limita el núcleo de líneas sobre el que se calcula LCS exacto.
	DefaultMaxDiffLines = 1500
	// DefaultMaxDiffOutputLines limita el número de líneas formateadas en la salida unificada.
	DefaultMaxDiffOutputLines = 200
	// DefaultDiffContextLines define cuántas líneas de contexto se muestran alrededor de cada cambio.
	DefaultDiffContextLines = 3
)

// DiffOptions configura límites y contexto del comparador de archivos.
type DiffOptions struct {
	MaxFileBytes   int64
	MaxLines       int
	ContextLines   int
	MaxOutputLines int
}

// DefaultDiffOptions devuelve opciones seguras por defecto para comparar archivos locales.
func DefaultDiffOptions() DiffOptions {
	return DiffOptions{
		MaxFileBytes:   DefaultMaxDiffFileBytes,
		MaxLines:       DefaultMaxDiffLines,
		ContextLines:   DefaultDiffContextLines,
		MaxOutputLines: DefaultMaxDiffOutputLines,
	}
}

func normalizeDiffOptions(opts DiffOptions) DiffOptions {
	if opts.MaxFileBytes <= 0 {
		opts.MaxFileBytes = DefaultMaxDiffFileBytes
	}
	if opts.MaxLines <= 0 {
		opts.MaxLines = DefaultMaxDiffLines
	}
	if opts.ContextLines < 0 {
		opts.ContextLines = DefaultDiffContextLines
	}
	if opts.MaxOutputLines <= 0 {
		opts.MaxOutputLines = DefaultMaxDiffOutputLines
	}
	return opts
}

// DiffResult contiene el resumen y el diff unificado resultante de comparar dos archivos.
type DiffResult struct {
	PathA       string
	PathB       string
	Identical   bool
	Binary      bool
	HashA       string
	HashB       string
	SizeA       int64
	SizeB       int64
	TotalLinesA int
	TotalLinesB int
	Added       int
	Removed     int
	Truncated   bool
	Note        string
	Unified     string
}

type diffOp struct {
	kind  byte // ' ', '-', '+'
	lineA int  // 1-indexed (0 si '+')
	lineB int  // 1-indexed (0 si '-')
	text  string
}

// CompareFiles compara dos archivos locales fuera del sandbox.
// Primero verifica igualdad exacta por SHA-256 (rápido incluso en binarios/grandes),
// y para texto plano genera un diff unificado con LCS sobre el núcleo diferente.
func CompareFiles(rawA, rawB string, opts DiffOptions) (DiffResult, error) {
	opts = normalizeDiffOptions(opts)
	if strings.ContainsRune(rawA, 0) || strings.ContainsRune(rawB, 0) {
		return DiffResult{}, errors.New("ruta inválida")
	}
	pathA := filepath.Clean(ExpandHomePath(strings.TrimSpace(rawA)))
	pathB := filepath.Clean(ExpandHomePath(strings.TrimSpace(rawB)))

	stA, err := os.Stat(pathA)
	if err != nil {
		return DiffResult{}, fmt.Errorf("no se pudo acceder a %q: %w", pathA, err)
	}
	if stA.IsDir() {
		return DiffResult{}, fmt.Errorf("%q es una carpeta, no un archivo", pathA)
	}
	stB, err := os.Stat(pathB)
	if err != nil {
		return DiffResult{}, fmt.Errorf("no se pudo acceder a %q: %w", pathB, err)
	}
	if stB.IsDir() {
		return DiffResult{}, fmt.Errorf("%q es una carpeta, no un archivo", pathB)
	}

	hashA, binA, linesCntA, truncHashA, err := hashAndScanFile(pathA, DefaultHashMaxBytes)
	if err != nil {
		return DiffResult{}, fmt.Errorf("error leyendo %q: %w", pathA, err)
	}
	hashB, binB, linesCntB, truncHashB, err := hashAndScanFile(pathB, DefaultHashMaxBytes)
	if err != nil {
		return DiffResult{}, fmt.Errorf("error leyendo %q: %w", pathB, err)
	}

	res := DiffResult{
		PathA:       pathA,
		PathB:       pathB,
		Binary:      binA || binB,
		HashA:       hashA,
		HashB:       hashB,
		SizeA:       stA.Size(),
		SizeB:       stB.Size(),
		TotalLinesA: linesCntA,
		TotalLinesB: linesCntB,
	}

	if stA.Size() == stB.Size() && hashA == hashB && !truncHashA && !truncHashB {
		res.Identical = true
		res.Note = "Los archivos son idénticos (mismo tamaño y SHA-256)."
		return res, nil
	}
	if res.Binary {
		res.Note = "Uno o ambos archivos son binarios y difieren en contenido (comparados por tamaño y SHA-256)."
		return res, nil
	}
	if stA.Size() > opts.MaxFileBytes || stB.Size() > opts.MaxFileBytes {
		res.Note = fmt.Sprintf("Archivos distintos (uno supera %d KB; se omite diff línea a línea).", opts.MaxFileBytes/1024)
		return res, nil
	}

	dataA, err := readAllCapped(pathA, opts.MaxFileBytes)
	if err != nil {
		return DiffResult{}, err
	}
	dataB, err := readAllCapped(pathB, opts.MaxFileBytes)
	if err != nil {
		return DiffResult{}, err
	}

	linesA := splitNormalizedLines(string(dataA))
	linesB := splitNormalizedLines(string(dataB))
	res.TotalLinesA = len(linesA)
	res.TotalLinesB = len(linesB)

	ops, note := computeDiffOps(linesA, linesB, opts.MaxLines)
	if note != "" {
		res.Note = note
	}
	for _, op := range ops {
		switch op.kind {
		case '+':
			res.Added++
		case '-':
			res.Removed++
		}
	}
	if res.Added == 0 && res.Removed == 0 {
		res.Identical = true
		res.Note = "Sin diferencias de texto (posible diferencia solo en saltos de línea CRLF/LF)."
		return res, nil
	}

	unified, truncated := formatUnifiedDiff(pathA, pathB, ops, opts.ContextLines, opts.MaxOutputLines)
	res.Unified = unified
	res.Truncated = truncated
	return res, nil
}

func readAllCapped(cleanPath string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes+1))
}

func splitNormalizedLines(raw string) []string {
	if raw == "" {
		return nil
	}
	norm := normalizeNewlines(raw)
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return nil
	}
	return strings.Split(norm, "\n")
}

func computeDiffOps(a, b []string, maxCore int) ([]diffOp, string) {
	// Recortar prefijo y sufijo idénticos para acelerar drásticamente el LCS.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix &&
		a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	midA := a[prefix : len(a)-suffix]
	midB := b[prefix : len(b)-suffix]

	var ops []diffOp
	for i := 0; i < prefix; i++ {
		ops = append(ops, diffOp{kind: ' ', lineA: i + 1, lineB: i + 1, text: a[i]})
	}

	note := ""
	if len(midA) > maxCore || len(midB) > maxCore || len(midA)*len(midB) > maxCore*maxCore {
		note = fmt.Sprintf("Diferencia extensa (%d vs %d líneas modificadas); mostrando comparación posicional.", len(midA), len(midB))
		common := min(len(midA), len(midB))
		for i := 0; i < common; i++ {
			if midA[i] == midB[i] {
				ops = append(ops, diffOp{kind: ' ', lineA: prefix + i + 1, lineB: prefix + i + 1, text: midA[i]})
			} else {
				ops = append(ops, diffOp{kind: '-', lineA: prefix + i + 1, text: midA[i]})
				ops = append(ops, diffOp{kind: '+', lineB: prefix + i + 1, text: midB[i]})
			}
		}
		for i := common; i < len(midA); i++ {
			ops = append(ops, diffOp{kind: '-', lineA: prefix + i + 1, text: midA[i]})
		}
		for i := common; i < len(midB); i++ {
			ops = append(ops, diffOp{kind: '+', lineB: prefix + i + 1, text: midB[i]})
		}
	} else {
		ops = append(ops, lcsDiffOps(midA, midB, prefix+1, prefix+1)...)
	}

	for i := 0; i < suffix; i++ {
		ai := len(a) - suffix + i
		bi := len(b) - suffix + i
		ops = append(ops, diffOp{kind: ' ', lineA: ai + 1, lineB: bi + 1, text: a[ai]})
	}
	return ops, note
}

func lcsDiffOps(a, b []string, startA, startB int) []diffOp {
	m, n := len(a), len(b)
	if m == 0 && n == 0 {
		return nil
	}
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var ops []diffOp
	i, j := 0, 0
	for i < m && j < n {
		if a[i] == b[j] {
			ops = append(ops, diffOp{kind: ' ', lineA: startA + i, lineB: startB + j, text: a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			ops = append(ops, diffOp{kind: '-', lineA: startA + i, text: a[i]})
			i++
		} else {
			ops = append(ops, diffOp{kind: '+', lineB: startB + j, text: b[j]})
			j++
		}
	}
	for ; i < m; i++ {
		ops = append(ops, diffOp{kind: '-', lineA: startA + i, text: a[i]})
	}
	for ; j < n; j++ {
		ops = append(ops, diffOp{kind: '+', lineB: startB + j, text: b[j]})
	}
	return ops
}

func formatUnifiedDiff(pathA, pathB string, ops []diffOp, ctxLines, maxOut int) (string, bool) {
	// Identificar rangos de índices que contienen cambios + contexto.
	type hunkRange struct{ start, end int }
	var hunks []hunkRange
	for i, op := range ops {
		if op.kind == ' ' {
			continue
		}
		s := max(0, i-ctxLines)
		e := min(len(ops), i+ctxLines+1)
		if len(hunks) > 0 && s <= hunks[len(hunks)-1].end {
			if e > hunks[len(hunks)-1].end {
				hunks[len(hunks)-1].end = e
			}
		} else {
			hunks = append(hunks, hunkRange{start: s, end: e})
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", filepath.ToSlash(pathA), filepath.ToSlash(pathB))
	outLines := 2
	truncated := false

	for _, h := range hunks {
		if outLines >= maxOut {
			truncated = true
			break
		}
		firstA, firstB := 0, 0
		countA, countB := 0, 0
		for _, op := range ops[h.start:h.end] {
			if op.kind != '+' {
				if firstA == 0 {
					firstA = op.lineA
				}
				countA++
			}
			if op.kind != '-' {
				if firstB == 0 {
					firstB = op.lineB
				}
				countB++
			}
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", firstA, countA, firstB, countB)
		outLines++
		for _, op := range ops[h.start:h.end] {
			if outLines >= maxOut {
				truncated = true
				break
			}
			b.WriteByte(op.kind)
			b.WriteString(truncateOneLine(op.text, 180))
			b.WriteByte('\n')
			outLines++
		}
		if truncated {
			break
		}
	}
	if truncated {
		fmt.Fprintf(&b, "… (diff truncado a %d líneas)\n", maxOut)
	}
	return strings.TrimRight(b.String(), "\n"), truncated
}
