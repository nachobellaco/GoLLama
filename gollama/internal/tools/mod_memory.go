package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/usuario/gollama/internal/core"
	"github.com/usuario/gollama/internal/llama"
)

type memoryModule struct{}

func (m *memoryModule) ID() string    { return "memoria" }
func (m *memoryModule) Title() string { return "Memoria de Notas y Errores" }
func (m *memoryModule) Group() string { return "MEMORIA DE NOTAS Y VERDAD (SQLite 5 MB)" }
func (m *memoryModule) Description() string {
	return "Consulta semántica y guardado confirmado de errores técnicos, notas, archivos, plantillas Lua e importaciones."
}

func (m *memoryModule) Commands() []core.CommandHelp {
	return []core.CommandHelp{
		{
			Group:   m.Group(),
			Syntax:  "/memoria",
			Example: "/memoria",
			Summary: "abre panel de notas y errores (F7)",
		},
		{
			Group:   m.Group(),
			Syntax:  "/guardar <nota|archivo|script|lua|importar>",
			Example: "/guardar lua",
			Summary: "guarda notas, archivos, plantilla Lua o importa JSON/TXT con confirmación",
		},
		{
			Group:   m.Group(),
			Syntax:  "/olvidar <id>",
			Example: "/olvidar err-17355",
			Summary: "elimina una regla o nota de memoria",
		},
	}
}

func (m *memoryModule) LLMTools() []llama.Tool {
	return llama.MemoryTools()
}

func (m *memoryModule) HandleCommand(_ context.Context, host core.UIHost, hub *core.Hub, prompt string) (bool, error) {
	if hub == nil || hub.Memory == nil {
		return false, nil
	}
	p := strings.TrimSpace(prompt)
	switch {
	case p == "/memoria":
		host.OpenPanel("memoria")
		return true, nil

	case strings.HasPrefix(p, "/olvidar "):
		id := strings.TrimSpace(strings.TrimPrefix(p, "/olvidar "))
		if hub.Memory.Delete(id) {
			host.LogEvent("MEMORY_DELETE", fmt.Sprintf("id=%s", id))
			host.Log("ok", fmt.Sprintf("Regla %s eliminada.", id))
		} else {
			host.Log("warn", fmt.Sprintf("No se encontró la regla %s.", id))
		}
		return true, nil

	case p == "/guardar":
		host.Log("system", "Uso en TUI:\n  /guardar <nota o regla>\n  /guardar archivo <ruta> (o /guardar script <nombre>)\n  /guardar lua (guarda plantilla Lua avanzada en memoria y sandbox)\n  /guardar importar <data/errors_memory.json>\n  (Pide confirmación antes de guardar en disco)")
		return true, nil

	case strings.HasPrefix(p, "/memoria importar ") || strings.HasPrefix(p, "/memoria import "):
		target := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(p, "/memoria importar "), "/memoria import "))
		m.runManualSave(host, hub, "importar "+target)
		return true, nil

	case strings.HasPrefix(p, "/guardar ") || strings.HasPrefix(p, "/guardar_archivo ") || strings.HasPrefix(p, "/guardar_script "):
		arg := p
		if strings.HasPrefix(arg, "/guardar ") {
			arg = strings.TrimSpace(strings.TrimPrefix(arg, "/guardar "))
		} else if strings.HasPrefix(arg, "/guardar_archivo ") {
			arg = "archivo " + strings.TrimSpace(strings.TrimPrefix(arg, "/guardar_archivo "))
		} else {
			arg = "script " + strings.TrimSpace(strings.TrimPrefix(arg, "/guardar_script "))
		}
		if arg == "" {
			host.Log("warn", "Uso: /guardar <nota> · /guardar archivo <ruta> · /guardar script <nombre> · /guardar lua")
			return true, nil
		}
		m.runManualSave(host, hub, arg)
		return true, nil
	}
	return false, nil
}

