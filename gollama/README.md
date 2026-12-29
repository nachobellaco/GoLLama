# GoLlama (Go 1.22 + llama.cpp)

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

## 3. Compilar binario

```bash
make build
./bin/gollama -mode cli
```
