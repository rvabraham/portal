// Package luablock implements the Lua custom block runtime: blocks defined
// in Lua scripts using rex.block.define and rex.tui.*, executed with a
// per-call watchdog timeout and rendered into server-side libghostty-vt
// replicas over rex.data.terminal.v1.
package luablock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	glua "github.com/yuin/gopher-lua"

	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/tui/luatui"
)

const (
	defaultCols     = 80
	defaultRows     = 24
	defaultWatchdog = 2 * time.Second
	vtRingCap       = 256 * 1024
)

// Runtime owns a Lua VM hosting custom block creators and instances.
type Runtime struct {
	mu       sync.Mutex
	L        *glua.LState
	srv      *server.Server
	watchdog time.Duration
	creators map[string]*luaCreator
	blocks   map[string]*luaBlock
	closed   bool
}

// NewRuntime creates a Lua custom block runtime bound to srv's creator registry.
func NewRuntime(srv *server.Server) *Runtime {
	L := glua.NewState(glua.Options{SkipOpenLibs: false})
	rt := &Runtime{
		L:        L,
		srv:      srv,
		watchdog: defaultWatchdog,
		creators: map[string]*luaCreator{},
		blocks:   map[string]*luaBlock{},
	}
	rt.installAPI()
	return rt
}

// SetWatchdog configures the maximum execution duration for any Lua callback.
func (rt *Runtime) SetWatchdog(d time.Duration) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if d > 0 {
		rt.watchdog = d
	}
}

// Close shuts down the Lua VM and unregisters its creators.
func (rt *Runtime) Close() {
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		return
	}
	rt.closed = true
	names := make([]string, 0, len(rt.creators))
	for n := range rt.creators {
		names = append(names, n)
	}
	rt.creators = map[string]*luaCreator{}
	rt.L.Close()
	rt.mu.Unlock()

	if rt.srv != nil {
		for _, n := range names {
			rt.srv.Registry().Remove(n)
		}
	}
}

// LoadString evaluates a Lua script that may define one or more custom blocks.
func (rt *Runtime) LoadString(source, name string) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closed {
		return errors.New("luablock runtime closed")
	}
	return rt.runWithWatchdogLocked(func() error {
		return rt.L.DoString(source)
	})
}

func (rt *Runtime) runWithWatchdogLocked(fn func() error) error {
	ctx, cancel := context.WithTimeout(context.Background(), rt.watchdog)
	defer cancel()
	rt.L.SetContext(ctx)
	defer rt.L.SetContext(context.Background())
	err := fn()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("luablock watchdog timeout after %s", rt.watchdog)
	}
	return err
}