func (m *memoryModule) runManualSave(host core.UIHost, hub *core.Hub, rawArg string) {
	if !host.RunAsync("Confirmando nota...", func(workCtx context.Context) {
		handleManualNoteSave(workCtx, host, hub, rawArg)
	}) {
		host.Log("warn", "Espera a que termine la operación actual.")
	}
}

func resolvePotentialFilePath(hub *core.Hub, rawPath string) (string, bool) {
	raw := expandHomePath(strings.TrimSpace(rawPath))
	if raw == "" {
		return "", false
	}
	sandboxDir := "./sandbox"
	dataDir := "./data"
	if hub != nil && hub.Config != nil {
		if strings.TrimSpace(hub.Config.SandboxDir) != "" {
			sandboxDir = hub.Config.SandboxDir
		}
		if strings.TrimSpace(hub.Config.DataDir) != "" {
			dataDir = hub.Config.DataDir
		}
	}
	candidates := []string{
		raw,
		filepath.Join(sandboxDir, raw),
		filepath.Join("sandbox", raw),
		filepath.Join(dataDir, raw),
	}
	for _, c := range candidates {
		info, err := os.Stat(c)
		if err == nil && !info.IsDir() {
			return c, true
		}
	}
	return raw, false
}

func extractTitleFromCode(code, filename, ctxName string) string {
	lines := strings.Split(code, "\n")
	for i := 0; i < len(lines) && i < 15; i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		for _, prefix := range []string{"--", "//", "#", "/*", "*"} {
			if strings.HasPrefix(line, prefix) {
				clean := strings.TrimSpace(strings.TrimPrefix(line, prefix))
				clean = strings.Trim(clean, "-=*# ")
				if len(clean) >= 4 {
					if len(clean) > 80 {
						clean = clean[:77] + "..."
					}
					return clean
				}
			}
		}
	}
	return fmt.Sprintf("Script %s (%s)", filename, ctxName)
}

