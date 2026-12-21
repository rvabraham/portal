package fsbrowser

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
)

const (
	vtRingCap = 1 << 20 // 1 MiB
	listRowY0 = 2       // header (row 0) + divider (row 1)
)

// DragItem matches the com.superlogical.fs.drag/drop item wire schema.
type DragItem struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	MIME string `json:"mime,omitempty"`
	Size *int64 `json:"size,omitempty"`
	Path string `json:"path,omitempty"`
	Data string `json:"data,omitempty"`
}

// DropSendSpec names a target data ref for dropped item upload.
type DropSendSpec struct {
	Item int    `json:"item"`
	Ref  string `json:"ref"`
}

// Options configures a Browser instance.
type Options struct {
	Dir        string
	Cols       uint16
	Rows       uint16
	ColumnView bool
	ShowHidden bool
	OpenFn     func(path string) error
	EmitFn     func(name string, payload any)
}

// Browser is a server-side lipgloss v2 filesystem browser TUI backed by a
// libghostty-vt replica and rex.data.terminal.v1 stream.
type Browser struct {
	mu sync.Mutex

	dir        string
	entries    []Entry
	parent     []Entry
	cursor     int
	scroll     int
	cols       int
	rows       int
	showHidden bool
	columnView bool
	showHelp   bool

	// inline rename state
	renaming    bool
	renameBuf   string
	renameOrig  string
	statusMsg   string
	lastClickAt time.Time
	lastClickIX int

	// hit-test bounds for current column in list/column view
	curColX0 int
	curColX1 int

	openFn func(path string) error
	emitFn func(name string, payload any)

	vt        *ghostty.Terminal
	ring      []byte
	total     uint64
	consumers map[*consumer]bool
	closed    bool
}

type consumer struct {
	sink   server.DataSink
	ch     chan []byte
	stopCh chan struct{}
	once   sync.Once
}

// New creates and renders a new Browser rooted at opts.Dir.
func New(opts Options) (*Browser, error) {
	dir := opts.Dir
	if dir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			dir = h
		} else {
			dir = "."
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	cols := int(opts.Cols)
	if cols <= 0 {
		cols = 100
	}
	rows := int(opts.Rows)
	if rows <= 0 {
		rows = 30
	}
	openFn := opts.OpenFn
	if openFn == nil {
		openFn = OpenWithDefault
	}
	vt, err := ghostty.NewTerminal(uint16(cols), uint16(rows), nil)
	if err != nil {
		return nil, err
	}
	b := &Browser{
		dir:        abs,
		cols:       cols,
		rows:       rows,
		showHidden: opts.ShowHidden,
		columnView: opts.ColumnView,
		openFn:     openFn,
		emitFn:     opts.EmitFn,
		vt:         vt,
		consumers:  map[*consumer]bool{},
	}
	// Enable SGR mouse reporting + hide cursor in rendered frame.
	b.writeFrameLocked([]byte("\x1b[?1000h\x1b[?1006h\x1b[?25l"))
	b.reloadLocked()
	b.renderLocked()
	return b, nil
}

// SetEmitter attaches the session event callback.
func (b *Browser) SetEmitter(fn func(name string, payload any)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.emitFn = fn
}

// Dir returns the directory currently displayed by the browser.
func (b *Browser) Dir() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dir
}

// Selected returns the currently highlighted Entry, if any.
func (b *Browser) Selected() (Entry, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cursor < 0 || b.cursor >= len(b.entries) {
		return Entry{}, false
	}
	return b.entries[b.cursor], true
}

// Close releases the VT replica and disconnects all consumers.
func (b *Browser) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for c := range b.consumers {
		c.once.Do(func() { close(c.stopCh) })
		delete(b.consumers, c)
	}
	b.vt.Close()
}

// Resize updates the viewport dimensions and re-renders.
func (b *Browser) Resize(cols, rows uint16) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || cols == 0 || rows == 0 {
		return nil
	}
	b.cols = int(cols)
	b.rows = int(rows)
	err := b.vt.Resize(cols, rows, 8, 16)
	b.renderLocked()
	return err
}

