package lua

import (
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	glua "github.com/yuin/gopher-lua"

	"github.com/rvabraham/portal/internal/keymap"
)

// RunMode identifies how a Lua Runtime is used (Appendix C §2.1).
type RunMode int

const (
	ModeConfig RunMode = iota
	ModeClientScript
	ModeScript
)

const (
	MaxInvokeDepth  = 16
	MaxLiveTimers   = 1024
	MaxPickItems    = 2000
	MaxLogLineBytes = 4096
	ActionTimeout   = 30 * time.Second
	KeyFnTimeout    = 5 * time.Second
	ScriptLoadLimit = 5 * time.Second
)

// CallContext is exposed to Lua callbacks as `ctx`.
type CallContext struct {
	SessionID string
	BlockID   string
	ClientID  string
	Origin    string // "key", "palette", "api", "script", "event", "timer"
	Server    string
}

// Host bridges a Lua Runtime to the server (in-process) or RPC client (`portal do`).
type Host interface {
	Call(ctx context.Context, method string, args map[string]any) (any, error)
	QueueClientAction(clientID, action string, args map[string]any) error
	Prompt(ctx context.Context, kind string, opts map[string]any) (any, string, string) // result, reason, detail
	ExecSession(ctx context.Context, sessionID string, argv []string, opts map[string]any) (any, error)
	Log(level, source, msg string)
	Servers() []string
	CallServer(ctx context.Context, label, method string, args map[string]any) (any, error)
	ResolveBlock(ctx context.Context, sessionID, target string) (blockID, resolvedSessID, creator string, err error)
}

// BindingRecord holds a binding created by rex.bind.
type BindingRecord struct {
	Key    string
	Mode   string
	Keys   []string
	Action string
	Fn     *glua.LFunction
	Args   json.RawMessage
	Source string
}

// ActionRecord holds a custom action created by rex.action.
type ActionRecord struct {
	Name        string
	Title       string
	Description string
	Category    string
	Keywords    string
	ArgsSchema  json.RawMessage
	ArgSpec     map[string]string
	Repeats     bool
	Run         *glua.LFunction
	Source      string
}

// HostDecl holds a host declared by rex.host.
type HostDecl struct {
	ID        string
	Label     string
	Endpoints []string
	Icon      string
	Source    string
}

// PluginDecl holds a block plugin declared by rex.plugin.
type PluginDecl struct {
	Name       string
	Command    []string
	Flavors    []string
	Env        map[string]string
	Settings   map[string]any
	Enabled    bool
	AutoUpdate bool
	Source     string
}

// ValidatePluginName enforces Rex's 64-byte lowercase plugin name rule.
func ValidatePluginName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		isSep := c == '.' || c == '_' || c == '-'
		if i == 0 && !(isLower || isDigit) {
			return false
		}
		if !(isLower || isDigit || isSep) {
			return false
		}
	}
	return true
}

// SettingRecord holds one rex.set(key, value) call in order.
type SettingRecord struct {
	Key    string
	Value  any
	Source string
}

// EventRecord is delivered to rex.on / rex.wait handlers.
type EventRecord struct {
	Name      string
	Type      string
	SessionID string
	BlockID   string
	ClientID  string
	Creator   string
	Payload   map[string]any
}

type blockHandleData struct {
	id        string
	sessionID string
	creator   string
	server    string
}

type timerItem struct {
	id       uint64
	fireAt   time.Time
	interval time.Duration // 0 for rex.after
	fn       *glua.LFunction
	ctx      CallContext
	active   bool
	index    int
}

type timerHeap []*timerItem

func (h timerHeap) Len() int           { return len(h) }
func (h timerHeap) Less(i, j int) bool { return h[i].fireAt.Before(h[j].fireAt) }
func (h timerHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}
func (h *timerHeap) Push(x any) {
	it := x.(*timerItem)
	it.index = len(*h)
	*h = append(*h, it)
}
func (h *timerHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	it.index = -1
	*h = old[:n-1]
	return it
}

type eventHandler struct {
	event string
	fn    *glua.LFunction
}

// ErrStopped is returned when a script calls rex.stop(code) or os.exit(code).
type ErrStopped struct {
	Code int
}

func (e ErrStopped) Error() string { return fmt.Sprintf("script stopped with code %d", e.Code) }

// Runtime executes Lua 5.1 code with the full `rex.*` API.
type Runtime struct {
	L         *glua.LState
	mode      RunMode
	host      Host
	entryPath string
	baseDir   string

	mu            sync.Mutex
	inLoad        bool
	inAction      bool
	inKeyFn       bool
	inHandler     bool
	invokeDepth   int
	curCtx        CallContext
	queuedActions []queuedClientAction
	procs         []*procHandle

	Bindings    []BindingRecord
	Removals    []keymap.Removal
	Modes       []keymap.ModeDecl
	Actions     map[string]*ActionRecord
	ActionOrder []string
	Hosts       []HostDecl
	Plugins     []PluginDecl
	Settings    []SettingRecord
	Diagnostics []keymap.Diagnostic

	handlers   []eventHandler
	eventCh    chan EventRecord
	timers     timerHeap
	timerWake  chan struct{}
	nextTimer  uint64
	activeTmrs int
	stopped    bool
	stopCode   int
	stopOnce   sync.Once
	stopCh     chan struct{}
	failFast   bool

	// Script globals (ModeScript only)
	scriptArgs      map[string]any
	scriptSessionID string
	scriptBlockID   string
	scriptClientID  string

	// Rate limiter for rex.log in config mode (200 burst, 20/s).
	logTokens  float64
	logLast    time.Time
	logDropped int

	// Prompt wait duration excluded from action timeout.
	promptWait time.Duration
	output     func(string)
}

type queuedClientAction struct {
	clientID string
	action   string
	args     map[string]any
}

// RuntimeOptions configures a new Runtime.
type RuntimeOptions struct {
	Mode      RunMode
	Host      Host
	EntryPath string
	BaseDir   string
	Args      map[string]any
	SessionID string
	BlockID   string
	ClientID  string
	FailFast  bool
	Output    func(string)
}

// NewRuntime creates a sandboxed Lua 5.1 runtime with `rex.*` registered.
func NewRuntime(opts RuntimeOptions) *Runtime {
	L := glua.NewState(glua.Options{
		CallStackSize:       256,
		RegistrySize:        1024 * 64,
		RegistryMaxSize:     1024 * 512,
		RegistryGrowStep:    1024,
		MinimizeStackMemory: true,
	})
	baseDir := opts.BaseDir
	if baseDir == "" && opts.EntryPath != "" {
		baseDir = filepath.Dir(opts.EntryPath)
	}
	r := &Runtime{
		L:               L,
		mode:            opts.Mode,
		host:            opts.Host,
		entryPath:       opts.EntryPath,
		baseDir:         baseDir,
		Actions:         map[string]*ActionRecord{},
		eventCh:         make(chan EventRecord, 1024),
		timerWake:       make(chan struct{}, 1),
		stopCh:          make(chan struct{}),
		failFast:        opts.FailFast,
		scriptArgs:      opts.Args,
		scriptSessionID: opts.SessionID,
		scriptBlockID:   opts.BlockID,
		scriptClientID:  opts.ClientID,
		logTokens:       200,
		logLast:         time.Now(),
		output:          opts.Output,
	}
	if r.scriptArgs == nil {
		r.scriptArgs = map[string]any{}
	}
	applySandbox(L, opts.Mode, baseDir, func(code int) {
		r.Stop(code)
		L.RaiseError("__portal_stop__:%d", code)
	})
	r.registerRex()
	return r
}

// Close stops tracked child processes and closes the Lua state.
func (r *Runtime) Close() {
	r.Stop(0)
	r.cleanupProcs()
	r.L.Close()
}

// Stop signals the script runtime to exit with code.
func (r *Runtime) Stop(code int) {
	r.stopOnce.Do(func() {
		r.mu.Lock()
		r.stopped = true
		r.stopCode = code
		r.mu.Unlock()
		close(r.stopCh)
		select {
		case r.timerWake <- struct{}{}:
		default:
		}
	})
}

func (r *Runtime) trackProc(ph *procHandle) {
	r.mu.Lock()
	r.procs = append(r.procs, ph)
	r.mu.Unlock()
}

func (r *Runtime) cleanupProcs() {
	r.mu.Lock()
	procs := r.procs
	r.procs = nil
	r.mu.Unlock()
	for _, ph := range procs {
		if ph.running() {
			ph.kill(syscall.SIGTERM)
		}
	}
}

func (r *Runtime) addDiag(severity, msg, source string) {
	r.mu.Lock()
	r.Diagnostics = append(r.Diagnostics, keymap.Diagnostic{
		Severity: severity,
		Source:   source,
		Message:  msg,
	})
	r.mu.Unlock()
}

func (r *Runtime) callerSource(L *glua.LState) string {
	for lvl := 1; lvl <= 6; lvl++ {
		dbg, ok := L.GetStack(lvl)
		if !ok {
			break
		}
		_, err := L.GetInfo("Sl", dbg, glua.LNil)
		if err != nil {
			continue
		}
		if dbg.What == "C" {
			continue
		}
		src := strings.TrimPrefix(dbg.Source, "@")
		if r.baseDir != "" {
			if rel, err := filepath.Rel(r.baseDir, src); err == nil && !strings.HasPrefix(rel, "..") {
				src = rel
			}
		} else {
			src = filepath.Base(src)
		}
		if dbg.CurrentLine > 0 {
			return fmt.Sprintf("%s:%d", src, dbg.CurrentLine)
		}
		return src
	}
	if r.entryPath != "" {
		return filepath.Base(r.entryPath)
	}
	return ""
}