func handleManualNoteSave(ctx context.Context, host core.UIHost, hub *core.Hub, rawArg string) {
	arg := strings.TrimSpace(rawArg)
	sandboxDir := "./sandbox"
	dataDir := "./data"
	if hub != nil && hub.Config != nil {
		if strings.TrimSpace(hub.Config.SandboxDir) != "" {
			sandboxDir = hub.Config.SandboxDir
		}
		if strings.TrimSpace(hub.Config.DataDir) != "" {
			dataDir = hub.Config.DataDir
		}
	}

	// 1. Importación JSON (memoria) o TXT (Verdad)
	if strings.HasPrefix(arg, "importar ") || strings.HasPrefix(arg, "import ") {
		srcPath := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(arg, "importar "), "import "))
		if srcPath == "" {
			srcPath = filepath.Join(dataDir, "errors_memory.json")
		}
		resolved := expandHomePath(srcPath)
		if !filepath.IsAbs(resolved) {
			if _, err := os.Stat(resolved); err != nil {
				candidate := filepath.Join(dataDir, resolved)
				if _, errC := os.Stat(candidate); errC == nil {
					resolved = candidate
				}
			}
		}
		if strings.HasSuffix(strings.ToLower(resolved), ".json") {
			imp, upd, err := hub.Memory.ImportJSON(resolved)
			if err != nil {
				host.Log("error", fmt.Sprintf("Error importando JSON %s: %v", resolved, err))
			} else {
				host.Log("ok", fmt.Sprintf("Memoria actualizada desde %s: %d importadas, %d actualizadas.", filepath.Base(resolved), imp, upd))
			}
		} else if hub.Truth != nil {
			imp, upd, skip, err := hub.Truth.ImportFromText(resolved)
			if err != nil {
				host.Log("error", fmt.Sprintf("Error importando texto %s: %v", resolved, err))
			} else {
				host.RefreshPanel("verdad")
				host.Log("ok", fmt.Sprintf("Verdad actualizada desde %s: %d nuevas, %d actualizadas, %d omitidas.", filepath.Base(resolved), imp, upd, skip))
			}
		} else {
			host.Log("warn", "Formato no reconocido. Usa un archivo .json de memoria o .txt de Verdad.")
		}
		return
	}

	// 2. Plantilla Lua Avanzada (/guardar lua)
	lower := strings.ToLower(arg)
	if lower == "lua" || lower == "plantilla lua" || lower == "plantilla" || lower == "template lua" {
		targetFile := filepath.Join(sandboxDir, "plantilla.lua")
		_ = os.MkdirAll(sandboxDir, 0o755)
		_ = os.WriteFile(targetFile, []byte(advancedLuaTemplate), 0o644)

		title := "PLANTILLA LUA AVANZADA: Manejo Seguro con pcall, Asserts [OK]/[FAIL] y Patrones"
		preview := fmt.Sprintf("Plantilla Lua Avanzada para sandbox y pruebas automáticas.\nArchivo generado: %s\n\nVista previa:\n%s",
			targetFile, previewSnippet(advancedLuaTemplate, 180))
		if host.Confirm(ctx, "Guardar plantilla Lua en memoria", preview, "S: Guardar", "N: Cancelar") {
			tags := []string{"lua", "plantilla", "sandbox", "pcall", "assert", "avanzado"}
			saved, err := hub.Memory.Save("lua", title, advancedLuaTemplate, tags)
			if err != nil {
				host.Log("error", fmt.Sprintf("Error guardando plantilla Lua: %v", err))
				return
			}
			host.LogEvent("MEMORY_SAVE", fmt.Sprintf("lua_template id=%s", saved.ID))
			host.Log("ok", fmt.Sprintf("Plantilla Lua guardada en memoria (%s) y disponible en %s.", saved.ID, targetFile))
		} else {
			host.Log("system", fmt.Sprintf("Guardado cancelado. El archivo sigue listo en %s.", targetFile))
		}
		return
	}

	// 3. Archivo o script en disco
	isExplicitFile := false
	filePath := arg
	for _, pfx := range []string{"archivo ", "file ", "script ", "sandbox "} {
		if strings.HasPrefix(arg, pfx) {
			filePath = strings.TrimSpace(strings.TrimPrefix(arg, pfx))
			isExplicitFile = true
			break
		}
	}

	cleanPath, isFileFound := resolvePotentialFilePath(hub, filePath)
	if isExplicitFile || isFileFound {
		if !isFileFound {
			host.Log("error", fmt.Sprintf("No se encontró el archivo: %s", filePath))
			return
		}
		content, _, _, err := readLocalTextFile(cleanPath, maxToolFileReadBytes)
		if err != nil {
			host.Log("error", fmt.Sprintf("No se pudo leer %s: %v", cleanPath, err))
			return
		}
		baseName := filepath.Base(cleanPath)
		ext := strings.ToLower(filepath.Ext(cleanPath))
		ctxName := strings.TrimPrefix(ext, ".")
		if ctxName == "" {
			ctxName = "archivo"
		}
		title := extractTitleFromCode(content, baseName, ctxName)
		preview := fmt.Sprintf("Guardar archivo %s en memoria:\nContexto: %s\nBytes: %d\n\nVista previa:\n%s",
			baseName, ctxName, len(content), previewSnippet(content, 180))
		if host.Confirm(ctx, fmt.Sprintf("Guardar %s en memoria", baseName), preview, "S: Guardar", "N: Cancelar") {
			tags := []string{ctxName, "archivo", baseName, "plantilla"}
			saved, err := hub.Memory.Save(ctxName, title, content, tags)
			if err != nil {
				host.Log("error", fmt.Sprintf("Error guardando archivo: %v", err))
				return
			}
			host.LogEvent("MEMORY_SAVE", fmt.Sprintf("file id=%s file=%s", saved.ID, baseName))
			host.Log("ok", fmt.Sprintf("Archivo guardado en memoria (%s): %s (%d bytes).", saved.ID, baseName, len(content)))
		} else {
			host.Log("system", "Guardado cancelado.")
		}
		return
	}

	// 4. Nota de texto plano
	if host.Confirm(ctx, "Guardar nota en memoria", arg, "S: Guardar", "N: Cancelar") {
		saved, err := hub.Memory.Save("nota", arg, arg, []string{"nota"})
		if err != nil {
			host.Log("error", fmt.Sprintf("Error guardando nota: %v", err))
			return
		}
		host.LogEvent("MEMORY_SAVE", fmt.Sprintf("nota id=%s", saved.ID))
		host.Log("ok", fmt.Sprintf("Guardado en memoria (%s).", saved.ID))
	} else {
		host.Log("system", "Guardado cancelado.")
	}
}