// Refresh reloads the active directory and re-renders.
func (b *Browser) Refresh() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reloadLocked()
	b.renderLocked()
}

// Capture formats the VT replica as text, vt, or html.
func (b *Browser) Capture(format string, unwrap, trim bool) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, errors.New("browser closed")
	}
	return b.vt.Format(format, unwrap, trim)
}

// HandleKey processes a named key (e.g. "down", "enter", "escape", "backspace", "r").
func (b *Browser) HandleKey(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.handleKeyLocked(key)
	b.renderLocked()
}

// HandleInput processes raw terminal input bytes (keyboard characters, escape sequences, SGR mouse).
func (b *Browser) HandleInput(data string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	i := 0
	for i < len(data) {
		rest := data[i:]
		// SGR mouse sequence
		if strings.HasPrefix(rest, "\x1b[<") {
			if ev, n, ok := parseSGRMouse(rest); ok {
				b.handleMouseLocked(ev)
				i += n
				continue
			}
		}
		// Common CSI arrow / nav sequences
		switch {
		case strings.HasPrefix(rest, "\x1b[A"):
			b.handleKeyLocked("up")
			i += 3
		case strings.HasPrefix(rest, "\x1b[B"):
			b.handleKeyLocked("down")
			i += 3
		case strings.HasPrefix(rest, "\x1b[C"):
			b.handleKeyLocked("right")
			i += 3
		case strings.HasPrefix(rest, "\x1b[D"):
			b.handleKeyLocked("left")
			i += 3
		case strings.HasPrefix(rest, "\x1bOQ"):
			b.handleKeyLocked("f2")
			i += 3
		case strings.HasPrefix(rest, "\x1b[1;2Q"):
			b.handleKeyLocked("f2")
			i += 6
		case rest[0] == '\x1b':
			b.handleKeyLocked("escape")
			i++
		case rest[0] == '\r' || rest[0] == '\n':
			b.handleKeyLocked("enter")
			i++
		case rest[0] == 0x7f || rest[0] == '\b':
			b.handleKeyLocked("backspace")
			i++
		default:
			b.handleKeyLocked(string(rest[0]))
			i++
		}
	}
	b.renderLocked()
}

func (b *Browser) handleKeyLocked(key string) {
	if b.renaming {
		switch key {
		case "escape":
			b.renaming = false
			b.renameBuf = ""
			b.statusMsg = "rename cancelled"
		case "enter":
			b.commitRenameLocked()
		case "backspace":
			if len(b.renameBuf) > 0 {
				r := []rune(b.renameBuf)
				b.renameBuf = string(r[:len(r)-1])
			}
		default:
			if len([]rune(key)) == 1 {
				b.renameBuf += key
			}
		}
		return
	}

	if b.showHelp {
		if key == "?" || key == "escape" || key == "q" {
			b.showHelp = false
		}
		return
	}

	switch key {
	case "j", "down":
		if b.cursor < len(b.entries)-1 {
			b.cursor++
		}
		b.ensureVisibleLocked()
	case "k", "up":
		if b.cursor > 0 {
			b.cursor--
		}
		b.ensureVisibleLocked()
	case "g", "home":
		b.cursor = 0
		b.scroll = 0
	case "G", "end":
		if len(b.entries) > 0 {
			b.cursor = len(b.entries) - 1
		}
		b.ensureVisibleLocked()
	case "l", "right", "enter":
		b.activateSelectedLocked()
	case "h", "left", "backspace", "-":
		b.goParentLocked()
	case ".":
		b.showHidden = !b.showHidden
		b.reloadLocked()
		if b.showHidden {
			b.statusMsg = "showing hidden files"
		} else {
			b.statusMsg = "hiding dotfiles"
		}
	case "v":
		b.columnView = !b.columnView
		if b.columnView {
			b.statusMsg = "column view"
		} else {
			b.statusMsg = "list view"
		}
	case "r", "f2":
		if b.cursor >= 0 && b.cursor < len(b.entries) {
			b.renaming = true
			b.renameOrig = b.entries[b.cursor].Name
			b.renameBuf = b.renameOrig
			b.statusMsg = "rename: enter to save, esc to cancel"
		}
	case "y":
		if b.cursor >= 0 && b.cursor < len(b.entries) {
			p := b.entries[b.cursor].Path
			b.statusMsg = "copied " + p
			if b.emitFn != nil {
				b.emitFn("terminal.clipboard_written", map[string]any{
					"text":  p,
					"bytes": len(p),
				})
			}
		}
	case "?":
		b.showHelp = true
	case "R":
		b.reloadLocked()
		b.statusMsg = "refreshed"
	}
}

