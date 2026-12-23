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
	listRowY0 = 1       // row 0 = minimal header, row 1 = first entry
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
	Dir         string
	Cols        uint16
	Rows        uint16
	ColumnView  bool
	ShowHidden  bool
	OpenFn      func(path string) error
	OpenItemsFn func(items []Entry, index int) error
	EmitFn      func(name string, payload any)
	CloseFn     func()
}

// Browser is a server-side lipgloss v2 filesystem browser TUI backed by a
// libghostty-vt replica and rex.data.terminal.v1 stream.
type Browser struct {
	mu sync.Mutex

	dir         string
	allEntries  []Entry
	entries     []Entry // filtered view of allEntries
	parent      []Entry
	hiddenCount int
	cursor      int
	scroll      int
	cols        int
	rows        int
	showHidden  bool
	columnView  bool
	showHelp    bool
	lastTitle   string

	// live filter state ('/')
	filterMode  bool
	filterQuery string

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

	// hasSelection is true once a UI stream attaches or a user/action moves selection.
	hasSelection bool

	openFn      func(path string) error
	openItemsFn func(items []Entry, index int) error
	emitFn      func(name string, payload any)
	closeFn     func()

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

type openRequest struct {
	entry Entry
	items []Entry
	index int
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
		dir:         abs,
		cols:        cols,
		rows:        rows,
		showHidden:  opts.ShowHidden,
		columnView:  opts.ColumnView,
		openFn:      openFn,
		openItemsFn: opts.OpenItemsFn,
		emitFn:      opts.EmitFn,
		closeFn:     opts.CloseFn,
		vt:          vt,
		consumers:   map[*consumer]bool{},
	}
	// Enable SGR mouse reporting + hide cursor in rendered frame.
	b.writeFrameLocked([]byte("\x1b[?1000h\x1b[?1006h\x1b[?25l"))
	b.reloadLocked()
	title := b.renderLocked()
	emit := b.emitFn
	if title != "" && emit != nil {
		emit("title_changed", map[string]any{"title": title})
	}
	return b, nil
}

// SetEmitter attaches the session event callback.
func (b *Browser) SetEmitter(fn func(name string, payload any)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.emitFn = fn
}

