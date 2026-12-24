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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	glua "github.com/yuin/gopher-lua"

	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/lua"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/tui/luatui"
)

const (
	defaultCols       = 80
	defaultRows       = 24
	defaultWatchdog   = 2 * time.Second
	defaultAutosave   = 2 * time.Second
	idleDrawThrottle  = time.Second
	vtRingCap         = 256 * 1024
)

// CallbackStat records execution counts and timings for one Lua callback name.
type CallbackStat struct {
	Calls   int64 `json:"calls"`
	Errors  int64 `json:"errors"`
	TotalNS int64 `json:"total_ns"`
	MaxNS   int64 `json:"max_ns"`
}

// Runtime owns a Lua VM hosting custom block creators and instances.
type Runtime struct {
	mu       sync.Mutex
	L        *glua.LState
	srv      *server.Server
	watchdog time.Duration
	deadline time.Time
	inDraw   bool
	stateDir string
	creators map[string]*luaCreator
	blocks   map[string]*luaBlock
	stats    map[string]*CallbackStat
	timers   []*blockTimer
	closed   bool
}

type blockTimer struct {
	rt     *Runtime
	fn     *glua.LFunction
	every  bool
	active bool
	stopCh chan struct{}
	once   sync.Once
}

func (t *blockTimer) cancel() {
	t.once.Do(func() {
		t.rt.mu.Lock()
		t.active = false
		t.rt.mu.Unlock()
		close(t.stopCh)
	})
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
		stats:    map[string]*CallbackStat{},
	}
	rt.installAPI()
	return rt
}

// SetStateDir sets the directory used for debounced autosave snapshots of block state.
func (rt *Runtime) SetStateDir(dir string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.stateDir = dir
}

// CallbackStats returns a snapshot of recorded callback metrics.
func (rt *Runtime) CallbackStats() map[string]CallbackStat {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	out := make(map[string]CallbackStat, len(rt.stats))
	for k, v := range rt.stats {
		out[k] = *v
	}
	return out
}

