package blockplugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rvabraham/portal/internal/ghostty"
	"github.com/rvabraham/portal/internal/lua"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
	sdkproto "github.com/rvabraham/portal/sdk/blockplugin/protocol"
)

const (
	registerTimeout = 10 * time.Second
	callTimeout     = 30 * time.Second
	vtRingCapacity  = 1 << 20 // 1 MiB per terminal-UI plugin block
)

// Error codes returned by Manager.Restart matching server.plugin_restart.
var (
	ErrPluginNotFound   = errors.New("plugin_not_found")
	ErrPluginDisabled   = errors.New("plugin_disabled")
	ErrPluginsNotRun    = errors.New("plugins_not_running")
)

// Manager owns all block plugin processes declared by init.lua.
type Manager struct {
	mu              sync.Mutex
	srv             *server.Server
	logFn           func(level, plugin, msg string)
	plugins         map[string]*managedPlugin
	generation      int
	closed          bool
	nextReqID       atomic.Uint64
	backoffSchedule []time.Duration
}

// SetBackoffSchedule overrides the crash restart backoff delays (primarily for tests).
func (m *Manager) SetBackoffSchedule(d []time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]time.Duration, len(d))
	copy(cp, d)
	m.backoffSchedule = cp
}

func (m *Manager) getBackoff() []time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.backoffSchedule) > 0 {
		return m.backoffSchedule
	}
	return DefaultBackoffSchedule
}

type managedPlugin struct {
	mu         sync.Mutex
	decl       lua.PluginDecl
	proc       *pluginProc
	creator    *pluginCreator
	restarts   int
	crashCount int
	failed     bool
	retryAt    time.Time
	retryTimer *time.Timer
	lastError  *server.StatusPluginError
	crashed    bool
	stopping   bool
	blocks     map[string]*pluginBlock
}

type pluginProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	framed atomic.Pointer[framedTransport]
	wmu    sync.Mutex
	reg    PluginMsg
	pid    int
	pmu    sync.Mutex
	wait   map[string]chan PluginMsg
	done   chan struct{}
	err    error
}

// NewManager creates a Manager wired to srv's registry and control event stream.
func NewManager(srv *server.Server, logFn func(level, plugin, msg string)) *Manager {
	return &Manager{
		srv:     srv,
		logFn:   logFn,
		plugins: map[string]*managedPlugin{},
	}
}

func (m *Manager) log(level, plugin, msg string) {
	if m.logFn != nil {
		m.logFn(level, plugin, msg)
	}
}

func (m *Manager) emitPluginsChanged() {
	if m.srv == nil {
		return
	}
	m.mu.Lock()
	m.generation++
	gen := m.generation
	m.mu.Unlock()
	m.srv.EmitControlEvent(map[string]any{
		"type":       "plugins_changed",
		"generation": gen,
	}, false)
}

// Statuses implements server.Config.StatusPluginsProvider.
func (m *Manager) Statuses() ([]server.StatusPlugin, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.plugins))
	for n := range m.plugins {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]server.StatusPlugin, 0, len(names))
	for _, n := range names {
		mp := m.plugins[n]
		mp.mu.Lock()
		st := server.StatusPlugin{
			Name:     mp.decl.Name,
			Restarts: mp.restarts,
		}
		if mp.creator != nil {
			st.Creators = []string{mp.creator.name}
		}
		if !mp.decl.Enabled {
			st.Availability = &server.StatusPluginAvailability{
				State:  "unavailable",
				Reason: "plugin_disabled",
			}
		} else if mp.failed {
			msg := ""
			if mp.lastError != nil {
				msg = mp.lastError.Message
			}
			st.Availability = &server.StatusPluginAvailability{
				State:   "unavailable",
				Reason:  "plugin_failed",
				Message: msg,
			}
		} else if mp.crashed {
			msg := ""
			if mp.lastError != nil {
				msg = mp.lastError.Message
			}
			retryStr := ""
			if !mp.retryAt.IsZero() {
				retryStr = mp.retryAt.UTC().Format(time.RFC3339)
			}
			st.Availability = &server.StatusPluginAvailability{
				State:   "unavailable",
				Reason:  "plugin_crashed",
				Message: msg,
				RetryAt: retryStr,
			}
		} else if mp.proc != nil {
			st.PID = mp.proc.pid
			st.Version = mp.proc.reg.Version
			st.Availability = &server.StatusPluginAvailability{
				State:  "available",
				Reason: "ready",
			}
		} else {
			st.Availability = &server.StatusPluginAvailability{
				State:  "unavailable",
				Reason: "starting",
			}
		}
		if mp.lastError != nil {
			cp := *mp.lastError
			st.LastError = &cp
		}
		mp.mu.Unlock()
		out = append(out, st)
	}
	return out, m.generation
}