// LoadFile parses and executes a Lua file at load time.
func (r *Runtime) LoadFile(path string) (glua.LValue, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return glua.LNil, err
	}
	return r.LoadString(string(raw), path)
}

// LoadString parses and executes Lua source with chunk name `name`.
func (r *Runtime) LoadString(source, name string) (glua.LValue, error) {
	if r.mode == ModeScript {
		r.curCtx = CallContext{
			SessionID: r.scriptSessionID,
			BlockID:   r.scriptBlockID,
			ClientID:  r.scriptClientID,
			Origin:    "script",
		}
	}
	r.inLoad = true
	defer func() { r.inLoad = false }()

	fn, err := r.L.Load(strings.NewReader(source), name)
	if err != nil {
		return glua.LNil, err
	}
	if r.mode == ModeClientScript {
		ctx, cancel := context.WithTimeout(context.Background(), ScriptLoadLimit)
		defer cancel()
		r.L.SetContext(ctx)
		defer r.L.SetContext(context.Background())
	}
	top := r.L.GetTop()
	if err := r.L.CallByParam(glua.P{Fn: fn, NRet: 1, Protect: true}); err != nil {
		return glua.LNil, r.unwrapLuaErr(err)
	}
	var ret glua.LValue = glua.LNil
	if r.L.GetTop() > top {
		ret = r.L.Get(-1)
		r.L.Pop(1)
	}
	return ret, nil
}

func (r *Runtime) unwrapLuaErr(err error) error {
	if err == nil {
		return nil
	}
	var ae *glua.ApiError
	if errors.As(err, &ae) {
		msg := ExtractErrorMessage(ae.Object)
		if idx := strings.Index(msg, "__portal_stop__:"); idx >= 0 {
			var code int
			_, _ = fmt.Sscanf(msg[idx:], "__portal_stop__:%d", &code)
			return ErrStopped{Code: code}
		}
		return errors.New(msg)
	}
	if strings.Contains(err.Error(), "__portal_stop__:") {
		return ErrStopped{Code: r.stopCode}
	}
	return err
}

// HasEventLoop reports whether the script registered any event handlers or live timers.
func (r *Runtime) HasEventLoop() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.handlers) > 0 || r.activeTmrs > 0
}

// HandlerCount returns the number of registered rex.on handlers.
func (r *Runtime) HandlerCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.handlers)
}

// ActiveTimers returns the number of live (unfired or repeating) timers.
func (r *Runtime) ActiveTimers() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeTmrs
}

// PushEvent queues an incoming event for rex.on / rex.wait.
func (r *Runtime) PushEvent(ev EventRecord) {
	select {
	case r.eventCh <- ev:
	default:
	}
}

// RunLoop executes registered event handlers and timers serially until stopped,
// ctx expires, or all timers finish with no handlers.
func (r *Runtime) RunLoop(ctx context.Context) error {
	defer r.cleanupProcs()
	for {
		r.mu.Lock()
		if r.stopped {
			code := r.stopCode
			r.mu.Unlock()
			if code != 0 {
				return ErrStopped{Code: code}
			}
			return nil
		}
		hasHandlers := len(r.handlers) > 0
		var nextTimer *timerItem
		var waitDur time.Duration
		if len(r.timers) > 0 {
			nextTimer = r.timers[0]
			waitDur = time.Until(nextTimer.fireAt)
			if waitDur < 0 {
				waitDur = 0
			}
		}
		if !hasHandlers && nextTimer == nil {
			r.mu.Unlock()
			return nil
		}
		r.mu.Unlock()

		var tmrCh <-chan time.Time
		var tmr *time.Timer
		if nextTimer != nil {
			tmr = time.NewTimer(waitDur)
			tmrCh = tmr.C
		}

		select {
		case <-ctx.Done():
			if tmr != nil {
				tmr.Stop()
			}
			return nil
		case <-r.stopCh:
			if tmr != nil {
				tmr.Stop()
			}
			if r.stopCode != 0 {
				return ErrStopped{Code: r.stopCode}
			}
			return nil
		case <-r.timerWake:
			if tmr != nil {
				tmr.Stop()
			}
			continue
		case ev := <-r.eventCh:
			if tmr != nil {
				tmr.Stop()
			}
			if err := r.dispatchEvent(ev); err != nil {
				return err
			}
		case <-tmrCh:
			if err := r.fireDueTimers(); err != nil {
				return err
			}
		}
	}
}

func (r *Runtime) dispatchEvent(ev EventRecord) error {
	r.mu.Lock()
	hs := append([]eventHandler(nil), r.handlers...)
	r.mu.Unlock()
	for _, h := range hs {
		if !eventMatches(h.event, ev) {
			continue
		}
		prevCtx := r.curCtx
		r.curCtx = CallContext{
			SessionID: ev.SessionID,
			BlockID:   ev.BlockID,
			ClientID:  ev.ClientID,
			Origin:    "event",
		}
		r.inHandler = true
		err := r.L.CallByParam(glua.P{Fn: h.fn, NRet: 0, Protect: true}, r.ctxTable(r.curCtx), r.eventTable(ev))
		r.inHandler = false
		r.curCtx = prevCtx
		if err != nil {
			uerr := r.unwrapLuaErr(err)
			if _, ok := uerr.(ErrStopped); ok {
				return uerr
			}
			if r.output != nil {
				r.output("Error: " + uerr.Error())
			}
			if r.failFast {
				return uerr
			}
		}
	}
	return nil
}

func (r *Runtime) fireDueTimers() error {
	now := time.Now()
	for {
		r.mu.Lock()
		if len(r.timers) == 0 || r.timers[0].fireAt.After(now) {
			r.mu.Unlock()
			return nil
		}
		it := heap.Pop(&r.timers).(*timerItem)
		if !it.active {
			r.mu.Unlock()
			continue
		}
		if it.interval > 0 {
			// Coalesce missed ticks into a single run.
			it.fireAt = now.Add(it.interval)
			heap.Push(&r.timers, it)
		} else {
			it.active = false
			r.activeTmrs--
		}
		r.mu.Unlock()

		prevCtx := r.curCtx
		r.curCtx = it.ctx
		r.inHandler = true
		err := r.L.CallByParam(glua.P{Fn: it.fn, NRet: 0, Protect: true}, r.ctxTable(it.ctx))
		r.inHandler = false
		r.curCtx = prevCtx
		if err != nil {
			uerr := r.unwrapLuaErr(err)
			if _, ok := uerr.(ErrStopped); ok {
				return uerr
			}
			if r.output != nil {
				r.output("Error: " + uerr.Error())
			}
			if r.failFast {
				return uerr
			}
		}
	}
}

func eventMatches(pattern string, ev EventRecord) bool {
	if pattern == ev.Name {
		return true
	}
	if pattern == "block_event" && ev.Type == "block_event" {
		return true
	}
	if ev.Creator != "" && ev.Name != "" {
		short := ev.Name
		if ev.Creator == "com.superlogical.terminal" && pattern == "terminal."+short {
			return true
		}
		if pattern == ev.Creator+"."+short {
			return true
		}
	}
	return false
}

// RunAction executes a registered `rex.action` with timeout and queued client actions.
func (r *Runtime) RunAction(name string, ctx CallContext, args map[string]any) (any, error) {
	act, ok := r.Actions[name]
	if !ok {
		return nil, fmt.Errorf("unknown action %q", name)
	}
	if args == nil {
		args = map[string]any{}
	}
	prevCtx := r.curCtx
	prevInAction := r.inAction
	prevQueued := r.queuedActions
	prevPromptWait := r.promptWait
	r.curCtx = ctx
	r.inAction = true
	r.queuedActions = nil
	r.promptWait = 0
	defer func() {
		r.curCtx = prevCtx
		r.inAction = prevInAction
		r.queuedActions = prevQueued
		r.promptWait = prevPromptWait
		r.cleanupProcs()
	}()

	lctx, cancel := context.WithTimeout(context.Background(), ActionTimeout)
	defer cancel()
	r.L.SetContext(lctx)
	defer r.L.SetContext(context.Background())

	top := r.L.GetTop()
	err := r.L.CallByParam(glua.P{Fn: act.Run, NRet: 1, Protect: true}, r.ctxTable(ctx), FromJSONValue(r.L, args))
	if err != nil {
		return nil, r.unwrapLuaErr(err)
	}
	var ret glua.LValue = glua.LNil
	if r.L.GetTop() > top {
		ret = r.L.Get(-1)
		r.L.Pop(1)
	}
	// Flush queued client actions in order after run returns without error.
	if r.host != nil {
		for _, qa := range r.queuedActions {
			cid := qa.clientID
			if cid == "" {
				cid = ctx.ClientID
			}
			_ = r.host.QueueClientAction(cid, qa.action, qa.args)
		}
	}
	if ret == glua.LNil || ret == glua.LTrue {
		return nil, nil
	}
	return ToJSONValue(ret)
}

