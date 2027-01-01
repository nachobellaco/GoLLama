# GoLlama TUI (Go 1.22 + llama.cpp)

Asistente local ligero y portable para **Linux y Windows** con interfaz **TUI** en Go puro (cero dependencias externas, soporte completo de ratón, barra de botones clicables y atajos `F1`–`F10`).

## 1. Inicia `llama-server`

```bash
# Modelo 1 (charla / agente / planificador)
llama-server -m ./modelo-general.gguf -c 4096 -ngl 35 --port 8080

# Opcional — Modelo 2 (programador / revisión y mejora de código)
llama-server -m ./modelo-codigo.gguf -c 4096 -ngl 35 --port 8082

# Opcional — Modelo 3 (embeddings semánticos para memoria; no consume CTX de chat)
llama-server -m ./nomic-embed-text.gguf --embedding -c 2048 --port 8083
```

## 2. Ejecuta GoLlama

```bash
go run .

# O forzar perfil / archivo .env distinto
go run . -profile programador
go run . -env otro-modelo.env
```

Compilar binario único portable:

```bash
make build
./bin/gollama
```

## Funciones principales

- **Contadores de contexto independientes (`M1` y `M2`):** cada modelo LLM muestra su propio presupuesto real (detectado vía `/props`, ej. `4096`), sin mezclar `nomic-embed-text` (mostrado solo como estado `E:OK/OFF`).
- **Compactación de contexto (`Compactar` / `/compactar`):** resume turnos antiguos al acercarse al límite (o automáticamente si activas `Auto-compactar` en Ajustes).
- **Sesiones guardadas (`Sesiones` / `/sesiones`):** guarda, lista y reanuda conversaciones en `data/sessions/`.
- **Sandbox con explorador, revisión, mejora, `diff` y `.bak` (`F4 Sandbox` / `/sandbox ver`):** lista scripts, permite ejecutarlos, revisarlos, mejorarlos mostrando qué líneas cambian antes de confirmar y deshacer el último cambio con un clic.
- **Acciones rápidas y Ajustes en vivo (`Ajustes` / `/ajustes`):** cambia temperatura, `max_tokens`, `CTX`, timeout y `Auto-compactar` sin editar `.env`, además de prompts rápidos con un clic.
- **Interruptor de los 3 modelos (`F2 3M` / `/modelos`):** interruptor maestro `[1]`, switches individuales `[2]`/`[3]` y respaldo automático al Modelo 1 si el secundario cae.
- **Log de eventos y exportación (`Log`, `Exportar`):** registro persistente en `data/events.log` y exportación con un clic a `data/exports/chat-FECHA.txt` (`ultimo_chat.txt` + copia al portapapeles UTF-8).
- **Auditoría y plan exhaustivo (`/auditar <script>`, `/plan exhaustivo <objetivo>`):** cuenta casos `OK / FALLOS / omitidos` (`pytest`, `unittest`, `go test`, Node/TAP) y lista cada fallo exacto incluso si el script termina con `exit=0`.
- **Memoria de Verdad (`Verdad` / `/verdad`, `data/verdad/verdad_001.db`):** volúmenes **SQLite de 5 MB** con rotación automática (y respaldo `.json` si no tienes `sqlite3`), accesible por los 3 roles (`charla`, `programador`, `agente`). Guarda **éxitos, fallos y fallos ocultos corregidos** (estos últimos se guardan automáticamente), distingue **`[PROBADO]`** de **`[OPINIÓN MODELO]`** (los modelos nunca pueden marcar algo como probado), detecta **duplicados y contradicciones** antes de guardar (`Reemplazar` / `Actualizar` / `Guardar ambas` / `Cancelar`), registra **historia de ediciones con `[Restaurar]`**, permite **votos `+Sirvió` / `-Mal`**, **filtros por rol, fecha y tipo**, **contador de notas sin leer** en el botón `Verdad (N)`, **barra de estado inferior** con espacio y notas restantes antes de rotar, y **exportación/importación en `.txt`**.
- **Memoria de notas y scripts (`F7 Memoria` / `/guardar`):** guarda notas confirmadas (`/guardar <nota>`), scripts completos (`/guardar archivo <ruta>`, `/guardar script <nombre>`), plantilla avanzada de Lua (`/guardar lua`), importación directa (`/guardar importar <archivo.json>`) y protección de pegado multilínea en terminal (bracketed paste).
- **Conocimiento web estructurado (`/web`):** indexa secciones/temas y bloques de código exactos de cualquier URL (`/web <url|#>`), permite listar temas (`/web temas` o preguntando *"dime los temas que aborda"*), mostrar los códigos encontrados (`/web ejemplos`) y guardar cualquier ejemplo oficial en `./sandbox/` y memoria citando su fuente (`/web guardar <#> [archivo]`).

