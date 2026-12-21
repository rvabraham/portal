package blockplugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/lua"
	"github.com/rvabraham/portal/internal/server"
)

func TestNotesPluginE2ECrashAndRestart(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "notes-block")
	build := exec.Command("go", "build", "-o", bin, "../../examples/plugins/notes")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build notes plugin: %v\n%s", err, out)
	}

	srv := server.New(server.Config{Endpoint: "test"}, server.NewRegistry())
	mgr := NewManager(srv, func(level, plugin, msg string) {
		t.Logf("[%s:%s] %s", level, plugin, msg)
	})
	defer mgr.Close()
	srv.SetStatusProviders(nil, mgr.Statuses)

	decl := lua.PluginDecl{
		Name:    "notes",
		Command: []string{bin},
		Flavors: []string{"com.example.notes.page"},
		Enabled: true,
	}
	mgr.Sync([]lua.PluginDecl{decl})

	cr, ok := srv.Registry().CreatorForFlavor("com.example.notes.page")
	if !ok {
		t.Fatal("expected com.example.notes.page creator to be registered")
	}
	blk, err := cr.Create("com.example.notes.page", json.RawMessage(`{"title":"Sprint"}`))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	var events []string
	blk.SetEmitter(func(name string, payload any) {
		events = append(events, name)
	})
	if err := blk.Start(context.Background(), "block:notes-1"); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Call append and get methods.
	if _, err := blk.Method(context.Background(), "append", json.RawMessage(`{"text":"Ship M3"}`)); err != nil {
		t.Fatalf("append: %v", err)
	}
	got, err := blk.Method(context.Background(), "get", nil)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	gotJSON, _ := json.Marshal(got)
	if !strings.Contains(string(gotJSON), "Ship M3") {
		t.Fatalf("expected Ship M3 in get output, got %s", gotJSON)
	}

	// Capture rendered VT screen.
	capRes, err := blk.Method(context.Background(), "capture", json.RawMessage(`{"format":"text","trim":true}`))
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	capMap := capRes.(map[string]any)
	content := capMap["content"].(string)
	if !strings.Contains(content, "Notes: Sprint") || !strings.Contains(content, "Ship M3") {
		t.Fatalf("unexpected captured screen:\n%s", content)
	}
	if len(events) == 0 || events[0] != "updated" {
		t.Fatalf("expected updated event, got %v", events)
	}

	// Simulate crash by killing plugin PID.
	st, genBefore := mgr.Statuses()
	if len(st) != 1 || st[0].PID == 0 {
		t.Fatalf("unexpected status: %+v", st)
	}
	proc, err := os.FindProcess(st[0].PID)
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Kill(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = mgr.Statuses()
		if st[0].Availability != nil && st[0].Availability.Reason == "plugin_crashed" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if st[0].Availability == nil || st[0].Availability.Reason != "plugin_crashed" {
		t.Fatalf("expected plugin_crashed status, got %+v", st[0])
	}

	// Restart restores availability and increments generation.
	if err := mgr.Restart("notes"); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	st2, genAfter := mgr.Statuses()
	if genAfter <= genBefore {
		t.Fatalf("expected plugins_generation to increase (%d -> %d)", genBefore, genAfter)
	}
	if st2[0].Availability == nil || st2[0].Availability.State != "available" || st2[0].Restarts != 1 {
		t.Fatalf("expected healthy restarted plugin, got %+v", st2[0])
	}

	// Unknown plugin error matches server.plugin_restart contract.
	if err := mgr.Restart("missing"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("expected ErrPluginNotFound, got %v", err)
	}
}