// SetCloseFn attaches the block exit callback invoked by 'q'.
func (b *Browser) SetCloseFn(fn func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closeFn = fn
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
	if !b.hasSelection || b.cursor < 0 || b.cursor >= len(b.entries) {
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
	b.reloadLocked()
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	if title != "" && emit != nil {
		emit("title_changed", map[string]any{"title": title})
	}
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
	b.HandleKeyWithOpen(key, nil)
}

// HandleKeyWithOpen processes a named key using openItemsFn (if non-nil) to
// dispatch file opens without holding Browser.mu.
func (b *Browser) HandleKeyWithOpen(key string, openItemsFn func(items []Entry, index int) error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	req, wantClose := b.handleKeyLocked(key)
	b.hasSelection = len(b.entries) > 0
	title := b.renderLocked()
	emit := b.emitFn
	closeFn := b.closeFn
	fallbackItems := b.openItemsFn
	fallbackOne := b.openFn
	b.mu.Unlock()

	if title != "" && emit != nil {
		emit("title_changed", map[string]any{"title": title})
	}
	if req != nil {
		b.dispatchOpen(req, openItemsFn, fallbackItems, fallbackOne)
	}
	if wantClose && closeFn != nil {
		go closeFn()
	}
}

// HandleInput processes raw terminal input bytes (keyboard characters, escape sequences, SGR mouse).
func (b *Browser) HandleInput(data string) {
	b.HandleInputWithOpen(data, nil)
}

// HandleInputWithOpen processes raw terminal input bytes using openItemsFn (if
// non-nil) to dispatch file opens without holding Browser.mu.
func (b *Browser) HandleInputWithOpen(data string, openItemsFn func(items []Entry, index int) error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	var reqs []*openRequest
	wantClose := false
	i := 0
	for i < len(data) {
		rest := data[i:]
		// SGR mouse sequence
		if strings.HasPrefix(rest, "\x1b[<") {
			if ev, n, ok := parseSGRMouse(rest); ok {
				if req := b.handleMouseLocked(ev); req != nil {
					reqs = append(reqs, req)
				}
				i += n
				continue
			}
		}
		// Common CSI arrow / nav sequences
		switch {
		case strings.HasPrefix(rest, "\x1b[A"):
			r, cl := b.handleKeyLocked("up")
			if r != nil {
				reqs = append(reqs, r)
			}
			wantClose = wantClose || cl
			i += 3
		case strings.HasPrefix(rest, "\x1b[B"):
			r, cl := b.handleKeyLocked("down")
			if r != nil {
				reqs = append(reqs, r)
			}
			wantClose = wantClose || cl
			i += 3
		case strings.HasPrefix(rest, "\x1b[C"):
			r, cl := b.handleKeyLocked("right")
			if r != nil {
				reqs = append(reqs, r)
			}
			wantClose = wantClose || cl
			i += 3
		case strings.HasPrefix(rest, "\x1b[D"):
			r, cl := b.handleKeyLocked("left")
			if r != nil {
				reqs = append(reqs, r)
			}
			wantClose = wantClose || cl
			i += 3
		case strings.HasPrefix(rest, "\x1bOQ"):
			r, cl := b.handleKeyLocked("f2")
			if r != nil {
				reqs = append(reqs, r)
			}
			wantClose = wantClose || cl
			i += 3
		case strings.HasPrefix(rest, "\x1b[1;2Q"):
			r, cl := b.handleKeyLocked("f2")
			if r != nil {
				reqs = append(reqs, r)
			}
			wantClose = wantClose || cl
			i += 6
		case rest[0] == '\x1b':
			r, cl := b.handleKeyLocked("escape")
			if r != nil {
				reqs = append(reqs, r)
			}
			wantClose = wantClose || cl
			i++
		case rest[0] == '\r' || rest[0] == '\n':
			r, cl := b.handleKeyLocked("enter")
			if r != nil {
				reqs = append(reqs, r)
			}
			wantClose = wantClose || cl
			i++
		case rest[0] == 0x7f || rest[0] == '\b':
			r, cl := b.handleKeyLocked("backspace")
			if r != nil {
				reqs = append(reqs, r)
			}
			wantClose = wantClose || cl
			i++
		default:
			r, cl := b.handleKeyLocked(string(rest[0]))
			if r != nil {
				reqs = append(reqs, r)
			}
			wantClose = wantClose || cl
			i++
		}
	}
	title := b.renderLocked()
	b.hasSelection = len(b.entries) > 0
	emit := b.emitFn
	closeFn := b.closeFn
	fallbackItems := b.openItemsFn
	fallbackOne := b.openFn
	b.mu.Unlock()

	if title != "" && emit != nil {
		emit("title_changed", map[string]any{"title": title})
	}
	for _, req := range reqs {
		b.dispatchOpen(req, openItemsFn, fallbackItems, fallbackOne)
	}
	if wantClose && closeFn != nil {
		go closeFn()
	}
}

func (b *Browser) dispatchOpen(
	req *openRequest,
	callItemsFn func(items []Entry, index int) error,
	optItemsFn func(items []Entry, index int) error,
	singleFn func(path string) error,
) {
	var err error
	switch {
	case callItemsFn != nil:
		err = callItemsFn(req.items, req.index)
	case optItemsFn != nil:
		err = optItemsFn(req.items, req.index)
	case singleFn != nil:
		err = singleFn(req.entry.Path)
	}
	b.mu.Lock()
	if !b.closed {
		if err != nil {
			b.statusMsg = "open failed: " + err.Error()
		} else {
			b.statusMsg = "opened " + req.entry.Name
		}
		b.renderLocked()
	}
	b.mu.Unlock()
}

func (b *Browser) handleKeyLocked(key string) (*openRequest, bool) {
	if b.filterMode {
		switch key {
		case "escape":
			b.filterMode = false
			b.filterQuery = ""
			b.applyFilterLocked()
			b.statusMsg = ""
		case "enter":
			b.filterMode = false
			b.statusMsg = ""
		case "backspace":
			if len(b.filterQuery) > 0 {
				r := []rune(b.filterQuery)
				b.filterQuery = string(r[:len(r)-1])
				b.applyFilterLocked()
			}
		default:
			if len([]rune(key)) == 1 && key[0] >= 0x20 && key[0] != 0x7f {
				b.filterQuery += key
				b.applyFilterLocked()
			}
		}
		return nil, false
	}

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
		return nil, false
	}

	if b.showHelp {
		if key == "?" || key == "escape" || key == "q" {
			b.showHelp = false
		}
		return nil, false
	}

	switch key {
	case "j", "down":
		if b.cursor < len(b.entries)-1 {
			b.cursor++
		}
		b.statusMsg = ""
		b.ensureVisibleLocked()
	case "k", "up":
		if b.cursor > 0 {
			b.cursor--
		}
		b.statusMsg = ""
		b.ensureVisibleLocked()
	case "g", "home":
		b.cursor = 0
		b.scroll = 0
		b.statusMsg = ""
	case "G", "end":
		if len(b.entries) > 0 {
			b.cursor = len(b.entries) - 1
		}
		b.statusMsg = ""
		b.ensureVisibleLocked()
	case "l", "right", "enter":
		return b.activateSelectedLocked(), false
	case "h", "left", "backspace", "-":
		b.goParentLocked()
	case "/":
		b.filterMode = true
		b.statusMsg = ""
	case "escape":
		if b.filterQuery != "" {
			b.filterQuery = ""
			b.applyFilterLocked()
			b.statusMsg = ""
		}
	case ".":
		b.showHidden = !b.showHidden
		b.reloadLocked()
		b.statusMsg = ""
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
	case "q":
		return nil, true
	}
	return nil, false
}

