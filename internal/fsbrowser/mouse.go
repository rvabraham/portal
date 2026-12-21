package fsbrowser

import (
	"strconv"
	"strings"
)

// MouseEvent represents a decoded SGR mouse report.
type MouseEvent struct {
	Button  int  // 0=left, 1=middle, 2=right, 64=wheelUp, 65=wheelDown
	Col     int  // 0-based column
	Row     int  // 0-based row
	Release bool // true when terminated by 'm'
}

// parseSGRMouse parses an SGR mouse sequence starting at seq (`\x1b[<b;c;rM|m`).
// Returns the event, bytes consumed, and ok=true on success.
func parseSGRMouse(seq string) (MouseEvent, int, bool) {
	if !strings.HasPrefix(seq, "\x1b[<") {
		return MouseEvent{}, 0, false
	}
	end := -1
	release := false
	for i := 3; i < len(seq); i++ {
		if seq[i] == 'M' || seq[i] == 'm' {
			end = i
			release = seq[i] == 'm'
			break
		}
	}
	if end < 0 {
		return MouseEvent{}, 0, false
	}
	parts := strings.Split(seq[3:end], ";")
	if len(parts) != 3 {
		return MouseEvent{}, 0, false
	}
	btn, err1 := strconv.Atoi(parts[0])
	col, err2 := strconv.Atoi(parts[1])
	row, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return MouseEvent{}, 0, false
	}
	return MouseEvent{
		Button:  btn,
		Col:     col - 1,
		Row:     row - 1,
		Release: release,
	}, end + 1, true
}