func (rt *Runtime) installAPI() {
	L := rt.L
	rex := L.NewTable()
	luatui.Register(L, rex)

	blkTbl := L.NewTable()
	blkTbl.RawSetString("define", L.NewFunction(func(L *glua.LState) int {
		tbl := L.CheckTable(1)
		name := tblStr(tbl, "name")
		if name == "" {
			L.RaiseError("rex.block.define: name is required")
			return 0
		}
		flavor := tblStr(tbl, "flavor")
		if flavor == "" {
			flavor = name + ".default"
		}
		shortFlavor := flavor
		if idx := strings.LastIndexByte(flavor, '.'); idx >= 0 && idx+1 < len(flavor) {
			shortFlavor = flavor[idx+1:]
		}
		ui := []string{"terminal"}
		if ut, ok := tbl.RawGetString("ui").(*glua.LTable); ok && ut.Len() > 0 {
			ui = nil
			for i := 1; i <= ut.Len(); i++ {
				ui = append(ui, ut.RawGetInt(i).String())
			}
		}
		var claims []server.OpenClaim
		if ot, ok := tbl.RawGetString("open").(*glua.LTable); ok {
			for i := 1; i <= ot.Len(); i++ {
				if ct, ok := ot.RawGetInt(i).(*glua.LTable); ok {
					var types []string
					if tt, ok := ct.RawGetString("types").(*glua.LTable); ok {
						for j := 1; j <= tt.Len(); j++ {
							types = append(types, tt.RawGetInt(j).String())
						}
					}
					many := false
					if mb, ok := ct.RawGetString("many").(glua.LBool); ok {
						many = bool(mb)
					}
					claims = append(claims, server.OpenClaim{
						Types: types,
						Rank:  tblStr(ct, "rank"),
						Many:  many,
					})
				}
			}
		}
		methods := map[string]*glua.LFunction{}
		if mt, ok := tbl.RawGetString("methods").(*glua.LTable); ok {
			mt.ForEach(func(k, v glua.LValue) {
				if ks, ok1 := k.(glua.LString); ok1 {
					if fn, ok2 := v.(*glua.LFunction); ok2 {
						methods[string(ks)] = fn
					}
				}
			})
		}

		cr := &luaCreator{
			rt:          rt,
			name:        name,
			title:       tblStr(tbl, "title"),
			description: tblStr(tbl, "description"),
			shortFlavor: shortFlavor,
			flavor:      flavor,
			ui:          ui,
			claims:      claims,
			methods:     methods,
			initFn:      tblFn(tbl, "init"),
			renderFn:    tblFn(tbl, "render"),
			onKeyFn:     tblFn(tbl, "on_key"),
			onEventFn:   tblFn(tbl, "on_event"),
			onOpenFn:    tblFn(tbl, "on_open"),
		}
		if cr.title == "" {
			cr.title = name
		}
		rt.creators[name] = cr
		if rt.srv != nil {
			go rt.srv.Registry().Add(cr)
		}
		return 0
	}))

	// rex.block.call(block_id, method, args_table)
	blkTbl.RawSetString("call", L.NewFunction(func(L *glua.LState) int {
		blockID := L.CheckString(1)
		method := L.CheckString(2)
		var argsJSON json.RawMessage
		if L.GetTop() >= 3 && L.Get(3) != glua.LNil {
			if b, err := json.Marshal(luaToGo(L.Get(3))); err == nil {
				argsJSON = b
			}
		}
		if rt.srv == nil {
			L.RaiseError("rex.block.call: server unavailable")
			return 0
		}
		sess, _, ok := rt.srv.FindBlock(blockID)
		if !ok {
			L.RaiseError("rex.block.call: block not found: %s", blockID)
			return 0
		}
		// Avoid deadlocking when a Lua block calls itself synchronously:
		// dispatch directly into the block method handler without re-locking rt.mu.
		if lb, isLocal := rt.blocks[blockID]; isLocal {
			res, err := lb.callMethodLocked(method, argsJSON)
			if err != nil {
				L.RaiseError("rex.block.call: %v", err)
				return 0
			}
			L.Push(goToLua(L, res))
			return 1
		}
		res, err := rt.srv.CallBlockMethod(context.Background(), sess, blockID, method, argsJSON)
		if err != nil {
			L.RaiseError("rex.block.call: %v", err)
			return 0
		}
		L.Push(goToLua(L, res))
		return 1
	}))

	rex.RawSetString("block", blkTbl)
	L.SetGlobal("rex", rex)
}

// Call invokes a custom block method directly via Runtime (convenience for tests/host).
func (rt *Runtime) Call(ctx context.Context, blockID, method string, args any) (any, error) {
	if rt.srv == nil {
		return nil, errors.New("server unavailable")
	}
	sess, _, ok := rt.srv.FindBlock(blockID)
	if !ok {
		return nil, server.ErrBlockNotFound(blockID)
	}
	var raw json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	return rt.srv.CallBlockMethod(ctx, sess, blockID, method, raw)
}

type luaCreator struct {
	rt          *Runtime
	name        string
	title       string
	description string
	shortFlavor string
	flavor      string
	ui          []string
	claims      []server.OpenClaim
	methods     map[string]*glua.LFunction
	initFn      *glua.LFunction
	renderFn    *glua.LFunction
	onKeyFn     *glua.LFunction
	onEventFn   *glua.LFunction
	onOpenFn    *glua.LFunction
}

func (c *luaCreator) Name() string        { return c.name }
func (c *luaCreator) Title() string       { return c.title }
func (c *luaCreator) Description() string { return c.description }

func (c *luaCreator) Flavors() []server.FlavorInfo {
	return []server.FlavorInfo{{
		Name:        c.shortFlavor,
		Flavor:      c.flavor,
		Title:       c.title,
		Description: c.description,
		UI:          c.ui,
		Open:        c.claims,
	}}
}

func (c *luaCreator) API() server.CreatorAPI {
	api := server.CreatorAPI{Events: map[string]json.RawMessage{}}
	for mname := range c.methods {
		api.Methods = append(api.Methods, server.CreatorMethod{
			Name:   mname,
			Invoke: c.name + "." + mname,
		})
	}
	if c.onOpenFn != nil {
		api.Methods = append(api.Methods, server.CreatorMethod{
			Name:   "open",
			Invoke: c.name + ".open",
		})
	}
	return api
}

func (c *luaCreator) Create(flavor string, options json.RawMessage) (server.BlockImpl, error) {
	if flavor != c.flavor {
		return nil, server.ErrNotFound("unknown flavor: " + flavor)
	}
	return &luaBlock{
		cr:      c,
		options: options,
		cols:    defaultCols,
		rows:    defaultRows,
		conns:   map[*consumer]bool{},
	}, nil
}