func (b *Browser) handleMouseLocked(ev MouseEvent) {
	if ev.Release || b.renaming || b.showHelp {
		return
	}
	switch ev.Button {
	case 64: // wheel up
		if b.cursor > 0 {
			b.cursor--
		}
		b.ensureVisibleLocked()
		return
	case 65: // wheel down
		if b.cursor < len(b.entries)-1 {
			b.cursor++
		}
		b.ensureVisibleLocked()
		return
	case 0: // left click
		idx := b.entryIndexAtLocked(ev.Col, ev.Row)
		if idx < 0 || idx >= len(b.entries) {
			return
		}
		now := time.Now()
		if idx == b.lastClickIX && now.Sub(b.lastClickAt) < 400*time.Millisecond {
			b.cursor = idx
			b.activateSelectedLocked()
			b.lastClickAt = time.Time{}
			return
		}
		b.cursor = idx
		b.lastClickIX = idx
		b.lastClickAt = now
	}
}

func (b *Browser) entryIndexAtLocked(col, row int) int {
	if row < listRowY0 || row >= b.rows-1 {
		return -1
	}
	if col < b.curColX0 || col >= b.curColX1 {
		return -1
	}
	idx := b.scroll + (row - listRowY0)
	if idx < 0 || idx >= len(b.entries) {
		return -1
	}
	return idx
}

func (b *Browser) activateSelectedLocked() {
	if b.cursor < 0 || b.cursor >= len(b.entries) {
		return
	}
	e := b.entries[b.cursor]
	if e.IsDir {
		b.dir = e.Path
		b.cursor = 0
		b.scroll = 0
		b.reloadLocked()
		b.statusMsg = ""
		return
	}
	if err := b.openFn(e.Path); err != nil {
		b.statusMsg = "open failed: " + err.Error()
	} else {
		b.statusMsg = "opened " + e.Name
	}
}

func (b *Browser) goParentLocked() {
	parent := filepath.Dir(b.dir)
	if parent == b.dir {
		return
	}
	prevName := filepath.Base(b.dir)
	b.dir = parent
	b.scroll = 0
	b.reloadLocked()
	for i, e := range b.entries {
		if e.Name == prevName {
			b.cursor = i
			b.ensureVisibleLocked()
			break
		}
	}
}

func (b *Browser) commitRenameLocked() {
	newName := strings.TrimSpace(b.renameBuf)
	b.renaming = false
	if newName == "" || newName == b.renameOrig {
		b.statusMsg = ""
		return
	}
	if strings.ContainsRune(newName, '/') || strings.ContainsRune(newName, filepath.Separator) {
		b.statusMsg = "rename error: name cannot contain path separator"
		return
	}
	oldPath := filepath.Join(b.dir, b.renameOrig)
	newPath := filepath.Join(b.dir, newName)
	if err := os.Rename(oldPath, newPath); err != nil {
		b.statusMsg = "rename error: " + err.Error()
		return
	}
	b.reloadLocked()
	for i, e := range b.entries {
		if e.Name == newName {
			b.cursor = i
			b.ensureVisibleLocked()
			break
		}
	}
	b.statusMsg = fmt.Sprintf("renamed %s → %s", b.renameOrig, newName)
}

