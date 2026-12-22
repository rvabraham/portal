// Package tui provides small helpers for building ANSI terminal UI screens in custom blocks.
package tui

import "strings"

// ClearScreen resets the viewport and moves the cursor to row 1, column 1.
const ClearScreen = "\x1b[2J\x1b[H"

// HideCursor hides the terminal cursor.
const HideCursor = "\x1b[?25l"

// ShowCursor shows the terminal cursor.
const ShowCursor = "\x1b[?25h"

// Frame formats a titled header, body lines, and footer hint bar as VT output.
func Frame(title string, body []string, footer string) string {
	var sb strings.Builder
	sb.WriteString(ClearScreen)
	sb.WriteString("\x1b[1m" + title + "\x1b[0m\r\n")
	sb.WriteString(strings.Repeat("─", 48) + "\r\n")
	for _, ln := range body {
		sb.WriteString(ln + "\x1b[K\r\n")
	}
	if footer != "" {
		sb.WriteString("\x1b[2m" + footer + "\x1b[0m\x1b[K")
	}
	return sb.String()
}
