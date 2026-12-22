// Package viewer implements the com.superlogical.viewer built-in block creator
// and its com.superlogical.viewer.file terminal-mode TUI viewer.
package viewer

import (
	"bytes"
	"context"
	"encoding/base64"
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
	"github.com/google/uuid"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/sdk/filetype"
)

const (
	defaultCols = 100
	defaultRows = 30
	vtRingCap   = 256 * 1024
	maxDropData = 64 * 1024 // 64 KiB total inline data per drop request
	maxReadFile = 8 * 1024 * 1024
)

// Item represents an open or dropped entry shown by the viewer.
type Item struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	MIME string `json:"mime,omitempty"`
	Path string `json:"path,omitempty"`
	Size *int64 `json:"size,omitempty"`
	Data []byte `json:"-"`
}

// DragItem matches the rev 64 drop input schema.
type DragItem struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	MIME string `json:"mime,omitempty"`
	Size *int64 `json:"size,omitempty"`
	Path string `json:"path,omitempty"`
	Data string `json:"data,omitempty"`
	Ref  string `json:"ref,omitempty"`
}

// DropSendSpec matches the rev 64 drop output send entry.
type DropSendSpec struct {
	Item int    `json:"item"`
	Ref  string `json:"ref"`
}

// Creator implements server.Creator for com.superlogical.viewer.
type Creator struct{}

// NewCreator returns a new viewer block creator.
func NewCreator() *Creator { return &Creator{} }

func (c *Creator) Name() string  { return brand.CreatorViewer }
func (c *Creator) Title() string { return "Viewer" }
func (c *Creator) Description() string {
	return "Shows a file on the machine where the block is running."
}