// DispatchKeyFn invokes Lua function bindings matching mode/prefix/chords from newest to oldest.
func (r *Runtime) DispatchKeyFn(ctx CallContext, prefix, candidateChords []string) (handled bool, err error) {
	ctx.Origin = "key"
	for i := len(r.Bindings) - 1; i >= 0; i-- {
		b := r.Bindings[i]
		if b.Fn == nil || b.Mode != "" {
			continue
		}
		if len(b.Keys) != len(prefix)+1 {
			continue
		}
		prefixMatch := true
		for j := range prefix {
			pNorm, _ := keymap.TryNormalizeChord(prefix[j])
			if b.Keys[j] != pNorm {
				prefixMatch = false
				break
			}
		}
		if !prefixMatch {
			continue
		}
		last := b.Keys[len(b.Keys)-1]
		matchedLast := false
		for _, cand := range candidateChords {
			if cand == last {
				matchedLast = true
				break
			}
		}
		if !matchedLast {
			continue
		}

		evTbl := r.L.NewTable()
		evTbl.RawSetString("keybinding", glua.LString(last))
		if len(prefix) > 0 {
			pt := r.L.NewTable()
			for j, pk := range prefix {
				pt.RawSetInt(j+1, glua.LString(pk))
			}
			evTbl.RawSetString("prefix", pt)
		}

		prevCtx := r.curCtx
		prevInKey := r.inKeyFn
		r.curCtx = ctx
		r.inKeyFn = true
		kctx, cancel := context.WithTimeout(context.Background(), KeyFnTimeout)
		r.L.SetContext(kctx)
		top := r.L.GetTop()
		callErr := r.L.CallByParam(glua.P{Fn: b.Fn, NRet: 1, Protect: true}, r.ctxTable(ctx), evTbl)
		cancel()
		r.L.SetContext(context.Background())
		r.inKeyFn = prevInKey
		r.curCtx = prevCtx
		if callErr != nil {
			return false, r.unwrapLuaErr(callErr)
		}
		var ret glua.LValue = glua.LNil
		if r.L.GetTop() > top {
			ret = r.L.Get(-1)
			r.L.Pop(1)
		}
		if glua.LVAsBool(ret) {
			return true, nil
		}
	}
	return false, nil
}

// KeymapLayer builds the keymap.Layer produced by this runtime.
func (r *Runtime) KeymapLayer(name string) keymap.Layer {
	layer := keymap.Layer{
		Name:         name,
		IsUserConfig: r.mode == ModeConfig,
		Removals:     append([]keymap.Removal(nil), r.Removals...),
		Modes:        append([]keymap.ModeDecl(nil), r.Modes...),
	}
	for _, b := range r.Bindings {
		action := b.Action
		if b.Fn != nil {
			action = keymap.ForwardAction
		}
		layer.Bindings = append(layer.Bindings, keymap.Binding{
			Keys:   append([]string(nil), b.Keys...),
			Action: action,
			Args:   b.Args,
			Source: b.Source,
			Mode:   b.Mode,
		})
	}
	return layer
}

// ActionSpecs returns keymap.ActionSpec entries for all rex.action definitions.
func (r *Runtime) ActionSpecs() []keymap.ActionSpec {
	out := make([]keymap.ActionSpec, 0, len(r.ActionOrder))
	for _, name := range r.ActionOrder {
		a := r.Actions[name]
		if a == nil {
			continue
		}
		out = append(out, keymap.ActionSpec{
			Name:        a.Name,
			Kind:        "lua",
			Title:       a.Title,
			Description: a.Description,
			Category:    a.Category,
			Keywords:    a.Keywords,
			Args:        a.ArgsSchema,
			Repeats:     a.Repeats,
			Source:      a.Source,
		})
	}
	return out
}

func (r *Runtime) ctxTable(ctx CallContext) *glua.LTable {
	t := r.L.NewTable()
	if ctx.SessionID != "" {
		t.RawSetString("session_id", glua.LString(ctx.SessionID))
	}
	if ctx.BlockID != "" {
		t.RawSetString("block_id", glua.LString(ctx.BlockID))
	}
	if ctx.ClientID != "" {
		t.RawSetString("client_id", glua.LString(ctx.ClientID))
	}
	if ctx.Origin != "" {
		t.RawSetString("origin", glua.LString(ctx.Origin))
	}
	if ctx.Server != "" {
		t.RawSetString("server", glua.LString(ctx.Server))
	}
	return t
}

func (r *Runtime) eventTable(ev EventRecord) *glua.LTable {
	t := r.L.NewTable()
	if ev.Payload != nil {
		for k, v := range ev.Payload {
			t.RawSetString(k, FromJSONValue(r.L, v))
		}
		t.RawSetString("payload", FromJSONValue(r.L, ev.Payload))
	} else {
		t.RawSetString("payload", r.L.NewTable())
	}
	evType := ev.Type
	if evType == "" {
		evType = ev.Name
	}
	t.RawSetString("type", glua.LString(evType))
	if ev.SessionID != "" {
		t.RawSetString("session_id", glua.LString(ev.SessionID))
	}
	if ev.BlockID != "" {
		t.RawSetString("block_id", glua.LString(ev.BlockID))
	}
	if ev.Creator != "" {
		t.RawSetString("creator_name", glua.LString(ev.Creator))
	}
	if ev.Name != "" && ev.Type == "block_event" {
		t.RawSetString("name", glua.LString(ev.Name))
	}
	return t
}

// ---- `rex.*` registration ----

func (r *Runtime) registerRex() {
	L := r.L
	rex := L.NewTable()

	r.registerBindings(rex)
	r.registerActions(rex)
	r.registerUI(rex)
	r.registerAPI(rex)
	r.registerLayout(rex)
	r.registerEventsAndTimers(rex)
	r.registerHostsAndPlugins(rex)
	r.registerSettingsAndMatchers(rex)
	r.registerExec(rex)
	r.registerJSONAndLog(rex)

	if r.mode == ModeScript {
		rex.RawSetString("args", FromJSONValue(L, r.scriptArgs))
		if r.scriptSessionID != "" {
			rex.RawSetString("session_id", glua.LString(r.scriptSessionID))
		}
		if r.scriptBlockID != "" {
			rex.RawSetString("block_id", glua.LString(r.scriptBlockID))
		}
		if r.scriptClientID != "" {
			rex.RawSetString("client_id", glua.LString(r.scriptClientID))
		}
	}

	L.SetGlobal("rex", rex)
}

