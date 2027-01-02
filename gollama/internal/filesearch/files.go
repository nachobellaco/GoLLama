package filesearch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultReadMaxBytes limita los bytes leídos al abrir un archivo de texto para el LLM.
	DefaultReadMaxBytes = 256 * 1024
	// DefaultPromptMaxChars limita los caracteres incluidos en un prompt de lectura de archivo.
	DefaultPromptMaxChars = 12000
	// DefaultHashMaxBytes limita el hash rápido SHA-256 en inspecciones de archivos muy grandes.
	DefaultHashMaxBytes = 16 * 1024 * 1024
	// DefaultMaxListEntries limita las entradas devueltas por ListDirectory.
	DefaultMaxListEntries = 100
)

// FileInfo resume los metadatos, tipo (texto/binario), líneas y hash SHA-256 de un archivo local.
type FileInfo struct {
	Path          string
	Name          string
	Size          int64
	ModTime       time.Time
	IsDir         bool
	IsBinary      bool
	Lines         int
	SHA256        string
	TruncatedHash bool
}

// DirEntryInfo resume una entrada de un directorio fuera del sandbox.
type DirEntryInfo struct {
	Name    string
	IsDir   bool
	Size    int64
	ModTime time.Time
}

// ExpandHomePath expande un prefijo "~" al directorio personal del usuario.
func ExpandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// ParsePathAndInstruction separa la primera ruta (soporta comillas y espacios escapados)
// del resto del texto (orden o segunda ruta).
func ParsePathAndInstruction(input string) (string, string) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", ""
	}
	var pathBuf strings.Builder
	i := 0
	if s[0] == '"' || s[0] == '\'' {
		quote := s[0]
		i++
		for i < len(s) {
			if s[i] == quote {
				i++
				break
			}
			pathBuf.WriteByte(s[i])
			i++
		}
	} else {
		for i < len(s) {
			ch := s[i]
			if ch == '\\' && i+1 < len(s) && s[i+1] == ' ' {
				pathBuf.WriteByte(' ')
				i += 2
				continue
			}
			if ch == ' ' || ch == '\t' {
				break
			}
			pathBuf.WriteByte(ch)
			i++
		}
	}
	filePath := ExpandHomePath(strings.TrimSpace(pathBuf.String()))
	rest := strings.TrimSpace(s[i:])
	return filePath, rest
}

// ParseTwoPaths extrae dos rutas locales (admitiendo comillas y espacios escapados).
func ParseTwoPaths(input string) (string, string, error) {
	first, rest := ParsePathAndInstruction(input)
	if first == "" || rest == "" {
		return "", "", errors.New("se requieren dos rutas de archivo")
	}
	second, _ := ParsePathAndInstruction(rest)
	if second == "" {
		return "", "", errors.New("falta la segunda ruta de archivo")
	}
	return first, second, nil
}

// ReadTextFile lee un archivo de texto plano fuera del sandbox aplicando límites de tamaño,
// detección rápida de binarios y normalización de saltos de línea.
func ReadTextFile(rawPath string, maxChars int) (content string, totalRunes int, truncated bool, err error) {
	if strings.ContainsRune(rawPath, 0) {
		return "", 0, false, fmt.Errorf("ruta inválida")
	}
	cleanPath := filepath.Clean(ExpandHomePath(strings.TrimSpace(rawPath)))
	info, err := os.Stat(cleanPath)
	if err != nil {
		return "", 0, false, fmt.Errorf("no se pudo acceder a %q: %w", cleanPath, err)
	}
	if info.IsDir() {
		return "", 0, false, fmt.Errorf("la ruta %q es una carpeta, no un archivo", cleanPath)
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return "", 0, false, fmt.Errorf("no se pudo abrir %q: %w", cleanPath, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, DefaultReadMaxBytes))
	if err != nil {
		return "", 0, false, fmt.Errorf("error leyendo %q: %w", cleanPath, err)
	}
	if len(data) == 0 {
		return "", 0, false, fmt.Errorf("el archivo %q está vacío", cleanPath)
	}
	if isBinarySample(data) {
		return "", 0, false, fmt.Errorf("el archivo parece binario; solo se admiten archivos de texto plano")
	}
	text := strings.TrimSpace(normalizeNewlines(string(data)))
	if text == "" {
		return "", 0, false, fmt.Errorf("el archivo %q no contiene texto legible", cleanPath)
	}
	totalRunes = utf8.RuneCountInString(text)
	if info.Size() > DefaultReadMaxBytes {
		truncated = true
	}
	if maxChars > 0 && totalRunes > maxChars {
		runes := []rune(text)
		text = string(runes[:maxChars])
		truncated = true
	}
	return text, totalRunes, truncated, nil
}