type consumer struct {
	sink   server.DataSink
	ch     chan []byte
	stopCh chan struct{}
	once   sync.Once
}

type luaBlock struct {
	cr      *luaCreator
	options json.RawMessage
	blockID string
	emit    func(name string, payload any)
	exited  func(code int, msg string)

	mu     sync.Mutex
	vt     *ghostty.Terminal
	ring   []byte
	total  uint64
	conns  map[*consumer]bool
	closed bool
	cols   int
	rows   int

	state *glua.LTable // protected by cr.rt.mu
}

func (b *luaBlock) SetEmitter(emit func(name string, payload any)) { b.emit = emit }
func (b *luaBlock) SetExited(fn func(code int, msg string))        { b.exited = fn }

func (b *luaBlock) Start(ctx context.Context, blockID string) error {
	vt, err := ghostty.NewTerminal(defaultCols, defaultRows, &ghostty.Effects{
		WritePty: func([]byte) {},
	})
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.blockID = blockID
	b.vt = vt
	b.mu.Unlock()

	rt := b.cr.rt
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closed {
		return errors.New("luablock runtime closed")
	}
	rt.blocks[blockID] = b
	b.state = rt.L.NewTable()
	b.state.RawSetString("id", glua.LString(blockID))
	b.state.RawSetString("cols", glua.LNumber(defaultCols))
	b.state.RawSetString("rows", glua.LNumber(defaultRows))

	if b.cr.initFn != nil {
		var opts any
		if len(b.options) > 0 {
			_ = json.Unmarshal(b.options, &opts)
		}
		if err := rt.runWithWatchdogLocked(func() error {
			return rt.L.CallByParam(glua.P{Fn: b.cr.initFn, NRet: 0, Protect: true}, b.state, goToLua(rt.L, opts))
		}); err != nil {
			return err
		}
	}
	b.renderLocked()
	return nil
}

func (b *luaBlock) Close(reason string) error {
	b.cr.rt.mu.Lock()
	delete(b.cr.rt.blocks, b.blockID)
	b.cr.rt.mu.Unlock()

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

func (b *luaBlock) DataRef(id string) (server.DataProvider, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id == "terminal" && !b.closed && b.vt != nil {
		return b, true
	}
	return nil, false
}

func (b *luaBlock) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	switch name {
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
			return nil, errors.New("block closed")
		}
		raw, err := b.vt.Format(in.Format, in.Unwrap, in.Trim)
		if err != nil {
			return nil, err
		}
		return map[string]any{"content": string(raw)}, nil

	case "resize":
		var in struct {
			Cols uint16 `json:"cols"`
			Rows uint16 `json:"rows"`
		}
		_ = json.Unmarshal(args, &in)
		b.mu.Lock()
		if !b.closed && b.vt != nil && in.Cols > 0 && in.Rows > 0 {
			b.cols = int(in.Cols)
			b.rows = int(in.Rows)
			_ = b.vt.Resize(in.Cols, in.Rows, 8, 16)
		}
		b.mu.Unlock()
		b.cr.rt.mu.Lock()
		if b.state != nil && in.Cols > 0 && in.Rows > 0 {
			b.state.RawSetString("cols", glua.LNumber(in.Cols))
			b.state.RawSetString("rows", glua.LNumber(in.Rows))
		}
		b.renderLocked()
		b.cr.rt.mu.Unlock()
		return map[string]any{}, nil

	case "send_key":
		var in struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(args, &in)
		b.cr.rt.mu.Lock()
		defer b.cr.rt.mu.Unlock()
		if b.cr.onKeyFn != nil && in.Key != "" {
			if err := b.cr.rt.runWithWatchdogLocked(func() error {
				return b.cr.rt.L.CallByParam(glua.P{Fn: b.cr.onKeyFn, NRet: 0, Protect: true}, b.state, glua.LString(in.Key))
			}); err != nil {
				return nil, err
			}
			b.renderLocked()
		}
		return map[string]any{}, nil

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
		b.cr.rt.mu.Lock()
		defer b.cr.rt.mu.Unlock()
		if b.cr.onKeyFn != nil {
			for i := 0; i < len(s); i++ {
				ch := string(s[i])
				if err := b.cr.rt.runWithWatchdogLocked(func() error {
					return b.cr.rt.L.CallByParam(glua.P{Fn: b.cr.onKeyFn, NRet: 0, Protect: true}, b.state, glua.LString(ch))
				}); err != nil {
					return nil, err
				}
			}
			b.renderLocked()
		}
		return map[string]any{}, nil
	}

	b.cr.rt.mu.Lock()
	defer b.cr.rt.mu.Unlock()
	return b.callMethodLocked(name, args)
}