// Sync reconciles running plugin processes against the latest rex.plugin declarations.
func (m *Manager) Sync(decls []lua.PluginDecl) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	want := make(map[string]lua.PluginDecl, len(decls))
	for _, d := range decls {
		if d.Name == "" {
			continue
		}
		if !lua.ValidatePluginName(d.Name) {
			m.log("error", d.Name, "invalid plugin name (must be 1..64 lowercase bytes [a-z0-9._-])")
			continue
		}
		want[d.Name] = d
	}

	changed := false
	var toStop []*managedPlugin
	var toStart []*managedPlugin

	// Stop removed plugins.
	for name, mp := range m.plugins {
		if _, ok := want[name]; !ok {
			toStop = append(toStop, mp)
			delete(m.plugins, name)
			changed = true
		}
	}

	// Add or update declared plugins.
	for name, d := range want {
		mp, exists := m.plugins[name]
		if !exists {
			mp = &managedPlugin{decl: d, blocks: map[string]*pluginBlock{}}
			m.plugins[name] = mp
			if d.Enabled {
				toStart = append(toStart, mp)
			}
			changed = true
			continue
		}
		mp.mu.Lock()
		same := reflect.DeepEqual(mp.decl.Command, d.Command) &&
			reflect.DeepEqual(mp.decl.Env, d.Env) &&
			reflect.DeepEqual(mp.decl.Flavors, d.Flavors) &&
			mp.decl.Enabled == d.Enabled
		mp.decl = d
		mp.mu.Unlock()
		if !same {
			toStop = append(toStop, mp)
			if d.Enabled {
				toStart = append(toStart, mp)
			}
			changed = true
		}
	}
	m.mu.Unlock()

	for _, mp := range toStop {
		m.stopPlugin(mp, true)
	}
	for _, mp := range toStart {
		_ = m.startPlugin(mp)
	}
	if changed {
		m.emitPluginsChanged()
	}
}

// Restart restarts the named plugin (server.plugin_restart).
func (m *Manager) Restart(name string) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrPluginsNotRun
	}
	mp, ok := m.plugins[name]
	m.mu.Unlock()
	if !ok {
		return ErrPluginNotFound
	}
	mp.mu.Lock()
	enabled := mp.decl.Enabled
	mp.mu.Unlock()
	if !enabled {
		return ErrPluginDisabled
	}
	m.stopPlugin(mp, false)
	mp.mu.Lock()
	if mp.retryTimer != nil {
		mp.retryTimer.Stop()
		mp.retryTimer = nil
	}
	mp.crashCount = 0
	mp.failed = false
	mp.retryAt = time.Time{}
	mp.restarts++
	mp.mu.Unlock()
	err := m.startPlugin(mp)
	m.emitPluginsChanged()
	return err
}

// Close stops all plugins cleanly.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	all := make([]*managedPlugin, 0, len(m.plugins))
	for _, mp := range m.plugins {
		all = append(all, mp)
	}
	m.mu.Unlock()
	for _, mp := range all {
		m.stopPlugin(mp, true)
	}
}

