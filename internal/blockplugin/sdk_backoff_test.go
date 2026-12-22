package blockplugin

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/lua"
	"github.com/rvabraham/portal/internal/server"
)

type stubDefaultTextCreator struct{}

func (s *stubDefaultTextCreator) Name() string        { return "com.example.textdefault" }
func (s *stubDefaultTextCreator) Title() string       { return "Text Default" }
func (s *stubDefaultTextCreator) Description() string { return "Claims text/plain at default rank." }
func (s *stubDefaultTextCreator) API() server.CreatorAPI {
	return server.CreatorAPI{Events: map[string]json.RawMessage{}}
}
func (s *stubDefaultTextCreator) Flavors() []server.FlavorInfo {
	return []server.FlavorInfo{{
		Name:   "text",
		Flavor: "com.example.textdefault.text",
		Title:  "Text",
		Open: []server.OpenClaim{{
			Types: []string{"text/plain"},
			Rank:  "default",
		}},
	}}
}
func (s *stubDefaultTextCreator) Create(flavor string, options json.RawMessage) (server.BlockImpl, error) {
	return &stubBlock{}, nil
}

type stubBlock struct{}

func (b *stubBlock) Start(ctx context.Context, id string) error            { return nil }
func (b *stubBlock) Close(reason string) error                             { return nil }
func (b *stubBlock) SetEmitter(fn func(name string, payload any))          {}
func (b *stubBlock) SetExited(fn func(exitCode int, err string))           {}
func (b *stubBlock) DataRef(id string) (server.DataProvider, bool)         { return nil, false }
func (b *stubBlock) Method(ctx context.Context, n string, a json.RawMessage) (any, error) {
	if n == "open" {
		return map[string]any{}, nil
	}
	return map[string]any{}, nil
}

func TestBackoffScheduleAndPluginFailed(t *testing.T) {
	want := []time.Duration{2 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}
	if len(DefaultBackoffSchedule) != len(want) {
		t.Fatalf("DefaultBackoffSchedule len = %d, want %d", len(DefaultBackoffSchedule), len(want))
	}
	for i := range want {
		if DefaultBackoffSchedule[i] != want[i] {
			t.Fatalf("backoff[%d] = %v, want %v", i, DefaultBackoffSchedule[i], want[i])
		}
	}

	// Verify plugin name validation rejects uppercase and >64 bytes.
	if lua.ValidatePluginName("BadName") {
		t.Fatal("expected uppercase plugin name rejected")
	}
	if lua.ValidatePluginName(strings.Repeat("a", 65)) {
		t.Fatal("expected 65-byte plugin name rejected")
	}
	if !lua.ValidatePluginName(strings.Repeat("a", 64)) {
		t.Fatal("expected 64-byte lowercase plugin name accepted")
	}

	// Build a crashing plugin script and verify 5 retries -> plugin_failed.
	script := filepath.Join(t.TempDir(), "crash.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	srv := server.New(server.Config{Endpoint: "test"}, server.NewRegistry())
	mgr := NewManager(srv, nil)
	defer mgr.Close()
	mgr.SetBackoffSchedule([]time.Duration{
		20 * time.Millisecond,
		20 * time.Millisecond,
		20 * time.Millisecond,
		20 * time.Millisecond,
		20 * time.Millisecond,
	})

	// Manually insert and trigger crash sequence so we don't wait for initial register timeout.
	mp := &managedPlugin{
		decl:   lua.PluginDecl{Name: "crasher", Command: []string{script}, Enabled: true},
		blocks: map[string]*pluginBlock{},
	}
	mgr.mu.Lock()
	mgr.plugins["crasher"] = mp
	mgr.mu.Unlock()
	mgr.handleCrash(mp, "boom")

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := mgr.Statuses()
		if len(st) == 1 && st[0].Availability != nil && st[0].Availability.Reason == "plugin_failed" {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	st, _ := mgr.Statuses()
	t.Fatalf("expected plugin_failed after 5 backoff retries, got %+v", st)
}

func TestOpenItemsSpecificityDispatchesToSDKPlugin(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "notes-sdk")
	build := exec.Command("go", "build", "-o", bin, "../../examples/plugins/notes")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build notes plugin: %v\n%s", err, out)
	}

	reg := server.NewRegistry()
	reg.Add(&stubDefaultTextCreator{})
	srv := server.New(server.Config{Endpoint: "test"}, reg)
	mgr := NewManager(srv, nil)
	defer mgr.Close()

	mgr.Sync([]lua.PluginDecl{{
		Name:    "notes",
		Command: []string{bin},
		Enabled: true,
	}})

	sess, err := srv.CreateSession("open-test")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	// Put an anchor block in a window.
	_, _, _, err = srv.NewWindow(sess, "w1", []byte(`{"block":{"flavor":"com.example.textdefault.text"}}`), nil, "", false)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}

	csvPath := filepath.Join(t.TempDir(), "sprint.csv")
	if err := os.WriteFile(csvPath, []byte("task,status\nTASK-16,done\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := srv.OpenItems(context.Background(), sess, server.OpenItemsRequest{
		Items: []server.OpenItem{{Kind: "file", Path: csvPath}},
		Index: 0,
	})
	if err != nil {
		t.Fatalf("OpenItems: %v", err)
	}
	if res.Flavor != "com.example.notes.page" {
		t.Fatalf("expected text/csv@fallback (com.example.notes.page) to win, got %q", res.Flavor)
	}
	if res.MIME != "text/csv" {
		t.Fatalf("expected mime text/csv, got %q", res.MIME)
	}
	capRes, err := srv.CallBlockMethod(context.Background(), sess, res.BlockID, "capture", json.RawMessage(`{"format":"text","trim":true}`))
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if !strings.Contains(capRes.(map[string]any)["content"].(string), "TASK-16,done") {
		t.Fatalf("expected CSV lines in plugin screen, got %+v", capRes)
	}
}
