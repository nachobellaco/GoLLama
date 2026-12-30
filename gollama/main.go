package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/usuario/gollama/internal/cli"
	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/llama"
	"github.com/usuario/gollama/internal/memory"
	"github.com/usuario/gollama/internal/server"
	"github.com/usuario/gollama/internal/store"
	"github.com/usuario/gollama/internal/tui"
)

//go:embed web/*
var embeddedWeb embed.FS

func main() {
	envFile := flag.String("env", ".env", "Ruta al archivo .env de configuración")
	modeFlag := flag.String("mode", "", "Modo de ejecución: web, cli, tui o both")
	addrFlag := flag.String("addr", "", "Dirección HTTP del servidor web")
	llamaURLFlag := flag.String("llama-url", "", "URL base de llama-server")
	profileFlag := flag.String("profile", "", "Perfil inicial: charla, programador o agente")
	flag.Parse()

	cfg, err := config.Load(*envFile)
	if err != nil {
		log.Fatalf("no se pudo cargar configuración: %v", err)
	}
	if *modeFlag != "" {
		cfg.Mode = *modeFlag
	}
	if *addrFlag != "" {
		cfg.ServerAddr = *addrFlag
	}
	if *llamaURLFlag != "" {
		cfg.LlamaURL = *llamaURLFlag
	}
	if *profileFlag != "" {
		if !cfg.SetProfile(*profileFlag) {
			log.Printf("Perfil %q no reconocido; usando %q", *profileFlag, cfg.Profile)
		}
	}

	if cfg.EnvLoaded {
		log.Printf("Configuración cargada desde %s (perfil activo: %s)", cfg.EnvFile, cfg.Profile)
	} else {
		log.Printf("No se encontró %s; usando valores iniciales (perfil activo: %s)", cfg.EnvFile, cfg.Profile)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := llama.NewClient(cfg.LlamaURL, cfg.APIKey)

	healthCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	if err := client.Health(healthCtx); err != nil {
		log.Printf("Aviso: llama-server no responde aún en %s (%v)", cfg.LlamaURL, err)
	} else {
		log.Printf("Conectado a llama-server en %s", cfg.LlamaURL)
	}
	cancel()

	mem, err := memory.New(cfg.DataDir)
	if err != nil {
		log.Fatalf("no se pudo inicializar la memoria de errores: %v", err)
	}
	st, err := store.New(cfg.DataDir)
	if err != nil {
		log.Fatalf("no se pudo inicializar el almacenamiento: %v", err)
	}
	webFS, err := fs.Sub(embeddedWeb, "web")
	if err != nil {
		log.Fatalf("no se pudo cargar web/: %v", err)
	}
	httpSrv := &http.Server{
		Addr:              cfg.ServerAddr,
		Handler:           server.New(&cfg, client, st, mem, webFS),
		ReadHeaderTimeout: 10 * time.Second,
	}

	if cfg.Mode == "web" || cfg.Mode == "both" {
		go func() {
			log.Printf("Interfaz web disponible en http://localhost%s", cfg.ServerAddr)
			if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Fatalf("error HTTP: %v", err)
			}
		}()
	}

	if cfg.Mode == "cli" || cfg.Mode == "both" {
		if err := cli.Run(ctx, &cfg, client, mem); err != nil {
			log.Fatalf("error en CLI: %v", err)
		}
		stop()
	}

	if cfg.Mode == "tui" {
		if err := tui.Run(ctx, &cfg, client, mem); err != nil {
			log.Fatalf("error en TUI: %v", err)
		}
		stop()
	}

	<-ctx.Done()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	log.Println("GoLlama finalizado.")
}
