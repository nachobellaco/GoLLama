//go:build windows

package tui

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	winEnableProcessedInput         = 0x0001
	winEnableLineInput              = 0x0002
	winEnableEchoInput              = 0x0004
	winEnableMouseInput             = 0x0010
	winEnableExtendedFlags          = 0x0080
	winEnableVirtualTerminalInput   = 0x0200
	winEnableProcessedOutput        = 0x0001
	winEnableVirtualTerminalProcess = 0x0004
)

var (
	modKernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode           = modKernel32.NewProc("GetConsoleMode")
	procSetConsoleMode           = modKernel32.NewProc("SetConsoleMode")
	procGetConsoleScreenBufInfo  = modKernel32.NewProc("GetConsoleScreenBufferInfo")
)

type winCoord struct {
	X int16
	Y int16
}

type winSmallRect struct {
	Left   int16
	Top    int16
	Right  int16
	Bottom int16
}

type winConsoleScreenBufferInfo struct {
	Size              winCoord
	CursorPosition    winCoord
	Attributes        uint16
	Window            winSmallRect
	MaximumWindowSize winCoord
}

type terminalState struct {
	inHandle  syscall.Handle
	outHandle syscall.Handle
	inMode    uint32
	outMode   uint32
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
	inH := syscall.Handle(os.Stdin.Fd())
	outH := syscall.Handle(os.Stdout.Fd())

	var origIn, origOut uint32
	r1, _, err1 := procGetConsoleMode.Call(uintptr(inH), uintptr(unsafe.Pointer(&origIn)))
	if r1 == 0 {
		return nil, fmt.Errorf("no se pudo leer modo de entrada Windows: %v", err1)
	}
	r2, _, err2 := procGetConsoleMode.Call(uintptr(outH), uintptr(unsafe.Pointer(&origOut)))
	if r2 == 0 {
		return nil, fmt.Errorf("no se pudo leer modo de salida Windows: %v", err2)
	}

	newIn := origIn &^ (winEnableEchoInput | winEnableLineInput | winEnableProcessedInput)
	newIn |= winEnableVirtualTerminalInput | winEnableMouseInput | winEnableExtendedFlags
	if r, _, err := procSetConsoleMode.Call(uintptr(inH), uintptr(newIn)); r == 0 {
		return nil, fmt.Errorf("no se pudo activar entrada VT en Windows: %v", err)
	}

	newOut := origOut | winEnableProcessedOutput | winEnableVirtualTerminalProcess
	if r, _, err := procSetConsoleMode.Call(uintptr(outH), uintptr(newOut)); r == 0 {
		_, _, _ = procSetConsoleMode.Call(uintptr(inH), uintptr(origIn))
		return nil, fmt.Errorf("no se pudo activar salida ANSI en Windows: %v", err)
	}

	fmt.Print("\x1b[?1049h\x1b[?1000h\x1b[?1006h\x1b[?25h\x1b[2J\x1b[H")
	return &terminalState{
		inHandle:  inH,
		outHandle: outH,
		inMode:    origIn,
		outMode:   origOut,
		active:    true,
	}, nil
}

func (s *terminalState) restore() {
	if s == nil || !s.active {
		return
	}
	s.active = false
	fmt.Print("\x1b[?1006l\x1b[?1000l\x1b[?25h\x1b[?1049l\x1b[0m")
	_, _, _ = procSetConsoleMode.Call(uintptr(s.inHandle), uintptr(s.inMode))
	_, _, _ = procSetConsoleMode.Call(uintptr(s.outHandle), uintptr(s.outMode))
}

func getTermSize() (width, height int) {
	outH := syscall.Handle(os.Stdout.Fd())
	var info winConsoleScreenBufferInfo
	r, _, _ := procGetConsoleScreenBufInfo.Call(uintptr(outH), uintptr(unsafe.Pointer(&info)))
	if r != 0 {
		cols := int(info.Window.Right-info.Window.Left) + 1
		rows := int(info.Window.Bottom-info.Window.Top) + 1
		if cols >= 30 && rows >= 8 {
			return cols, rows
		}
	}
	return 80, 24
}