func (r *Runtime) registerBindings(rex *glua.LTable) {
	L := r.L
	rex.RawSetString("bind", L.NewFunction(func(L *glua.LState) int {
		src := r.callerSource(L)
		if r.mode == ModeScript {
			return 0
		}
		keyVal := L.Get(1)
		keyStr, ok := keyVal.(glua.LString)
		if !ok {
			L.RaiseError("rex.bind: expected a string, got %s", keyVal.Type().String())
			return 0
		}
		mode, keys, err := keymap.ParseBindingSpec(string(keyStr))
		if err != nil {
			r.addDiag("error", err.Error(), src)
			return 0
		}
		target := L.Get(2)
		rec := BindingRecord{
			Key:    strings.Join(keys, ">"),
			Mode:   mode,
			Keys:   keys,
			Source: src,
		}
		switch tv := target.(type) {
		case glua.LString:
			if !r.inLoad {
				L.RaiseError("rex.bind: action bindings are only allowed at load time")
				return 0
			}
			rec.Action = string(tv)
			if L.GetTop() >= 3 && L.Get(3) != glua.LNil {
				b, err := EncodeJSON(L.Get(3), false)
				if err != nil {
					r.addDiag("error", "rex.bind: "+err.Error(), src)
					return 0
				}
				rec.Args = b
			}
		case *glua.LFunction:
			if mode != "" {
				r.addDiag("error", "rex.bind: function bindings are not allowed in a mode", src)
				return 0
			}
			rec.Fn = tv
		default:
			r.addDiag("error", fmt.Sprintf("rex.bind: expected action name or function, got %s", target.Type().String()), src)
			return 0
		}
		r.Bindings = append(r.Bindings, rec)
		return 0
	}))

	rex.RawSetString("unbind", L.NewFunction(func(L *glua.LState) int {
		src := r.callerSource(L)
		if r.mode == ModeScript {
			L.Push(glua.LNumber(0))
			return 1
		}
		arg := L.Get(1)
		switch v := arg.(type) {
		case *glua.LTable:
			if mv, ok := v.RawGetString("mode").(glua.LString); ok && v.RawGetString("key") == glua.LNil {
				name := string(mv)
				r.Removals = append(r.Removals, keymap.Removal{Mode: name})
				kept := r.Bindings[:0]
				removed := 0
				for _, b := range r.Bindings {
					if b.Mode == name {
						removed++
						continue
					}
					kept = append(kept, b)
				}
				r.Bindings = kept
				keptM := r.Modes[:0]
				for _, m := range r.Modes {
					if m.Name != name {
						keptM = append(keptM, m)
					}
				}
				r.Modes = keptM
				L.Push(glua.LNumber(removed))
				return 1
			}
			// Binding table returned by rex.bindings().
			bkey, _ := v.RawGetString("key").(glua.LString)
			bmode, _ := v.RawGetString("mode").(glua.LString)
			bsrc, _ := v.RawGetString("source").(glua.LString)
			bact, _ := v.RawGetString("action").(glua.LString)
			for i, b := range r.Bindings {
				if b.Key == string(bkey) && b.Mode == string(bmode) && b.Source == string(bsrc) && b.Action == string(bact) {
					r.Bindings = append(r.Bindings[:i], r.Bindings[i+1:]...)
					L.Push(glua.LNumber(1))
					return 1
				}
			}
			L.Push(glua.LNumber(0))
			return 1

		case glua.LString:
			mode, keys, err := keymap.ParseBindingSpec(string(v))
			if err != nil {
				r.addDiag("error", err.Error(), src)
				L.Push(glua.LNumber(0))
				return 1
			}
			var targetAction string
			var targetFn *glua.LFunction
			hasTarget := L.GetTop() >= 2 && L.Get(2) != glua.LNil
			if hasTarget {
				switch tv := L.Get(2).(type) {
				case glua.LString:
					targetAction = string(tv)
				case *glua.LFunction:
					targetFn = tv
				}
			}
			if targetFn == nil {
				r.Removals = append(r.Removals, keymap.Removal{
					Keys:   keys,
					Action: targetAction,
					Mode:   mode,
				})
			}
			keyJoined := strings.Join(keys, ">")
			removed := 0
			kept := r.Bindings[:0]
			for _, b := range r.Bindings {
				if b.Mode == mode && b.Key == keyJoined {
					if !hasTarget || (targetAction != "" && b.Action == targetAction) || (targetFn != nil && b.Fn == targetFn) {
						removed++
						continue
					}
				}
				kept = append(kept, b)
			}
			r.Bindings = kept
			L.Push(glua.LNumber(removed))
			return 1
		}
		L.Push(glua.LNumber(0))
		return 1
	}))

	rex.RawSetString("mode", L.NewFunction(func(L *glua.LState) int {
		if r.mode == ModeScript {
			return 0
		}
		if !r.inLoad {
			L.RaiseError("rex.mode can only be called at load time")
			return 0
		}
		src := r.callerSource(L)
		name := L.CheckString(1)
		if !keymap.ValidModeName(name) {
			r.addDiag("error", fmt.Sprintf("invalid mode name %q", name), src)
			return 0
		}
		excl := false
		if opts := L.OptTable(2, nil); opts != nil {
			if v, ok := opts.RawGetString("exclusive").(glua.LBool); ok {
				excl = bool(v)
			}
		}
		for i := range r.Modes {
			if r.Modes[i].Name == name {
				r.Modes[i].Exclusive = excl
				r.Modes[i].Source = src
				return 0
			}
		}
		r.Modes = append(r.Modes, keymap.ModeDecl{Name: name, Exclusive: excl, Source: src})
		return 0
	}))

	rex.RawSetString("bindings", L.NewFunction(func(L *glua.LState) int {
		if r.mode == ModeScript {
			L.Push(L.NewTable())
			return 1
		}
		if !r.inLoad {
			L.RaiseError("rex.bindings can only be called at load time")
			return 0
		}
		filter := L.OptTable(1, nil)
		var fKey, fMode, fAction string
		if filter != nil {
			if s, ok := filter.RawGetString("key").(glua.LString); ok {
				fKey = string(s)
			}
			if s, ok := filter.RawGetString("mode").(glua.LString); ok {
				fMode = string(s)
			}
			if s, ok := filter.RawGetString("action").(glua.LString); ok {
				fAction = string(s)
			}
		}
		out := L.NewTable()
		idx := 1
		for _, b := range r.Bindings {
			if fKey != "" && b.Key != fKey {
				continue
			}
			if fMode != "" && b.Mode != fMode {
				continue
			}
			if fAction != "" && b.Action != fAction {
				continue
			}
			row := L.NewTable()
			row.RawSetString("key", glua.LString(b.Key))
			if b.Mode != "" {
				row.RawSetString("mode", glua.LString(b.Mode))
			}
			if b.Action != "" {
				row.RawSetString("action", glua.LString(b.Action))
			}
			if b.Fn != nil {
				row.RawSetString("fn", b.Fn)
			}
			if len(b.Args) > 0 {
				if v, err := DecodeJSON(L, string(b.Args)); err == nil {
					row.RawSetString("args", v)
				}
			}
			row.RawSetString("source", glua.LString(b.Source))
			out.RawSetInt(idx, row)
			idx++
		}
		L.Push(out)
		return 1
	}))

	rex.RawSetString("modes", L.NewFunction(func(L *glua.LState) int {
		if r.mode == ModeScript {
			L.Push(L.NewTable())
			return 1
		}
		if !r.inLoad {
			L.RaiseError("rex.modes can only be called at load time")
			return 0
		}
		seen := map[string]keymap.ModeDecl{}
		var order []string
		for _, m := range r.Modes {
			if _, ok := seen[m.Name]; !ok {
				order = append(order, m.Name)
			}
			seen[m.Name] = m
		}
		for _, b := range r.Bindings {
			if b.Mode != "" {
				if _, ok := seen[b.Mode]; !ok {
					order = append(order, b.Mode)
					seen[b.Mode] = keymap.ModeDecl{Name: b.Mode, Source: b.Source}
				}
			}
		}
		out := L.NewTable()
		for i, name := range order {
			m := seen[name]
			row := L.NewTable()
			row.RawSetString("name", glua.LString(m.Name))
			row.RawSetString("exclusive", glua.LBool(m.Exclusive))
			row.RawSetString("source", glua.LString(m.Source))
			out.RawSetInt(i+1, row)
		}
		L.Push(out)
		return 1
	}))
}

func (r *Runtime) registerActions(rex *glua.LTable) {
	L := r.L
	rex.RawSetString("action", L.NewFunction(func(L *glua.LState) int {
		if !r.inLoad {
			L.RaiseError("rex.action can only be called at load time")
			return 0
		}
		src := r.callerSource(L)
		tbl := L.CheckTable(1)
		nameLV, ok := tbl.RawGetString("name").(glua.LString)
		if !ok || string(nameLV) == "" {
			r.addDiag("error", "rex.action: name is required", src)
			return 0
		}
		name := string(nameLV)
		if strings.ContainsRune(name, '.') {
			r.addDiag("error", fmt.Sprintf("rex.action: %q must not contain '.'", name), src)
			return 0
		}
		titleLV, ok := tbl.RawGetString("title").(glua.LString)
		if !ok || string(titleLV) == "" {
			r.addDiag("error", fmt.Sprintf("rex.action %q: title is required", name), src)
			return 0
		}
		runFn, ok := tbl.RawGetString("run").(*glua.LFunction)
		if !ok {
			r.addDiag("error", fmt.Sprintf("rex.action %q: run function is required", name), src)
			return 0
		}
		rec := &ActionRecord{
			Name:     name,
			Title:    string(titleLV),
			Category: "Actions",
			Run:      runFn,
			Source:   src,
		}
		if s, ok := tbl.RawGetString("description").(glua.LString); ok {
			rec.Description = string(s)
		}
		if s, ok := tbl.RawGetString("category").(glua.LString); ok && string(s) != "" {
			rec.Category = string(s)
		}
		if s, ok := tbl.RawGetString("keywords").(glua.LString); ok {
			rec.Keywords = string(s)
		}
		if b, ok := tbl.RawGetString("repeats").(glua.LBool); ok {
			rec.Repeats = bool(b)
		}
		if argsTbl, ok := tbl.RawGetString("args").(*glua.LTable); ok {
			if argsTbl.RawGetString("type") != glua.LNil {
				if raw, err := EncodeJSON(argsTbl, false); err == nil {
					rec.ArgsSchema = raw
				}
			} else {
				props := map[string]any{}
				var req []string
				argsTbl.ForEach(func(k, v glua.LValue) {
					ks, ok1 := k.(glua.LString)
					vs, ok2 := v.(glua.LString)
					if !ok1 || !ok2 {
						return
					}
					typ := string(vs)
					optional := strings.HasSuffix(typ, "?")
					typ = strings.TrimSuffix(typ, "?")
					props[string(ks)] = map[string]any{"type": typ}
					if !optional {
						req = append(req, string(ks))
					}
				})
				sch := map[string]any{
					"type":                 "object",
					"properties":           props,
					"additionalProperties": false,
				}
				if len(req) > 0 {
					sort.Strings(req)
					sch["required"] = req
				}
				if raw, err := json.Marshal(sch); err == nil {
					rec.ArgsSchema = raw
				}
			}
		}
		if _, dup := r.Actions[name]; dup {
			r.addDiag("warning", fmt.Sprintf("rex.action: %q redefined, later definition wins", name), src)
		} else {
			r.ActionOrder = append(r.ActionOrder, name)
		}
		r.Actions[name] = rec
		return 0
	}))

	rex.RawSetString("invoke", L.NewFunction(func(L *glua.LState) int {
		if r.inLoad && r.mode == ModeConfig {
			r.addDiag("warning", "rex.invoke cannot run at config load time", r.callerSource(L))
			L.Push(glua.LNil)
			L.Push(glua.LString("rex.invoke cannot run at config load time"))
			return 2
		}
		name := L.CheckString(1)
		args := map[string]any{}
		if tbl := L.OptTable(2, nil); tbl != nil {
			if v, err := ToJSONValue(tbl); err == nil {
				if m, ok := v.(map[string]any); ok {
					args = m
				}
			}
		}
		if r.invokeDepth >= MaxInvokeDepth {
			L.Push(glua.LNil)
			L.Push(glua.LString("rex.invoke nesting limit (16) exceeded"))
			return 2
		}
		act, ok := r.Actions[name]
		if !ok {
			if r.mode == ModeScript && r.host != nil {
				res, err := r.host.Call(context.Background(), "client.action", map[string]any{
					"action":     name,
					"args":       args,
					"session_id": r.curCtx.SessionID,
					"block_id":   r.curCtx.BlockID,
					"origin":     "script",
				})
				if err != nil {
					L.Push(glua.LNil)
					L.Push(glua.LString(err.Error()))
					return 2
				}
				L.Push(FromJSONValue(L, res))
				return 1
			}
			L.Push(glua.LNil)
			L.Push(glua.LString(fmt.Sprintf("unknown action %q", name)))
			return 2
		}
		r.invokeDepth++
		top := L.GetTop()
		err := L.CallByParam(glua.P{Fn: act.Run, NRet: 1, Protect: true}, r.ctxTable(r.curCtx), FromJSONValue(L, args))
		r.invokeDepth--
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(r.unwrapLuaErr(err).Error()))
			return 2
		}
		if L.GetTop() > top {
			return 1
		}
		L.Push(glua.LNil)
		return 1
	}))
}