func (c *Creator) Flavors() []server.FlavorInfo {
	return []server.FlavorInfo{{
		Name:        "file",
		Flavor:      brand.FlavorViewerFile,
		Title:       "Viewer",
		Description: "Shows one file as text, hex, JSON, CSV table, archive, folder, image preview, or info card.",
		OptionsSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"additionalProperties":false}`),
		UI:          []string{"terminal"},
		Drop:        []string{"file", "directory", "text/plain"},
		Open: []server.OpenClaim{{
			Types: []string{"*/*"},
			Rank:  "fallback",
			Many:  true,
		}},
	}}
}

func (c *Creator) API() server.CreatorAPI {
	api := server.CreatorAPI{Events: map[string]json.RawMessage{}}
	cr, ok := schema.CreatorByName(brand.CreatorViewer)
	if !ok {
		return api
	}
	var parsed struct {
		Events  map[string]json.RawMessage `json:"events"`
		Methods map[string]struct {
			Description  string          `json:"description"`
			InputSchema  json.RawMessage `json:"input_schema"`
			OutputSchema json.RawMessage `json:"output_schema"`
		} `json:"methods"`
	}
	if err := json.Unmarshal(cr.API, &parsed); err != nil {
		return api
	}
	for k, v := range parsed.Events {
		api.Events[k] = v
	}
	for name, m := range parsed.Methods {
		api.Methods = append(api.Methods, server.CreatorMethod{
			Name: name, Description: m.Description, Invoke: brand.CreatorViewer + "." + name,
			ArgsSchema: m.InputSchema, OutSchema: m.OutputSchema,
		})
	}
	return api
}

func (c *Creator) Create(flavor string, options json.RawMessage) (server.BlockImpl, error) {
	if flavor != brand.FlavorViewerFile {
		return nil, server.ErrNotFound("unknown flavor: " + flavor)
	}
	var opts struct {
		Path string `json:"path"`
	}
	if len(options) > 0 {
		_ = json.Unmarshal(options, &opts)
	}
	return &block{
		initPath: expandHome(opts.Path),
		cols:     defaultCols,
		rows:     defaultRows,
		mode:     modeAuto,
		drops:    map[string]*dropStreamProvider{},
		conns:    map[*consumer]bool{},
	}, nil
}

type viewMode int

const (
	modeAuto viewMode = iota
	modeText
	modeHex
	modeJSON
	modeCSV
	modeArchive
	modeFolder
	modeImage
	modeInfo
)

func (m viewMode) String() string {
	switch m {
	case modeText:
		return "text"
	case modeHex:
		return "hex"
	case modeJSON:
		return "json"
	case modeCSV:
		return "csv"
	case modeArchive:
		return "archive"
	case modeFolder:
		return "folder"
	case modeImage:
		return "image"
	case modeInfo:
		return "info"
	default:
		return "auto"
	}
}

type consumer struct {
	sink   server.DataSink
	ch     chan []byte
	stopCh chan struct{}
	once   sync.Once
}

type block struct {
	mu       sync.Mutex
	initPath string
	blockID  string
	emit     func(name string, payload any)
	exited   func(code int, msg string)

	vt     *ghostty.Terminal
	ring   []byte
	total  uint64
	conns  map[*consumer]bool
	closed bool

	cols int
	rows int

	items       []Item
	index       int
	activeMode  viewMode
	mode        viewMode
	showInfo    bool
	forceHex    bool
	scroll      int
	filterMode  bool
	filterInput string
	filterQuery string
	collapsed   bool // JSON top-level collapse toggle
	errBanner   string

	// Cached decoded representation for the current item.
	loadedKey string
	content   []byte
	info      fileMeta
	lines     []string
	modeAuto  viewMode

	drops map[string]*dropStreamProvider
}

type fileMeta struct {
	Name    string
	Path    string
	MIME    string
	Size    int64
	Mode    os.FileMode
	ModTime time.Time
	SHA256  string
	IsDir   bool
	InMem   bool
}

func (b *block) Start(ctx context.Context, blockID string) error {
	vt, err := ghostty.NewTerminal(defaultCols, defaultRows, &ghostty.Effects{
		WritePty: func([]byte) {},
	})
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.blockID = blockID
	b.vt = vt
	if b.initPath != "" {
		b.items = []Item{{
			Kind: itemKind(b.initPath),
			Name: filepath.Base(b.initPath),
			Path: b.initPath,
		}}
		b.index = 0
		b.loadCurrentLocked()
	}
	b.writeFrameLocked([]byte("\x1b[?25l"))
	b.renderLocked()
	b.mu.Unlock()
	return nil
}

func (b *block) Close(reason string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	for c := range b.conns {
		c.once.Do(func() { close(c.stopCh) })
		delete(b.conns, c)
	}
	if b.vt != nil {
		b.vt.Close()
		b.vt = nil
	}
	return nil
}

func (b *block) SetEmitter(emit func(name string, payload any)) {
	b.mu.Lock()
	b.emit = emit
	b.mu.Unlock()
}

func (b *block) SetExited(fn func(exitCode int, err string)) {
	b.mu.Lock()
	b.exited = fn
	b.mu.Unlock()
}

func (b *block) DataRef(id string) (server.DataProvider, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id == "terminal" && !b.closed && b.vt != nil {
		return b, true
	}
	p, ok := b.drops[id]
	return p, ok
}

func (b *block) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	switch name {
	case "open":
		var in struct {
			Items []Item `json:"items"`
			Index int    `json:"index"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if len(in.Items) == 0 {
			return nil, server.ErrBadRequest("input: validating: items must be non-empty")
		}
		if in.Index < 0 || in.Index >= len(in.Items) {
			return nil, server.ErrBadRequest("input: validating: index out of range")
		}
		cur := in.Items[in.Index]
		if cur.Kind != "file" && cur.Kind != "directory" {
			return map[string]any{"declined": true}, nil
		}
		if cur.Path == "" {
			return map[string]any{"declined": true}, nil
		}
		p := expandHome(cur.Path)
		if _, err := os.Stat(p); err != nil {
			return nil, server.ErrRefused(fmt.Sprintf("cannot open %s: %v", p, err))
		}
		for i := range in.Items {
			in.Items[i].Path = expandHome(in.Items[i].Path)
			if in.Items[i].Name == "" && in.Items[i].Path != "" {
				in.Items[i].Name = filepath.Base(in.Items[i].Path)
			}
		}
		b.mu.Lock()
		b.items = in.Items
		b.index = in.Index
		b.scroll = 0
		b.filterQuery = ""
		b.filterMode = false
		b.showInfo = false
		b.forceHex = false
		b.loadedKey = ""
		b.loadCurrentLocked()
		b.renderLocked()
		b.mu.Unlock()
		return map[string]any{}, nil

	case "drop":
		var in struct {
			At *struct {
				X int `json:"x"`
				Y int `json:"y"`
			} `json:"at"`
			Items []DragItem `json:"items"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if len(in.Items) == 0 {
			return map[string]any{}, nil
		}
		// Never allow forwarded source refs, and enforce 64 KiB total inline data.
		totalInline := 0
		decoded := make([][]byte, len(in.Items))
		for i, it := range in.Items {
			if it.Ref != "" {
				return nil, server.ErrBadRequest("drop items must not forward source ref")
			}
			if it.Data != "" {
				raw, err := base64.StdEncoding.DecodeString(it.Data)
				if err != nil {
					return nil, server.ErrBadRequest("invalid base64 data: " + err.Error())
				}
				totalInline += len(raw)
				if totalInline > maxDropData {
					return nil, server.ErrBadRequest("total inline drop data exceeds 64 KiB limit")
				}
				decoded[i] = raw
			}
		}

		var newItems []Item
		var sends []DropSendSpec
		b.mu.Lock()
		for i, it := range in.Items {
			if it.Path != "" {
				newItems = append(newItems, Item{
					Kind: it.Kind,
					Name: it.Name,
					MIME: it.MIME,
					Size: it.Size,
					Path: expandHome(it.Path),
				})
				continue
			}
			if len(decoded[i]) > 0 {
				nm := it.Name
				if nm == "" {
					nm = "dropped-data"
				}
				mt := it.MIME
				if mt == "" {
					mt = filetype.DetectFromNameAndBytes(nm, decoded[i])
				}
				sz := int64(len(decoded[i]))
				newItems = append(newItems, Item{
					Kind: "data",
					Name: nm,
					MIME: mt,
					Size: &sz,
					Data: decoded[i],
				})
				continue
			}
			// Request content stream via a new target-side data ref.
			ref := "drop:" + uuid.NewString()
			itemCopy := it
			p := &dropStreamProvider{
				onData: func(data []byte) {
					nm := itemCopy.Name
					if nm == "" {
						nm = "dropped-stream"
					}
					mt := itemCopy.MIME
					if mt == "" {
						mt = filetype.DetectFromNameAndBytes(nm, data)
					}
					sz := int64(len(data))
					b.mu.Lock()
					delete(b.drops, ref)
					b.items = []Item{{Kind: "data", Name: nm, MIME: mt, Size: &sz, Data: data}}
					b.index = 0
					b.scroll = 0
					b.loadedKey = ""
					b.loadCurrentLocked()
					b.renderLocked()
					b.mu.Unlock()
				},
			}
			b.drops[ref] = p
			sends = append(sends, DropSendSpec{Item: i, Ref: ref})
		}
		if len(newItems) > 0 {
			b.items = newItems
			b.index = 0
			b.scroll = 0
			b.filterQuery = ""
			b.showInfo = false
			b.forceHex = false
			b.loadedKey = ""
			b.loadCurrentLocked()
			b.renderLocked()
		}
		b.mu.Unlock()
		if len(sends) > 0 {
			return map[string]any{"send": sends}, nil
		}
		return map[string]any{}, nil

	case "capture":
		var in struct {
			Format string `json:"format"`
			Unwrap bool   `json:"unwrap"`
			Trim   bool   `json:"trim"`
		}
		_ = json.Unmarshal(args, &in)
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.closed || b.vt == nil {
			return nil, errors.New("viewer closed")
		}
		raw, err := b.vt.Format(in.Format, in.Unwrap, in.Trim)
		if err != nil {
			return nil, err
		}
		return map[string]any{"content": string(raw)}, nil

	case "input":
		var in struct {
			Data string `json:"data"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(args, &in)
		s := in.Data
		if s == "" {
			s = in.Text
		}
		b.handleInput(s)
		return map[string]any{}, nil

	case "send_key":
		var in struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(args, &in)
		b.handleKey(in.Key)
		return map[string]any{}, nil

	case "resize":
		var in struct {
			Cols uint16 `json:"cols"`
			Rows uint16 `json:"rows"`
		}
		_ = json.Unmarshal(args, &in)
		b.mu.Lock()
		defer b.mu.Unlock()
		if !b.closed && b.vt != nil && in.Cols > 0 && in.Rows > 0 {
			b.cols = int(in.Cols)
			b.rows = int(in.Rows)
			_ = b.vt.Resize(in.Cols, in.Rows, 8, 16)
			b.renderLocked()
		}
		return map[string]any{}, nil

	default:
		return nil, server.ErrNotFound("unknown method: " + name)
	}
}

func (b *block) handleInput(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	i := 0
	for i < len(s) {
		rest := s[i:]
		switch {
		case strings.HasPrefix(rest, "\x1b[A"):
			b.handleKeyLocked("up")
			i += 3
		case strings.HasPrefix(rest, "\x1b[B"):
			b.handleKeyLocked("down")
			i += 3
		case strings.HasPrefix(rest, "\x1b[5~"):
			b.handleKeyLocked("page_up")
			i += 4
		case strings.HasPrefix(rest, "\x1b[6~"):
			b.handleKeyLocked("page_down")
			i += 4
		case rest[0] == '\x1b':
			b.handleKeyLocked("escape")
			i++
		case rest[0] == '\r' || rest[0] == '\n':
			b.handleKeyLocked("enter")
			i++
		case rest[0] == 0x7f || rest[0] == 0x08:
			b.handleKeyLocked("backspace")
			i++
		default:
			b.handleKeyLocked(string(rest[0]))
			i++
		}
	}
	b.renderLocked()
}

func (b *block) handleKey(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.handleKeyLocked(strings.ToLower(key))
	b.renderLocked()
}

func (b *block) handleKeyLocked(key string) {
	if b.filterMode {
		switch key {
		case "escape":
			b.filterMode = false
			b.filterInput = ""
			b.filterQuery = ""
			b.scroll = 0
		case "enter":
			b.filterMode = false
			b.filterQuery = b.filterInput
			b.scroll = 0
		case "backspace":
			if len(b.filterInput) > 0 {
				b.filterInput = b.filterInput[:len(b.filterInput)-1]
			}
		default:
			if len(key) == 1 && key[0] >= 0x20 && key[0] <= 0x7e {
				b.filterInput += key
			}
		}
		return
	}

	pageSize := b.rows - 4
	if pageSize < 1 {
		pageSize = 1
	}

	switch key {
	case "j", "down":
		b.scroll++
	case "k", "up":
		if b.scroll > 0 {
			b.scroll--
		}
	case "d", "page_down", "pgdn":
		b.scroll += pageSize
	case "u", "page_up", "pgup":
		b.scroll -= pageSize
		if b.scroll < 0 {
			b.scroll = 0
		}
	case "g", "home":
		b.scroll = 0
	case "shift+g", "end":
		b.scroll = 1 << 20
	case "h":
		b.showInfo = false
		b.forceHex = !b.forceHex
		b.scroll = 0
		b.rebuildViewLocked()
	case "i":
		b.showInfo = !b.showInfo
		b.scroll = 0
		b.rebuildViewLocked()
	case "c":
		if b.modeAuto == modeJSON {
			b.collapsed = !b.collapsed
			b.scroll = 0
			b.rebuildViewLocked()
		}
	case "/":
		b.filterMode = true
		b.filterInput = b.filterQuery
	case "[":
		if len(b.items) > 1 {
			b.index = (b.index - 1 + len(b.items)) % len(b.items)
			b.scroll = 0
			b.filterQuery = ""
			b.forceHex = false
			b.showInfo = false
			b.loadedKey = ""
			b.loadCurrentLocked()
		}
	case "]":
		if len(b.items) > 1 {
			b.index = (b.index + 1) % len(b.items)
			b.scroll = 0
			b.filterQuery = ""
			b.forceHex = false
			b.showInfo = false
			b.loadedKey = ""
			b.loadCurrentLocked()
		}
	case "q", "escape":
		if b.showInfo {
			b.showInfo = false
			b.rebuildViewLocked()
		} else if b.filterQuery != "" {
			b.filterQuery = ""
			b.scroll = 0
		} else if b.exited != nil {
			go b.exited(0, "")
		}
	}
}

// --- server.DataProvider ---

func (b *block) TotalSent() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}