func (m *Manager) stopPlugin(mp *managedPlugin, removeCreator bool) {
	mp.mu.Lock()
	mp.stopping = true
	if mp.retryTimer != nil {
		mp.retryTimer.Stop()
		mp.retryTimer = nil
	}
	mp.retryAt = time.Time{}
	proc := mp.proc
	mp.proc = nil
	creator := mp.creator
	if removeCreator {
		mp.creator = nil
	}
	mp.mu.Unlock()

	if removeCreator && creator != nil && m.srv != nil {
		m.srv.Registry().Remove(creator.name)
	}
	if proc != nil {
		if ft := proc.framed.Load(); ft != nil {
			_ = ft.w.WriteMessage(sdkproto.RequestHeader{}, sdkproto.TypeShutdown, sdkproto.Shutdown{Reason: "stop", DeadlineMS: 1500})
			ft.close()
		}
		if proc.stdin != nil {
			_ = proc.stdin.Close()
		}
		select {
		case <-proc.done:
		case <-time.After(2 * time.Second):
			if proc.cmd.Process != nil {
				_ = proc.cmd.Process.Kill()
			}
			<-proc.done
		}
	}
}

func (m *Manager) handleCrash(mp *managedPlugin, msg string) {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return
	}
	sched := m.getBackoff()

	mp.mu.Lock()
	if mp.stopping {
		mp.mu.Unlock()
		return
	}
	mp.crashCount++
	attempt := mp.crashCount
	mp.lastError = &server.StatusPluginError{
		Message: msg,
		At:      time.Now().UTC().Format(time.RFC3339),
	}
	blockIDs := make([]string, 0, len(mp.blocks))
	for bid, blk := range mp.blocks {
		blockIDs = append(blockIDs, bid)
		blk.notifyExited(1, msg)
	}
	name := mp.decl.Name
	if attempt > len(sched) {
		mp.failed = true
		mp.crashed = true
		mp.retryAt = time.Time{}
		mp.mu.Unlock()
		if m.srv != nil {
			m.srv.EmitControlEvent(map[string]any{"type": "plugin_failed", "name": name, "message": msg}, false)
			for _, bid := range blockIDs {
				m.srv.EmitControlEvent(map[string]any{"type": "block_unavailable", "block_id": bid, "plugin": name, "reason": "plugin_failed", "message": msg}, false)
			}
		}
		m.emitPluginsChanged()
		return
	}

	delay := sched[attempt-1]
	mp.crashed = true
	mp.failed = false
	mp.retryAt = time.Now().Add(delay)
	if mp.retryTimer != nil {
		mp.retryTimer.Stop()
	}
	mp.retryTimer = time.AfterFunc(delay, func() {
		m.mu.Lock()
		isClosed := m.closed
		m.mu.Unlock()
		if isClosed {
			return
		}
		mp.mu.Lock()
		shouldStop := mp.stopping || !mp.decl.Enabled
		mp.mu.Unlock()
		if shouldStop {
			return
		}
		mp.mu.Lock()
		mp.restarts++
		mp.mu.Unlock()
		if err := m.startPlugin(mp); err != nil {
			m.handleCrash(mp, err.Error())
			return
		}
		m.emitPluginsChanged()
	})
	mp.mu.Unlock()

	if m.srv != nil {
		m.srv.EmitControlEvent(map[string]any{
			"type":     "plugin_crashed",
			"name":     name,
			"message":  msg,
			"retry_at": mp.retryAt.UTC().Format(time.RFC3339),
			"attempt":  attempt,
		}, false)
		for _, bid := range blockIDs {
			m.srv.EmitControlEvent(map[string]any{
				"type":     "block_unavailable",
				"block_id": bid,
				"plugin":   name,
				"reason":   "plugin_crashed",
				"message":  msg,
			}, false)
		}
	}
	m.emitPluginsChanged()
}

