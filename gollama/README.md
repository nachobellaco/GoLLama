# GoLlama (Go 1.22 + llama.cpp)

Chat local en Go con **archivo `.env`**, **3 perfiles separados (`charla`, `programador`, `agente`)** y **memoria de errores con confirmación antes de guardar**.

## 1. Inicia llama-server

```bash
llama-server -m ./tu-modelo.gguf -c 4096 -ngl 35 --port 8080
```

## 2. Configura `.env`

Edita `gollama/.env` (o copia `.env.example` a `.env`) para ajustar URL, modelo, prompt del sistema, temperatura, `top_p`, `max_tokens` y `repeat_penalty` por cada perfil:

- **`charla`** (perfil por defecto y al restablecer)
- **`programador`** (código, temperatura baja)
- **`agente`** (pasos precisos y uso de memoria/herramientas)

## 3. Ejecuta GoLlama

```bash
# Nueva interfaz TUI ligera y portable (Linux y Windows, sin dependencias extra, ratón + F1-F10)
go run . -mode tui

# Consola clásica (CLI) - inicia en el perfil de .env (charla)
go run . -mode cli

# Forzar perfil o archivo .env distinto
go run . -mode tui -profile programador
go run . -mode cli -env otro-modelo.env

# Web (http://localhost:8081)
go run . -mode web
```

## Comandos en CLI

- `/ayuda` — menú completo con explicación y ejemplo de cada comando
- `/herramientas` — menú interactivo para activar o desactivar cada herramienta y ahorrar tokens (`on`/`off <1-4|nombre|todas>`)
- `/perfil` — ver ajustes del perfil activo y tokens de herramientas
- `/perfil charla` | `/perfil programador` | `/perfil agente` — cambiar modo
- `/recargar` — releer `.env` al instante sin reiniciar
- `/restablecer` — volver a los ajustes iniciales de **`charla`**
- `/buscar <consulta>` — buscar datos en internet y responder con las fuentes encontradas
- `/web <url> [pregunta]` — leer una página web específica y responder sobre su contenido
- `/memoria` — listar notas y errores guardados
- `/guardar <nota>` — guardar nota rápida pidiendo confirmación `[s/N]`
- `/guardar` — asistente paso a paso para guardar errores
- `/olvidar <id>` — eliminar una entrada
- `/archivo <ruta> [orden]` — leer un archivo local de texto y responder tu orden (alias: `/leer`, `/file`, `/resumir`, `/resume`)
- `/pegar` — modo multilínea para pegar o escribir textos largos (termina con `/fin`)
- `/modelos` (`on` | `off` | `embed on` | `embed off`) — interruptor y estado de los 2 modelos + `nomic-embed-text`
- `/sandbox <ruta>` (`on` | `off`) — activar ruta segura para ejecutar scripts con timeout y `sleep`
- `/plan <objetivo>` — organizar tareas en modo `agente` (`data/current_plan.json`)
- `/ejecutar` (`<script> [orden]` | `--pasos N`) — ejecutar el bucle controlado con pausa y confirmación de errores en memoria
- `/models` — listar modelos de `llama-server`
- `/reset` — limpiar historial de conversación actual
- `/salir` — salir

## Modo multi-modelo (2 modelos + `nomic-embed-text`)

```bash
# Puerto 8080: Modelo 1 (charla / agente / planificador)
llama-server -m ./modelo-general.gguf -c 4096 -ngl 35 --port 8080

# Puerto 8082: Modelo 2 (programador / scripts)
llama-server -m ./modelo-codigo.gguf -c 4096 -ngl 35 --port 8082

# Puerto 8083: Embeddings semánticos (apoya memoria en ambos modelos)
llama-server -m ./nomic-embed-text.gguf --embedding -c 2048 --port 8083
```

Luego en la CLI usa `/modelos on` (o `MULTI_MODEL_ENABLED=true` en `.env`), `/sandbox ./sandbox`, `/plan <tu objetivo>` y `/ejecutar`.

