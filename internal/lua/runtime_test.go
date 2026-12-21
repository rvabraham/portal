package lua

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeHost struct {
	mu      sync.Mutex
	calls   []fakeCall
	queued  []fakeCall
	logs    []string
	prompt  func(kind string, opts map[string]any) (any, string, string)
	blocks  map[string]struct{ sess, creator string }
	servers []string
}

type fakeCall struct {
	server string
	method string
	args   map[string]any
}

func (h *fakeHost) Call(ctx context.Context, method string, args map[string]any) (any, error) {
	h.mu.Lock()
	h.calls = append(h.calls, fakeCall{method: method, args: args})
	h.mu.Unlock()
	if method == "session.list" {
		return map[string]any{"sessions": []any{map[string]any{"id": "session:1", "label": "main"}}}, nil
	}
	if method == "block.create" {
		return map[string]any{"block_id": "block:new"}, nil
	}
	return map[string]any{"ok": true, "method": method}, nil
}

func (h *fakeHost) QueueClientAction(clientID, action string, args map[string]any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.queued = append(h.queued, fakeCall{server: clientID, method: action, args: args})
	return nil
}

func (h *fakeHost) Prompt(ctx context.Context, kind string, opts map[string]any) (any, string, string) {
	if h.prompt != nil {
		return h.prompt(kind, opts)
	}
	if kind == "input" {
		return "typed", "", ""
	}
	return "opt1", "", ""
}

func (h *fakeHost) ExecSession(ctx context.Context, sessionID string, argv []string, opts map[string]any) (any, error) {
	return map[string]any{"code": 0, "stdout": strings.Join(argv, " "), "stderr": ""}, nil
}

func (h *fakeHost) Log(level, source, msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.logs = append(h.logs, fmt.Sprintf("%s:%s:%s", level, source, msg))
}

func (h *fakeHost) Servers() []string { return h.servers }

func (h *fakeHost) CallServer(ctx context.Context, label, method string, args map[string]any) (any, error) {
	h.mu.Lock()
	h.calls = append(h.calls, fakeCall{server: label, method: method, args: args})
	h.mu.Unlock()
	return map[string]any{"ok": true, "server": label, "method": method}, nil
}

func (h *fakeHost) ResolveBlock(ctx context.Context, sessionID, target string) (string, string, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if target == "" {
		return "block:focused", sessionID, "com.superlogical.terminal", nil
	}
	if info, ok := h.blocks[target]; ok {
		return target, info.sess, info.creator, nil
	}
	return "", "", "", fmt.Errorf("block %q not found", target)
}

