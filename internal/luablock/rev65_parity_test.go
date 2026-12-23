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

func TestRev65BlockTypeAutosaveDrawGuardTimerAndStats(t *testing.T) {
	reg := server.NewRegistry()
	srv := server.New(server.Config{Endpoint: "test"}, reg)
	rt := NewRuntime(srv)
	stateDir := t.TempDir()
	rt.SetStateDir(stateDir)
	defer rt.Close()

	script := `
ticks = 0
rex.every(0.05, function()
  ticks = ticks + 1
end)

rex.block_type({
  name = "com.example.rev65",
  title = "Rev65 Block",
  flavor = "com.example.rev65.app",
  autosave = true,
  init = function(state)
    state.count = 1
    state.fs_blocked = false
  end,
  draw = function(state)
    local ok, err = pcall(function()
      rex.fs.exists("/tmp")
    end)
    if not ok and tostring(err):find("draw/render") then
      state.fs_blocked = true
    end
    return "COUNT=" .. tostring(state.count) .. " TICKS=" .. tostring(ticks) .. " BLOCKED=" .. tostring(state.fs_blocked)
  end,
  methods = {
    inc = function(state)
      state.count = state.count + 1
      return { count = state.count, ticks = ticks, stats = rex.callbackstats() }
    end,
  },
})
`
	if err := rt.LoadString(script, "rev65.lua"); err != nil {
		t.Fatalf("LoadString: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := reg.CreatorForFlavor("com.example.rev65.app"); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sess, err := srv.CreateSession("s1")
	if err != nil {
		t.Fatal(err)
	}
	_, bids, _, err := srv.NewWindow(sess, "w1", []byte(`{"block":{"flavor":"com.example.rev65.app"}}`), nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	bid := bids[0]

	// Wait for plugin timer ticks without rex.on.
	time.Sleep(180 * time.Millisecond)

	res, err := rt.Call(context.Background(), bid, "inc", nil)
	if err != nil {
		t.Fatal(err)
	}
	rm := res.(map[string]any)
	if rm["count"].(float64) != 2 {
		t.Fatalf("expected count=2, got %v", rm["count"])
	}
	if rm["ticks"].(float64) < 1 {
		t.Fatalf("expected plugin timer ticks >= 1, got %v", rm["ticks"])
	}

	capRes, err := srv.CallBlockMethod(context.Background(), sess, bid, "format", json.RawMessage(`{"format":"text","trim":true}`))
	if err != nil {
		t.Fatal(err)
	}
	screen := capRes.(map[string]any)["content"].(string)
	if !strings.Contains(screen, "BLOCKED=true") {
		t.Fatalf("expected rex.fs to be blocked inside draw, screen=%q", screen)
	}

	stats := rt.CallbackStats()
	if stats["init"].Calls < 1 || stats["render"].Calls < 1 || stats["method:inc"].Calls < 1 || stats["timer"].Calls < 1 {
		t.Fatalf("unexpected callback stats: %+v", stats)
	}

	// Verify autosave writes state JSON on close.
	if _, _, err := srv.CloseBlock(sess, &bid, nil, false, "test", false, 0); err != nil {
		t.Fatal(err)
	}
	savedPath := filepath.Join(stateDir, "luablock-"+bid+".json")
	data, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("expected autosave file %s: %v", savedPath, err)
	}
	if !strings.Contains(string(data), `"count":2`) {
		t.Fatalf("expected count=2 in autosave JSON, got %s", string(data))
	}
}