func (b *block) RingStart() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total - uint64(len(b.ring))
}

func (b *block) Attach(sink server.DataSink, resumeOffset uint64, resume bool, _, _ bool) (server.DetachFunc, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.vt == nil {
		return nil, errors.New("viewer closed")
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
	b.conns[c] = true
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
			delete(b.conns, c)
			b.mu.Unlock()
		})
	}, nil
}

func (b *block) writeFrameLocked(data []byte) {
	if len(data) == 0 || b.closed || b.vt == nil {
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
	for c := range b.conns {
		select {
		case c.ch <- cp:
		default:
		}
	}
}

func (b *block) renderLocked() {
	if b.closed || b.vt == nil {
		return
	}
	w := b.cols
	if w < 20 {
		w = 20
	}
	h := b.rows
	if h < 6 {
		h = 6
	}

	headerStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#2b3a67"))
	footerStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#b0b7c3")).Background(lipgloss.Color("#1f2430"))
	dimStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#7f8794"))
	errStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff6b6b")).Bold(true)

	var sb strings.Builder
	sb.WriteString("\x1b[2J\x1b[H")

	if len(b.items) == 0 {
		sb.WriteString(headerStyle.Render(padRight(" Viewer", w)) + "\r\n")
		sb.WriteString("\r\n")
		sb.WriteString(dimStyle.Render("  No file open. Call com.superlogical.viewer.open or drop a file here.") + "\r\n")
		b.writeFrameLocked([]byte(sb.String()))
		return
	}

	title := b.info.Name
	if title == "" {
		title = filepath.Base(b.info.Path)
	}
	modeLabel := b.activeMode.String()
	if b.showInfo {
		modeLabel = "info"
	}
	pos := ""
	if len(b.items) > 1 {
		pos = fmt.Sprintf(" [%d/%d]", b.index+1, len(b.items))
	}
	hdr := fmt.Sprintf(" %s%s  (%s | %s | %s)", title, pos, b.info.MIME, humanSize(b.info.Size), modeLabel)
	sb.WriteString(headerStyle.Render(padRight(truncate(hdr, w), w)) + "\r\n")

	bodyRows := h - 2
	if b.filterMode || b.filterQuery != "" {
		bodyRows--
	}
	if bodyRows < 1 {
		bodyRows = 1
	}

	if b.errBanner != "" {
		sb.WriteString(errStyle.Render(" "+b.errBanner) + "\r\n")
	} else {
		visible := b.lines
		if b.filterQuery != "" && !b.showInfo {
			q := strings.ToLower(b.filterQuery)
			var matched []string
			for _, ln := range b.lines {
				if strings.Contains(strings.ToLower(ln), q) {
					matched = append(matched, ln)
				}
			}
			visible = matched
		}
		maxScroll := len(visible) - bodyRows
		if maxScroll < 0 {
			maxScroll = 0
		}
		if b.scroll > maxScroll {
			b.scroll = maxScroll
		}
		end := b.scroll + bodyRows
		if end > len(visible) {
			end = len(visible)
		}
		for i := b.scroll; i < end; i++ {
			sb.WriteString(visible[i] + "\x1b[K\r\n")
		}
		for i := end - b.scroll; i < bodyRows; i++ {
			sb.WriteString("\x1b[K\r\n")
		}
	}

	if b.filterMode {
		sb.WriteString(fmt.Sprintf(" /%s_\x1b[K\r\n", b.filterInput))
	} else if b.filterQuery != "" {
		sb.WriteString(dimStyle.Render(fmt.Sprintf(" filter: %s (Esc to clear)", b.filterQuery)) + "\x1b[K\r\n")
	}

	hints := " j/k scroll  / filter  h hex  i info  [/] prev/next  q back/quit"
	sb.WriteString(footerStyle.Render(padRight(truncate(hints, w), w)))
	b.writeFrameLocked([]byte(sb.String()))
}

type dropStreamProvider struct {
	onData func([]byte)
}

func (d *dropStreamProvider) Attach(sink server.DataSink, resumeOffset uint64, resume bool, _, _ bool) (server.DetachFunc, error) {
	return func() {}, nil
}
func (d *dropStreamProvider) TotalSent() uint64 { return 0 }
func (d *dropStreamProvider) RingStart() uint64 { return 0 }
func (d *dropStreamProvider) ServeBytes(ctx context.Context, stream server.BytesStream) error {
	var buf bytes.Buffer
	if _, err := server.ReadAllBytes(stream, &buf); err != nil {
		return err
	}
	if d.onData != nil {
		d.onData(buf.Bytes())
	}
	return stream.WriteEOF()
}

func expandHome(p string) string {
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
	}
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func itemKind(p string) string {
	if fi, err := os.Stat(p); err == nil && fi.IsDir() {
		return "directory"
	}
	return "file"
}

func padRight(s string, w int) string {
	n := len([]rune(s))
	if n >= w {
		return s
	}
	return s + strings.Repeat(" ", w-n)
}

func truncate(s string, w int) string {
	r := []rune(s)
	if len(r) <= w {
		return s
	}
	if w <= 1 {
		return string(r[:w])
	}
	return string(r[:w-1]) + "…"
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fK", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

var _ = io.EOF
