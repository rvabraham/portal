// Package keymap implements Portal's key notation parser, mode and sequence
// semantics, layered keymap merge, conflict detection, and diagnostics.
package keymap

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Modifier order matches client.keymap.json and client.set_script.json:
// ctrl, alt, shift, cmd.
const (
	ModCtrl  = 1 << iota
	ModAlt
	ModShift
	ModCmd
)

var modeNameRe = regexp.MustCompile(`^[a-z0-9_-]+$`)

// ValidModeName reports whether name is a legal keymap mode name.
func ValidModeName(name string) bool {
	return name != "" && name != "root" && modeNameRe.MatchString(name)
}

var namedKeys = map[string]string{
	"enter": "enter", "return": "enter",
	"esc": "escape", "escape": "escape",
	"tab": "tab",
	"space": "space",
	"backspace": "backspace",
	"del": "delete", "delete": "delete",
	"insert": "insert",
	"left": "left", "right": "right", "up": "up", "down": "down",
	"arrow_left": "left", "arrow_right": "right", "arrow_up": "up", "arrow_down": "down",
	"home": "home", "end": "end",
	"pageup": "pageup", "page_up": "pageup", "pgup": "pageup",
	"pagedown": "pagedown", "page_down": "pagedown", "pgdn": "pagedown",
	"f1": "f1", "f2": "f2", "f3": "f3", "f4": "f4",
	"f5": "f5", "f6": "f6", "f7": "f7", "f8": "f8",
	"f9": "f9", "f10": "f10", "f11": "f11", "f12": "f12",
	"f13": "f13", "f14": "f14", "f15": "f15", "f16": "f16",
	"f17": "f17", "f18": "f18", "f19": "f19", "f20": "f20",
	"f21": "f21", "f22": "f22", "f23": "f23", "f24": "f24",
	"caps_lock": "caps_lock", "num_lock": "num_lock", "scroll_lock": "scroll_lock",
	"context_menu": "context_menu", "print_screen": "print_screen", "pause": "pause",
	"browser_back": "browser_back", "browser_forward": "browser_forward",
	"browser_home": "browser_home", "browser_refresh": "browser_refresh",
	"browser_search": "browser_search", "browser_stop": "browser_stop",
	"browser_favorites": "browser_favorites",
	"media_play_pause": "media_play_pause", "media_stop": "media_stop",
	"media_track_next": "media_track_next", "media_track_previous": "media_track_previous",
	"media_select": "media_select",
	"audio_volume_up": "audio_volume_up", "audio_volume_down": "audio_volume_down",
	"audio_volume_mute": "audio_volume_mute",
	"numpad_0": "numpad_0", "numpad_1": "numpad_1", "numpad_2": "numpad_2",
	"numpad_3": "numpad_3", "numpad_4": "numpad_4", "numpad_5": "numpad_5",
	"numpad_6": "numpad_6", "numpad_7": "numpad_7", "numpad_8": "numpad_8",
	"numpad_9": "numpad_9", "numpad_add": "numpad_add", "numpad_subtract": "numpad_subtract",
	"numpad_multiply": "numpad_multiply", "numpad_divide": "numpad_divide",
	"numpad_decimal": "numpad_decimal", "numpad_enter": "numpad_enter",
	"numpad_equal": "numpad_equal", "numpad_up": "numpad_up", "numpad_down": "numpad_down",
	"numpad_left": "numpad_left", "numpad_right": "numpad_right",
	"numpad_home": "numpad_home", "numpad_end": "numpad_end",
	"numpad_page_up": "numpad_page_up", "numpad_page_down": "numpad_page_down",
	"numpad_insert": "numpad_insert", "numpad_delete": "numpad_delete",
	"plus": "+", "minus": "-", "equal": "=", "comma": ",", "period": ".",
	"slash": "/", "backslash": `\`, "semicolon": ";", "quote": "'", "backquote": "`",
	"bracket_left": "[", "bracket_right": "]",
}

var physicalCodeRe = regexp.MustCompile(`^\[([A-Za-z][A-Za-z0-9]*)\]$`)