func (b *Browser) handleMouseLocked(ev MouseEvent) *openRequest {
	if ev.Release || b.renaming || b.showHelp || b.filterMode {
		return nil
	}
	switch ev.Button {
	case 64: // wheel up
		if b.cursor > 0 {
			b.cursor--
		}
		b.ensureVisibleLocked()
		return nil
	case 65: // wheel down
		if b.cursor < len(b.entries)-1 {
			b.cursor++
		}
		b.ensureVisibleLocked()
		return nil
	case 0: // left click
		idx := b.entryIndexAtLocked(ev.Col, ev.Row)
		if idx < 0 || idx >= len(b.entries) {
			return nil
		}
		now := time.Now()
		if idx == b.lastClickIX && now.Sub(b.lastClickAt) < 400*time.Millisecond {
			b.cursor = idx
			b.lastClickAt = time.Time{}
			return b.activateSelectedLocked()
		}
		b.cursor = idx
		b.lastClickIX = idx
		b.lastClickAt = now
	}
	return nil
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

func (b *Browser) activateSelectedLocked() *openRequest {
	if b.cursor < 0 || b.cursor >= len(b.entries) {
		return nil
	}
	e := b.entries[b.cursor]
	if e.IsDir {
		b.dir = e.Path
		b.cursor = 0
		b.scroll = 0
		b.filterQuery = ""
		b.filterMode = false
		b.reloadLocked()
		b.statusMsg = ""
		return nil
	}
	// Collect sibling non-directory entries so viewer.file gets the full sibling list.
	var items []Entry
	selIdx := 0
	for _, ent := range b.entries {
		if ent.IsDir {
			continue
		}
		if ent.Path == e.Path {
			selIdx = len(items)
		}
		items = append(items, ent)
	}
	if len(items) == 0 {
		items = []Entry{e}
		selIdx = 0
	}
	return &openRequest{entry: e, items: items, index: selIdx}
}

func (b *Browser) goParentLocked() {
	parent := filepath.Dir(b.dir)
	if parent == b.dir {
		return
	}
	prevName := filepath.Base(b.dir)
	b.dir = parent
	b.scroll = 0
	b.filterQuery = ""
	b.filterMode = false
	b.reloadLocked()
	for i, e := range b.entries {
		if e.Name == prevName {
			b.cursor = i
			b.ensureVisibleLocked()
			break
		}
	}
	b.statusMsg = ""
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
	entries, hiddenCount, err := ReadDirWithHiddenCount(b.dir, b.showHidden)
	if err != nil {
		b.statusMsg = "error: " + err.Error()
		b.allEntries = nil
		b.entries = nil
		b.hiddenCount = 0
		b.cursor = 0
		return
	}
	b.allEntries = entries
	b.hiddenCount = hiddenCount
	b.applyFilterLocked()
	parentDir := filepath.Dir(b.dir)
	if parentDir != b.dir {
		b.parent, _ = ReadDir(parentDir, b.showHidden)
	} else {
		b.parent = nil
	}
	b.ensureVisibleLocked()
}

func (b *Browser) applyFilterLocked() {
	if b.filterQuery == "" {
		b.entries = b.allEntries
	} else {
		q := strings.ToLower(b.filterQuery)
		filtered := make([]Entry, 0, len(b.allEntries))
		for _, e := range b.allEntries {
			if strings.Contains(strings.ToLower(e.Name), q) {
				filtered = append(filtered, e)
			}
		}
		b.entries = filtered
	}
	if b.cursor >= len(b.entries) {
		if len(b.entries) == 0 {
			b.cursor = 0
		} else {
			b.cursor = len(b.entries) - 1
		}
	}
	b.ensureVisibleLocked()
}

func (b *Browser) visibleRowsLocked() int {
	h := b.rows - 2 // row 0 minimal header + bottom footer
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

// --- lipgloss v2 minimal Rex-style rendering ---

func displayPath(p string) string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		if p == h {
			return "~"
		}
		if strings.HasPrefix(p, h+string(filepath.Separator)) {
			return "~" + p[len(h):]
		}
	}
	return p
}