// InspectFile obtiene metadatos, detección de binario, conteo de líneas (si es texto)
// y hash SHA-256 de un archivo local sin cargar archivos enormes en memoria.
func InspectFile(rawPath string) (FileInfo, error) {
	if strings.ContainsRune(rawPath, 0) {
		return FileInfo{}, errors.New("ruta inválida")
	}
	cleanPath := filepath.Clean(ExpandHomePath(strings.TrimSpace(rawPath)))
	st, err := os.Stat(cleanPath)
	if err != nil {
		return FileInfo{}, err
	}
	info := FileInfo{
		Path:    cleanPath,
		Name:    filepath.Base(cleanPath),
		Size:    st.Size(),
		ModTime: st.ModTime(),
		IsDir:   st.IsDir(),
	}
	if st.IsDir() {
		return info, nil
	}
	sum, isBin, lines, truncated, err := hashAndScanFile(cleanPath, DefaultHashMaxBytes)
	if err != nil {
		return info, err
	}
	info.SHA256 = sum
	info.IsBinary = isBin
	info.Lines = lines
	info.TruncatedHash = truncated
	return info, nil
}

// ListDirectory lista entradas de una carpeta local (carpetas primero, luego orden alfabético).
func ListDirectory(rawPath string, maxEntries int) ([]DirEntryInfo, bool, error) {
	if strings.ContainsRune(rawPath, 0) {
		return nil, false, errors.New("ruta inválida")
	}
	if maxEntries <= 0 {
		maxEntries = DefaultMaxListEntries
	}
	cleanPath := filepath.Clean(ExpandHomePath(strings.TrimSpace(rawPath)))
	entries, err := os.ReadDir(cleanPath)
	if err != nil {
		return nil, false, err
	}
	out := make([]DirEntryInfo, 0, len(entries))
	for _, e := range entries {
		var size int64
		var modTime time.Time
		if st, sErr := e.Info(); sErr == nil {
			size = st.Size()
			modTime = st.ModTime()
		}
		out = append(out, DirEntryInfo{
			Name:    e.Name(),
			IsDir:   e.IsDir(),
			Size:    size,
			ModTime: modTime,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	truncated := false
	if len(out) > maxEntries {
		out = out[:maxEntries]
		truncated = true
	}
	return out, truncated, nil
}

func isBinarySample(data []byte) bool {
	sample := data
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	return bytes.IndexByte(sample, 0) != -1
}

func normalizeNewlines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

func hashAndScanFile(cleanPath string, maxBytes int64) (hexSum string, isBin bool, lines int, truncated bool, err error) {
	f, err := os.Open(cleanPath)
	if err != nil {
		return "", false, 0, false, err
	}
	defer f.Close()

	h := sha256.New()
	var buf [32 * 1024]byte
	var total int64
	firstChunk := true
	var lastByte byte
	sawAny := false
	newlines := 0

	for {
		toRead := int64(len(buf))
		if maxBytes > 0 && total+toRead > maxBytes {
			toRead = maxBytes - total
		}
		if toRead <= 0 {
			truncated = true
			break
		}
		n, rErr := f.Read(buf[:toRead])
		if n > 0 {
			chunk := buf[:n]
			if firstChunk {
				isBin = isBinarySample(chunk)
				firstChunk = false
			}
			_, _ = h.Write(chunk)
			if !isBin {
				newlines += bytes.Count(chunk, []byte{'\n'})
			}
			lastByte = chunk[n-1]
			sawAny = true
			total += int64(n)
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return "", false, 0, false, rErr
		}
	}
	if !isBin && sawAny {
		lines = newlines
		if lastByte != '\n' {
			lines++
		}
	}
	return hex.EncodeToString(h.Sum(nil)), isBin, lines, truncated, nil
}