// KnownPhysicalCodes covers W3C KeyboardEvent.code names accepted inside brackets.
var knownPhysicalCodes = map[string]bool{
	"KeyA": true, "KeyB": true, "KeyC": true, "KeyD": true, "KeyE": true, "KeyF": true,
	"KeyG": true, "KeyH": true, "KeyI": true, "KeyJ": true, "KeyK": true, "KeyL": true,
	"KeyM": true, "KeyN": true, "KeyO": true, "KeyP": true, "KeyQ": true, "KeyR": true,
	"KeyS": true, "KeyT": true, "KeyU": true, "KeyV": true, "KeyW": true, "KeyX": true,
	"KeyY": true, "KeyZ": true,
	"Digit0": true, "Digit1": true, "Digit2": true, "Digit3": true, "Digit4": true,
	"Digit5": true, "Digit6": true, "Digit7": true, "Digit8": true, "Digit9": true,
	"Minus": true, "Equal": true, "BracketLeft": true, "BracketRight": true,
	"Backslash": true, "Semicolon": true, "Quote": true, "Backquote": true,
	"Comma": true, "Period": true, "Slash": true,
	"IntlBackslash": true, "IntlRo": true, "IntlYen": true,
	"Enter": true, "Escape": true, "Backspace": true, "Tab": true, "Space": true,
	"Delete": true, "Insert": true, "Home": true, "End": true, "PageUp": true, "PageDown": true,
	"ArrowLeft": true, "ArrowRight": true, "ArrowUp": true, "ArrowDown": true,
	"CapsLock": true, "NumLock": true, "ScrollLock": true, "ContextMenu": true,
	"BrowserBack": true, "BrowserForward": true, "BrowserHome": true,
	"BrowserRefresh": true, "BrowserSearch": true, "BrowserStop": true,
	"F1": true, "F2": true, "F3": true, "F4": true, "F5": true, "F6": true,
	"F7": true, "F8": true, "F9": true, "F10": true, "F11": true, "F12": true,
	"Numpad0": true, "Numpad1": true, "Numpad2": true, "Numpad3": true, "Numpad4": true,
	"Numpad5": true, "Numpad6": true, "Numpad7": true, "Numpad8": true, "Numpad9": true,
	"NumpadAdd": true, "NumpadSubtract": true, "NumpadMultiply": true, "NumpadDivide": true,
	"NumpadDecimal": true, "NumpadEnter": true, "NumpadEqual": true,
}

// ParseBindingSpec parses `[mode/]chord{>chord}` from init.lua notation.
// Returns (mode, canonicalKeys, error).
func ParseBindingSpec(spec string) (string, []string, error) {
	if strings.TrimSpace(spec) == "" {
		return "", nil, fmt.Errorf("empty key binding")
	}
	mode := ""
	seqStr := spec
	// Only treat "/" as a mode separator when it's not a lone "/" key or "mod//".
	if idx := strings.IndexByte(spec, '/'); idx > 0 {
		prefix := spec[:idx]
		rest := spec[idx+1:]
		if !strings.Contains(prefix, "+") && rest != "" && modeNameRe.MatchString(prefix) {
			if prefix == "root" {
				return "", nil, fmt.Errorf(`invalid mode "root"`)
			}
			mode = prefix
			seqStr = rest
		} else if !strings.Contains(prefix, "+") && rest != "" && !strings.ContainsAny(prefix, ">[]") {
			return "", nil, fmt.Errorf("invalid mode %q", prefix)
		}
	}
	parts := strings.Split(seqStr, ">")
	keys := make([]string, 0, len(parts))
	for _, p := range parts {
		canon, err := ParseChord(p)
		if err != nil {
			return "", nil, err
		}
		keys = append(keys, canon)
	}
	return mode, keys, nil
}

// ParseChord parses one key chord (e.g. "Shift+Cmd+D", "ctrl+[KeyA]", "ctrl+b")
// and returns its canonical spelling (`ctrl+alt+shift+cmd+<key>`).
func ParseChord(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("empty key")
	}
	// Handle literal "+" key (e.g. "+" or "cmd++").
	if s == "+" {
		return "+", nil
	}
	var mods int
	var keyPart string
	if strings.HasSuffix(s, "++") {
		keyPart = "+"
		modStr := s[:len(s)-2]
		if modStr != "" {
			for _, tok := range strings.Split(modStr, "+") {
				bit, ok := parseMod(tok)
				if !ok {
					return "", fmt.Errorf("unknown modifier %q in %q", tok, raw)
				}
				mods |= bit
			}
		}
	} else {
		toks := strings.Split(s, "+")
		keyPart = toks[len(toks)-1]
		for _, tok := range toks[:len(toks)-1] {
			bit, ok := parseMod(tok)
			if !ok {
				return "", fmt.Errorf("unknown modifier %q in %q", tok, raw)
			}
			mods |= bit
		}
	}
	canonKey, err := normalizeKeyToken(keyPart)
	if err != nil {
		return "", err
	}
	return formatChord(mods, canonKey), nil
}