func (m *Manager) startPlugin(mp *managedPlugin) error {
	mp.mu.Lock()
	decl := mp.decl
	mp.stopping = false
	mp.crashed = false
	mp.mu.Unlock()

	if len(decl.Command) == 0 {
		m.recordError(mp, "plugin command is empty")
		return errors.New("plugin command is empty")
	}
	cmd := exec.Command(decl.Command[0], decl.Command[1:]...)

	// Create bidirectional REX_PLUGIN_PIPES pair (plugin fd 3 = read, fd 4 = write).
	p2hR, p2hW, err := os.Pipe()
	if err != nil {
		m.recordError(mp, err.Error())
		return err
	}
	h2pR, h2pW, err := os.Pipe()
	if err != nil {
		_ = p2hR.Close()
		_ = p2hW.Close()
		m.recordError(mp, err.Error())
		return err
	}
	cmd.ExtraFiles = []*os.File{h2pR, p2hW} // fd 3, fd 4 in child

	env := os.Environ()
	env = append(env, sdkproto.EnvPipes+"=3,4")
	for k, v := range decl.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = p2hR.Close()
		_ = p2hW.Close()
		_ = h2pR.Close()
		_ = h2pW.Close()
		m.recordError(mp, err.Error())
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		_ = p2hR.Close()
		_ = p2hW.Close()
		_ = h2pR.Close()
		_ = h2pW.Close()
		m.recordError(mp, err.Error())
		return err
	}
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = p2hR.Close()
		_ = p2hW.Close()
		_ = h2pR.Close()
		_ = h2pW.Close()
		m.recordError(mp, err.Error())
		return err
	}
	// Close child-side descriptors in parent immediately.
	_ = h2pR.Close()
	_ = p2hW.Close()

	if stderr != nil {
		go func() {
			sc := bufio.NewScanner(stderr)
			for sc.Scan() {
				m.log("warn", decl.Name, sc.Text())
			}
		}()
	}

	ft := &framedTransport{
		r:      sdkproto.NewReader(p2hR),
		w:      sdkproto.NewWriter(h2pW),
		closer: []io.Closer{p2hR, h2pW},
	}

	proc := &pluginProc{
		cmd:   cmd,
		stdin: stdin,
		pid:   cmd.Process.Pid,
		wait:  map[string]chan PluginMsg{},
		done:  make(chan struct{}),
	}

	type regOutcome struct {
		msg    PluginMsg
		framed bool
		err    error
	}
	regCh := make(chan regOutcome, 2)
	var finishOnce sync.Once
	finishProc := func(waitErr error) {
		finishOnce.Do(func() {
			ft.close()
			proc.pmu.Lock()
			proc.err = waitErr
			for id, ch := range proc.wait {
				close(ch)
				delete(proc.wait, id)
			}
			proc.pmu.Unlock()
			close(proc.done)

			mp.mu.Lock()
			stopping := mp.stopping
			isCur := mp.proc == proc
			if !stopping && isCur {
				mp.proc = nil
			}
			mp.mu.Unlock()
			if !stopping && isCur {
				emsg := "plugin exited unexpectedly"
				if waitErr != nil {
					emsg = waitErr.Error()
				}
				m.handleCrash(mp, emsg)
			}
		})
	}

	// Reader A: framed REX_PLUGIN_PIPES protocol (sdk/blockplugin).
	go func() {
		env, rerr := ft.r.ReadEnvelope()
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				regCh <- regOutcome{err: rerr}
			}
			return
		}
		if env.Type != sdkproto.TypeHello {
			regCh <- regOutcome{err: fmt.Errorf("expected hello envelope, got %q", env.Type)}
			return
		}
		var hello sdkproto.Hello
		if err := json.Unmarshal(env.Body, &hello); err != nil {
			regCh <- regOutcome{err: fmt.Errorf("invalid hello body: %w", err)}
			return
		}
		var settingsRaw json.RawMessage
		if len(decl.Settings) > 0 {
			settingsRaw, _ = json.Marshal(decl.Settings)
		}
		hostID := ""
		instID := ""
		if m.srv != nil {
			hostID = m.srv.HostID()
			instID = m.srv.InstanceID()
		}
		_ = ft.w.WriteMessage(sdkproto.RequestHeader{}, sdkproto.TypeWelcome, sdkproto.Welcome{
			Version:    sdkproto.ProtocolVersion,
			HostID:     hostID,
			InstanceID: instID,
			Settings:   settingsRaw,
		})
		proc.framed.Store(ft)
		regCh <- regOutcome{msg: helloToPluginMsg(hello), framed: true}

		for {
			e2, err := ft.r.ReadEnvelope()
			if err != nil {
				break
			}
			m.handleFramedEnv(mp, proc, e2)
		}
		finishProc(cmd.Wait())
	}()

	// Reader B: legacy NDJSON stdin/stdout protocol fallback.
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		if !sc.Scan() {
			if proc.framed.Load() == nil {
				// Both closed without registering -> finishProc
				if err := sc.Err(); err != nil {
					regCh <- regOutcome{err: err}
				} else {
					regCh <- regOutcome{err: errors.New("plugin exited before registering")}
				}
				finishProc(cmd.Wait())
			}
			return
		}
		if proc.framed.Load() != nil {
			// Framed plugin emitted debug text on stdout; log it.
			m.log("info", decl.Name, sc.Text())
			for sc.Scan() {
				m.log("info", decl.Name, sc.Text())
			}
			return
		}
		var msg PluginMsg
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			regCh <- regOutcome{err: fmt.Errorf("invalid register message: %w", err)}
			_ = cmd.Process.Kill()
			finishProc(cmd.Wait())
			return
		}
		if msg.Type != "register" {
			regCh <- regOutcome{err: fmt.Errorf("expected register message, got %q", msg.Type)}
			_ = cmd.Process.Kill()
			finishProc(cmd.Wait())
			return
		}
		ft.close()
		regCh <- regOutcome{msg: msg, framed: false}

		for sc.Scan() {
			var m2 PluginMsg
			if err := json.Unmarshal(sc.Bytes(), &m2); err != nil {
				m.log("warn", decl.Name, "invalid plugin message: "+err.Error())
				continue
			}
			m.handlePluginMsg(mp, proc, m2)
		}
		finishProc(cmd.Wait())
	}()

	select {
	case out := <-regCh:
		if out.err != nil {
			_ = cmd.Process.Kill()
			ft.close()
			m.recordError(mp, out.err.Error())
			return out.err
		}
		proc.reg = out.msg
	case <-time.After(registerTimeout):
		_ = cmd.Process.Kill()
		ft.close()
		err := errors.New("plugin register timeout")
		m.recordError(mp, err.Error())
		return err
	}

	creatorName := proc.reg.Creator
	if creatorName == "" {
		creatorName = "plugin." + decl.Name
	}
	creator := &pluginCreator{
		mgr:  m,
		mp:   mp,
		name: creatorName,
		reg:  proc.reg,
	}

	mp.mu.Lock()
	mp.proc = proc
	mp.creator = creator
	mp.crashed = false
	mp.failed = false
	mp.retryAt = time.Time{}
	mp.lastError = nil
	mp.mu.Unlock()

	if m.srv != nil {
		m.srv.Registry().Add(creator)
	}
	return nil
}

