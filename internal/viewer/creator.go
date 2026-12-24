package viewer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	defaultCols        = 100
	defaultRows        = 30
	vtRingCap          = 2 * 1024 * 1024  // 2 MiB so Kitty image frames replay cleanly
	maxDropData        = 64 * 1024        // 64 KiB total inline data per drop request
	maxDropStreamBytes = 64 * 1024 * 1024 // 64 MiB max per streamed drop item
	defaultDropTTL     = 2 * time.Minute
	maxReadFile        = 8 * 1024 * 1024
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
		Name:          "file",
		Flavor:        brand.FlavorViewerFile,
		Title:         "Viewer",
		Description:   "Shows one file as text, hex, JSON, CSV table, archive, folder, image preview, or info card.",
		OptionsSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"additionalProperties":false}`),
		UI:            []string{"terminal"},
		Drop:          []string{"file", "directory", "text/plain"},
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
			Description  string                    `json:"description"`
			InputSchema  json.RawMessage           `json:"input_schema"`
			OutputSchema json.RawMessage           `json:"output_schema"`
			Action       *server.CreatorActionMeta `json:"action"`
		} `json:"methods"`
		Keys []server.CreatorKey `json:"keys"`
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
			ArgsSchema: m.InputSchema, OutSchema: m.OutputSchema, Action: m.Action,
		})
	}
	api.Keys = parsed.Keys
	return api
}

func (c *Creator) Create(flavor string, options json.RawMessage) (server.BlockImpl, error) {
	if flavor != brand.FlavorViewerFile {
		return nil, server.ErrNotFound("unknown flavor: " + flavor)
	}
	var opts struct {
		Path      string `json:"path"`
		HalfBlock bool   `json:"half_block"`
	}
	if len(options) > 0 {
		_ = json.Unmarshal(options, &opts)
	}
	return &block{
		initPath:        expandHome(opts.Path),
		halfBlockMode:   opts.HalfBlock,
		cols:            defaultCols,
		rows:            defaultRows,
		mode:            modeAuto,
		showTableHeader: true,
		dropTTL:         defaultDropTTL,
		dropMaxBytes:    maxDropStreamBytes,
		drops:           map[string]*dropStreamProvider{},
		conns:           map[*consumer]bool{},
		closeCh:         make(chan struct{}),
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
		return "table"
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

type tabViewMode int

const (
	tabAuto tabViewMode = iota
	tabText
	tabHex
)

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

	vt      *ghostty.Terminal
	ring    []byte
	total   uint64
	conns   map[*consumer]bool
	closed  bool
	closeCh chan struct{}

	cols int
	rows int

	items         []Item
	index         int
	activeMode    viewMode
	mode          viewMode
	tabMode       tabViewMode
	showInfo      bool
	forceHex      bool
	showList        bool
	listScroll      int
	scroll          int
	scrollX         int
	wrap            bool
	showLineNumbers bool
	showTableHeader bool
	filterMode      bool
	filterInput   string
	filterQuery   string
	collapsed     bool // JSON top-level collapse toggle
	errBanner     string
	halfBlockMode bool
	hasKittyImage bool
	lastTitle     string

	// Cached decoded representation for the current item.
	loadedKey     string
	content       []byte
	info          fileMeta
	lines         []string
	modeAuto      viewMode
	csvTable      *csvTable
	archiveStack  []*archiveFrame
	decodedImg    image.Image
	decodedImgFmt string
	imgErr        string

	dropTTL      time.Duration
	dropMaxBytes int64
	drops        map[string]*dropStreamProvider
}

type fileMeta struct {
	Name     string
	Path     string
	RealPath string
	MIME     string
	Size     int64
	Mode     os.FileMode
	ModTime  time.Time
	SHA256   string
	IsDir    bool
	InMem    bool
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
		b.showList = false
		b.loadCurrentLocked()
	}
	b.writeFrameLocked([]byte("\x1b[?25l"))
	title := b.renderLocked()
	emit := b.emit
	b.mu.Unlock()
	if title != "" && emit != nil {
		emit("title_changed", map[string]any{"title": title})
	}
	return nil
}

func (b *block) Close(reason string) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	close(b.closeCh)
	b.resetViewResourcesLocked()
	drops := make([]*dropStreamProvider, 0, len(b.drops))
	for ref, p := range b.drops {
		drops = append(drops, p)
		delete(b.drops, ref)
	}
	for c := range b.conns {
		c.once.Do(func() { close(c.stopCh) })
		delete(b.conns, c)
	}
	if b.hasKittyImage && b.vt != nil {
		b.vt.VTWrite([]byte(kittyClearSeq))
		b.hasKittyImage = false
	}
	if b.vt != nil {
		b.vt.Close()
		b.vt = nil
	}
	b.mu.Unlock()
	for _, p := range drops {
		p.cancel()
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
		b.showList = len(in.Items) > 1
		b.listScroll = 0
		b.loadedKey = ""
		b.loadCurrentLocked()
		if len(b.archiveStack) > 0 && len(b.archiveStack[len(b.archiveStack)-1].entries) > 1 {
			b.showList = true
		}
		title := b.renderLocked()
		emit := b.emit
		b.mu.Unlock()
		if title != "" && emit != nil {
			emit("title_changed", map[string]any{"title": title})
		}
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
		var title string
		var emit func(string, any)
		b.mu.Lock()
		emit = b.emit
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
			p := newDropStreamProvider(
				b.dropMaxBytes,
				b.dropTTL,
				b.closeCh,
				func(data []byte) {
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
					if b.closed {
						b.mu.Unlock()
						return
					}
					delete(b.drops, ref)
					b.items = []Item{{Kind: "data", Name: nm, MIME: mt, Size: &sz, Data: data}}
					b.index = 0
					b.showList = false
					b.loadedKey = ""
					b.loadCurrentLocked()
					t := b.renderLocked()
					em := b.emit
					b.mu.Unlock()
					if t != "" && em != nil {
						em("title_changed", map[string]any{"title": t})
					}
				},
				func(err error) {
					b.mu.Lock()
					delete(b.drops, ref)
					if err != nil && !b.closed {
						b.errBanner = sanitizeSingleLine("drop failed: " + err.Error())
						b.renderLocked()
					}
					b.mu.Unlock()
				},
				func() {
					b.mu.Lock()
					delete(b.drops, ref)
					b.mu.Unlock()
				},
			)
			b.drops[ref] = p
			sends = append(sends, DropSendSpec{Item: i, Ref: ref})
		}
		if len(newItems) > 0 {
			b.items = newItems
			b.index = 0
			b.showList = len(newItems) > 1
			b.listScroll = 0
			b.loadedKey = ""
			b.loadCurrentLocked()
			title = b.renderLocked()
		}
		b.mu.Unlock()
		if title != "" && emit != nil {
			emit("title_changed", map[string]any{"title": title})
		}
		if len(sends) > 0 {
			return map[string]any{"send": sends}, nil
		}
		return map[string]any{}, nil

	case "capture", "format":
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
		if res, ok, err := b.handleActionMethod(name, args); ok {
			return res, err
		}
		return nil, server.ErrNotFound("unknown method: " + name)
	}
}

func (b *block) handleInput(s string) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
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
		case strings.HasPrefix(rest, "\x1b[C"):
			b.handleKeyLocked("right")
			i += 3
		case strings.HasPrefix(rest, "\x1b[D"):
			b.handleKeyLocked("left")
			i += 3
		case strings.HasPrefix(rest, "\x1b[5~"):
			b.handleKeyLocked("page_up")
			i += 4
		case strings.HasPrefix(rest, "\x1b[6~"):
			b.handleKeyLocked("page_down")
			i += 4
		case strings.HasPrefix(rest, "\x1b[H"):
			b.handleKeyLocked("home")
			i += 3
		case strings.HasPrefix(rest, "\x1b[F"):
			b.handleKeyLocked("end")
			i += 3
		case rest[0] == '\x1b':
			b.handleKeyLocked("escape")
			i++
		case rest[0] == '\t':
			b.handleKeyLocked("tab")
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
	title := b.renderLocked()
	emit := b.emit
	b.mu.Unlock()
	if title != "" && emit != nil {
		emit("title_changed", map[string]any{"title": title})
	}
}

func (b *block) handleKey(key string) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.handleKeyLocked(strings.ToLower(key))
	title := b.renderLocked()
	emit := b.emit
	b.mu.Unlock()
	if title != "" && emit != nil {
		emit("title_changed", map[string]any{"title": title})
	}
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
				r := []rune(b.filterInput)
				b.filterInput = string(r[:len(r)-1])
			}
		default:
			if len([]rune(key)) == 1 && key[0] >= 0x20 && key[0] != 0x7f {
				b.filterInput += key
			}
		}
		return
	}

	pageSize := b.rows - 3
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
		b.scroll = 1 << 22
	case "n":
		b.showList = !b.showList
	case "tab":
		b.showInfo = false
		b.forceHex = false
		b.scroll = 0
		switch b.modeAuto {
		case modeJSON, modeCSV:
			switch b.tabMode {
			case tabAuto:
				b.tabMode = tabText
			case tabText:
				b.tabMode = tabHex
			default:
				b.tabMode = tabAuto
			}
		case modeText:
			if b.tabMode == tabHex {
				b.tabMode = tabAuto
			} else {
				b.tabMode = tabHex
			}
		case modeHex:
			if b.tabMode == tabText {
				b.tabMode = tabHex
			} else {
				b.tabMode = tabText
			}
		case modeImage:
			if b.tabMode == tabHex {
				b.tabMode = tabAuto
			} else {
				b.tabMode = tabHex
			}
		default:
			if b.tabMode == tabHex {
				b.tabMode = tabAuto
			} else {
				b.tabMode = tabHex
			}
		}
		b.rebuildViewLocked()
	case "h":
		b.showInfo = false
		b.forceHex = !b.forceHex
		if b.forceHex {
			b.tabMode = tabHex
		} else {
			b.tabMode = tabAuto
		}
		b.scroll = 0
		b.rebuildViewLocked()
	case "i":
		b.showInfo = !b.showInfo
		b.scroll = 0
		b.rebuildViewLocked()
	case "c":
		if b.modeAuto == modeJSON && b.tabMode == tabAuto {
			b.collapsed = !b.collapsed
			b.scroll = 0
			b.rebuildViewLocked()
		}
	case "/":
		b.filterMode = true
		b.filterInput = b.filterQuery
	case "enter", "l", "right":
		// Re-drill into root archive summary after popping out with backspace.
		if len(b.archiveStack) == 0 && b.modeAuto == modeArchive && len(b.content) > 0 {
			nested, err := openArchive(b.info.Name, b.info.MIME, b.content, 0)
			if err != nil {
				b.errBanner = sanitizeSingleLine(err.Error())
				return
			}
			b.archiveStack = append(b.archiveStack, nested)
			if len(nested.entries) > 0 {
				b.showList = len(nested.entries) > 1 || len(b.items) > 1
				b.loadArchiveEntryLocked(nested, 0)
			} else {
				b.lines = []string{"  (empty archive)"}
			}
			return
		}
		// Drill into nested archive entry inside the current archive stack.
		if len(b.archiveStack) > 0 && b.modeAuto == modeArchive && len(b.content) > 0 {
			top := b.archiveStack[len(b.archiveStack)-1]
			if top.selected >= 0 && top.selected < len(top.entries) {
				ent := top.entries[top.selected]
				mt := filetype.DetectFromNameAndBytes(ent.Name, b.content)
				if isArchiveNameOrMIME(ent.Name, mt) {
					nested, err := openArchive(filepath.Base(ent.Name), mt, b.content, len(b.archiveStack))
					if err != nil {
						b.errBanner = sanitizeSingleLine(err.Error())
						return
					}
					b.archiveStack = append(b.archiveStack, nested)
					if len(nested.entries) > 0 {
						b.loadArchiveEntryLocked(nested, 0)
					} else {
						b.lines = []string{"  (empty archive)"}
					}
					return
				}
			}
		}
	case "backspace":
		if len(b.archiveStack) > 0 {
			b.archiveStack = b.archiveStack[:len(b.archiveStack)-1]
			if len(b.archiveStack) > 0 {
				parent := b.archiveStack[len(b.archiveStack)-1]
				b.loadArchiveEntryLocked(parent, parent.selected)
			} else {
				// Popped out of root archive back to sibling file list.
				b.loadedKey = ""
				b.loadCurrentLocked()
				if len(b.archiveStack) > 0 {
					// If root item itself is an archive, stay on its summary instead of looping.
					b.archiveStack = nil
					b.modeAuto = modeArchive
					b.errBanner = ""
					b.lines = renderArchiveSummary(b.info.Name, b.info.MIME, b.content)
				}
			}
		}
	case "[":
		if len(b.archiveStack) > 0 {
			top := b.archiveStack[len(b.archiveStack)-1]
			if len(top.entries) > 1 {
				next := (top.selected - 1 + len(top.entries)) % len(top.entries)
				b.loadArchiveEntryLocked(top, next)
			}
			return
		}
		if len(b.items) > 1 {
			b.index = (b.index - 1 + len(b.items)) % len(b.items)
			b.loadedKey = ""
			b.loadCurrentLocked()
		}
	case "]":
		if len(b.archiveStack) > 0 {
			top := b.archiveStack[len(b.archiveStack)-1]
			if len(top.entries) > 1 {
				next := (top.selected + 1) % len(top.entries)
				b.loadArchiveEntryLocked(top, next)
			}
			return
		}
		if len(b.items) > 1 {
			b.index = (b.index + 1) % len(b.items)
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
		} else if key == "q" && b.exited != nil {
			go b.exited(0, "")
		}
	}
}

func (b *block) breadcrumbPathLocked() string {
	var parts []string
	for _, fr := range b.archiveStack {
		parts = append(parts, fr.name)
		if fr.selected >= 0 && fr.selected < len(fr.entries) {
			if fr == b.archiveStack[len(b.archiveStack)-1] {
				parts = append(parts, filepath.Base(fr.entries[fr.selected].Name))
			}
		}
	}
	return strings.Join(parts, " · ")
}

func (b *block) activeTitleLocked() string {
	if len(b.archiveStack) > 0 {
		top := b.archiveStack[len(b.archiveStack)-1]
		if top.selected >= 0 && top.selected < len(top.entries) {
			return sanitizeTitle(filepath.Base(top.entries[top.selected].Name))
		}
		return sanitizeTitle(top.name)
	}
	if b.info.Name != "" {
		return sanitizeTitle(b.info.Name)
	}
	if b.info.Path != "" {
		return sanitizeTitle(filepath.Base(b.info.Path))
	}
	return ""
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

func (b *block) siblingListLocked() (names []string, active int, inArchive bool) {
	if len(b.archiveStack) > 0 {
		top := b.archiveStack[len(b.archiveStack)-1]
		names = make([]string, len(top.entries))
		for i, e := range top.entries {
			names[i] = e.DisplayName
		}
		return names, top.selected, true
	}
	names = make([]string, len(b.items))
	for i, it := range b.items {
		nm := it.Name
		if nm == "" && it.Path != "" {
			nm = filepath.Base(it.Path)
		}
		names[i] = sanitizeSingleLine(nm)
	}
	return names, b.index, false
}

// renderLocked writes one complete VT frame matching Rex's minimal viewer chrome
// and returns a new title string when the active title changed.
func (b *block) renderLocked() string {
	if b.closed || b.vt == nil {
		return ""
	}
	w := b.cols
	if w < 20 {
		w = 20
	}
	h := b.rows
	if h < 6 {
		h = 6
	}

	titleBold := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#c0caf5"))
	dimStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#7f8794"))
	divStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#414868"))
	selItemStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#c0caf5"))
	itemDimStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#9aa5ce"))
	keyStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#c0caf5"))
	errStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff6b6b")).Bold(true)

	var sb strings.Builder
	// Clear prior Kitty image placements so stale images never linger on redraw.
	if b.hasKittyImage {
		sb.WriteString(kittyClearSeq)
		b.hasKittyImage = false
	}
	sb.WriteString("\x1b[2J\x1b[H")

	// Emit OSC 2 title sequence when active file changes.
	var changedTitle string
	curTitle := b.activeTitleLocked()
	if curTitle != "" && curTitle != b.lastTitle {
		b.lastTitle = curTitle
		changedTitle = curTitle
		sb.WriteString("\x1b]2;" + curTitle + "\x07")
	}

	if len(b.items) == 0 && b.errBanner == "" {
		sb.WriteString(titleBold.Render("Viewer") + "\r\n")
		sb.WriteString("\r\n")
		sb.WriteString(dimStyle.Render("  No file open. Call com.superlogical.viewer.open or drop a file here.") + "\r\n")
		b.writeFrameLocked([]byte(sb.String()))
		return changedTitle
	}

	bodyRows := h - 2
	if b.filterMode || b.filterQuery != "" {
		bodyRows--
	}
	if bodyRows < 1 {
		bodyRows = 1
	}

	// Determine left sibling list width.
	sibNames, sibActive, inArchive := b.siblingListLocked()
	showList := b.showList && len(sibNames) > 0 && w >= 44
	listW := 0
	if showList {
		switch {
		case w <= 80:
			listW = 16
		case w <= 120:
			listW = 20
		default:
			listW = 24
		}
	}
	mainColOffset := 1
	mainW := w
	if showList {
		mainColOffset = listW + 2 // 1-based column right after "│"
		mainW = w - listW - 1
		if mainW < 8 {
			mainW = 8
		}
	}

	// Prepare main pane lines + right header metadata.
	var visible []string
	var rightMeta string
	var kittySeq string

	isImageRender := b.errBanner == "" && !b.showInfo && b.activeMode == modeImage && b.decodedImg != nil
	if b.errBanner != "" {
		visible = []string{" " + errStyle.Render(sanitizeSingleLine(b.errBanner))}
		rightMeta = b.activeMode.String()
	} else if !b.showInfo && b.activeMode == modeCSV && b.csvTable != nil {
		var firstVis, lastVis, totalRows int
		visible, firstVis, lastVis, totalRows, b.scroll = b.csvTable.viewportLines(b.scroll, bodyRows, b.filterQuery)
		if totalRows == 0 {
			rightMeta = "table  0/0"
		} else {
			rightMeta = fmt.Sprintf("table  %d-%d/%d", firstVis, lastVis, totalRows)
		}
	} else if isImageRender {
		ib := b.decodedImg.Bounds()
		rightMeta = fmt.Sprintf("image  %d x %d", ib.Dx(), ib.Dy())
		if b.halfBlockMode {
			visible = renderImageHalfBlocks(b.decodedImg, mainW-1, bodyRows*2)
		} else {
			seq, err := encodeKittyImage(b.decodedImg, 2, mainColOffset, mainW, bodyRows)
			if err != nil {
				visible = []string{" " + errStyle.Render(sanitizeSingleLine("image encode error: "+err.Error()))}
			} else {
				kittySeq = seq
			}
		}
	} else {
		rawLines := b.lines
		if b.filterQuery != "" && !b.showInfo {
			q := strings.ToLower(b.filterQuery)
			var matched []string
			for _, ln := range rawLines {
				if strings.Contains(strings.ToLower(ln), q) {
					matched = append(matched, ln)
				}
			}
			rawLines = matched
		}
		total := len(rawLines)
		maxScroll := total - bodyRows
		if maxScroll < 0 {
			maxScroll = 0
		}
		if b.scroll > maxScroll {
			b.scroll = maxScroll
		}
		end := b.scroll + bodyRows
		if end > total {
			end = total
		}
		visible = rawLines[b.scroll:end]
		if (b.showLineNumbers || b.scrollX > 0) && !b.showInfo {
			adj := make([]string, len(visible))
			for i, ln := range visible {
				s := ln
				if b.scrollX > 0 {
					rs := []rune(s)
					if b.scrollX < len(rs) {
						s = string(rs[b.scrollX:])
					} else {
						s = ""
					}
				}
				if b.showLineNumbers {
					s = fmt.Sprintf("%4d │ %s", b.scroll+i+1, s)
				}
				adj[i] = s
			}
			visible = adj
		}

		modeLabel := b.activeMode.String()
		if b.showInfo {
			modeLabel = "info"
		}
		if b.showInfo {
			rightMeta = "info"
		} else if total == 0 {
			rightMeta = fmt.Sprintf("%s  0/0", modeLabel)
		} else {
			rightMeta = fmt.Sprintf("%s  %d-%d/%d", modeLabel, b.scroll+1, end, total)
		}
	}

	// Row 0: minimal header ("minified.json · 4 of 5" left, "json  1-14/245" right).
	var hdrLeftPlain string
	var hdrLeftStyled string
	if inArchive {
		bc := b.breadcrumbPathLocked()
		top := b.archiveStack[len(b.archiveStack)-1]
		pos := fmt.Sprintf(" · %d of %d", top.selected+1, len(top.entries))
		hdrLeftPlain = bc + pos
		hdrLeftStyled = titleBold.Render(bc) + dimStyle.Render(pos)
	} else {
		nm := sanitizeSingleLine(b.info.Name)
		if nm == "" {
			nm = sanitizeSingleLine(filepath.Base(b.info.Path))
		}
		if len(b.items) > 1 {
			pos := fmt.Sprintf(" · %d of %d", b.index+1, len(b.items))
			hdrLeftPlain = nm + pos
			hdrLeftStyled = titleBold.Render(nm) + dimStyle.Render(pos)
		} else {
			hdrLeftPlain = nm
			hdrLeftStyled = titleBold.Render(nm)
		}
	}
	rightLen := len([]rune(rightMeta))
	leftLen := len([]rune(hdrLeftPlain))
	gap := w - leftLen - rightLen
	if gap < 1 {
		availLeft := w - rightLen - 1
		if availLeft < 4 {
			availLeft = 4
		}
		hdrLeftStyled = titleBold.Render(truncateEnd(hdrLeftPlain, availLeft))
		gap = w - len([]rune(truncateEnd(hdrLeftPlain, availLeft))) - rightLen
		if gap < 1 {
			gap = 1
		}
	}
	sb.WriteString(hdrLeftStyled + strings.Repeat(" ", gap) + dimStyle.Render(rightMeta) + "\r\n")

	// Maintain sibling list scroll window so active item stays visible.
	if showList {
		if sibActive < b.listScroll {
			b.listScroll = sibActive
		}
		if sibActive >= b.listScroll+bodyRows {
			b.listScroll = sibActive - bodyRows + 1
		}
		if b.listScroll < 0 {
			b.listScroll = 0
		}
	}

	// Render body rows with optional left sibling list + vertical divider.
	for row := 0; row < bodyRows; row++ {
		if showList {
			idx := b.listScroll + row
			nameMax := listW - 3 // "❯ " + 1 trailing pad
			if nameMax < 4 {
				nameMax = 4
			}
			var cell string
			if idx < len(sibNames) {
				nm := sibNames[idx]
				if inArchive {
					nm = truncateMiddle(nm, nameMax)
				} else {
					nm = truncateEnd(nm, nameMax)
				}
				padded := padRight(nm, nameMax)
				if idx == sibActive {
					cell = selItemStyle.Render("❯ " + padded + " ")
				} else {
					cell = itemDimStyle.Render("  " + padded + " ")
				}
			} else {
				cell = strings.Repeat(" ", listW)
			}
			sb.WriteString(cell + divStyle.Render("│"))
		}
		if row < len(visible) {
			sb.WriteString(visible[row])
		}
		sb.WriteString("\r\n")
	}

	// Optional live filter bar.
	if b.filterMode {
		sb.WriteString(fmt.Sprintf(" /%s_%s\r\n", sanitizeSingleLine(b.filterInput), dimStyle.Render("  enter confirm · esc clear")))
	} else if b.filterQuery != "" {
		sb.WriteString(dimStyle.Render(fmt.Sprintf(" filter: %s (Esc to clear)", sanitizeSingleLine(b.filterQuery))) + "\r\n")
	}

	// Minimal dotted footer.
	tabLabel := "hex"
	switch b.activeMode {
	case modeJSON, modeCSV:
		tabLabel = "text"
	case modeHex:
		if b.modeAuto == modeJSON {
			tabLabel = "json"
		} else if b.modeAuto == modeCSV {
			tabLabel = "table"
		} else if b.modeAuto == modeImage {
			tabLabel = "image"
		} else {
			tabLabel = "text"
		}
	case modeText:
		tabLabel = "hex"
	case modeImage:
		tabLabel = "hex"
	}
	hint := func(k, lbl string) string {
		return keyStyle.Render(k) + " " + dimStyle.Render(lbl)
	}
	sep := dimStyle.Render(" · ")
	parts := []string{
		hint("]", "next"),
		hint("[", "previous"),
		hint("n", "list"),
	}
	if inArchive {
		parts = append(parts, hint("backspace", "out"))
	}
	if b.activeMode == modeText || b.activeMode == modeJSON || b.activeMode == modeCSV {
		parts = append(parts, hint("/", "filter"))
	}
	parts = append(parts, hint("tab", tabLabel), hint("i", "details"))
	sb.WriteString(strings.Join(parts, sep))

	// Emit Kitty graphics overlay AFTER clearing/drawing chrome so it sits cleanly
	// in the right image pane area without overlapping the left sibling list.
	if kittySeq != "" {
		sb.WriteString(kittySeq)
		b.hasKittyImage = true
	}

	b.writeFrameLocked([]byte(sb.String()))
	return changedTitle
}

// --- dropStreamProvider (rex.data.bytes.v1) ---

type dropStreamProvider struct {
	maxBytes int64
	closeCh  <-chan struct{}
	onData   func([]byte)
	onError  func(error)
	onDone   func()

	claimed  atomic.Bool
	received atomic.Int64

	mu       sync.Mutex
	timer    *time.Timer
	cancelFn context.CancelFunc
}

func newDropStreamProvider(
	maxBytes int64,
	ttl time.Duration,
	closeCh <-chan struct{},
	onData func([]byte),
	onError func(error),
	onDone func(),
) *dropStreamProvider {
	if maxBytes <= 0 {
		maxBytes = maxDropStreamBytes
	}
	d := &dropStreamProvider{
		maxBytes: maxBytes,
		closeCh:  closeCh,
		onData:   onData,
		onError:  onError,
		onDone:   onDone,
	}
	if ttl > 0 {
		d.timer = time.AfterFunc(ttl, func() {
			if d.claimed.CompareAndSwap(false, true) {
				if d.onDone != nil {
					d.onDone()
				}
			}
		})
	}
	return d
}

func (d *dropStreamProvider) cancel() {
	d.mu.Lock()
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	fn := d.cancelFn
	d.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (d *dropStreamProvider) Attach(sink server.DataSink, resumeOffset uint64, resume bool, _, _ bool) (server.DetachFunc, error) {
	return nil, errors.New("drop ref only supports rex.data.bytes.v1")
}

func (d *dropStreamProvider) TotalSent() uint64 { return uint64(d.received.Load()) }
func (d *dropStreamProvider) RingStart() uint64 { return 0 }

func (d *dropStreamProvider) ServeBytes(ctx context.Context, stream server.BytesStream) error {
	if !d.claimed.CompareAndSwap(false, true) {
		return errors.New("drop ref already claimed or expired")
	}
	sctx, cancel := context.WithCancel(ctx)
	d.mu.Lock()
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.cancelFn = cancel
	d.mu.Unlock()
	defer cancel()

	// Cancel reading if the owning viewer block closes mid-transfer.
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	if d.closeCh != nil {
		go func() {
			select {
			case <-d.closeCh:
				cancel()
			case <-stopWatch:
			}
		}()
	}

	var buf bytes.Buffer
	var total int64
	for {
		if err := sctx.Err(); err != nil {
			if d.onError != nil {
				d.onError(err)
			}
			return err
		}
		chunk, eof, err := stream.ReadChunk()
		if err != nil {
			if d.onError != nil {
				d.onError(err)
			}
			return err
		}
		if eof {
			break
		}
		if total+int64(len(chunk)) > d.maxBytes {
			limitErr := fmt.Errorf("dropped item exceeds %s limit", humanSize(d.maxBytes))
			if d.onError != nil {
				d.onError(limitErr)
			}
			return limitErr
		}
		buf.Write(chunk)
		total += int64(len(chunk))
		d.received.Store(total)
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
	return truncateEnd(s, w)
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fk", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}