// TryNormalizeChord returns the canonical chord and true if valid; otherwise
// returns raw unchanged and false (preserving unknown keys per client.keymap.json).
func TryNormalizeChord(raw string) (string, bool) {
	canon, err := ParseChord(raw)
	if err != nil {
		return raw, false
	}
	return canon, true
}

func parseMod(tok string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(tok)) {
	case "ctrl", "control":
		return ModCtrl, true
	case "alt", "opt", "option":
		return ModAlt, true
	case "shift":
		return ModShift, true
	case "cmd", "command", "super", "meta", "win":
		return ModCmd, true
	default:
		return 0, false
	}
}

func normalizeKeyToken(k string) (string, error) {
	if k == "" {
		return "", fmt.Errorf("missing key name")
	}
	if m := physicalCodeRe.FindStringSubmatch(k); m != nil {
		if !knownPhysicalCodes[m[1]] {
			return "", fmt.Errorf("unknown key %q", k)
		}
		return "[" + m[1] + "]", nil
	}
	low := strings.ToLower(k)
	if canon, ok := namedKeys[low]; ok {
		return canon, nil
	}
	// Reject ambiguous/disallowed spellings noted in Appendix F.
	if strings.HasPrefix(low, "key_") || low == "shift_left" || low == "shift_right" ||
		low == "control_left" || low == "control_right" || low == "alt_left" || low == "alt_right" ||
		low == "meta_left" || low == "meta_right" {
		return "", fmt.Errorf("unknown key %q", k)
	}
	if utf8.RuneCountInString(k) == 1 {
		r, _ := utf8.DecodeRuneInString(k)
		if r > 0x20 && r != 0x7f {
			return strings.ToLower(k), nil
		}
	}
	return "", fmt.Errorf("unknown key %q", k)
}

func formatChord(mods int, key string) string {
	var parts []string
	if mods&ModCtrl != 0 {
		parts = append(parts, "ctrl")
	}
	if mods&ModAlt != 0 {
		parts = append(parts, "alt")
	}
	if mods&ModShift != 0 {
		parts = append(parts, "shift")
	}
	if mods&ModCmd != 0 {
		parts = append(parts, "cmd")
	}
	parts = append(parts, key)
	return strings.Join(parts, "+")
}

// ClientKeyEvent matches the `key` object sent to `client.key`.
type ClientKeyEvent struct {
	Key                string `json:"key"`
	Mods               string `json:"mods"`
	ConsumedMods       string `json:"consumed_mods"`
	Text               string `json:"text"`
	UnshiftedCodepoint int32  `json:"unshifted_codepoint"`
	Composing          bool   `json:"composing"`
	Action             string `json:"action"`
}

// EventToChords converts a client.key event into candidate canonical chords
// (layout-dependent chord first, then physical `[Code]` chord).
func EventToChords(ev ClientKeyEvent) []string {
	var mods int
	if ev.Mods != "" {
		for _, tok := range strings.Split(ev.Mods, "+") {
			if bit, ok := parseMod(tok); ok {
				mods |= bit
			}
		}
	}
	var out []string
	if ev.UnshiftedCodepoint > 0x20 && ev.UnshiftedCodepoint < 0x110000 {
		ch := strings.ToLower(string(rune(ev.UnshiftedCodepoint)))
		out = append(out, formatChord(mods, ch))
	} else if ev.Text != "" && utf8.RuneCountInString(ev.Text) == 1 {
		r, _ := utf8.DecodeRuneInString(ev.Text)
		if r > 0x20 && r != 0x7f {
			out = append(out, formatChord(mods, strings.ToLower(string(r))))
		}
	}
	if ev.Key != "" && ev.Key != "unidentified" {
		if canon, ok := namedKeys[ev.Key]; ok {
			c := formatChord(mods, canon)
			if len(out) == 0 || out[0] != c {
				out = append(out, c)
			}
		}
		if code := snakeToPhysicalCode(ev.Key); code != "" {
			c := formatChord(mods, "["+code+"]")
			out = append(out, c)
		}
	}
	return out
}