func (m *Manager) recordError(mp *managedPlugin, msg string) {
	mp.mu.Lock()
	mp.crashed = true
	mp.lastError = &server.StatusPluginError{
		Message: msg,
		At:      time.Now().UTC().Format(time.RFC3339),
	}
	mp.mu.Unlock()
}

func (m *Manager) handlePluginMsg(mp *managedPlugin, proc *pluginProc, msg PluginMsg) {
	switch msg.Type {
	case "reply":
		proc.pmu.Lock()
		ch, ok := proc.wait[msg.ID]
		if ok {
			delete(proc.wait, msg.ID)
		}
		proc.pmu.Unlock()
		if ok {
			ch <- msg
			close(ch)
		}
	case "emit_event":
		mp.mu.Lock()
		blk := mp.blocks[msg.BlockID]
		mp.mu.Unlock()
		if blk != nil && blk.emit != nil {
			blk.emit(msg.Event, msg.Payload)
		}
	case "terminal_output":
		mp.mu.Lock()
		blk := mp.blocks[msg.BlockID]
		mp.mu.Unlock()
		if blk != nil && blk.term != nil {
			blk.term.appendOutput([]byte(msg.Data))
		}
	case "log":
		lvl := msg.Level
		if lvl == "" {
			lvl = "info"
		}
		m.log(lvl, mp.decl.Name, msg.Message)
	}
}

