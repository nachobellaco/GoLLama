# GoLlama (Go 1.22 + llama.cpp)

Chat local en Go con **memoria de errores y confirmación obligatoria antes de guardar**.

## 1. Inicia llama-server

```bash
llama-server -m ./tu-modelo.gguf -c 4096 -ngl 35 --port 8080
```

## 2. Ejecuta GoLlama

```bash
# Consola (CLI)
go run . -mode cli

# Web (http://localhost:8081)
go run . -mode web

# Ambos
go run . -mode both
```

## Memoria de errores con confirmación

Los recuerdos se guardan en `data/errors_memory.json` y se inyectan automáticamente en el prompt del sistema antes de cada pregunta. Nada se guarda sin tu confirmación:

- **Consola (`-mode cli`):** cuando el modelo pide `guardar_error` (o usas `/guardar`), Go te muestra el error y la solución y pregunta `¿Guardar este error en data/errors_memory.json? [s/N]:`.
- **Comandos útiles en CLI:** `/memoria`, `/guardar`, `/olvidar <id>`, `/models`, `/reset`, `/salir`.
- **Web (`-mode web`):** cuando el modelo propone `guardar_error`, aparece una tarjeta de confirmación en pantalla; `POST /api/memory` exige `"confirmed": true`.

## 3. Compilar binario

```bash
make build
./bin/gollama -mode cli
```