func (b *Browser) reloadLocked() {
	entries, err := ReadDir(b.dir, b.showHidden)
	if err != nil {
		b.statusMsg = "error: " + err.Error()
		b.entries = nil
		b.cursor = 0
		return
	}
	b.entries = entries
	if b.cursor >= len(b.entries) {
		if len(b.entries) == 0 {
			b.cursor = 0
		} else {
			b.cursor = len(b.entries) - 1
		}
	}
	parentDir := filepath.Dir(b.dir)
	if parentDir != b.dir {
		b.parent, _ = ReadDir(parentDir, b.showHidden)
	} else {
		b.parent = nil
	}
	b.ensureVisibleLocked()
}

func (b *Browser) visibleRowsLocked() int {
	h := b.rows - 3 // header + divider + status bar
	if h < 1 {
		h = 1
	}
	return h
}

func (b *Browser) ensureVisibleLocked() {
	vis := b.visibleRowsLocked()
	if b.cursor < b.scroll {
		b.scroll = b.cursor
	}
	if b.cursor >= b.scroll+vis {
		b.scroll = b.cursor - vis + 1
	}
	if b.scroll < 0 {
		b.scroll = 0
	}
}

// Drag implements com.superlogical.fs.drag at cell (x, y).
func (b *Browser) Drag(x, y int) []DragItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	idx := b.entryIndexAtLocked(x, y)
	if idx < 0 {
		// Fall back to selected item only when no explicit cell hits a row? No, spec says empty means nothing there.
		return nil
	}
	e := b.entries[idx]
	item := DragItem{
		Name: e.Name,
		Path: e.Path,
	}
	if e.IsDir {
		item.Kind = "directory"
	} else {
		item.Kind = "file"
		sz := e.Size
		item.Size = &sz
		item.MIME = GuessMIME(e.Name)
	}
	return []DragItem{item}
}

// Drop implements com.superlogical.fs.drop. Same-host items carrying Path are
// copied into the displayed directory; remote items return upload ref specs.
func (b *Browser) Drop(items []DragItem) ([]DropSendSpec, error) {
	b.mu.Lock()
	destDir := b.dir
	b.mu.Unlock()

	var sends []DropSendSpec
	copied := 0
	for i, it := range items {
		if it.Kind != "file" && it.Kind != "directory" {
			continue
		}
		if it.Path != "" {
			if _, err := os.Stat(it.Path); err == nil {
				name := it.Name
				if name == "" {
					name = filepath.Base(it.Path)
				}
				dst := filepath.Join(destDir, name)
				if dst != it.Path {
					if err := copyEntry(it.Path, dst); err != nil {
						return nil, err
					}
					copied++
				}
				continue
			}
		}
		sends = append(sends, DropSendSpec{
			Item: i,
			Ref:  fmt.Sprintf("upload:drop-%d-%d", time.Now().UnixNano(), i),
		})
	}
	if copied > 0 {
		b.mu.Lock()
		b.reloadLocked()
		b.statusMsg = fmt.Sprintf("copied %d dropped item(s)", copied)
		b.renderLocked()
		b.mu.Unlock()
	}
	return sends, nil
}