func (m *Manager) sendNotify(mp *managedPlugin, msg HostMsg) error {
	mp.mu.Lock()
	proc := mp.proc
	mp.mu.Unlock()
	if proc == nil {
		return server.ErrConflict("plugin_crashed: plugin is not running")
	}
	if ft := proc.framed.Load(); ft != nil {
		return m.sendFramed(ft, msg, 0)
	}
	line, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	proc.wmu.Lock()
	_, werr := proc.stdin.Write(line)
	proc.wmu.Unlock()
	return werr
}

func (m *Manager) sendAndWait(mp *managedPlugin, msg HostMsg) (PluginMsg, error) {
	mp.mu.Lock()
	proc := mp.proc
	mp.mu.Unlock()
	if proc == nil {
		return PluginMsg{}, server.ErrConflict("plugin_crashed: plugin is not running")
	}
	if ft := proc.framed.Load(); ft != nil {
		fid := ft.nextID.Add(1)
		idStr := fmt.Sprintf("f%d", fid)
		ch := make(chan PluginMsg, 1)
		proc.pmu.Lock()
		proc.wait[idStr] = ch
		proc.pmu.Unlock()
		if err := m.sendFramed(ft, msg, fid); err != nil {
			proc.pmu.Lock()
			delete(proc.wait, idStr)
			proc.pmu.Unlock()
			return PluginMsg{}, err
		}
		select {
		case rep, ok := <-ch:
			if !ok {
				return PluginMsg{}, server.ErrConflict("plugin_crashed: plugin exited")
			}
			if !rep.OK && rep.Error != "" {
				return rep, apiErrFromPlugin(rep.ErrorCode, rep.Error)
			}
			return rep, nil
		case <-time.After(callTimeout):
			proc.pmu.Lock()
			delete(proc.wait, idStr)
			proc.pmu.Unlock()
			return PluginMsg{}, server.ErrInternal(errors.New("plugin call timeout"))
		}
	}
	if msg.ID == "" {
		msg.ID = fmt.Sprintf("r%d", m.nextReqID.Add(1))
	}
	ch := make(chan PluginMsg, 1)
	proc.pmu.Lock()
	proc.wait[msg.ID] = ch
	proc.pmu.Unlock()

	line, err := json.Marshal(msg)
	if err != nil {
		proc.pmu.Lock()
		delete(proc.wait, msg.ID)
		proc.pmu.Unlock()
		return PluginMsg{}, err
	}
	line = append(line, '\n')
	proc.wmu.Lock()
	_, werr := proc.stdin.Write(line)
	proc.wmu.Unlock()
	if werr != nil {
		proc.pmu.Lock()
		delete(proc.wait, msg.ID)
		proc.pmu.Unlock()
		return PluginMsg{}, werr
	}

	select {
	case rep, ok := <-ch:
		if !ok {
			return PluginMsg{}, server.ErrConflict("plugin_crashed: plugin exited")
		}
		if !rep.OK && rep.Error != "" {
			return rep, apiErrFromPlugin(rep.ErrorCode, rep.Error)
		}
		return rep, nil
	case <-time.After(callTimeout):
		proc.pmu.Lock()
		delete(proc.wait, msg.ID)
		proc.pmu.Unlock()
		return PluginMsg{}, server.ErrInternal(errors.New("plugin call timeout"))
	}
}

// pluginCreator implements server.Creator for one registered plugin.
type pluginCreator struct {
	mgr  *Manager
	mp   *managedPlugin
	name string
	reg  PluginMsg
}

func (c *pluginCreator) Name() string        { return c.name }
func (c *pluginCreator) Title() string       { return c.reg.Title }
func (c *pluginCreator) Description() string { return c.reg.Desc }

func (c *pluginCreator) Flavors() []server.FlavorInfo {
	out := make([]server.FlavorInfo, 0, len(c.reg.Flavors))
	for _, f := range c.reg.Flavors {
		out = append(out, server.FlavorInfo{
			Name:          f.Name,
			Flavor:        f.Flavor,
			Title:         f.Title,
			Description:   f.Description,
			OptionsSchema: f.OptionsSchema,
			UI:            f.UI,
			Drag:          f.Drag,
			Drop:          f.Drop,
			Open:          f.Open,
		})
	}
	return out
}

