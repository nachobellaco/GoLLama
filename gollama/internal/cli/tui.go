package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/usuario/gollama/internal/config"
	"github.com/usuario/gollama/internal/llama"
)

// Run inicia una sesión de chat interactiva en terminal conectada a llama-server.
func Run(ctx context.Context, cfg config.Config, client *llama.Client) error {
	reader := bufio.NewReader(os.Stdin)
	messages := []llama.Message{
		{Role: "system", Content: cfg.SystemText},
	}

	fmt.Printf("GoLlama CLI conectado a %s\n", cfg.LlamaURL)
	fmt.Println("Comandos: /reset, /models, /salir")
	fmt.Println(strings.Repeat("-", 48))

	for {
		fmt.Print("\nTú > ")
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil
		}
		prompt := strings.TrimSpace(line)
		if prompt == "" {
			continue
		}

		switch prompt {
		case "/salir", "/exit", "/quit":
			fmt.Println("Sesión cerrada.")
			return nil
		case "/reset":
			messages = messages[:1]
			fmt.Println("Historial reiniciado.")
			continue
		case "/models":
			models, err := client.ListModels(ctx)
			if err != nil {
				fmt.Printf("Error: %v\n", err)
				continue
			}
			for _, m := range models {
				fmt.Printf("- %s\n", m.ID)
			}
			continue
		}

		messages = append(messages, llama.Message{Role: "user", Content: prompt})
		fmt.Print("IA > ")
		start := time.Now()

		reply, timings, err := client.ChatStream(ctx, llama.ChatRequest{
			Messages:    messages,
			Stream:      true,
			Temperature: 0.7,
			TopP:        0.9,
			MaxTokens:   1024,
		}, func(delta string, _ llama.StreamChunk) error {
			fmt.Print(delta)
			return nil
		})
		fmt.Println()

		if err != nil {
			fmt.Printf("Error de inferencia: %v\n", err)
			messages = messages[:len(messages)-1]
			continue
		}

		messages = append(messages, llama.Message{Role: "assistant", Content: reply})
		if timings != nil && timings.PredictedPerSecond > 0 {
			fmt.Printf("[%d tokens · %.1f tok/s · %s]\n",
				timings.PredictedN,
				timings.PredictedPerSecond,
				time.Since(start).Round(time.Millisecond),
			)
		}
	}
}