func stylePerms(mode os.FileMode) string {
	perm := mode.Perm().String()
	// Strip leading file-type char ('d', 'l', '-') so we show 9 chars: rwxr-xr-x.
	if len(perm) == 10 {
		perm = perm[1:]
	}
	rStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#e0af68"))
	wStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#f7768e"))
	xStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#9ece6a"))
	dStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#565f89"))
	var sb strings.Builder
	for i := 0; i < len(perm); i++ {
		c := perm[i]
		switch c {
		case 'r':
			sb.WriteString(rStyle.Render("r"))
		case 'w':
			sb.WriteString(wStyle.Render("w"))
		case 'x', 's', 't':
			sb.WriteString(xStyle.Render(string(c)))
		default:
			sb.WriteString(dStyle.Render(string(c)))
		}
	}
	return sb.String()
}

func styleForKind(k FileKind) lipgloss.Style {
	switch k {
	case KindDir:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#6ea8fe"))
	case KindImage:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#c084fc"))
	case KindArchive:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#fb7185"))
	case KindDoc:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#4ade80"))
	case KindLink:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#22d3ee"))
	case KindBrokenLink:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#f7768e"))
	case KindExec:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#86efac"))
	default:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("#d8dee9"))
	}
}

func (b *Browser) renderLocked() string {
	selStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#1a1b26")).Background(lipgloss.Color("#d8cee8"))
	dimStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#7f848e"))
	pathBold := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#c0caf5"))
	keyStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#c0caf5"))
	errStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#f7768e"))
	divStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#414868"))

	var sb strings.Builder
	sb.WriteString("\x1b[H\x1b[2J")

	// Emit OSC 2 live title on directory change.
	dispDir := sanitizeName(displayPath(b.dir))
	changedTitle := ""
	if dispDir != b.lastTitle {
		b.lastTitle = dispDir
		changedTitle = dispDir
		oscSafe := strings.ReplaceAll(dispDir, ";", ":")
		sb.WriteString("\x1b]2;" + oscSafe + "\x07")
	}

	// Row 0: minimal header ("~/demo/files" left, "1/6 · 1 hidden" right).
	posStr := "0/0"
	if len(b.entries) > 0 {
		posStr = fmt.Sprintf("%d/%d", b.cursor+1, len(b.entries))
	}
	rightParts := []string{posStr}
	if !b.showHidden && b.hiddenCount > 0 {
		rightParts = append(rightParts, fmt.Sprintf("%d hidden", b.hiddenCount))
	}
	if b.filterQuery != "" {
		rightParts = append(rightParts, "filter:"+sanitizeName(b.filterQuery))
	}
	if b.columnView {
		rightParts = append(rightParts, "columns")
	}
	rightPlain := strings.Join(rightParts, " · ")

	var leftPlain, leftStyled string
	if dispDir == "~" || dispDir == "/" {
		leftPlain = dispDir
		leftStyled = pathBold.Render(dispDir)
	} else {
		parentPart := filepath.Dir(dispDir)
		basePart := filepath.Base(dispDir)
		if !strings.HasSuffix(parentPart, "/") {
			parentPart += "/"
		}
		leftPlain = parentPart + basePart
		leftStyled = dimStyle.Render(parentPart) + pathBold.Render(basePart)
	}
	leftLen := len([]rune(leftPlain))
	rightLen := len([]rune(rightPlain))
	gap := b.cols - leftLen - rightLen
	if gap < 1 {
		avail := b.cols - rightLen - 1
		if avail >= 4 && leftLen > avail {
			r := []rune(leftPlain)
			short := "…" + string(r[len(r)-(avail-1):])
			leftStyled = pathBold.Render(short)
			gap = b.cols - len([]rune(short)) - rightLen
		}
		if gap < 1 {
			gap = 1
		}
	}
	sb.WriteString(leftStyled + strings.Repeat(" ", gap) + dimStyle.Render(rightPlain) + "\r\n")

	vis := b.visibleRowsLocked()

	if b.showHelp {
		help := []string{
			"Keys:",
			"  j / k / ↑ / ↓   Move selection",
			"  l / → / Enter   Enter directory or open file",
			"  h / ← / -       Parent directory",
			"  /               Live filter entries",
			"  g / G           Jump to top / bottom",
			"  .               Toggle hidden files",
			"  r / F2          Rename selected entry",
			"  y               Copy absolute path",
			"  v               Toggle column / list view",
			"  q               Close browser",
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
					preview = append(preview, Symbol(se)+" "+sanitizeName(se.Name))
					if len(preview) >= vis {
						break
					}
				}
			} else {
				preview = PreviewLines(sel.Path, vis, vW)
			}
		}

		for row := 0; row < vis; row++ {
			pText := ""
			if row < len(b.parent) {
				pe := b.parent[row]
				pText = fmt.Sprintf("%s %s", Symbol(pe), sanitizeName(pe.Name))
			}
			pText = fitWidth(pText, pW)

			idx := b.scroll + row
			cText := ""
			cIsSel := false
			cKind := KindRegular
			if idx < len(b.entries) {
				ce := b.entries[idx]
				cKind = Classify(ce)
				if b.renaming && idx == b.cursor {
					cText = "✎ " + sanitizeName(b.renameBuf) + "_"
					cIsSel = true
				} else {
					cText = fmt.Sprintf("%s %s", Symbol(ce), sanitizeName(ce.Name))
					cIsSel = idx == b.cursor
				}
			}
			cText = fitWidth(cText, cW)
			if cIsSel {
				cText = selStyle.Render(cText)
			} else {
				cText = styleForKind(cKind).Render(cText)
			}

			vText := ""
			if row < len(preview) {
				vText = preview[row]
			}
			vText = fitWidth(vText, vW)

			sb.WriteString(dimStyle.Render(pText))
			sb.WriteString(divStyle.Render("│"))
			sb.WriteString(cText)
			sb.WriteString(divStyle.Render("│"))
			sb.WriteString(vText)
			sb.WriteString("\r\n")
		}
	} else {
		b.curColX0 = 0
		b.curColX1 = b.cols
		if len(b.entries) == 0 {
			emptyMsg := "(empty)"
			if b.filterQuery != "" {
				emptyMsg = "(no matches)"
			}
			sb.WriteString(dimStyle.Render(emptyMsg) + "\r\n")
			for row := 1; row < vis; row++ {
				sb.WriteString("\r\n")
			}
		} else {
			for row := 0; row < vis; row++ {
				idx := b.scroll + row
				if idx >= len(b.entries) {
					sb.WriteString("\r\n")
					continue
				}
				e := b.entries[idx]
				kind := Classify(e)
				sizeStr := "-"
				if !e.IsDir && !e.IsLink {
					sizeStr = HumanSize(e.Size)
				}
				mtimeStr := FormatModTime(e.ModTime)
				permPlain := e.Mode.Perm().String()
				if len(permPlain) == 10 {
					permPlain = permPlain[1:]
				}
				rightPlain := fmt.Sprintf("%6s  %s  %s", sizeStr, mtimeStr, permPlain)
				avail := b.cols - len([]rune(rightPlain)) - 2
				if avail < 8 {
					avail = 8
				}

				nameDisp := sanitizeName(e.Name)
				if b.renaming && idx == b.cursor {
					nameDisp = "✎ " + sanitizeName(b.renameBuf) + "_"
				} else if e.IsDir && !e.IsLink {
					nameDisp += "/"
				}
				linkSuffix := ""
				linkSuffixStyled := ""
				if e.IsLink && e.Target != "" {
					tgt := sanitizeName(e.Target)
					linkSuffix = " -> " + tgt
					if e.LinkBroken {
						linkSuffixStyled = errStyle.Render(" -> " + tgt)
					} else {
						linkSuffixStyled = dimStyle.Render(" -> " + tgt)
					}
				}

				marker := "  "
				if idx == b.cursor {
					marker = "❯ "
				}
				sym := Symbol(e)
				if idx == b.cursor {
					leftFull := marker + sym + " " + nameDisp + linkSuffix
					leftFitted := fitWidth(leftFull, avail)
					line := leftFitted + "  " + rightPlain
					sb.WriteString(selStyle.Render(fitWidth(line, b.cols)))
				} else {
					prefixPlain := marker + sym + " " + nameDisp
					totalLeftPlain := prefixPlain + linkSuffix
					prefixRunes := []rune(totalLeftPlain)
					var leftRendered string
					if len(prefixRunes) > avail {
						// Truncate preserving name and as much target as fits.
						if linkSuffix != "" {
							shortFull := fitWidth(totalLeftPlain, avail)
							pLen := len([]rune(prefixPlain))
							if pLen >= avail {
								leftRendered = styleForKind(kind).Render(shortFull)
							} else {
								rem := avail - pLen
								shortTgt := fitWidth(linkSuffix, rem)
								if e.LinkBroken {
									leftRendered = styleForKind(kind).Render(prefixPlain) + errStyle.Render(shortTgt)
								} else {
									leftRendered = styleForKind(kind).Render(prefixPlain) + dimStyle.Render(shortTgt)
								}
							}
						} else {
							leftRendered = styleForKind(kind).Render(fitWidth(prefixPlain, avail))
						}
					} else {
						pad := strings.Repeat(" ", avail-len(prefixRunes))
						leftRendered = styleForKind(kind).Render(prefixPlain) + linkSuffixStyled + pad
					}
					sb.WriteString(leftRendered + "  " + dimStyle.Render(fmt.Sprintf("%6s  %s", sizeStr, mtimeStr)) + "  " + stylePerms(e.Mode))
				}
				sb.WriteString("\r\n")
			}
		}
	}

	// Bottom minimal dotted footer.
	if b.filterMode {
		sb.WriteString(fmt.Sprintf("/%s_%s", sanitizeName(b.filterQuery), dimStyle.Render("  enter confirm · esc clear")))
	} else if b.statusMsg != "" {
		sb.WriteString(dimStyle.Render(fitWidth(sanitizeName(b.statusMsg), b.cols)) + "")
	} else {
		hint := func(k, lbl string) string {
			return keyStyle.Render(k) + " " + dimStyle.Render(lbl)
		}
		sep := dimStyle.Render(" · ")
		parts := []string{
			hint("enter", "open"),
			hint("h", "up"),
			hint("/", "filter"),
			hint("y", "copy path"),
			hint(".", "hidden"),
			hint("q", "close"),
		}
		sb.WriteString(strings.Join(parts, sep) + "")
	}

	b.writeFrameLocked([]byte(sb.String()))
	return changedTitle
}

func fitWidth(s string, w int) string {
	r := []rune(s)
	if len(r) > w {
		if w <= 0 {
			return ""
		}
		if w == 1 {
			return string(r[:1])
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
	b.hasSelection = len(b.entries) > 0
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