func (c *pluginCreator) API() server.CreatorAPI {
	api := server.CreatorAPI{Events: map[string]json.RawMessage{}}
	for k, v := range c.reg.Events {
		api.Events[k] = v
	}
	for _, md := range c.reg.Methods {
		api.Methods = append(api.Methods, server.CreatorMethod{
			Name:        md.Name,
			Description: md.Description,
			Invoke:      c.name + "." + md.Name,
			ArgsSchema:  md.InputSchema,
			OutSchema:   md.OutputSchema,
		})
	}
	return api
}

func (c *pluginCreator) Create(flavor string, options json.RawMessage) (server.BlockImpl, error) {
	hasTerm := false
	found := false
	for _, f := range c.reg.Flavors {
		if f.Flavor == flavor {
			found = true
			for _, u := range f.UI {
				if u == "terminal" {
					hasTerm = true
				}
			}
		}
	}
	if !found {
		return nil, server.ErrNotFound("unknown flavor: " + flavor)
	}
	blk := &pluginBlock{
		mgr:     c.mgr,
		mp:      c.mp,
		flavor:  flavor,
		options: options,
	}
	if hasTerm {
		vt, err := newVTReplica(80, 24)
		if err != nil {
			return nil, err
		}
		blk.term = vt
	}
	return blk, nil
}

// pluginBlock implements server.BlockImpl backed by an out-of-process plugin.
type pluginBlock struct {
	mgr     *Manager
	mp      *managedPlugin
	flavor  string
	options json.RawMessage
	blockID string
	emit    func(name string, payload any)
	exited  func(exitCode int, err string)
	term    *vtReplica
}

func (b *pluginBlock) SetEmitter(emit func(name string, payload any)) { b.emit = emit }
func (b *pluginBlock) SetExited(fn func(exitCode int, err string))    { b.exited = fn }

func (b *pluginBlock) notifyExited(code int, msg string) {
	if b.exited != nil {
		b.exited(code, msg)
	}
}

func (b *pluginBlock) Start(ctx context.Context, blockID string) error {
	b.blockID = blockID
	b.mp.mu.Lock()
	b.mp.blocks[blockID] = b
	b.mp.mu.Unlock()
	_, err := b.mgr.sendAndWait(b.mp, HostMsg{
		Type:    "create_block",
		BlockID: blockID,
		Flavor:  b.flavor,
		Options: b.options,
	})
	if err != nil {
		b.mp.mu.Lock()
		delete(b.mp.blocks, blockID)
		b.mp.mu.Unlock()
		return err
	}
	return nil
}

func (b *pluginBlock) Close(reason string) error {
	b.mp.mu.Lock()
	delete(b.mp.blocks, b.blockID)
	b.mp.mu.Unlock()
	_, _ = b.mgr.sendAndWait(b.mp, HostMsg{
		Type:    "close_block",
		BlockID: b.blockID,
		Reason:  reason,
	})
	if b.term != nil {
		b.term.close()
	}
	return nil
}

func (b *pluginBlock) DataRef(id string) (server.DataProvider, bool) {
	if b.term != nil && id == "terminal" {
		return b.term, true
	}
	return nil, false
}

