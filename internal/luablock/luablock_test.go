package luablock

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/server"
)

func TestLuaCustomBlockTUIRPCCallAndOpenItems(t *testing.T) {
	reg := server.NewRegistry()
	srv := server.New(server.Config{Endpoint: "test"}, reg)
	rt := NewRuntime(srv)
	defer rt.Close()

	script := `
local titleStyle = rex.tui.style({ bold = true, fg = "#7dcfff" })

rex.block.define({
  name = "com.example.counter",
  title = "Counter",
  description = "Interactive Lua counter block.",
  flavor = "com.example.counter.app",
  ui = { "terminal" },
  open = {
    { types = { "text/x-counter" }, rank = "default", many = false },
  },
  init = function(state, opts)
    state.count = (opts and opts.start) or 0
    state.items = { "Alpha", "Beta", "Gamma" }
    state.selected = 1
    state.filter = ""
  end,
  render = function(state)
    local header = titleStyle:render("COUNT=" .. tostring(state.count))
    local list = rex.tui.list({ items = state.items, selected = state.selected, title = "Items" })
    local field = rex.tui.field({ label = "Filter", value = state.filter, placeholder = "type...", focused = true })
    local tv = rex.tui.text_view({ lines = { "line one", "line two" }, scroll = 0, height = 2 })
    local hints = rex.tui.hints({ "j/k select", "+ inc", "q quit" })
    return rex.tui.frame({
      title = "Lua Counter",
      body = header .. "\n" .. list .. "\n" .. field .. "\n" .. tv,
      footer = hints,
      width = 60,
      height = 14,
    })
  end,
  on_key = function(state, key)
    if key == "j" and state.selected < #state.items then
      state.selected = state.selected + 1
    elseif key == "k" and state.selected > 1 then
      state.selected = state.selected - 1
    elseif key == "+" then
      state.count = state.count + 1
    end
  end,
  on_open = function(state, args)
    if args and args.items and args.items[1] then
      state.filter = args.items[1].name or ""
      return {}
    end
    return { declined = true }
  end,
  methods = {
    inc = function(state, args)
      local by = (args and args.by) or 1
      state.count = state.count + by
      return { count = state.count }
    end,
    get = function(state)
      return { count = state.count, selected = state.selected }
    end,
    call_self = function(state, args)
      return rex.block.call(state.id, "inc", { by = args.by })
    end,
  },
})
`
	if err := rt.LoadString(script, "counter.lua"); err != nil {
		t.Fatalf("LoadString: %v", err)
	}

	// Wait briefly for async Registry.Add goroutine.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := reg.CreatorForFlavor("com.example.counter.app"); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := reg.CreatorForFlavor("com.example.counter.app"); !ok {
		t.Fatal("expected Lua creator com.example.counter.app registered")
	}

	sess, err := srv.CreateSession("lua-test")
	if err != nil {
		t.Fatal(err)
	}
	_, bids, _, err := srv.NewWindow(sess, "w1", []byte(`{"block":{"flavor":"com.example.counter.app","options":{"start":5}}}`), nil, "", false)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	bid := bids[0]

	// Drive keyboard input ('+' and 'j').
	if _, err := srv.CallBlockMethod(context.Background(), sess, bid, "send_key", json.RawMessage(`{"key":"+"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.CallBlockMethod(context.Background(), sess, bid, "send_key", json.RawMessage(`{"key":"j"}`)); err != nil {
		t.Fatal(err)
	}

	// Invoke custom RPC via rex.block.call inside Lua.
	res, err := rt.Call(context.Background(), bid, "call_self", map[string]any{"by": 4})
	if err != nil {
		t.Fatalf("call_self: %v", err)
	}
	gotCount := res.(map[string]any)["count"].(float64)
	if gotCount != 10 {
		t.Fatalf("expected count=10 (5+1+4), got %v", gotCount)
	}

	// Verify VT snapshot output rendered via rex.tui.*.
	capRes, err := srv.CallBlockMethod(context.Background(), sess, bid, "capture", json.RawMessage(`{"format":"text","trim":true}`))
	if err != nil {
		t.Fatal(err)
	}
	screen := capRes.(map[string]any)["content"].(string)
	for _, needle := range []string{"Lua Counter", "COUNT=10", "▸ Beta", "Filter:", "line one", "j/k select"} {
		if !strings.Contains(screen, needle) {
			t.Errorf("expected %q in Lua TUI screen:\n%s", needle, screen)
		}
	}

	// Verify open method works through explicit `with` in session.open_items.
	f := filepath.Join(t.TempDir(), "tally.txt")
	_ = os.WriteFile(f, []byte("hello"), 0o644)
	openRes, err := srv.OpenItems(context.Background(), sess, server.OpenItemsRequest{
		Items: []server.OpenItem{{Kind: "file", Path: f}},
		With:  "com.example.counter.app",
	})
	if err != nil {
		t.Fatalf("OpenItems(with Lua block): %v", err)
	}
	if openRes.Flavor != "com.example.counter.app" {
		t.Fatalf("unexpected flavor %q", openRes.Flavor)
	}
}

func TestLuaBlockWatchdogTerminatesInfiniteLoop(t *testing.T) {
	srv := server.New(server.Config{Endpoint: "test"}, server.NewRegistry())
	rt := NewRuntime(srv)
	defer rt.Close()
	rt.SetWatchdog(100 * time.Millisecond)

	err := rt.LoadString("while true do end", "spin.lua")
	if err == nil || !strings.Contains(err.Error(), "watchdog timeout") {
		t.Fatalf("expected watchdog timeout error, got %v", err)
	}
}