var validUIIcons = map[string]bool{
	"document": true, "folder": true, "branch": true, "terminal": true,
	"code": true, "server": true, "database": true, "package": true,
	"globe": true, "link": true, "person": true, "tag": true,
	"clock": true, "star": true, "gear": true, "plus": true,
}

func (r *Runtime) registerUI(rex *glua.LTable) {
	L := r.L
	uiTbl := L.NewTable()
	checkCanPrompt := func(L *glua.LState) (bool, string) {
		if r.mode == ModeScript {
			return false, "unsupported"
		}
		if r.inLoad {
			r.addDiag("warning", "rex.ui cannot be called at config load time", r.callerSource(L))
			return false, "failed"
		}
		if !r.inAction || r.inKeyFn || r.inHandler || r.invokeDepth > 0 {
			return false, "failed"
		}
		return true, ""
	}
	runPrompt := func(L *glua.LState, kind string, opts map[string]any) int {
		if ok, reason := checkCanPrompt(L); !ok {
			L.Push(glua.LNil)
			L.Push(glua.LString(reason))
			return 2
		}
		if r.host == nil {
			L.Push(glua.LNil)
			L.Push(glua.LString("no_client"))
			return 2
		}
		start := time.Now()
		res, reason, detail := r.host.Prompt(context.Background(), kind, opts)
		r.promptWait += time.Since(start)
		if reason != "" {
			L.Push(glua.LNil)
			L.Push(glua.LString(reason))
			if detail != "" {
				L.Push(glua.LString(detail))
				return 3
			}
			return 2
		}
		L.Push(FromJSONValue(L, res))
		return 1
	}

	uiTbl.RawSetString("input", L.NewFunction(func(L *glua.LState) int {
		tbl := L.CheckTable(1)
		title, ok := tbl.RawGetString("title").(glua.LString)
		if !ok || string(title) == "" {
			L.RaiseError("rex.ui.input: title is required")
			return 0
		}
		opts := map[string]any{"title": string(title)}
		for _, k := range []string{"placeholder", "value", "confirm"} {
			if s, ok := tbl.RawGetString(k).(glua.LString); ok {
				opts[k] = string(s)
			}
		}
		timeout := 300.0
		if n, ok := tbl.RawGetString("timeout").(glua.LNumber); ok {
			timeout = float64(n)
			if timeout > 3600 {
				timeout = 3600
			}
		}
		opts["timeout"] = timeout
		return runPrompt(L, "input", opts)
	}))

	uiTbl.RawSetString("pick", L.NewFunction(func(L *glua.LState) int {
		tbl := L.CheckTable(1)
		title, ok := tbl.RawGetString("title").(glua.LString)
		if !ok || string(title) == "" {
			L.RaiseError("rex.ui.pick: title is required")
			return 0
		}
		itemsTbl, ok := tbl.RawGetString("items").(*glua.LTable)
		if !ok {
			L.RaiseError("rex.ui.pick: items table is required")
			return 0
		}
		multiple := glua.LVAsBool(tbl.RawGetString("multiple"))
		allowOther := glua.LVAsBool(tbl.RawGetString("allow_other"))
		if multiple && allowOther {
			L.RaiseError("rex.ui.pick: allow_other cannot be combined with multiple")
			return 0
		}
		n := itemsTbl.Len()
		if n > MaxPickItems {
			L.RaiseError("rex.ui.pick: at most %d items allowed", MaxPickItems)
			return 0
		}
		seenIDs := map[string]bool{}
		items := make([]map[string]any, 0, n)
		for i := 1; i <= n; i++ {
			rawItem := itemsTbl.RawGetInt(i)
			var item map[string]any
			switch iv := rawItem.(type) {
			case glua.LString:
				item = map[string]any{"id": string(iv), "title": string(iv)}
			case *glua.LTable:
				idLV, ok := iv.RawGetString("id").(glua.LString)
				if !ok || string(idLV) == "" {
					L.RaiseError("rex.ui.pick: item %d missing id", i)
					return 0
				}
				item = map[string]any{"id": string(idLV), "title": string(idLV)}
				if s, ok := iv.RawGetString("title").(glua.LString); ok {
					item["title"] = string(s)
				}
				if s, ok := iv.RawGetString("subtitle").(glua.LString); ok {
					item["subtitle"] = string(s)
				}
				if s, ok := iv.RawGetString("detail").(glua.LString); ok {
					item["detail"] = string(s)
				}
				if s, ok := iv.RawGetString("icon").(glua.LString); ok {
					if validUIIcons[string(s)] {
						item["icon"] = string(s)
					} else {
						r.addDiag("warning", fmt.Sprintf("rex.ui.pick: unknown icon %q", string(s)), r.callerSource(L))
					}
				}
				if b, ok := iv.RawGetString("selected").(glua.LBool); ok && bool(b) {
					item["selected"] = true
				}
			default:
				L.RaiseError("rex.ui.pick: item %d must be string or table", i)
				return 0
			}
			id := item["id"].(string)
			if seenIDs[id] {
				L.RaiseError("rex.ui.pick: duplicate item id %q", id)
				return 0
			}
			seenIDs[id] = true
			items = append(items, item)
		}
		opts := map[string]any{
			"title":       string(title),
			"items":       items,
			"multiple":    multiple,
			"allow_other": allowOther,
		}
		for _, k := range []string{"placeholder", "value", "confirm"} {
			if s, ok := tbl.RawGetString(k).(glua.LString); ok {
				opts[k] = string(s)
			}
		}
		return runPrompt(L, "pick", opts)
	}))

	rex.RawSetString("ui", uiTbl)
}

var knownSessionMethods = []string{
	"view", "list_blocks", "list_clients", "describe_block", "new_window", "new_split",
	"new_block", "new_layer", "close_window", "close_layer", "move_block", "swap_blocks",
	"detach_block", "float_block", "zoom_block", "resize_pane", "resize_layer",
	"set_layer_state", "raise_layer", "lower_layer", "move_window", "focus_block",
	"focus_window", "focus_direction", "focus_next_pane", "focus_previous_pane",
	"focus_next_window", "focus_previous_window", "set_label", "set_window_label",
	"set_block_label", "own_block", "disown_block", "attach", "detach", "help",
}

func (r *Runtime) callMethod(L *glua.LState, serverLabel, method string, args map[string]any) int {
	if r.inLoad && r.mode == ModeConfig {
		msg := method + " cannot be called at config load time"
		r.addDiag("warning", msg, r.callerSource(L))
		L.Push(glua.LNil)
		L.Push(glua.LString(msg))
		return 2
	}
	if r.host == nil {
		L.Push(glua.LNil)
		L.Push(glua.LString("no server connection"))
		return 2
	}
	var res any
	var err error
	if serverLabel != "" {
		res, err = r.host.CallServer(context.Background(), serverLabel, method, args)
	} else {
		res, err = r.host.Call(context.Background(), method, args)
	}
	if err != nil {
		L.Push(glua.LNil)
		L.Push(glua.LString(err.Error()))
		return 2
	}
	L.Push(FromJSONValue(L, res))
	return 1
}

