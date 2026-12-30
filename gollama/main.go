package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/memory"
	"github.com/usuario/gollama/internal/tui"
)

func main() {
	envFile := flag.String("env", ".env", "Ruta al archivo .env de configuración")
	llamaURLFlag := flag.String("llama-url", "", "URL base de llama-server (Modelo 1)")
	profileFlag := flag.String("profile", "", "Perfil inicial: charla, programador o agente")
	flag.Parse()

	cfg, err := config.Load(*envFile)
	if err != nil {
		log.Fatalf("no se pudo cargar configuración: %v", err)
	}
	cfg.Mode = "tui"
	if *llamaURLFlag != "" {
		cfg.LlamaURL = *llamaURLFlag
	}
	if *profileFlag != "" {
		if !cfg.SetProfile(*profileFlag) {
			log.Printf("Perfil %q no reconocido; usando %q", *profileFlag, cfg.Profile)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := llama.NewClient(cfg.LlamaURL, cfg.APIKey)

	healthCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	_ = client.Health(healthCtx)
	cancel()

	mem, err := memory.New(cfg.DataDir)
	if err != nil {
		log.Fatalf("no se pudo inicializar la memoria: %v", err)
	}

	if err := tui.Run(ctx, &cfg, client, mem); err != nil {
		log.Fatalf("error en TUI: %v", err)
	}
	stop()
}
