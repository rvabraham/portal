// Package luatui implements the rex.tui widget library for custom Lua blocks,
// rendering ANSI/VT screens server-side with charm.land/lipgloss/v2.
package luatui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	glua "github.com/yuin/gopher-lua"
)

// StyleSpec configures a reusable text style for rex.tui.style.
type StyleSpec struct {
	FG        string
	BG        string
	Bold      bool
	Dim       bool
	Italic    bool
	Underline bool
	Padding   int
}

// Render applies s to text using lipgloss v2.
func (s StyleSpec) Render(text string) string {
	st := lipgloss.NewStyle()
	if s.FG != "" {
		st = st.Foreground(lipgloss.Color(s.FG))
	}
	if s.BG != "" {
		st = st.Background(lipgloss.Color(s.BG))
	}
	if s.Bold {
		st = st.Bold(true)
	}
	if s.Dim {
		st = st.Faint(true)
	}
	if s.Italic {
		st = st.Italic(true)
	}
	if s.Underline {
		st = st.Underline(true)
	}
	if s.Padding > 0 {
		st = st.Padding(0, s.Padding)
	}
	return st.Render(text)
}

// FrameSpec configures rex.tui.frame.
type FrameSpec struct {
	Title  string
	Body   string
	Footer string
	Width  int
	Height int
	Border bool
}

// RenderFrame renders a titled frame with optional border and footer bar.
func RenderFrame(spec FrameSpec) string {
	w := spec.Width
	if w <= 0 {
		w = 80
	}
	titleStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#2b3a67"))
	var sb strings.Builder
	if spec.Border {
		box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#5b6e9e")).Width(w - 2)
		inner := ""
		if spec.Title != "" {
			inner += lipgloss.NewStyle().Bold(true).Render(spec.Title) + "\n"
		}
		inner += spec.Body
		if spec.Footer != "" {
			inner += "\n" + lipgloss.NewStyle().Faint(true).Render(spec.Footer)
		}
		return strings.ReplaceAll(box.Render(inner), "\n", "\r\n")
	}
	if spec.Title != "" {
		sb.WriteString(titleStyle.Render(padRight(" "+spec.Title, w)) + "\r\n")
	}
	bodyLines := strings.Split(strings.ReplaceAll(spec.Body, "\r\n", "\n"), "\n")
	targetBody := spec.Height
	if targetBody > 0 {
		if spec.Title != "" {
			targetBody--
		}
		if spec.Footer != "" {
			targetBody--
		}
	}
	for _, ln := range bodyLines {
		sb.WriteString(ln + "\x1b[K\r\n")
	}
	if targetBody > len(bodyLines) {
		for i := len(bodyLines); i < targetBody; i++ {
			sb.WriteString("\x1b[K\r\n")
		}
	}
	if spec.Footer != "" {
		footStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#b0b7c3")).Background(lipgloss.Color("#1f2430"))
		sb.WriteString(footStyle.Render(padRight(" "+spec.Footer, w)))
	}
	return sb.String()
}

// RenderList renders a selectable vertical list (rex.tui.list).
func RenderList(items []string, selected, height int, title string) string {
	var out []string
	if title != "" {
		out = append(out, lipgloss.NewStyle().Bold(true).Render(title))
	}
	if len(items) == 0 {
		out = append(out, "  (empty)")
		return strings.Join(out, "\r\n")
	}
	if selected < 0 {
		selected = 0
	}
	if selected >= len(items) {
		selected = len(items) - 1
	}
	start := 0
	end := len(items)
	if height > 0 && len(items) > height {
		if selected >= height {
			start = selected - height + 1
		}
		end = start + height
		if end > len(items) {
			end = len(items)
		}
	}
	selStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#3b4f82"))
	for i := start; i < end; i++ {
		if i == selected {
			out = append(out, selStyle.Render("▸ "+items[i]))
		} else {
			out = append(out, "  "+items[i])
		}
	}
	return strings.Join(out, "\r\n")
}

// RenderField renders a labeled input field (rex.tui.field).
func RenderField(label, value, placeholder string, focused bool) string {
	display := value
	if display == "" {
		display = lipgloss.NewStyle().Faint(true).Render(placeholder)
	}
	cursor := ""
	if focused {
		cursor = "▌"
	}
	lbl := lipgloss.NewStyle().Bold(focused).Render(label)
	if label != "" {
		return fmt.Sprintf("%s: [%s%s]", lbl, display, cursor)
	}
	return fmt.Sprintf("[%s%s]", display, cursor)
}

// RenderTextView renders a scrollable block of text lines (rex.tui.text_view).
func RenderTextView(lines []string, scroll, height int, title string) string {
	var out []string
	if title != "" {
		out = append(out, lipgloss.NewStyle().Bold(true).Render(title))
	}
	if scroll < 0 {
		scroll = 0
	}
	if scroll > len(lines) {
		scroll = len(lines)
	}
	end := len(lines)
	if height > 0 && scroll+height < end {
		end = scroll + height
	}
	for i := scroll; i < end; i++ {
		out = append(out, lines[i])
	}
	return strings.Join(out, "\r\n")
}

// RenderHints renders a compact key-hint bar (rex.tui.hints).
func RenderHints(items []string) string {
	return lipgloss.NewStyle().Faint(true).Render(strings.Join(items, "  •  "))
}