type saveErrorArgs struct {
	Context  string   `json:"contexto"`
	Error    string   `json:"error"`
	Solution string   `json:"solucion"`
	Tags     []string `json:"etiquetas"`
}

type searchErrorArgs struct {
	Query string `json:"consulta"`
}

func (m *memoryModule) ExecuteToolCall(ctx context.Context, host core.UIHost, hub *core.Hub, call llama.ToolCall) (bool, string, error) {
	if hub == nil || hub.Memory == nil {
		return false, "", nil
	}
	switch call.Function.Name {
	case "buscar_errores":
		var args searchErrorArgs
		_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
		found := hub.Memory.SearchSemantic(ctx, hub.Embedder(), args.Query, 5)
		raw, _ := json.Marshal(found)
		out := string(raw)
		host.Log("system", fmt.Sprintf("[herramienta buscar_errores: %q · %d res.]", args.Query, len(found)))
		return true, out, nil

	case "guardar_error":
		var args saveErrorArgs
		if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
			return true, "Argumentos inválidos para guardar_error.", nil
		}
		summary := args.Solution
		if args.Context != "nota" && args.Error != args.Solution {
			summary = fmt.Sprintf("%s -> %s", truncateOneLine(args.Error, 90), truncateOneLine(args.Solution, 120))
		}
		var output string
		if host.Confirm(ctx, "Guardar en memoria", summary, "S: Guardar", "N: Cancelar") {
			saved, err := hub.Memory.Save(args.Context, args.Error, args.Solution, args.Tags)
			if err != nil {
				output = fmt.Sprintf("No se pudo guardar: %v", err)
			} else {
				host.LogEvent("MEMORY_SAVE", fmt.Sprintf("tool=guardar_error id=%s", saved.ID))
				host.Log("ok", fmt.Sprintf("Guardado en memoria (%s).", saved.ID))
				output = fmt.Sprintf("Guardado confirmado por el usuario con ID %s.", saved.ID)
			}
		} else {
			host.Log("system", "Guardado cancelado.")
			output = "El usuario canceló el guardado en memoria."
		}
		host.Log("system", "[herramienta guardar_error]")
		return true, output, nil
	}
	return false, "", nil
}