func (rt *Runtime) recordStatLocked(name string, dur time.Duration, err error) {
	st, ok := rt.stats[name]
	if !ok {
		st = &CallbackStat{}
		rt.stats[name] = st
	}
	st.Calls++
	ns := dur.Nanoseconds()
	st.TotalNS += ns
	if ns > st.MaxNS {
		st.MaxNS = ns
	}
	if err != nil {
		st.Errors++
	}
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
	timers := append([]*blockTimer(nil), rt.timers...)
	rt.timers = nil
	names := make([]string, 0, len(rt.creators))
	for n := range rt.creators {
		names = append(names, n)
	}
	rt.creators = map[string]*luaCreator{}
	rt.L.Close()
	rt.mu.Unlock()

	for _, t := range timers {
		t.cancel()
	}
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
	rt.deadline = time.Now().Add(rt.watchdog)
	defer func() { rt.deadline = time.Time{} }()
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
	lua.RegisterStdlibExtensions(L)
	rex := L.NewTable()
	luatui.Register(L, rex)

	jsonTbl := L.NewTable()
	lua.RegisterJSONExtras(L, jsonTbl)
	rex.RawSetString("json", jsonTbl)

	lua.RegisterExtras(L, rex, lua.ExtrasHooks{
		InDraw: func() bool { return rt.inDraw },
		TimeLeft: func() time.Duration {
			if rt.deadline.IsZero() {
				return time.Hour * 24 * 365
			}
			return time.Until(rt.deadline)
		},
	})

	defineBlockFn := L.NewFunction(func(L *glua.LState) int {
		tbl := L.CheckTable(1)
		name := tblStr(tbl, "name")
		if name == "" {
			L.RaiseError("rex.block_type: name is required")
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
		var actionHints []luaActionHint
		if at, ok := tbl.RawGetString("actionhints").(*glua.LTable); ok {
			for i := 1; i <= at.Len(); i++ {
				if ht, ok := at.RawGetInt(i).(*glua.LTable); ok {
					h := luaActionHint{
						Method:      tblStr(ht, "method"),
						Key:         tblStr(ht, "key"),
						Title:       tblStr(ht, "title"),
						Description: tblStr(ht, "description"),
						Category:    tblStr(ht, "category"),
						When:        tblStr(ht, "when"),
						WhenFn:      tblFn(ht, "when"),
					}
					if h.Method != "" || h.Title != "" {
						actionHints = append(actionHints, h)
					}
				}
			}
		}
		renderFn := tblFn(tbl, "render")
		if renderFn == nil {
			renderFn = tblFn(tbl, "draw")
		}
		autosave := false
		if ab, ok := tbl.RawGetString("autosave").(glua.LBool); ok {
			autosave = bool(ab)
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
			renderFn:    renderFn,
			onKeyFn:     tblFn(tbl, "on_key"),
			onEventFn:   tblFn(tbl, "on_event"),
			onOpenFn:    tblFn(tbl, "on_open"),
			actionHints: actionHints,
			autosave:    autosave,
		}
		if cr.title == "" {
			cr.title = name
		}
		rt.creators[name] = cr
		if rt.srv != nil {
			go rt.srv.Registry().Add(cr)
		}
		return 0
	})

	rex.RawSetString("block_type", defineBlockFn)
	blkTbl := L.NewTable()
	blkTbl.RawSetString("define", defineBlockFn)

	rex.RawSetString("callbackstats", L.NewFunction(func(L *glua.LState) int {
		out := L.NewTable()
		for k, st := range rt.stats {
			row := L.NewTable()
			row.RawSetString("calls", glua.LNumber(st.Calls))
			row.RawSetString("errors", glua.LNumber(st.Errors))
			row.RawSetString("total_ms", glua.LNumber(float64(st.TotalNS)/1e6))
			row.RawSetString("max_ms", glua.LNumber(float64(st.MaxNS)/1e6))
			out.RawSetString(k, row)
		}
		L.Push(out)
		return 1
	}))

	// Plugin timers run independently without requiring rex.on.
	addBlockTimer := func(L *glua.LState, every bool) int {
		secs := float64(L.CheckNumber(1))
		fn := L.CheckFunction(2)
		if every && secs <= 0 {
			L.ArgError(1, "interval must be > 0")
			return 0
		}
		if secs < 0 {
			secs = 0
		}
		d := time.Duration(secs * float64(time.Second))
		bt := &blockTimer{
			rt:     rt,
			fn:     fn,
			every:  every,
			active: true,
			stopCh: make(chan struct{}),
		}
		rt.timers = append(rt.timers, bt)
		go func() {
			if every {
				tk := time.NewTicker(d)
				defer tk.Stop()
				for {
					select {
					case <-bt.stopCh:
						return
					case <-tk.C:
						bt.rt.mu.Lock()
						if bt.rt.closed || !bt.active {
							bt.rt.mu.Unlock()
							return
						}
						start := time.Now()
						err := bt.rt.runWithWatchdogLocked(func() error {
							return bt.rt.L.CallByParam(glua.P{Fn: bt.fn, NRet: 0, Protect: true})
						})
						bt.rt.recordStatLocked("timer", time.Since(start), err)
						for _, b := range bt.rt.blocks {
							b.scheduleAutosave()
							b.renderThrottledLocked()
						}
						bt.rt.mu.Unlock()
					}
				}
			} else {
				tmr := time.NewTimer(d)
				defer tmr.Stop()
				select {
				case <-bt.stopCh:
					return
				case <-tmr.C:
					bt.rt.mu.Lock()
					if bt.rt.closed || !bt.active {
						bt.rt.mu.Unlock()
						return
					}
					bt.active = false
					start := time.Now()
					err := bt.rt.runWithWatchdogLocked(func() error {
						return bt.rt.L.CallByParam(glua.P{Fn: bt.fn, NRet: 0, Protect: true})
					})
					bt.rt.recordStatLocked("timer", time.Since(start), err)
					for _, b := range bt.rt.blocks {
						b.scheduleAutosave()
						b.renderThrottledLocked()
					}
					bt.rt.mu.Unlock()
				}
			}
		}()
		ud := L.NewUserData()
		ud.Value = bt
		mt := L.NewTable()
		methods := L.NewTable()
		methods.RawSetString("cancel", L.NewFunction(func(L *glua.LState) int {
			bt.cancel()
			return 0
		}))
		methods.RawSetString("active", L.NewFunction(func(L *glua.LState) int {
			L.Push(glua.LBool(bt.active))
			return 1
		}))
		mt.RawSetString("__index", methods)
		L.SetMetatable(ud, mt)
		L.Push(ud)
		return 1
	}
	rex.RawSetString("after", L.NewFunction(func(L *glua.LState) int { return addBlockTimer(L, false) }))
	rex.RawSetString("every", L.NewFunction(func(L *glua.LState) int { return addBlockTimer(L, true) }))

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

type luaActionHint struct {
	Method      string
	Key         string
	Title       string
	Description string
	Category    string
	When        string
	WhenFn      *glua.LFunction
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
	actionHints []luaActionHint
	autosave    bool
}

// evalActionWhen evaluates a Lua block actionhint's `when` predicate against state.
// Supports either a Lua predicate function `when = function(state) ... end` or a
// simple field expression (`"flag"`, `"!flag"`, `"mode == 'edit'"`).
func evalActionWhen(L *glua.LState, state *glua.LTable, h luaActionHint) bool {
	if h.WhenFn != nil {
		if err := L.CallByParam(glua.P{Fn: h.WhenFn, NRet: 1, Protect: true}, state); err != nil {
			return false
		}
		res := L.Get(-1)
		L.Pop(1)
		return glua.LVAsBool(res)
	}
	expr := strings.TrimSpace(h.When)
	if expr == "" || state == nil {
		return true
	}
	if strings.HasPrefix(expr, "!") {
		key := strings.TrimSpace(expr[1:])
		return !glua.LVAsBool(state.RawGetString(key))
	}
	if idx := strings.Index(expr, "=="); idx > 0 {
		key := strings.TrimSpace(expr[:idx])
		want := strings.Trim(strings.TrimSpace(expr[idx+2:]), `"'`)
		return state.RawGetString(key).String() == want
	}
	if idx := strings.Index(expr, "!="); idx > 0 {
		key := strings.TrimSpace(expr[:idx])
		want := strings.Trim(strings.TrimSpace(expr[idx+2:]), `"'`)
		return state.RawGetString(key).String() != want
	}
	return glua.LVAsBool(state.RawGetString(expr))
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

	state      *glua.LTable // protected by cr.rt.mu
	lastDrawAt time.Time
	saveTimer  *time.Timer
	saveMu     sync.Mutex
}

func (b *luaBlock) statePath() string {
	dir := b.cr.rt.stateDir
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "luablock-"+b.blockID+".json")
}

func (b *luaBlock) scheduleAutosave() {
	if !b.cr.autosave {
		return
	}
	b.saveMu.Lock()
	defer b.saveMu.Unlock()
	if b.saveTimer != nil {
		b.saveTimer.Reset(defaultAutosave)
		return
	}
	b.saveTimer = time.AfterFunc(defaultAutosave, func() {
		_ = b.SaveState()
	})
}

// SaveState persists b.state to stateDir/luablock-<id>.json when autosave and stateDir are configured.
func (b *luaBlock) SaveState() error {
	rt := b.cr.rt
	rt.mu.Lock()
	if rt.closed || b.state == nil {
		rt.mu.Unlock()
		return nil
	}
	p := b.statePath()
	if p == "" {
		rt.mu.Unlock()
		return nil
	}
	val, err := lua.ToJSONValue(b.state)
	rt.mu.Unlock()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, raw, 0o600)
}