// Register installs the rex.tui table onto rex.
func Register(L *glua.LState, rex *glua.LTable) {
	tui := L.NewTable()

	// rex.tui.style({ fg, bg, bold, dim, italic, underline, padding })
	tui.RawSetString("style", L.NewFunction(func(L *glua.LState) int {
		tbl := L.OptTable(1, L.NewTable())
		spec := StyleSpec{
			FG:        strField(tbl, "fg"),
			BG:        strField(tbl, "bg"),
			Bold:      boolField(tbl, "bold"),
			Dim:       boolField(tbl, "dim"),
			Italic:    boolField(tbl, "italic"),
			Underline: boolField(tbl, "underline"),
			Padding:   intField(tbl, "padding", 0),
		}
		stTbl := L.NewTable()
		stTbl.RawSetString("render", L.NewFunction(func(L *glua.LState) int {
			idx := 1
			if _, ok := L.Get(1).(*glua.LTable); ok {
				idx = 2
			}
			L.Push(glua.LString(spec.Render(L.OptString(idx, ""))))
			return 1
		}))
		L.Push(stTbl)
		return 1
	}))

	// rex.tui.frame({ title, body, footer, width, height, border })
	tui.RawSetString("frame", L.NewFunction(func(L *glua.LState) int {
		tbl := L.CheckTable(1)
		body := strField(tbl, "body")
		if btbl, ok := tbl.RawGetString("body").(*glua.LTable); ok {
			body = strings.Join(tableStrings(btbl), "\r\n")
		}
		out := RenderFrame(FrameSpec{
			Title:  strField(tbl, "title"),
			Body:   body,
			Footer: strField(tbl, "footer"),
			Width:  intField(tbl, "width", 80),
			Height: intField(tbl, "height", 0),
			Border: boolField(tbl, "border"),
		})
		L.Push(glua.LString(out))
		return 1
	}))

	// rex.tui.list({ items, selected, height, title })
	tui.RawSetString("list", L.NewFunction(func(L *glua.LState) int {
		tbl := L.CheckTable(1)
		var items []string
		if itbl, ok := tbl.RawGetString("items").(*glua.LTable); ok {
			items = tableStrings(itbl)
		}
		// Lua indices are 1-based; convert selected to 0-based.
		sel := intField(tbl, "selected", 1) - 1
		height := intField(tbl, "height", 0)
		title := strField(tbl, "title")
		L.Push(glua.LString(RenderList(items, sel, height, title)))
		return 1
	}))

	// rex.tui.field({ label, value, placeholder, focused })
	tui.RawSetString("field", L.NewFunction(func(L *glua.LState) int {
		tbl := L.CheckTable(1)
		L.Push(glua.LString(RenderField(
			strField(tbl, "label"),
			strField(tbl, "value"),
			strField(tbl, "placeholder"),
			boolField(tbl, "focused"),
		)))
		return 1
	}))

	// rex.tui.text_view({ text, lines, scroll, height, title })
	tui.RawSetString("text_view", L.NewFunction(func(L *glua.LState) int {
		tbl := L.CheckTable(1)
		var lines []string
		if ltbl, ok := tbl.RawGetString("lines").(*glua.LTable); ok {
			lines = tableStrings(ltbl)
		} else if txt := strField(tbl, "text"); txt != "" {
			lines = strings.Split(strings.ReplaceAll(txt, "\r\n", "\n"), "\n")
		}
		scroll := intField(tbl, "scroll", 0)
		height := intField(tbl, "height", 0)
		title := strField(tbl, "title")
		L.Push(glua.LString(RenderTextView(lines, scroll, height, title)))
		return 1
	}))

	// rex.tui.hints({ "j/k move", "q quit" }) or { { key="j", label="move" }, ... }
	tui.RawSetString("hints", L.NewFunction(func(L *glua.LState) int {
		tbl := L.CheckTable(1)
		var items []string
		for i := 1; i <= tbl.Len(); i++ {
			v := tbl.RawGetInt(i)
			switch x := v.(type) {
			case glua.LString:
				items = append(items, string(x))
			case *glua.LTable:
				k := strField(x, "key")
				lbl := strField(x, "label")
				if k != "" && lbl != "" {
					items = append(items, k+" "+lbl)
				}
			}
		}
		L.Push(glua.LString(RenderHints(items)))
		return 1
	}))

	rex.RawSetString("tui", tui)
}

func strField(t *glua.LTable, k string) string {
	if s, ok := t.RawGetString(k).(glua.LString); ok {
		return string(s)
	}
	return ""
}

func boolField(t *glua.LTable, k string) bool {
	if b, ok := t.RawGetString(k).(glua.LBool); ok {
		return bool(b)
	}
	return false
}

func intField(t *glua.LTable, k string, def int) int {
	if n, ok := t.RawGetString(k).(glua.LNumber); ok {
		return int(n)
	}
	return def
}

func tableStrings(t *glua.LTable) []string {
	out := make([]string, 0, t.Len())
	for i := 1; i <= t.Len(); i++ {
		out = append(out, t.RawGetInt(i).String())
	}
	return out
}

func padRight(s string, w int) string {
	n := len([]rune(s))
	if n >= w {
		return s
	}
	return s + strings.Repeat(" ", w-n)
}