func (r *Runtime) tableToArgs(lv glua.LValue) map[string]any {
	if lv == nil || lv == glua.LNil {
		return map[string]any{}
	}
	v, err := ToJSONValue(lv)
	if err != nil {
		return map[string]any{}
	}
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

func (r *Runtime) makeSessionProxy(serverLabel string, autoFill bool) *glua.LTable {
	L := r.L
	t := L.NewTable()
	mt := L.NewTable()
	mt.RawSetString("__index", L.NewFunction(func(L *glua.LState) int {
		name := L.CheckString(2)
		L.Push(L.NewFunction(func(L *glua.LState) int {
			args := r.tableToArgs(L.Get(1))
			// Typo check for unknown session methods when host rejects with method_not_found.
			if autoFill {
				if tbl, ok := L.Get(1).(*glua.LTable); ok {
					if bh, ok := tbl.RawGetString("block_id").(*glua.LUserData); ok {
						if bhd, ok := bh.Value.(*blockHandleData); ok {
							if _, hasS := args["session_id"]; !hasS && bhd.sessionID != "" {
								args["session_id"] = bhd.sessionID
							}
						}
					}
				}
				if _, has := args["session_id"]; !has && r.curCtx.SessionID != "" {
					args["session_id"] = r.curCtx.SessionID
				}
			}
			// Check for obvious typos on known session methods.
			if !containsString(knownSessionMethods, name) {
				if sug := suggestSimilar(name, knownSessionMethods); sug != "" {
					L.RaiseError("session.%s: no such method. Did you mean %s?", name, sug)
					return 0
				}
			}
			return r.callMethod(L, serverLabel, "session."+name, args)
		}))
		return 1
	}))
	L.SetMetatable(t, mt)
	return t
}

func (r *Runtime) wrapBlockHandle(bhd *blockHandleData, expectedCreator string) *glua.LUserData {
	L := r.L
	ud := L.NewUserData()
	ud.Value = bhd
	mt := L.NewTable()
	mt.RawSetString("__index", L.NewFunction(func(L *glua.LState) int {
		key := L.CheckString(2)
		switch key {
		case "id":
			L.Push(glua.LString(bhd.id))
			return 1
		case "session_id":
			L.Push(glua.LString(bhd.sessionID))
			return 1
		case "close":
			L.Push(L.NewFunction(func(L *glua.LState) int {
				if L.Get(1) != ud {
					L.RaiseError("block method must be called with colon syntax (b:close)")
				}
				args := r.tableToArgs(L.Get(2))
				args["session_id"] = bhd.sessionID
				args["block_id"] = bhd.id
				return r.callMethod(L, bhd.server, "block.close", args)
			}))
			return 1
		case "event":
			L.Push(L.NewFunction(func(L *glua.LState) int {
				if L.Get(1) != ud {
					L.RaiseError("block method must be called with colon syntax (b:event)")
				}
				ev := r.tableToArgs(L.Get(2))
				evType, _ := ev["type"].(string)
				payload := map[string]any{}
				for k, v := range ev {
					if k != "type" {
						payload[k] = v
					}
				}
				return r.callMethod(L, bhd.server, "block.event", map[string]any{
					"session_id": bhd.sessionID,
					"block_id":   bhd.id,
					"event":      map[string]any{"type": evType, "payload": payload},
				})
			}))
			return 1
		case "call":
			L.Push(L.NewFunction(func(L *glua.LState) int {
				if L.Get(1) != ud {
					L.RaiseError("block method must be called with colon syntax (b:call)")
				}
				mname := L.CheckString(2)
				args := r.tableToArgs(L.Get(3))
				if expectedCreator != "" && bhd.creator != "" && bhd.creator != expectedCreator {
					L.Push(glua.LNil)
					L.Push(glua.LString(fmt.Sprintf("block is %s, expected %s", bhd.creator, expectedCreator)))
					return 2
				}
				return r.callMethod(L, bhd.server, "block.method", map[string]any{
					"session_id": bhd.sessionID,
					"block_id":   bhd.id,
					"method":     mname,
					"args":       args,
				})
			}))
			return 1
		default:
			L.Push(L.NewFunction(func(L *glua.LState) int {
				if L.Get(1) != ud {
					L.RaiseError("block method must be called with colon syntax (b:%s)", key)
				}
				args := r.tableToArgs(L.Get(2))
				if expectedCreator != "" && bhd.creator != "" && bhd.creator != expectedCreator {
					L.Push(glua.LNil)
					L.Push(glua.LString(fmt.Sprintf("block is %s, expected %s", bhd.creator, expectedCreator)))
					return 2
				}
				return r.callMethod(L, bhd.server, "block.method", map[string]any{
					"session_id": bhd.sessionID,
					"block_id":   bhd.id,
					"method":     key,
					"args":       args,
				})
			}))
			return 1
		}
	}))
	L.SetMetatable(ud, mt)
	return ud
}

func (r *Runtime) makeBlockTable(serverLabel string) *glua.LTable {
	L := r.L
	bt := L.NewTable()
	bt.RawSetString("call", L.NewFunction(func(L *glua.LState) int {
		creator := L.CheckString(1)
		method := L.CheckString(2)
		args := r.tableToArgs(L.Get(3))
		payload := map[string]any{
			"session_id": r.curCtx.SessionID,
			"block_id":   r.curCtx.BlockID,
			"method":     method,
			"args":       args,
		}
		if sid, ok := args["session_id"].(string); ok && sid != "" {
			payload["session_id"] = sid
			delete(args, "session_id")
		}
		if bid, ok := args["block_id"].(string); ok && bid != "" {
			payload["block_id"] = bid
			delete(args, "block_id")
		}
		return r.callMethod(L, serverLabel, creator+"."+method, map[string]any{
			"session_id": payload["session_id"],
			"block_id":   payload["block_id"],
			"args":       args,
		})
	}))
	mt := L.NewTable()
	mt.RawSetString("__call", L.NewFunction(func(L *glua.LState) int {
		target := ""
		creator := ""
		sessOverride := r.curCtx.SessionID
		if L.GetTop() >= 2 && L.Get(2) != glua.LNil {
			target = L.CheckString(2)
		}
		if L.GetTop() >= 3 && L.Get(3) != glua.LNil {
			switch tv := L.Get(3).(type) {
			case glua.LString:
				creator = string(tv)
			case *glua.LTable:
				if s, ok := tv.RawGetString("session").(glua.LString); ok {
					sessOverride = string(s)
				}
				if c, ok := tv.RawGetString("creator").(glua.LString); ok {
					creator = string(c)
				}
			}
		}
		if target == "" {
			if r.curCtx.BlockID == "" {
				L.RaiseError("rex.block(): no current block")
				return 0
			}
			L.Push(r.wrapBlockHandle(&blockHandleData{id: r.curCtx.BlockID, sessionID: sessOverride, server: serverLabel}, creator))
			return 1
		}
		if r.host == nil {
			L.Push(r.wrapBlockHandle(&blockHandleData{id: target, sessionID: sessOverride, creator: creator, server: serverLabel}, creator))
			return 1
		}
		bid, sid, actualCreator, err := r.host.ResolveBlock(context.Background(), sessOverride, target)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(r.wrapBlockHandle(&blockHandleData{id: bid, sessionID: sid, creator: actualCreator, server: serverLabel}, creator))
		return 1
	}))
	L.SetMetatable(bt, mt)
	return bt
}

func (r *Runtime) registerAPI(rex *glua.LTable) {
	L := r.L
	rex.RawSetString("call", L.NewFunction(func(L *glua.LState) int {
		method := L.CheckString(1)
		args := r.tableToArgs(L.Get(2))
		return r.callMethod(L, "", method, args)
	}))
	rex.RawSetString("session", r.makeSessionProxy("", true))
	rex.RawSetString("block", r.makeBlockTable(""))

	clientTbl := L.NewTable()
	clientTbl.RawSetString("queue", L.NewFunction(func(L *glua.LState) int {
		if r.inLoad && r.mode == ModeConfig {
			L.RaiseError("rex.client.queue cannot be called at config load time")
			return 0
		}
		if r.mode == ModeConfig && !r.inAction {
			L.RaiseError("rex.client.queue can only be called inside an action")
			return 0
		}
		name := L.CheckString(1)
		args := r.tableToArgs(L.Get(2))
		if r.curCtx.ClientID == "" {
			L.RaiseError("rex.client.queue: no client")
			return 0
		}
		if r.mode == ModeScript {
			if r.host != nil {
				if err := r.host.QueueClientAction(r.curCtx.ClientID, name, args); err != nil {
					L.RaiseError("rex.client.queue: %s", err.Error())
				}
			}
			return 0
		}
		r.queuedActions = append(r.queuedActions, queuedClientAction{
			clientID: r.curCtx.ClientID,
			action:   name,
			args:     args,
		})
		return 0
	}))
	clientMT := L.NewTable()
	clientMT.RawSetString("__index", L.NewFunction(func(L *glua.LState) int {
		name := L.CheckString(2)
		L.Push(L.NewFunction(func(L *glua.LState) int {
			args := r.tableToArgs(L.Get(1))
			if _, has := args["client_id"]; !has && r.curCtx.ClientID != "" {
				args["client_id"] = r.curCtx.ClientID
			}
			return r.callMethod(L, "", "client."+name, args)
		}))
		return 1
	}))
	L.SetMetatable(clientTbl, clientMT)
	rex.RawSetString("client", clientTbl)

	rex.RawSetString("servers", L.NewFunction(func(L *glua.LState) int {
		out := L.NewTable()
		if r.host != nil {
			for i, s := range r.host.Servers() {
				out.RawSetInt(i+1, glua.LString(s))
			}
		}
		L.Push(out)
		return 1
	}))
	rex.RawSetString("server", L.NewFunction(func(L *glua.LState) int {
		label := L.CheckString(1)
		found := false
		if r.host != nil {
			for _, s := range r.host.Servers() {
				if s == label {
					found = true
					break
				}
			}
		}
		if !found {
			L.RaiseError("rex.server: unknown server %q", label)
			return 0
		}
		proxy := L.NewTable()
		proxy.RawSetString("session", r.makeSessionProxy(label, false))
		proxy.RawSetString("block", r.makeBlockTable(label))
		proxy.RawSetString("call", L.NewFunction(func(L *glua.LState) int {
			method := L.CheckString(1)
			args := r.tableToArgs(L.Get(2))
			return r.callMethod(L, label, method, args)
		}))
		L.Push(proxy)
		return 1
	}))
}

func (r *Runtime) registerLayout(rex *glua.LTable) {
	L := r.L
	lt := L.NewTable()
	lt.RawSetString("block", L.NewFunction(func(L *glua.LState) int {
		tbl := L.CheckTable(1)
		node := L.NewTable()
		inner := L.NewTable()
		if fl := tbl.RawGetInt(1); fl != glua.LNil {
			inner.RawSetString("flavor", fl)
		} else if fl := tbl.RawGetString("flavor"); fl != glua.LNil {
			inner.RawSetString("flavor", fl)
		}
		if opts := tbl.RawGetInt(2); opts != glua.LNil {
			inner.RawSetString("options", opts)
		} else if opts := tbl.RawGetString("options"); opts != glua.LNil {
			inner.RawSetString("options", opts)
		}
		node.RawSetString("block", inner)
		L.Push(node)
		return 1
	}))
	makeSplit := func(dir string) glua.LGFunction {
		return func(L *glua.LState) int {
			ratio := L.CheckNumber(1)
			a := L.CheckTable(2)
			b := L.CheckTable(3)
			node := L.NewTable()
			sp := L.NewTable()
			sp.RawSetString("direction", glua.LString(dir))
			sp.RawSetString("ratio", ratio)
			sp.RawSetString("first", a)
			sp.RawSetString("second", b)
			node.RawSetString("split", sp)
			L.Push(node)
			return 1
		}
	}
	lt.RawSetString("horizontal", L.NewFunction(makeSplit("horizontal")))
	lt.RawSetString("vertical", L.NewFunction(makeSplit("vertical")))
	rex.RawSetString("layout", lt)
}

func (r *Runtime) registerEventsAndTimers(rex *glua.LTable) {
	L := r.L
	rex.RawSetString("on", L.NewFunction(func(L *glua.LState) int {
		if r.mode != ModeScript {
			r.addDiag("warning", "rex.on in init.lua is never called", r.callerSource(L))
			return 0
		}
		if !r.inLoad {
			L.RaiseError("rex.on must be called at top level")
			return 0
		}
		evName := L.CheckString(1)
		fn := L.CheckFunction(2)
		r.mu.Lock()
		r.handlers = append(r.handlers, eventHandler{event: evName, fn: fn})
		r.mu.Unlock()
		return 0
	}))

	if r.mode != ModeScript {
		return
	}

	rex.RawSetString("stop", L.NewFunction(func(L *glua.LState) int {
		code := L.OptInt(1, 0)
		r.Stop(code)
		L.RaiseError("__portal_stop__:%d", code)
		return 0
	}))

	rex.RawSetString("sleep", L.NewFunction(func(L *glua.LState) int {
		sec := float64(L.CheckNumber(1))
		if sec <= 0 || math.IsNaN(sec) {
			return 0
		}
		if math.IsInf(sec, 1) {
			<-r.stopCh
			return 0
		}
		d := time.Duration(sec * float64(time.Second))
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
		case <-r.stopCh:
		}
		return 0
	}))

	rex.RawSetString("wait", L.NewFunction(func(L *glua.LState) int {
		evName := L.CheckString(1)
		var filterTbl *glua.LTable
		var filterFn *glua.LFunction
		timeout := time.Duration(-1)
		if L.GetTop() >= 2 && L.Get(2) != glua.LNil {
			switch tv := L.Get(2).(type) {
			case *glua.LTable:
				filterTbl = tv
			case *glua.LFunction:
				filterFn = tv
			case glua.LNumber:
				if !math.IsInf(float64(tv), 1) {
					timeout = time.Duration(float64(tv) * float64(time.Second))
				}
			}
		}
		if L.GetTop() >= 3 && L.Get(3) != glua.LNil {
			if n, ok := L.Get(3).(glua.LNumber); ok && !math.IsInf(float64(n), 1) {
				timeout = time.Duration(float64(n) * float64(time.Second))
			}
		}
		var tmr *time.Timer
		var tmrCh <-chan time.Time
		if timeout >= 0 {
			tmr = time.NewTimer(timeout)
			defer tmr.Stop()
			tmrCh = tmr.C
		}
		for {
			select {
			case <-r.stopCh:
				L.Push(glua.LNil)
				L.Push(glua.LString("stopped"))
				return 2
			case <-tmrCh:
				L.Push(glua.LNil)
				L.Push(glua.LString("timeout"))
				return 2
			case ev := <-r.eventCh:
				if !eventMatches(evName, ev) {
					continue
				}
				evT := r.eventTable(ev)
				ctxT := r.ctxTable(CallContext{SessionID: ev.SessionID, BlockID: ev.BlockID, ClientID: ev.ClientID, Origin: "event"})
				if filterTbl != nil {
					match := true
					filterTbl.ForEach(func(k, v glua.LValue) {
						if !match {
							return
						}
						want := v
						if ud, ok := v.(*glua.LUserData); ok {
							if bhd, ok := ud.Value.(*blockHandleData); ok {
								want = glua.LString(bhd.id)
							}
						}
						if evT.RawGet(k) != want {
							match = false
						}
					})
					if !match {
						continue
					}
				}
				if filterFn != nil {
					if err := L.CallByParam(glua.P{Fn: filterFn, NRet: 1, Protect: true}, evT, ctxT); err != nil {
						L.RaiseError("%s", r.unwrapLuaErr(err).Error())
						return 0
					}
					ok := glua.LVAsBool(L.Get(-1))
					L.Pop(1)
					if !ok {
						continue
					}
				}
				L.Push(evT)
				L.Push(ctxT)
				return 2
			}
		}
	}))

	addTimer := func(L *glua.LState, repeating bool) int {
		sec := float64(L.CheckNumber(1))
		fn := L.CheckFunction(2)
		if repeating && (sec <= 0 || math.IsNaN(sec) || math.IsInf(sec, 1)) {
			L.ArgError(1, "interval must be a positive finite number")
			return 0
		}
		if sec < 0 || math.IsNaN(sec) {
			L.ArgError(1, "delay must be non-negative")
			return 0
		}
		r.mu.Lock()
		if r.activeTmrs >= MaxLiveTimers {
			r.mu.Unlock()
			r.Stop(1)
			L.RaiseError("__portal_stop__:1")
			return 0
		}
		r.nextTimer++
		var interval time.Duration
		if repeating {
			interval = time.Duration(sec * float64(time.Second))
		}
		fireAt := time.Now().Add(time.Duration(sec * float64(time.Second)))
		if math.IsInf(sec, 1) {
			fireAt = time.Now().Add(100 * 365 * 24 * time.Hour)
		}
		it := &timerItem{
			id:       r.nextTimer,
			fireAt:   fireAt,
			interval: interval,
			fn:       fn,
			ctx: CallContext{
				SessionID: r.scriptSessionID,
				BlockID:   r.scriptBlockID,
				ClientID:  r.scriptClientID,
				Origin:    "timer",
			},
			active: true,
		}
		heap.Push(&r.timers, it)
		r.activeTmrs++
		r.mu.Unlock()
		select {
		case r.timerWake <- struct{}{}:
		default:
		}
		ud := L.NewUserData()
		ud.Value = it
		mt := L.NewTable()
		mt.RawSetString("__index", func() *glua.LTable {
			m := L.NewTable()
			m.RawSetString("cancel", L.NewFunction(func(L *glua.LState) int {
				r.mu.Lock()
				if it.active {
					it.active = false
					r.activeTmrs--
					if it.index >= 0 && it.index < len(r.timers) {
						heap.Remove(&r.timers, it.index)
					}
				}
				r.mu.Unlock()
				return 0
			}))
			m.RawSetString("active", L.NewFunction(func(L *glua.LState) int {
				r.mu.Lock()
				a := it.active
				r.mu.Unlock()
				L.Push(glua.LBool(a))
				return 1
			}))
			return m
		}())
		L.SetMetatable(ud, mt)
		L.Push(ud)
		return 1
	}

	rex.RawSetString("after", L.NewFunction(func(L *glua.LState) int { return addTimer(L, false) }))
	rex.RawSetString("every", L.NewFunction(func(L *glua.LState) int { return addTimer(L, true) }))
}