func TestSandboxEscapes(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "evil.lua"), []byte(`return "pwned"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "helper.lua"), []byte(`return 42`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlink inside dir pointing outside must be rejected.
	_ = os.Symlink(filepath.Join(outside, "evil.lua"), filepath.Join(dir, "link.lua"))

	cases := []struct {
		name   string
		mode   RunMode
		code   string
		substr string
	}{
		{"io_popen_blocked", ModeConfig, `io.popen("echo hi")`, "io.popen is disabled"},
		{"os_execute_blocked", ModeConfig, `os.execute("echo hi")`, "os.execute is disabled"},
		{"os_execute_blocked_script", ModeScript, `os.execute("echo hi")`, "os.execute is disabled"},
		{"package_loadlib_blocked", ModeConfig, `package.loadlib("libc.so.6", "system")`, "package.loadlib is disabled"},
		{"os_exit_blocked_in_config", ModeConfig, `os.exit(0)`, "os.exit is not allowed"},
		{"dofile_noarg_blocked", ModeConfig, `dofile()`, "dofile() without a filename"},
		{"loadfile_noarg_blocked", ModeConfig, `loadfile()`, "loadfile() without a filename"},
		{"io_read_blocked", ModeConfig, `io.read()`, "reading stdin is not allowed"},
		{"io_lines_noarg_blocked", ModeConfig, `io.lines()`, "reading stdin is not allowed"},
		{"io_stdin_read_blocked", ModeConfig, `io.stdin:read()`, "reading stdin is not allowed"},
		{"require_symlink_escape", ModeConfig, `require("link")`, "not found"},
		{"dofile_abs_escape", ModeConfig, fmt.Sprintf(`dofile(%q)`, filepath.Join(outside, "evil.lua")), "escapes config directory"},
		{"yield_across_pcall", ModeScript, `
			local co = coroutine.create(function()
				local ok, err = pcall(function() coroutine.yield(1) end)
				assert(not ok and string.find(err, "attempt to yield across"), "got: " .. tostring(err))
			end)
			assert(coroutine.resume(co))
		`, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := NewRuntime(RuntimeOptions{
				Mode:      tc.mode,
				Host:      &fakeHost{},
				EntryPath: filepath.Join(dir, "init.lua"),
				BaseDir:   dir,
			})
			defer rt.Close()
			_, err := rt.LoadString(tc.code, "test.lua")
			if tc.substr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.substr)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.substr)) {
				t.Fatalf("expected error containing %q, got: %v", tc.substr, err)
			}
		})
	}

	// Valid local require beside entry file MUST succeed.
	rt := NewRuntime(RuntimeOptions{
		Mode:      ModeConfig,
		Host:      &fakeHost{},
		EntryPath: filepath.Join(dir, "init.lua"),
		BaseDir:   dir,
	})
	defer rt.Close()
	if _, err := rt.LoadString(`local h = require("helper"); assert(h == 42)`, "init.lua"); err != nil {
		t.Fatalf("local require failed: %v", err)
	}
}

func TestAppendixCTmuxStyleConfigAndFeatures(t *testing.T) {
	dir := t.TempDir()
	host := &fakeHost{
		blocks: map[string]struct{ sess, creator string }{
			"tests": {sess: "session:1", creator: "com.superlogical.terminal"},
		},
		servers: []string{"local", "studio"},
	}
	initLua := `
rex.mode("resize", { exclusive = true })
rex.bind("ctrl+b>c", "tab.new")
rex.bind("ctrl+b>shift+5", "pane.split", { direction = "right" })
rex.bind("ctrl+b>shift+'", "pane.split", { direction = "down" })
rex.bind("ctrl+b>ctrl+b", "pane.send_key", { key = "ctrl+b" })
rex.bind("resize/h", "pane.resize", { direction = "left", amount = 5 })
rex.bind("resize/escape", "client.mode.exit")
rex.bind("ctrl+b>r", "client.mode.enter", { name = "resize" })
rex.bind("ctrl+b>x", function(ctx)
	rex.log("info", "key fired " .. tostring(ctx.session_id))
	return true
end)

rex.action({
	name = "prompt_rename",
	title = "Prompt Rename",
	run = function(ctx)
		local name = rex.ui.input({ title = "Label?" })
		rex.log("info", "rename to " .. tostring(name))
		return name
	end,
})

rex.action({
	name = "greet",
	title = "Greet",
	description = "Say hello",
	args = { who = "string" },
	run = function(ctx, args)
		return "hello " .. (args.who or "world")
	end,
})

rex.host({
	label = "studio",
	endpoints = { "unix:///tmp/studio.sock" },
	icon = "mac_studio",
})

rex.plugin({
	name = "notes",
	command = { "/usr/local/bin/notes-block" },
	flavors = { "com.example.notes.page" },
	env = { NOTES_DIR = "/tmp/notes" },
	enabled = true,
})

rex.set("resume.trust.myagent.env.MYAGENT_HOME", "keep")
rex.set("terminal.font", rex.match.any({ prefix = "JetBrains" }))

local enc = rex.json.encode({ a = 1, b = { "x", "y" } })
local dec = rex.json.decode(enc)
assert(dec.a == 1 and dec.b[2] == "y")
`
	initPath := filepath.Join(dir, "init.lua")
	if err := os.WriteFile(initPath, []byte(initLua), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := NewConfigManager(initPath, "inst-1", host)
	gen, hash, diags, err := mgr.Reload()
	if err != nil {
		t.Fatalf("Reload failed: %v (diags=%+v)", err, diags)
	}
	if gen != 1 || hash == "" {
		t.Fatalf("unexpected gen=%d hash=%q", gen, hash)
	}

	// Verify RunAction executes custom Lua action.
	res, found, err := mgr.RunAction("greet", CallContext{SessionID: "session:1", Origin: "api"}, map[string]any{"who": "portal"})
	if err != nil || !found {
		t.Fatalf("RunAction found=%v err=%v", found, err)
	}
	if res != "hello portal" {
		t.Fatalf("got %v, want %q", res, "hello portal")
	}

	// Verify Lua action using rex.ui.input.
	pname, pfound, err := mgr.RunAction("prompt_rename", CallContext{SessionID: "session:1", Origin: "api"}, nil)
	if err != nil || !pfound || pname != "typed" {
		t.Fatalf("prompt_rename got (%v, %v, %v)", pname, pfound, err)
	}

	// Verify Lua key function dispatch (ctrl+b>x).
	handled, err := mgr.DispatchKey(CallContext{SessionID: "session:1", Origin: "key"}, []string{"ctrl+b"}, []string{"x"})
	if err != nil || !handled {
		t.Fatalf("DispatchKey handled=%v err=%v", handled, err)
	}
	host.mu.Lock()
	foundLog := false
	for _, l := range host.logs {
		if strings.Contains(l, "rename to typed") {
			foundLog = true
		}
	}
	host.mu.Unlock()
	if !foundLog {
		t.Fatalf("expected log line 'rename to typed', got %v", host.logs)
	}

	// Reload again increments generation and keeps identical hash.
	gen2, hash2, _, err := mgr.Reload()
	if err != nil {
		t.Fatalf("second Reload failed: %v", err)
	}
	if gen2 != 2 || hash2 != hash {
		t.Fatalf("expected gen=2 hash=%q, got gen=%d hash=%q", hash, gen2, hash2)
	}

	// Check reports parsed plugins & settings without mutating active state.
	chk := mgr.Check(initPath)
	if chk.HasErrors {
		t.Fatalf("Check errors: %+v", chk.Diagnostics)
	}
}

func TestSessionTypoSuggestionAndMathHugeRejects(t *testing.T) {
	host := &fakeHost{}
	rt := NewRuntime(RuntimeOptions{Mode: ModeScript, Host: host})
	defer rt.Close()

	_, err := rt.LoadString(`rex.session.new_splt({})`, "typo.lua")
	if err == nil || !strings.Contains(err.Error(), "new_split") {
		t.Fatalf("expected suggestion for new_split, got: %v", err)
	}

	// rex.json.encode returns (nil, err) on math.huge.
	if _, err := rt.LoadString(`local s, err = rex.json.encode({ x = math.huge }); assert(s == nil and err)`, "huge.lua"); err != nil {
		t.Fatalf("expected rex.json.encode to reject math.huge: %v", err)
	}

	// rex.exec returns result table with stdout & exit code.
	res, err := rt.LoadString(`
		local r = rex.exec({ "echo", "portal" })
		assert(r.code == 0 and string.find(r.stdout, "portal"), "stdout=" .. tostring(r.stdout) .. " code=" .. tostring(r.code))
		return r.stdout
	`, "exec.lua")
	if err != nil {
		t.Fatalf("rex.exec failed: %v", err)
	}
	if !strings.Contains(res.String(), "portal") {
		t.Fatalf("unexpected rex.exec result: %v", res)
	}
}

func TestRexStopAndLogRateLimit(t *testing.T) {
	host := &fakeHost{}
	rt := NewRuntime(RuntimeOptions{Mode: ModeScript, Host: host})
	defer rt.Close()

	_, err := rt.LoadString(`rex.stop(7)`, "stop.lua")
	var stopped ErrStopped
	if !errors.As(err, &stopped) || stopped.Code != 7 {
		t.Fatalf("expected ErrStopped{7}, got %v", err)
	}

	// Config-mode logging enforces 200 burst and 4 KiB line cap.
	cfgRT := NewRuntime(RuntimeOptions{Mode: ModeConfig, Host: host})
	defer cfgRT.Close()
	if _, err := cfgRT.LoadString(`for i = 1, 250 do rex.log("info", string.rep("a", 5000)) end`, "logcap.lua"); err != nil {
		t.Fatalf("logcap failed: %v", err)
	}
	host.mu.Lock()
	count := len(host.logs)
	maxLen := 0
	for _, l := range host.logs {
		if len(l) > maxLen {
			maxLen = len(l)
		}
	}
	host.mu.Unlock()
	if count > 210 {
		t.Fatalf("expected burst rate limit (~200), got %d logs", count)
	}
	if maxLen > MaxLogLineBytes+64 {
		t.Fatalf("expected line cap around %d bytes, got %d", MaxLogLineBytes, maxLen)
	}
}

// TestScheduler10kStress verifies 10,000 coroutine/timer operations under -race
// and enforces the MaxLiveTimers (1024) guard.
func TestScheduler10kStress(t *testing.T) {
	host := &fakeHost{}
	rt := NewRuntime(RuntimeOptions{Mode: ModeScript, Host: host})
	defer rt.Close()

	// 10k Lua coroutines created, yielded, and resumed.
	_, err := rt.LoadString(`
		local total = 0
		for i = 1, 10000 do
			local co = coroutine.create(function(n)
				local x = coroutine.yield(n + 1)
				return x
			end)
			local ok1, v1 = coroutine.resume(co, i)
			assert(ok1 and v1 == i + 1)
			local ok2, v2 = coroutine.resume(co, v1)
			assert(ok2 and v2 == i + 1)
			total = total + 1
		end
		assert(total == 10000)
	`, "coro10k.lua")
	if err != nil {
		t.Fatalf("10k coroutine stress failed: %v", err)
	}

	// Enforce 1024 live timer cap while rapidly creating and cancelling 10k timers.
	_, err = rt.LoadString(`
		for i = 1, 10000 do
			local tmr = rex.after(60, function() end)
			tmr:cancel()
		end
	`, "timer10k.lua")
	if err != nil {
		t.Fatalf("10k timer create/cancel failed: %v", err)
	}
	if rt.ActiveTimers() != 0 {
		t.Fatalf("expected 0 active timers after cancel, got %d", rt.ActiveTimers())
	}

	// Exceeding MaxLiveTimers must stop the runtime cleanly.
	_, err = rt.LoadString(`
		local keep = {}
		for i = 1, 1025 do
			keep[i] = rex.after(60, function() end)
		end
	`, "timercap.lua")
	var stopped ErrStopped
	if !errors.As(err, &stopped) {
		t.Fatalf("expected live timer cap ErrStopped at 1025, got: %v", err)
	}

	// Fire a burst of short timers via RunLoop.
	rt2 := NewRuntime(RuntimeOptions{Mode: ModeScript, Host: host})
	defer rt2.Close()
	_, err = rt2.LoadString(`
		fired = 0
		for i = 1, 100 do
			rex.after(0.001, function()
				fired = fired + 1
				if fired == 100 then rex.stop(0) end
			end)
		end
	`, "fire100.lua")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runErr := rt2.RunLoop(ctx)
	var st ErrStopped
	if runErr != nil && !errors.As(runErr, &st) {
		t.Fatalf("RunLoop failed: %v", runErr)
	}
	if v := rt2.L.GetGlobal("fired"); v.String() != "100" {
		t.Fatalf("expected 100 timers fired, got %s", v.String())
	}
}
