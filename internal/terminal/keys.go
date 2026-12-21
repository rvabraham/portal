package terminal

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/rvabraham/portal/internal/ghostty"
)

// ParseKeyBinding parses a key specification such as "ctrl+c", "enter",
// "shift+left", or "alt+f" into libghostty modifiers, physical key, and
// optional UTF-8 text.
func ParseKeyBinding(spec string) (ghostty.Mods, ghostty.Key, string, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return 0, ghostty.KeyUnidentified, "", fmt.Errorf("input: validating: empty key spec")
	}

	parts := strings.Split(strings.ToLower(s), "+")
	// Preserve a literal "+" key at the end (e.g. "ctrl++" or "+").
	if len(parts) >= 2 && parts[len(parts)-1] == "" && parts[len(parts)-2] == "" {
		parts = append(parts[:len(parts)-2], "+")
	} else if s == "+" {
		parts = []string{"+"}
	}

	var mods ghostty.Mods
	for _, m := range parts[:len(parts)-1] {
		switch m {
		case "ctrl", "control", "c":
			mods |= ghostty.ModCtrl
		case "shift", "s":
			mods |= ghostty.ModShift
		case "alt", "meta", "opt", "option", "m":
			mods |= ghostty.ModAlt
		case "super", "cmd", "command", "win":
			mods |= ghostty.ModSuper
		default:
			return 0, ghostty.KeyUnidentified, "", fmt.Errorf("input: validating: unknown key modifier %q", m)
		}
	}

	name := parts[len(parts)-1]
	key, text, ok := lookupKey(name)
	if !ok {
		return 0, ghostty.KeyUnidentified, "", fmt.Errorf("input: validating: unknown key %q", name)
	}
	// When shift is held on a plain letter without ctrl/alt/super, produce uppercase text.
	if mods == ghostty.ModShift && len(text) == 1 && text[0] >= 'a' && text[0] <= 'z' {
		text = strings.ToUpper(text)
	}
	// Do not pass printable text when ctrl/alt/super is held so legacy encoding emits control/ESC bytes.
	if mods&(ghostty.ModCtrl|ghostty.ModAlt|ghostty.ModSuper) != 0 {
		text = ""
	}
	return mods, key, text, nil
}

func lookupKey(name string) (ghostty.Key, string, bool) {
	switch name {
	case "enter", "return", "ret", "cr":
		return ghostty.KeyEnter, "\r", true
	case "esc", "escape":
		return ghostty.KeyEscape, "\x1b", true
	case "tab":
		return ghostty.KeyTab, "\t", true
	case "bs", "backspace", "bspace":
		return ghostty.KeyBackspace, "\x7f", true
	case "space", "spc", " ":
		return ghostty.KeySpace, " ", true
	case "del", "delete":
		return ghostty.KeyDelete, "", true
	case "ins", "insert":
		return ghostty.KeyInsert, "", true
	case "up":
		return ghostty.KeyArrowUp, "", true
	case "down":
		return ghostty.KeyArrowDown, "", true
	case "left":
		return ghostty.KeyArrowLeft, "", true
	case "right":
		return ghostty.KeyArrowRight, "", true
	case "home":
		return ghostty.KeyHome, "", true
	case "end":
		return ghostty.KeyEnd, "", true
	case "pgup", "pageup", "page_up", "page-up":
		return ghostty.KeyPageUp, "", true
	case "pgdn", "pagedown", "page_down", "page-down":
		return ghostty.KeyPageDown, "", true
	case "f1":
		return ghostty.KeyF1, "", true
	case "f2":
		return ghostty.KeyF2, "", true
	case "f3":
		return ghostty.KeyF3, "", true
	case "f4":
		return ghostty.KeyF4, "", true
	case "f5":
		return ghostty.KeyF5, "", true
	case "f6":
		return ghostty.KeyF6, "", true
	case "f7":
		return ghostty.KeyF7, "", true
	case "f8":
		return ghostty.KeyF8, "", true
	case "f9":
		return ghostty.KeyF9, "", true
	case "f10":
		return ghostty.KeyF10, "", true
	case "f11":
		return ghostty.KeyF11, "", true
	case "f12":
		return ghostty.KeyF12, "", true
	case "-":
		return ghostty.KeyMinus, "-", true
	case "=":
		return ghostty.KeyEqual, "=", true
	case "+":
		return ghostty.KeyEqual, "+", true
	case "[":
		return ghostty.KeyBracketLeft, "[", true
	case "]":
		return ghostty.KeyBracketRight, "]", true
	case "\\":
		return ghostty.KeyBackslash, "\\", true
	case ";":
		return ghostty.KeySemicolon, ";", true
	case "'":
		return ghostty.KeyQuote, "'", true
	case "`":
		return ghostty.KeyBackquote, "`", true
	case ",":
		return ghostty.KeyComma, ",", true
	case ".":
		return ghostty.KeyPeriod, ".", true
	case "/":
		return ghostty.KeySlash, "/", true
	}

	if utf8.RuneCountInString(name) == 1 {
		r := []rune(name)[0]
		if r >= 'a' && r <= 'z' {
			return alphaKeys[r-'a'], name, true
		}
		if r >= '0' && r <= '9' {
			return digitKeys[r-'0'], name, true
		}
	}
	return ghostty.KeyUnidentified, "", false
}

var alphaKeys = [26]ghostty.Key{
	ghostty.KeyA, ghostty.KeyB, ghostty.KeyC, ghostty.KeyD, ghostty.KeyE,
	ghostty.KeyF, ghostty.KeyG, ghostty.KeyH, ghostty.KeyI, ghostty.KeyJ,
	ghostty.KeyK, ghostty.KeyL, ghostty.KeyM, ghostty.KeyN, ghostty.KeyO,
	ghostty.KeyP, ghostty.KeyQ, ghostty.KeyR, ghostty.KeyS, ghostty.KeyT,
	ghostty.KeyU, ghostty.KeyV, ghostty.KeyW, ghostty.KeyX, ghostty.KeyY,
	ghostty.KeyZ,
}

var digitKeys = [10]ghostty.Key{
	ghostty.KeyDigit0, ghostty.KeyDigit1, ghostty.KeyDigit2, ghostty.KeyDigit3, ghostty.KeyDigit4,
	ghostty.KeyDigit5, ghostty.KeyDigit6, ghostty.KeyDigit7, ghostty.KeyDigit8, ghostty.KeyDigit9,
}