func (r *Runtime) registerHostsAndPlugins(rex *glua.LTable) {
	L := r.L
	rex.RawSetString("host", L.NewFunction(func(L *glua.LState) int {
		if r.mode == ModeScript {
			return 0
		}
		if !r.inLoad {
			L.RaiseError("rex.host can only be called at load time")
			return 0
		}
		src := r.callerSource(L)
		tbl := L.CheckTable(1)
		label, ok := tbl.RawGetString("label").(glua.LString)
		if !ok || string(label) == "" {
			r.addDiag("error", "rex.host: label is required", src)
			return 0
		}
		hd := HostDecl{Label: string(label), Source: src}
		if id, ok := tbl.RawGetString("id").(glua.LString); ok {
			hd.ID = string(id)
		}
		if icon, ok := tbl.RawGetString("icon").(glua.LString); ok {
			hd.Icon = string(icon)
		}
		if ep, ok := tbl.RawGetString("endpoint").(glua.LString); ok {
			hd.Endpoints = []string{string(ep)}
		}
		if eps, ok := tbl.RawGetString("endpoints").(*glua.LTable); ok {
			for i := 1; i <= eps.Len(); i++ {
				if s, ok := eps.RawGetInt(i).(glua.LString); ok {
					hd.Endpoints = append(hd.Endpoints, string(s))
				}
			}
		}
		if len(hd.Endpoints) == 0 {
			r.addDiag("error", "rex.host: endpoint or endpoints is required", src)
			return 0
		}
		r.Hosts = append(r.Hosts, hd)
		return 0
	}))

	pluginTbl := L.NewTable()
	pluginTbl.RawSetString("restart", L.NewFunction(func(L *glua.LState) int {
		name := L.CheckString(1)
		if !ValidatePluginName(name) {
			L.RaiseError("rex.plugin.restart: invalid plugin name %q", name)
			return 0
		}
		if r.host == nil {
			L.RaiseError("rex.plugin.restart: server host unavailable")
			return 0
		}
		if _, err := r.host.Call(context.Background(), "server.plugin_restart", map[string]any{"name": name}); err != nil {
			L.RaiseError("rex.plugin.restart: %v", err)
			return 0
		}
		return 0
	}))
	pluginMT := L.NewTable()
	pluginMT.RawSetString("__call", L.NewFunction(func(L *glua.LState) int {
		if r.mode == ModeScript {
			return 0
		}
		if !r.inLoad {
			L.RaiseError("rex.plugin can only be called at load time")
			return 0
		}
		src := r.callerSource(L)
		tbl := L.CheckTable(2)
		name, ok := tbl.RawGetString("name").(glua.LString)
		if !ok || string(name) == "" {
			r.addDiag("error", "rex.plugin: name is required", src)
			return 0
		}
		if !ValidatePluginName(string(name)) {
			r.addDiag("error", fmt.Sprintf("rex.plugin: name %q must be 1..64 lowercase bytes [a-z0-9._-]", string(name)), src)
			return 0
		}
		cmdTbl, ok := tbl.RawGetString("command").(*glua.LTable)
		if !ok || cmdTbl.Len() == 0 {
			r.addDiag("error", "rex.plugin: command list is required", src)
			return 0
		}
		pd := PluginDecl{
			Name:    string(name),
			Enabled: true,
			Env:     map[string]string{},
			Source:  src,
		}
		for i := 1; i <= cmdTbl.Len(); i++ {
			if s, ok := cmdTbl.RawGetInt(i).(glua.LString); ok {
				pd.Command = append(pd.Command, string(s))
			}
		}
		if flTbl, ok := tbl.RawGetString("flavors").(*glua.LTable); ok {
			for i := 1; i <= flTbl.Len(); i++ {
				if s, ok := flTbl.RawGetInt(i).(glua.LString); ok {
					pd.Flavors = append(pd.Flavors, string(s))
				}
			}
		}
		if envTbl, ok := tbl.RawGetString("env").(*glua.LTable); ok {
			envTbl.ForEach(func(k, v glua.LValue) {
				if ks, ok1 := k.(glua.LString); ok1 {
					if vs, ok2 := v.(glua.LString); ok2 {
						pd.Env[string(ks)] = string(vs)
					}
				}
			})
		}
		if setTbl, ok := tbl.RawGetString("settings").(*glua.LTable); ok {
			if val, err := ToJSONValue(setTbl); err == nil {
				if m, ok := val.(map[string]any); ok {
					pd.Settings = m
				}
			}
		}
		if en, ok := tbl.RawGetString("enabled").(glua.LBool); ok {
			pd.Enabled = bool(en)
		}
		if au, ok := tbl.RawGetString("auto_update").(glua.LBool); ok {
			pd.AutoUpdate = bool(au)
		}
		r.Plugins = append(r.Plugins, pd)
		return 0
	}))
	L.SetMetatable(pluginTbl, pluginMT)
	rex.RawSetString("plugin", pluginTbl)
}

