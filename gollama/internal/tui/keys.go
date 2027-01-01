package tui

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
)

type keyKind int

const (
	keyNone keyKind = iota
	keyRune
	keyEnter
	keyBackspace
	keyDelete
	keyEscape
	keyLeft
	keyRight
	keyUp
	keyDown
	keyHome
	keyEnd
	keyPageUp
	keyPageDown
	keyCtrlC
	keyCtrlU
	keyCtrlL
	keyF1
	keyF2
	keyF3
	keyF4
	keyF5
	keyF6
	keyF7
	keyF8
	keyF9
	keyF10
	keyMouseClick
	keyMouseWheelUp
	keyMouseWheelDown
)

type inputEvent struct {
	kind   keyKind
	r      rune
	mouseX int // 1-indexed
	mouseY int // 1-indexed
}

var bracketedPasteActive bool

// parseInputChunk decodifica teclas, F1-F10, flechas y eventos de ratón SGR desde bytes crudos.
// También procesa marcadores bracketed paste (\x1b[200~ / \x1b[201~) para evitar ráfagas de Enter al pegar bloques multilínea.
func parseInputChunk(data []byte) ([]inputEvent, []byte) {
	var events []inputEvent
	i := 0
	for i < len(data) {
		b := data[i]

		if b == 0x1b { // ESC
			if i+1 >= len(data) {
				// Posible secuencia incompleta al final del buffer.
				return events, data[i:]
			}
			next := data[i+1]
			switch next {
			case '[':
				// Secuencia CSI: termina en byte 0x40..0x7E
				end := i + 2
				for end < len(data) && (data[end] < 0x40 || data[end] > 0x7e) {
					end++
				}
				if end >= len(data) {
					return events, data[i:]
				}
				params := string(data[i+2 : end])
				final := data[end]
				i = end + 1

				// Procesar marcadores de bracketed paste.
				if final == '~' && (params == "200" || params == "201") {
					bracketedPasteActive = (params == "200")
					continue
				}
				if ev, ok := decodeCSI(params, final); ok {
					events = append(events, ev)
				}
				continue

			case 'O':
				// SS3 (algunos terminales envían F1-F4 y flechas así)
				if i+2 >= len(data) {
					return events, data[i:]
				}
				final := data[i+2]
				i += 3
				switch final {
				case 'P':
					events = append(events, inputEvent{kind: keyF1})
				case 'Q':
					events = append(events, inputEvent{kind: keyF2})
				case 'R':
					events = append(events, inputEvent{kind: keyF3})
				case 'S':
					events = append(events, inputEvent{kind: keyF4})
				case 'A':
					events = append(events, inputEvent{kind: keyUp})
				case 'B':
					events = append(events, inputEvent{kind: keyDown})
				case 'C':
					events = append(events, inputEvent{kind: keyRight})
				case 'D':
					events = append(events, inputEvent{kind: keyLeft})
				case 'H':
					events = append(events, inputEvent{kind: keyHome})
				case 'F':
					events = append(events, inputEvent{kind: keyEnd})
				}
				continue

			default:
				events = append(events, inputEvent{kind: keyEscape})
				i++
				continue
			}
		}

		switch b {
		case 0x03: // Ctrl+C
			events = append(events, inputEvent{kind: keyCtrlC})
			i++
		case 0x0c: // Ctrl+L
			events = append(events, inputEvent{kind: keyCtrlL})
			i++
		case 0x15: // Ctrl+U
			events = append(events, inputEvent{kind: keyCtrlU})
			i++
		case '\r', '\n':
			if bracketedPasteActive {
				// Dentro de bracketed paste, convertir salto de línea en espacio para no disparar Enter masivos
				events = append(events, inputEvent{kind: keyRune, r: ' '})
			} else {
				events = append(events, inputEvent{kind: keyEnter})
			}
			i++
		case 0x7f, 0x08:
			events = append(events, inputEvent{kind: keyBackspace})
			i++
		case '\t':
			events = append(events, inputEvent{kind: keyRune, r: ' '})
			i++
		default:
			if b < 0x20 {
				i++
				continue
			}
			if !utf8.FullRune(data[i:]) {
				return events, data[i:]
			}
			r, size := utf8.DecodeRune(data[i:])
			if r != utf8.RuneError || size == 1 {
				events = append(events, inputEvent{kind: keyRune, r: r})
			}
			i += size
		}
	}
	return events, nil
}

func decodeCSI(params string, final byte) (inputEvent, bool) {
	// Ratón SGR: \x1b[<btn;x;yM  o  \x1b[<btn;x;ym
	if strings.HasPrefix(params, "<") && (final == 'M' || final == 'm') {
		parts := strings.Split(params[1:], ";")
		if len(parts) != 3 {
			return inputEvent{}, false
		}
		btn, err1 := strconv.Atoi(parts[0])
		x, err2 := strconv.Atoi(parts[1])
		y, err3 := strconv.Atoi(parts[2])
		if err1 != nil || err2 != nil || err3 != nil {
			return inputEvent{}, false
		}
		if final == 'M' {
			switch btn {
			case 0:
				return inputEvent{kind: keyMouseClick, mouseX: x, mouseY: y}, true
			case 64:
				return inputEvent{kind: keyMouseWheelUp, mouseX: x, mouseY: y}, true
			case 65:
				return inputEvent{kind: keyMouseWheelDown, mouseX: x, mouseY: y}, true
			}
		}
		return inputEvent{}, false
	}

	switch final {
	case 'A':
		return inputEvent{kind: keyUp}, true
	case 'B':
		return inputEvent{kind: keyDown}, true
	case 'C':
		return inputEvent{kind: keyRight}, true
	case 'D':
		return inputEvent{kind: keyLeft}, true
	case 'H':
		return inputEvent{kind: keyHome}, true
	case 'F':
		return inputEvent{kind: keyEnd}, true
	case '~':
		code := params
		if idx := bytes.IndexByte([]byte(params), ';'); idx != -1 {
			code = params[:idx]
		}
		switch code {
		case "1", "7":
			return inputEvent{kind: keyHome}, true
		case "3":
			return inputEvent{kind: keyDelete}, true
		case "4", "8":
			return inputEvent{kind: keyEnd}, true
		case "5":
			return inputEvent{kind: keyPageUp}, true
		case "6":
			return inputEvent{kind: keyPageDown}, true
		case "11":
			return inputEvent{kind: keyF1}, true
		case "12":
			return inputEvent{kind: keyF2}, true
		case "13":
			return inputEvent{kind: keyF3}, true
		case "14":
			return inputEvent{kind: keyF4}, true
		case "15":
			return inputEvent{kind: keyF5}, true
		case "17":
			return inputEvent{kind: keyF6}, true
		case "18":
			return inputEvent{kind: keyF7}, true
		case "19":
			return inputEvent{kind: keyF8}, true
		case "20":
			return inputEvent{kind: keyF9}, true
		case "21":
			return inputEvent{kind: keyF10}, true
		}
	}
	return inputEvent{}, false
}
