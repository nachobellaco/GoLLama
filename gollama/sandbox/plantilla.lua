-- ============================================================================
-- PLANTILLA LUA AVANZADA PARA GOLLAMA (SANDBOX, TESTS Y PRODUCCIÓN)
-- ============================================================================
-- 1. Manejo seguro de errores con pcall / xpcall y debug.traceback.
-- 2. Sistema de pruebas unitarias con aserciones [OK] y [FAIL] auditables.
-- 3. Programación Orientada a Objetos (metatablas, __index y constructores).
-- 4. Manipulación robusta de strings, patrones (%d, %a, etc.) y tablas.
-- 5. Manejo seguro de archivos y persistencia sin fugas de descriptores.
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