func copyEntry(src, dst string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		if err := os.MkdirAll(dst, fi.Mode().Perm()); err != nil {
			return err
		}
		des, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, de := range des {
			if err := copyEntry(filepath.Join(src, de.Name()), filepath.Join(dst, de.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fi.Mode().Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

// --- lipgloss v2 rendering ---

func (b *Browser) renderLocked() {
	hdrStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#2f4f6f")).Width(b.cols)
	selStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#1e222a")).Background(lipgloss.Color("#61afef"))
	dirStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#61afef"))
	dimStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#7f848e"))
	statusStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#abb2bf")).Background(lipgloss.Color("#21252b")).Width(b.cols)

	var sb strings.Builder
	sb.WriteString("\x1b[H\x1b[2J")

	// Row 0: header bar — preserve the item count and view mode tag even for long paths.
	modeTag := "list"
	if b.columnView {
		modeTag = "columns"
	}
	suffix := fmt.Sprintf("  [%d items | %s]", len(b.entries), modeTag)
	hdr := " " + b.dir + suffix
	if len([]rune(hdr)) > b.cols {
		avail := b.cols - 1 - len([]rune(suffix))
		dirRunes := []rune(b.dir)
		if avail >= 4 && len(dirRunes) > avail {
			hdr = " …" + string(dirRunes[len(dirRunes)-(avail-1):]) + suffix
		} else if avail > 0 && len(dirRunes) > avail {
			hdr = " " + string(dirRunes[len(dirRunes)-avail:]) + suffix
		} else if len([]rune(suffix)) <= b.cols {
			hdr = suffix
		} else {
			r := []rune(hdr)
			hdr = string(r[:b.cols])
		}
	}
	sb.WriteString(hdrStyle.Render(hdr))
	sb.WriteString("\r\n")

	// Row 1: divider
	sb.WriteString(dimStyle.Render(strings.Repeat("─", b.cols)))
	sb.WriteString("\r\n")

	vis := b.visibleRowsLocked()

	if b.showHelp {
		help := []string{
			"Keys:",
			"  j / k / ↑ / ↓   Move selection",
			"  l / → / Enter   Enter directory or open file",
			"  h / ← / -       Parent directory",
			"  g / G           Jump to top / bottom",
			"  .               Toggle hidden files",
			"  r / F2          Rename selected entry",
			"  y               Copy absolute path",
			"  v               Toggle column / list view",
			"  ? / Esc         Close help",
		}
		for row := 0; row < vis; row++ {
			if row < len(help) {
				sb.WriteString(help[row])
			}
			sb.WriteString("\r\n")
		}
	} else if b.columnView && b.cols >= 60 {
		pW := b.cols / 4
		cW := b.cols / 3
		vW := b.cols - pW - cW - 2
		b.curColX0 = pW + 1
		b.curColX1 = pW + 1 + cW

		var preview []string
		if b.cursor >= 0 && b.cursor < len(b.entries) {
			sel := b.entries[b.cursor]
			if sel.IsDir {
				sub, _ := ReadDir(sel.Path, b.showHidden)
				for _, se := range sub {
					preview = append(preview, Symbol(se)+" "+se.Name)
					if len(preview) >= vis {
						break
					}
				}
			} else {
				preview = PreviewLines(sel.Path, vis, vW)
			}
		}

		for row := 0; row < vis; row++ {
			// Parent column
			pText := ""
			if row < len(b.parent) {
				pe := b.parent[row]
				pText = fmt.Sprintf("%s %s", Symbol(pe), pe.Name)
			}
			pText = fitWidth(pText, pW)

			// Current column
			idx := b.scroll + row
			cText := ""
			cIsSel := false
			cIsDir := false
			if idx < len(b.entries) {
				ce := b.entries[idx]
				cIsDir = ce.IsDir
				if b.renaming && idx == b.cursor {
					cText = "✎ " + b.renameBuf + "_"
					cIsSel = true
				} else {
					cText = fmt.Sprintf("%s %s", Symbol(ce), ce.Name)
					cIsSel = idx == b.cursor
				}
			}
			cText = fitWidth(cText, cW)
			if cIsSel {
				cText = selStyle.Render(cText)
			} else if cIsDir {
				cText = dirStyle.Render(cText)
			}

			// Preview column
			vText := ""
			if row < len(preview) {
				vText = preview[row]
			}
			vText = fitWidth(vText, vW)

			sb.WriteString(dimStyle.Render(pText))
			sb.WriteString(dimStyle.Render("│"))
			sb.WriteString(cText)
			sb.WriteString(dimStyle.Render("│"))
			sb.WriteString(vText)
			sb.WriteString("\r\n")
		}
	} else {
		b.curColX0 = 0
		b.curColX1 = b.cols
		for row := 0; row < vis; row++ {
			idx := b.scroll + row
			if idx >= len(b.entries) {
				sb.WriteString("\r\n")
				continue
			}
			e := b.entries[idx]
			sizeStr := "<DIR>"
			if !e.IsDir {
				sizeStr = HumanSize(e.Size)
			}
			nameText := e.Name
			if b.renaming && idx == b.cursor {
				nameText = "✎ " + b.renameBuf + "_"
			} else if e.IsLink && e.Target != "" {
				nameText = fmt.Sprintf("%s -> %s", e.Name, e.Target)
			}
			left := fmt.Sprintf(" %s %s", Symbol(e), nameText)
			right := fmt.Sprintf("%7s  %s ", sizeStr, e.Mode.Perm().String())
			avail := b.cols - len(right)
			if avail < 1 {
				avail = 1
			}
			line := fitWidth(left, avail) + right
			if idx == b.cursor {
				sb.WriteString(selStyle.Render(line))
			} else if e.IsDir {
				sb.WriteString(dirStyle.Render(line))
			} else {
				sb.WriteString(line)
			}
			sb.WriteString("\r\n")
		}
	}

	// Bottom status bar
	status := b.statusMsg
	if status == "" {
		status = " j/k:move  enter:open  h/-:up  .:hidden  r:rename  y:copy path  v:view  ?:help"
	} else {
		status = " " + status
	}
	if len(status) > b.cols {
		status = status[:b.cols]
	}
	sb.WriteString(statusStyle.Render(status))
	b.writeFrameLocked([]byte(sb.String()))
}

func fitWidth(s string, w int) string {
	r := []rune(s)
	if len(r) > w {
		if w <= 1 {
			return string(r[:w])
		}
		return string(r[:w-1]) + "…"
	}
	if len(r) < w {
		return s + strings.Repeat(" ", w-len(r))
	}
	return s
}

func (b *Browser) writeFrameLocked(data []byte) {
	if len(data) == 0 || b.closed {
		return
	}
	b.vt.VTWrite(data)
	b.ring = append(b.ring, data...)
	if len(b.ring) > vtRingCap {
		b.ring = b.ring[len(b.ring)-vtRingCap:]
	}
	b.total += uint64(len(data))
	cp := make([]byte, len(data))
	copy(cp, data)
	for c := range b.consumers {
		select {
		case c.ch <- cp:
		default:
		}
	}
}

// --- server.DataProvider (rex.data.terminal.v1) ---

func (b *Browser) TotalSent() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}

func (b *Browser) RingStart() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total - uint64(len(b.ring))
}

func (b *Browser) Attach(sink server.DataSink, resumeOffset uint64, resume bool, _, _ bool) (server.DetachFunc, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, errors.New("browser closed")
	}
	if !resume {
		if snap, err := b.vt.Snapshot(); err == nil {
			_ = sink.WriteSnapshot(snap)
		}
		_ = sink.WriteControl(map[string]any{"type": "cols_rows", "cols": b.cols, "rows": b.rows})
	} else {
		start := b.total - uint64(len(b.ring))
		if resumeOffset >= start && resumeOffset <= b.total {
			off := int(resumeOffset - start)
			if off < len(b.ring) {
				cp := make([]byte, len(b.ring)-off)
				copy(cp, b.ring[off:])
				_ = sink.WriteRaw(cp)
			}
		}
	}
	c := &consumer{
		sink:   sink,
		ch:     make(chan []byte, 128),
		stopCh: make(chan struct{}),
	}
	b.consumers[c] = true
	go func() {
		for {
			select {
			case <-c.stopCh:
				return
			case data := <-c.ch:
				for len(data) > 0 {
					n := len(data)
					if n > protocol.MaxStreamMessage {
						n = protocol.MaxStreamMessage
					}
					if err := c.sink.WriteRaw(data[:n]); err != nil {
						return
					}
					data = data[n:]
				}
			}
		}
	}()
	return func() {
		c.once.Do(func() {
			close(c.stopCh)
			b.mu.Lock()
			delete(b.consumers, c)
			b.mu.Unlock()
		})
	}, nil
}

// MarshalJSON helper kept for callers wanting clean drag/drop responses.
var _ = json.Marshal