func (b *pluginBlock) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	// Support terminal convenience methods on terminal-UI plugins so
	// `portal capture`, `portal send`, and `portal send-key` work seamlessly.
	if b.term != nil {
		switch name {
		case "capture":
			var in struct {
				Format string `json:"format"`
				Unwrap bool   `json:"unwrap"`
				Trim   bool   `json:"trim"`
			}
			_ = json.Unmarshal(args, &in)
			data, err := b.term.format(in.Format, in.Unwrap, in.Trim)
			if err != nil {
				return nil, err
			}
			return map[string]any{"content": string(data)}, nil
		case "resize":
			var in struct {
				Cols uint16 `json:"cols"`
				Rows uint16 `json:"rows"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return nil, server.ErrBadRequest(err.Error())
			}
			if in.Cols > 0 && in.Rows > 0 {
				_ = b.term.resize(in.Cols, in.Rows)
			}
			return map[string]any{}, nil
		case "send_key":
			var in struct {
				Key string `json:"key"`
			}
			_ = json.Unmarshal(args, &in)
			if in.Key != "" {
				_ = b.mgr.sendNotify(b.mp, HostMsg{
					Type:    "event",
					BlockID: b.blockID,
					Event:   "input",
					Payload: mustJSON(map[string]any{"key": in.Key}),
				})
			}
			return map[string]any{}, nil
		case "input":
			_ = b.mgr.sendNotify(b.mp, HostMsg{
				Type:    "event",
				BlockID: b.blockID,
				Event:   "input",
				Payload: args,
			})
			return map[string]any{}, nil
		}
	}

	rep, err := b.mgr.sendAndWait(b.mp, HostMsg{
		Type:    "call",
		BlockID: b.blockID,
		Method:  name,
		Args:    args,
	})
	if err != nil {
		return nil, err
	}
	if len(rep.Result) == 0 {
		return map[string]any{}, nil
	}
	var out any
	if err := json.Unmarshal(rep.Result, &out); err != nil {
		return string(rep.Result), nil
	}
	return out, nil
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// vtReplica maintains a libghostty-vt replica and rex.data.terminal.v1 ring
// buffer for a terminal-UI plugin block.
type vtReplica struct {
	mu        sync.Mutex
	vt        *ghostty.Terminal
	ring      []byte
	total     uint64
	consumers map[*vtConsumer]bool
	closed    bool
}

type vtConsumer struct {
	sink   server.DataSink
	ch     chan []byte
	stopCh chan struct{}
	once   sync.Once
}

func newVTReplica(cols, rows uint16) (*vtReplica, error) {
	vt, err := ghostty.NewTerminal(cols, rows, nil)
	if err != nil {
		return nil, err
	}
	return &vtReplica{
		vt:        vt,
		consumers: map[*vtConsumer]bool{},
	}, nil
}

func (v *vtReplica) appendOutput(data []byte) {
	if len(data) == 0 {
		return
	}
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	v.vt.VTWrite(data)
	v.ring = append(v.ring, data...)
	if len(v.ring) > vtRingCapacity {
		v.ring = v.ring[len(v.ring)-vtRingCapacity:]
	}
	v.total += uint64(len(data))
	cp := make([]byte, len(data))
	copy(cp, data)
	for c := range v.consumers {
		select {
		case c.ch <- cp:
		default:
		}
	}
	v.mu.Unlock()
}

func (v *vtReplica) format(format string, unwrap, trim bool) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return nil, errors.New("terminal closed")
	}
	return v.vt.Format(format, unwrap, trim)
}

func (v *vtReplica) resize(cols, rows uint16) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return nil
	}
	return v.vt.Resize(cols, rows, 8, 16)
}

func (v *vtReplica) TotalSent() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.total
}

func (v *vtReplica) RingStart() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.total - uint64(len(v.ring))
}

func (v *vtReplica) Attach(sink server.DataSink, resumeOffset uint64, resume bool, _, _ bool) (server.DetachFunc, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return nil, errors.New("terminal closed")
	}
	if !resume {
		snap, err := v.vt.Snapshot()
		if err == nil {
			_ = sink.WriteSnapshot(snap)
		}
		_ = sink.WriteControl(map[string]any{"type": "cols_rows", "cols": v.vt.Cols(), "rows": v.vt.Rows()})
	} else {
		start := v.total - uint64(len(v.ring))
		if resumeOffset >= start && resumeOffset <= v.total {
			off := int(resumeOffset - start)
			if off < len(v.ring) {
				cp := make([]byte, len(v.ring)-off)
				copy(cp, v.ring[off:])
				_ = sink.WriteRaw(cp)
			}
		}
	}
	c := &vtConsumer{
		sink:   sink,
		ch:     make(chan []byte, 128),
		stopCh: make(chan struct{}),
	}
	v.consumers[c] = true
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
			v.mu.Lock()
			delete(v.consumers, c)
			v.mu.Unlock()
		})
	}, nil
}

func (v *vtReplica) close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return
	}
	v.closed = true
	for c := range v.consumers {
		c.once.Do(func() { close(c.stopCh) })
		delete(v.consumers, c)
	}
	v.vt.Close()
}