func snakeToPhysicalCode(s string) string {
	parts := strings.Split(s, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	code := b.String()
	if knownPhysicalCodes[code] {
		return code
	}
	return ""
}

// BlockTypeKeyFromChord converts a canonical chord (e.g. "shift+g", "cmd+k",
// "escape", "pageup") to the rev 69 block-type key format ("G", "super+k", "esc",
// "pgup"). Returns false when the chord cannot be represented in that format
// (such as "shift+/").
func BlockTypeKeyFromChord(chord string) (string, bool) {
	if chord == "" {
		return "", false
	}
	if chord == "+" {
		return "+", true
	}
	var mods int
	var keyPart string
	if strings.HasSuffix(chord, "++") {
		keyPart = "+"
		modStr := chord[:len(chord)-2]
		if modStr != "" {
			for _, tok := range strings.Split(modStr, "+") {
				bit, ok := parseMod(tok)
				if !ok {
					return "", false
				}
				mods |= bit
			}
		}
	} else {
		toks := strings.Split(chord, "+")
		keyPart = toks[len(toks)-1]
		for _, tok := range toks[:len(toks)-1] {
			bit, ok := parseMod(tok)
			if !ok {
				return "", false
			}
			mods |= bit
		}
	}
	if keyPart == "" {
		return "", false
	}
	// Physical code positions like [KeyJ] stay intact with "super" instead of "cmd".
	if strings.HasPrefix(keyPart, "[") && strings.HasSuffix(keyPart, "]") {
		return formatBlockTypeChord(mods, keyPart), true
	}
	// Named keys mapped to rev 69 short names.
	switch keyPart {
	case "escape":
		return formatBlockTypeChord(mods, "esc"), true
	case "pageup":
		return formatBlockTypeChord(mods, "pgup"), true
	case "pagedown":
		return formatBlockTypeChord(mods, "pgdown"), true
	}
	if _, isNamed := namedKeys[keyPart]; isNamed {
		return formatBlockTypeChord(mods, keyPart), true
	}
	if utf8.RuneCountInString(keyPart) == 1 {
		r, _ := utf8.DecodeRuneInString(keyPart)
		if r >= 'a' && r <= 'z' && mods&ModShift != 0 {
			mods &^= ModShift
			return formatBlockTypeChord(mods, strings.ToUpper(keyPart)), true
		}
		if r >= 'A' && r <= 'Z' && mods&ModShift != 0 {
			mods &^= ModShift
			return formatBlockTypeChord(mods, keyPart), true
		}
		// Shifted punctuation like "shift+/" cannot be written unambiguously as a block-type key.
		if mods&ModShift != 0 {
			return "", false
		}
		return formatBlockTypeChord(mods, keyPart), true
	}
	return "", false
}

func formatBlockTypeChord(mods int, key string) string {
	var parts []string
	if mods&ModCtrl != 0 {
		parts = append(parts, "ctrl")
	}
	if mods&ModAlt != 0 {
		parts = append(parts, "alt")
	}
	if mods&ModShift != 0 {
		parts = append(parts, "shift")
	}
	if mods&ModCmd != 0 {
		parts = append(parts, "super")
	}
	parts = append(parts, key)
	return strings.Join(parts, "+")
}

// LegacyKeyFromBlockType converts a rev 69 block-type key (e.g. "G", "super+k",
// "esc", "pgup") back to the pre-rev-69 chord format ("shift+g", "cmd+k",
// "escape", "pageup"). Returns false when the key cannot be represented in the
// legacy format (for example shifted symbols like "?").
func LegacyKeyFromBlockType(k string) (string, bool) {
	if k == "" {
		return "", false
	}
	if k == "+" {
		return "+", true
	}
	var mods int
	var keyPart string
	if strings.HasSuffix(k, "++") {
		keyPart = "+"
		modStr := k[:len(k)-2]
		if modStr != "" {
			for _, tok := range strings.Split(modStr, "+") {
				bit, ok := parseMod(tok)
				if !ok {
					return "", false
				}
				mods |= bit
			}
		}
	} else {
		toks := strings.Split(k, "+")
		keyPart = toks[len(toks)-1]
		for _, tok := range toks[:len(toks)-1] {
			bit, ok := parseMod(tok)
			if !ok {
				return "", false
			}
			mods |= bit
		}
	}
	if utf8.RuneCountInString(keyPart) == 1 {
		r, _ := utf8.DecodeRuneInString(keyPart)
		if r >= 'A' && r <= 'Z' {
			mods |= ModShift
			return formatChord(mods, strings.ToLower(keyPart)), true
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return formatChord(mods, keyPart), true
		}
		// Unshifted ASCII punctuation representable in legacy chord notation.
		switch r {
		case '-', '=', '[', ']', '\\', ';', '\'', '`', ',', '.', '/':
			return formatChord(mods, keyPart), true
		default:
			return "", false
		}
	}
	if canon, ok := namedKeys[strings.ToLower(keyPart)]; ok {
		return formatChord(mods, canon), true
	}
	if m := physicalCodeRe.FindStringSubmatch(keyPart); m != nil && knownPhysicalCodes[m[1]] {
		return formatChord(mods, "["+m[1]+"]"), true
	}
	return "", false
}