func (r *Runtime) registerSettingsAndMatchers(rex *glua.LTable) {
	L := r.L
	matchTbl := L.NewTable()
	makeMatcher := func(kind string) glua.LGFunction {
		return func(L *glua.LState) int {
			ms := &MatcherSpec{Kind: kind}
			if L.GetTop() >= 1 && L.Get(1) != glua.LNil {
				tbl, ok := L.Get(1).(*glua.LTable)
				if !ok {
					r.addDiag("warning", fmt.Sprintf("rex.match.%s takes one table of options, such as { prefix = \"T-\" }", kind), r.callerSource(L))
					L.Push(glua.LNil)
					return 1
				}
				if p, ok := tbl.RawGetString("prefix").(glua.LString); ok {
					ms.Prefix = string(p)
				}
			}
			ud := L.NewUserData()
			ud.Value = ms
			L.Push(ud)
			return 1
		}
	}
	for _, kind := range []string{"uuid", "id", "name", "any"} {
		k := kind
		mt := L.NewTable()
		mt.RawSetString("__call", L.NewFunction(func(L *glua.LState) int {
			ms := &MatcherSpec{Kind: k}
			if L.GetTop() >= 2 && L.Get(2) != glua.LNil {
				tbl, ok := L.Get(2).(*glua.LTable)
				if !ok {
					msg := fmt.Sprintf("rex.match.%s takes one table of options, such as { prefix = \"T-\" }", k)
					r.addDiag("warning", msg, r.callerSource(L))
					L.RaiseError("%s", msg)
					return 0
				}
				if p, ok := tbl.RawGetString("prefix").(glua.LString); ok {
					ms.Prefix = string(p)
				}
			}
			ud := L.NewUserData()
			ud.Value = ms
			L.Push(ud)
			return 1
		}))
		tbl := L.NewTable()
		L.SetMetatable(tbl, mt)
		_ = makeMatcher
		matchTbl.RawSetString(k, tbl)
	}
	matchTbl.RawSetString("under", L.NewFunction(func(L *glua.LState) int {
		dir := L.CheckString(1)
		ud := L.NewUserData()
		ud.Value = &MatcherSpec{Kind: "under", Dir: dir}
		L.Push(ud)
		return 1
	}))
	rex.RawSetString("match", matchTbl)

	rex.RawSetString("set", L.NewFunction(func(L *glua.LState) int {
		if !r.inLoad {
			L.RaiseError("rex.set can only be called at load time")
			return 0
		}
		src := r.callerSource(L)
		key := L.CheckString(1)
		val, err := ToJSONValue(L.Get(2))
		if err != nil {
			r.addDiag("error", fmt.Sprintf("rex.set %q: %s", key, err.Error()), src)
			return 0
		}
		if key != "resume.defaults" && !strings.HasPrefix(key, "resume.trust.") {
			r.addDiag("warning", fmt.Sprintf("unknown setting %q", key), src)
			return 0
		}
		if r.mode == ModeScript {
			return 0
		}
		r.Settings = append(r.Settings, SettingRecord{Key: key, Value: val, Source: src})
		return 0
	}))
}

func (r *Runtime) registerJSONAndLog(rex *glua.LTable) {
	L := r.L
	jsonTbl := L.NewTable()
	jsonTbl.RawSetString("encode", L.NewFunction(func(L *glua.LState) int {
		indent := false
		if opts := L.OptTable(2, nil); opts != nil {
			indent = glua.LVAsBool(opts.RawGetString("indent"))
		}
		b, err := EncodeJSON(L.Get(1), indent)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LString(string(b)))
		return 1
	}))
	jsonTbl.RawSetString("decode", L.NewFunction(func(L *glua.LState) int {
		text := L.CheckString(1)
		v, err := DecodeJSON(L, text)
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(v)
		return 1
	}))
	rex.RawSetString("json", jsonTbl)

	rex.RawSetString("log", L.NewFunction(func(L *glua.LState) int {
		top := L.GetTop()
		if top == 0 {
			return 0
		}
		level := "info"
		startIdx := 1
		if top >= 2 {
			if s, ok := L.Get(1).(glua.LString); ok {
				switch string(s) {
				case "debug", "info", "warn", "error":
					level = string(s)
					startIdx = 2
				}
			}
		}
		parts := make([]string, 0, top-startIdx+1)
		for i := startIdx; i <= top; i++ {
			parts = append(parts, L.ToStringMeta(L.Get(i)).String())
		}
		msg := strings.ReplaceAll(strings.Join(parts, "\t"), "\n", `\n`)
		if len(msg) > MaxLogLineBytes {
			msg = msg[:MaxLogLineBytes] + fmt.Sprintf("… (%d more bytes)", len(msg)-MaxLogLineBytes)
		}
		if r.mode == ModeConfig {
			r.mu.Lock()
			now := time.Now()
			r.logTokens += now.Sub(r.logLast).Seconds() * 20
			if r.logTokens > 200 {
				r.logTokens = 200
			}
			r.logLast = now
			if r.logTokens < 1 {
				r.logDropped++
				r.mu.Unlock()
				return 0
			}
			r.logTokens--
			dropped := r.logDropped
			r.logDropped = 0
			r.mu.Unlock()
			if dropped > 0 && r.host != nil {
				r.host.Log("warn", r.callerSource(L), fmt.Sprintf("dropped %d lines", dropped))
			}
		}
		if r.host != nil {
			r.host.Log(level, r.callerSource(L), msg)
		} else if r.output != nil {
			r.output(msg)
		}
		return 0
	}))
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
