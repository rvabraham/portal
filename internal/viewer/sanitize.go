package viewer

import (
	"strings"
	"unicode/utf8"
)

const replacementGlyph = "\uFFFD"

// sanitizeMultiline neutralizes untrusted control bytes before any styling or
// VT output: preserves '\n', normalizes '\r\n' to '\n', expands '\t' to four
// spaces, and replaces all other C0 controls (0x00-0x1F), DEL (0x7F), C1
// controls (U+0080-U+009F), and invalid UTF-8 bytes with U+FFFD.
func sanitizeMultiline(data []byte) string {
	var sb strings.Builder
	sb.Grow(len(data))
	for i := 0; i < len(data); {
		b := data[i]
		if b < utf8.RuneSelf {
			switch {
			case b == '\n':
				sb.WriteByte('\n')
				i++
			case b == '\r':
				if i+1 < len(data) && data[i+1] == '\n' {
					sb.WriteByte('\n')
					i += 2
				} else {
					sb.WriteString(replacementGlyph)
					i++
				}
			case b == '\t':
				sb.WriteString("    ")
				i++
			case b < 0x20 || b == 0x7f:
				sb.WriteString(replacementGlyph)
				i++
			default:
				sb.WriteByte(b)
				i++
			}
			continue
		}
		r, sz := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && sz == 1 {
			sb.WriteString(replacementGlyph)
			i++
			continue
		}
		if r >= 0x80 && r <= 0x9f {
			sb.WriteString(replacementGlyph)
			i += sz
			continue
		}
		sb.WriteRune(r)
		i += sz
	}
	return sb.String()
}

// sanitizeSingleLine replaces all C0 (0x00-0x1F including CR/LF), DEL (0x7F),
// C1 (U+0080-U+009F), and invalid UTF-8 bytes with U+FFFD. Tabs become spaces
// so single-line headers, cells, and filenames stay aligned without control injection.
func sanitizeSingleLine(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			switch {
			case b == '\t':
				sb.WriteByte(' ')
			case b < 0x20 || b == 0x7f:
				sb.WriteString(replacementGlyph)
			default:
				sb.WriteByte(b)
			}
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && sz == 1 {
			sb.WriteString(replacementGlyph)
			i++
			continue
		}
		if r >= 0x80 && r <= 0x9f {
			sb.WriteString(replacementGlyph)
			i += sz
			continue
		}
		sb.WriteRune(r)
		i += sz
	}
	return sb.String()
}

// sanitizeTitle returns a safe single-line title suitable for both title_changed
// events and OSC 2 terminal title sequences.
func sanitizeTitle(s string) string {
	clean := sanitizeSingleLine(s)
	// Strip OSC terminator/delimiter characters even though control bytes are replaced.
	clean = strings.ReplaceAll(clean, ";", ":")
	return clean
}

// truncateMiddle keeps both prefix and suffix of long nested paths visible
// (e.g. "…a/cities.csv" or "…ed/inner.zip"), matching the archive sidebar style.
func truncateMiddle(s string, w int) string {
	r := []rune(s)
	if len(r) <= w {
		return s
	}
	if w <= 1 {
		if w <= 0 {
			return ""
		}
		return string(r[:1])
	}
	if strings.ContainsRune(s, '/') && w >= 6 {
		return "…" + string(r[len(r)-(w-1):])
	}
	return string(r[:w-1]) + "…"
}

func truncateEnd(s string, w int) string {
	r := []rune(s)
	if len(r) <= w {
		return s
	}
	if w <= 1 {
		if w <= 0 {
			return ""
		}
		return string(r[:1])
	}
	return string(r[:w-1]) + "…"
}