func (b *luaBlock) callMethodLocked(name string, args json.RawMessage) (any, error) {
	rt := b.cr.rt
	if name == "open" && b.cr.onOpenFn != nil {
		var argVal any
		if len(args) > 0 {
			_ = json.Unmarshal(args, &argVal)
		}
		var ret glua.LValue
		if err := rt.runWithWatchdogLocked(func() error {
			err := rt.L.CallByParam(glua.P{Fn: b.cr.onOpenFn, NRet: 1, Protect: true}, b.state, goToLua(rt.L, argVal))
			if err != nil {
				return err
			}
			ret = rt.L.Get(-1)
			rt.L.Pop(1)
			return nil
		}); err != nil {
			return nil, err
		}
		b.renderLocked()
		if ret == glua.LNil {
			return map[string]any{}, nil
		}
		return luaToGo(ret), nil
	}

	fn, ok := b.cr.methods[name]
	if !ok {
		return nil, server.ErrNotFound("unknown method: " + name)
	}
	var argVal any
	if len(args) > 0 {
		_ = json.Unmarshal(args, &argVal)
	}
	var ret glua.LValue
	if err := rt.runWithWatchdogLocked(func() error {
		err := rt.L.CallByParam(glua.P{Fn: fn, NRet: 1, Protect: true}, b.state, goToLua(rt.L, argVal))
		if err != nil {
			return err
		}
		ret = rt.L.Get(-1)
		rt.L.Pop(1)
		return nil
	}); err != nil {
		return nil, err
	}
	b.renderLocked()
	if ret == glua.LNil {
		return map[string]any{}, nil
	}
	return luaToGo(ret), nil
}

func (b *luaBlock) renderLocked() {
	if b.cr.renderFn == nil || b.state == nil {
		return
	}
	rt := b.cr.rt
	var screen string
	err := rt.runWithWatchdogLocked(func() error {
		if err := rt.L.CallByParam(glua.P{Fn: b.cr.renderFn, NRet: 1, Protect: true}, b.state); err != nil {
			return err
		}
		res := rt.L.Get(-1)
		rt.L.Pop(1)
		screen = res.String()
		return nil
	})
	if err != nil {
		screen = "luablock render error: " + err.Error()
	}
	frame := "\x1b[2J\x1b[H" + screen
	b.writeFrame([]byte(frame))
}

func (b *luaBlock) writeFrame(data []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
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

func (b *luaBlock) TotalSent() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}

func (b *luaBlock) RingStart() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total - uint64(len(b.ring))
}

func (b *luaBlock) Attach(sink server.DataSink, resumeOffset uint64, resume bool, _, _ bool) (server.DetachFunc, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.vt == nil {
		return nil, errors.New("block closed")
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

func tblStr(t *glua.LTable, k string) string {
	if s, ok := t.RawGetString(k).(glua.LString); ok {
		return string(s)
	}
	return ""
}

func tblFn(t *glua.LTable, k string) *glua.LFunction {
	if fn, ok := t.RawGetString(k).(*glua.LFunction); ok {
		return fn
	}
	return nil
}

func goToLua(L *glua.LState, v any) glua.LValue {
	switch x := v.(type) {
	case nil:
		return glua.LNil
	case bool:
		return glua.LBool(x)
	case int:
		return glua.LNumber(x)
	case int64:
		return glua.LNumber(x)
	case float64:
		return glua.LNumber(x)
	case string:
		return glua.LString(x)
	case []any:
		t := L.NewTable()
		for _, elem := range x {
			t.Append(goToLua(L, elem))
		}
		return t
	case map[string]any:
		t := L.NewTable()
		for k, val := range x {
			t.RawSetString(k, goToLua(L, val))
		}
		return t
	default:
		return glua.LString(fmt.Sprintf("%v", x))
	}
}

func luaToGo(lv glua.LValue) any {
	switch v := lv.(type) {
	case *glua.LNilType:
		return nil
	case glua.LBool:
		return bool(v)
	case glua.LNumber:
		return float64(v)
	case glua.LString:
		return string(v)
	case *glua.LTable:
		n := v.Len()
		if n > 0 {
			arr := make([]any, 0, n)
			for i := 1; i <= n; i++ {
				arr = append(arr, luaToGo(v.RawGetInt(i)))
			}
			return arr
		}
		m := map[string]any{}
		v.ForEach(func(k, val glua.LValue) {
			m[k.String()] = luaToGo(val)
		})
		return m
	default:
		return v.String()
	}
}