const advancedLuaTemplate = `-- ============================================================================
-- PLANTILLA LUA AVANZADA PARA GOLLAMA (SANDBOX, TESTS Y PRODUCCIÓN)
-- ============================================================================
-- Incluye:
--   1. Mini-framework de pruebas con conteo [OK] / [FAIL]
--   2. Ejecución protegida con pcall / xpcall y traceback
--   3. Clase / objeto base con metatablas (POO en Lua)
--   4. Utilidades de strings y patrones
--   5. Suite de pruebas automáticas ejecutable
-- ============================================================================

local M = {}

-- ----------------------------------------------------------------------------
-- 1. Mini-Framework de Pruebas Unitarias y Aserciones
-- ----------------------------------------------------------------------------
local TestRunner = {
    passed = 0,
    failed = 0,
    cases = {}
}

function TestRunner:assert(cond, desc)
    if cond then
        self.passed = self.passed + 1
        print(string.format("[OK] %s", desc))
        table.insert(self.cases, { status = "OK", desc = desc })
        return true
    else
        self.failed = self.failed + 1
        print(string.format("[FAIL] %s", desc))
        table.insert(self.cases, { status = "FAIL", desc = desc })
        return false
    end
end

function TestRunner:assertEqual(actual, expected, desc)
    local ok = (actual == expected)
    local fullDesc = string.format("%s (esperado: %s, obtenido: %s)", desc, tostring(expected), tostring(actual))
    return self:assert(ok, fullDesc)
end

function TestRunner:summary()
    local total = self.passed + self.failed
    print(string.format("\nCasos: %d OK · %d FALLOS · 0 omitidos (total %d, exit=%d)",
        self.passed, self.failed, total, (self.failed == 0 and 0 or 1)))
    return self.failed == 0
end

-- ----------------------------------------------------------------------------
-- 2. Ejecución Protegida contra Errores (pcall / xpcall)
-- ----------------------------------------------------------------------------
function M.safeCall(fn, ...)
    local args = { ... }
    local status, result = xpcall(function()
        return fn(table.unpack(args))
    end, function(err)
        return debug.traceback(tostring(err), 2)
    end)
    return status, result
end

-- ----------------------------------------------------------------------------
-- 3. Clase / Objeto Base con Metatablas (POO en Lua)
-- ----------------------------------------------------------------------------
local Entidad = {}
Entidad.__index = Entidad

function Entidad:new(id, nombre, atributos)
    local self = setmetatable({}, Entidad)
    self.id = id or "sin-id"
    self.nombre = nombre or "anónimo"
    self.atributos = atributos or {}
    self.activo = true
    return self
end

function Entidad:actualizarAtributo(clave, valor)
    if type(clave) ~= "string" or clave == "" then
        error("La clave de atributo debe ser una cadena no vacía")
    end
    self.atributos[clave] = valor
    return true
end

function Entidad:obtener(clave, default)
    local v = self.atributos[clave]
    if v == nil then return default end
    return v
end

M.Entidad = Entidad

-- ----------------------------------------------------------------------------
-- 4. Utilidades de Strings y Patrones Lua
-- ----------------------------------------------------------------------------
function M.extraerNumeros(texto)
    local nums = {}
    for num in string.gmatch(texto, "%d+") do
        table.insert(nums, tonumber(num))
    end
    return nums
end

function M.limpiarEspacios(texto)
    return (string.gsub(texto, "^%s*(.-)%s*$", "%1"))
end

-- ----------------------------------------------------------------------------
-- 5. Suite de Pruebas Automáticas Ejecutable
-- ----------------------------------------------------------------------------
function M.ejecutarPruebas()
    print("=== INICIANDO PRUEBAS LUA (AUDITORÍA GOLLAMA) ===")
    
    -- Caso 1: Creación de Entidad y lectura de atributos
    local e = Entidad:new("ent-01", "Servidor Web", { puerto = 8080 })
    TestRunner:assertEqual(e.nombre, "Servidor Web", "Nombre de entidad correcto")
    TestRunner:assertEqual(e:obtener("puerto"), 8080, "Atributo numérico recuperado")
    
    -- Caso 2: Manejo de errores protegidos con pcall
    local okError, _ = M.safeCall(function()
        e:actualizarAtributo("", 123)
    end)
    TestRunner:assert(not okError, "Error controlado ante clave de atributo vacía")
    
    -- Caso 3: Patrones y extracción de números
    local lista = M.extraerNumeros("puerto 8080 y 8082 activos")
    TestRunner:assertEqual(#lista, 2, "Extracción de 2 números mediante patrones")
    TestRunner:assertEqual(lista[1], 8080, "Primer número extraído es 8080")
    
    -- Caso 4: Limpieza de espacios
    local limpio = M.limpiarEspacios("   hola mundo   ")
    TestRunner:assertEqual(limpio, "hola mundo", "Trim de espacios en string")
    
    return TestRunner:summary()
end

-- Ejecutar automáticamente si se invoca como script principal
if arg and arg[0] then
    local exito = M.ejecutarPruebas()
    if not exito then
        os.exit(1)
    end
end

return M
`