func (b *luaBlock) renderThrottledLocked() {
	b.mu.Lock()
	hasConns := len(b.conns) > 0
	b.mu.Unlock()
	if !hasConns && !b.lastDrawAt.IsZero() && time.Since(b.lastDrawAt) < idleDrawThrottle {
		return
	}
	b.renderLocked()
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
		start := time.Now()
		err := rt.runWithWatchdogLocked(func() error {
			return rt.L.CallByParam(glua.P{Fn: b.cr.initFn, NRet: 0, Protect: true}, b.state, goToLua(rt.L, opts))
		})
		rt.recordStatLocked("init", time.Since(start), err)
		if err != nil {
			return err
		}
	}
	b.renderLocked()
	b.scheduleAutosave()
	return nil
}

func (b *luaBlock) Close(reason string) error {
	b.saveMu.Lock()
	if b.saveTimer != nil {
		b.saveTimer.Stop()
		b.saveTimer = nil
	}
	b.saveMu.Unlock()
	if b.cr.autosave {
		_ = b.SaveState()
	}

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
			start := time.Now()
			err := b.cr.rt.runWithWatchdogLocked(func() error {
				return b.cr.rt.L.CallByParam(glua.P{Fn: b.cr.onKeyFn, NRet: 0, Protect: true}, b.state, glua.LString(in.Key))
			})
			b.cr.rt.recordStatLocked("on_key", time.Since(start), err)
			if err != nil {
				return nil, err
			}
			b.scheduleAutosave()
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
				start := time.Now()
				err := b.cr.rt.runWithWatchdogLocked(func() error {
					return b.cr.rt.L.CallByParam(glua.P{Fn: b.cr.onKeyFn, NRet: 0, Protect: true}, b.state, glua.LString(ch))
				})
				b.cr.rt.recordStatLocked("on_key", time.Since(start), err)
				if err != nil {
					return nil, err
				}
			}
			b.scheduleAutosave()
			b.renderLocked()
		}
		return map[string]any{}, nil

	case "shortcuts":
		if _, overridden := b.cr.methods["shortcuts"]; !overridden && len(b.cr.actionHints) > 0 {
			b.cr.rt.mu.Lock()
			defer b.cr.rt.mu.Unlock()
			actions := make([]map[string]any, 0, len(b.cr.actionHints))
			for _, h := range b.cr.actionHints {
				if !evalActionWhen(b.cr.rt.L, b.state, h) {
					continue
				}
				entry := map[string]any{"title": h.Title}
				if h.Method != "" {
					entry["method"] = h.Method
				}
				if h.Description != "" {
					entry["description"] = h.Description
				}
				if h.Category != "" {
					entry["category"] = h.Category
				}
				if h.Key != "" {
					entry["keys"] = []string{h.Key}
				}
				actions = append(actions, entry)
			}
			return map[string]any{"actions": actions}, nil
		}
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
		start := time.Now()
		err := rt.runWithWatchdogLocked(func() error {
			err := rt.L.CallByParam(glua.P{Fn: b.cr.onOpenFn, NRet: 1, Protect: true}, b.state, goToLua(rt.L, argVal))
			if err != nil {
				return err
			}
			ret = rt.L.Get(-1)
			rt.L.Pop(1)
			return nil
		})
		rt.recordStatLocked("on_open", time.Since(start), err)
		if err != nil {
			return nil, err
		}
		b.scheduleAutosave()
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
	start := time.Now()
	err := rt.runWithWatchdogLocked(func() error {
		err := rt.L.CallByParam(glua.P{Fn: fn, NRet: 1, Protect: true}, b.state, goToLua(rt.L, argVal))
		if err != nil {
			return err
		}
		ret = rt.L.Get(-1)
		rt.L.Pop(1)
		return nil
	})
	rt.recordStatLocked("method:"+name, time.Since(start), err)
	if err != nil {
		return nil, err
	}
	b.scheduleAutosave()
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
	start := time.Now()
	rt.inDraw = true
	err := rt.runWithWatchdogLocked(func() error {
		if err := rt.L.CallByParam(glua.P{Fn: b.cr.renderFn, NRet: 1, Protect: true}, b.state); err != nil {
			return err
		}
		res := rt.L.Get(-1)
		rt.L.Pop(1)
		screen = res.String()
		return nil
	})
	rt.inDraw = false
	rt.recordStatLocked("render", time.Since(start), err)
	b.lastDrawAt = time.Now()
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
