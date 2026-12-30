//go:build !windows

package tui

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

type terminalState struct {
	savedMode string
	active    bool
}

func isInteractiveTTY() bool {
	inInfo, err1 := os.Stdin.Stat()
	outInfo, err2 := os.Stdout.Stat()
	if err1 != nil || err2 != nil {
		return false
	}
	return (inInfo.Mode()&os.ModeCharDevice) != 0 && (outInfo.Mode()&os.ModeCharDevice) != 0
}

func enterRawMode() (*terminalState, error) {
	savedBytes, err := sttyOutput("-g")
	if err != nil {
		return nil, fmt.Errorf("no se pudo leer el estado de la terminal: %w", err)
	}
	saved := strings.TrimSpace(savedBytes)

	if err := sttyRun("raw", "-echo", "min", "1", "time", "0"); err != nil {
		return nil, fmt.Errorf("no se pudo activar modo TUI: %w", err)
	}

	// Pantalla alternativa + ratón SGR (clics y rueda) + ocultar cursor hasta dibujar.
	fmt.Print("\x1b[?1049h\x1b[?1000h\x1b[?1006h\x1b[?25h\x1b[2J\x1b[H")
	return &terminalState{savedMode: saved, active: true}, nil
}

func (s *terminalState) restore() {
	if s == nil || !s.active {
		return
	}
	s.active = false
	fmt.Print("\x1b[?1006l\x1b[?1000l\x1b[?25h\x1b[?1049l\x1b[0m")
	if s.savedMode != "" {
		_ = sttyRun(s.savedMode)
	} else {
		_ = sttyRun("sane")
	}
}

func getTermSize() (width, height int) {
	out, err := sttyOutput("size")
	if err == nil {
		fields := strings.Fields(out)
		if len(fields) == 2 {
			rows, errR := strconv.Atoi(fields[0])
			cols, errC := strconv.Atoi(fields[1])
			if errR == nil && errC == nil && rows >= 8 && cols >= 30 {
				return cols, rows
			}
		}
	}
	return 80, 24
}

func sttyOutput(args ...string) (string, error) {
	cmd := exec.Command("stty", args...)
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	return string(out), err
}

func sttyRun(args ...string) error {
	cmd := exec.Command("stty", args...)
	cmd.Stdin = os.Stdin
	return cmd.Run()
}
