package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
)

func TestAll117OracleMethodsRegisteredAndRouted(t *testing.T) {
	all, err := schema.AllMethodNames()
	if err != nil {
		t.Fatalf("AllMethodNames: %v", err)
	}
	if len(all) != 117 {
		t.Fatalf("expected 117 methods, got %d", len(all))
	}

	core, err := schema.CoreMethodNames()
	if err != nil {
		t.Fatalf("CoreMethodNames: %v", err)
	}
	if len(core) != 84 {
		t.Fatalf("expected 84 core methods, got %d", len(core))
	}

	srv := server.New(server.Config{StateDir: t.TempDir()}, server.NewRegistry())
	r := NewRouter(server.NewDataHub(srv))
	srv.SetRouter(r)

	for _, name := range all {
		if !r.MethodKnown(name) {
			t.Errorf("Router.MethodKnown(%q) returned false", name)
		}
	}

	// Verify no core method falls through to method_not_found.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn := &server.Conn{}
	for _, name := range core {
		if name == "server.stop" {
			continue
		}
		_, err := r.Handle(ctx, srv, conn, name, []byte("{}"))
		if err == nil {
			continue
		}
		var apiErr *server.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "method_not_found" {
			t.Errorf("core method %q is not routed in Router.Handle: %v", name, err)
		}
	}
}

func TestApplePrivacyAndFileAccessMatchOracle(t *testing.T) {
	srv := server.New(server.Config{StateDir: t.TempDir()}, server.NewRegistry())
	r := NewRouter(server.NewDataHub(srv))

	res, err := r.Handle(context.Background(), srv, nil, "server.apple.privacy_status", []byte("{}"))
	if err != nil {
		t.Fatalf("server.apple.privacy_status: %v", err)
	}
	b, _ := json.Marshal(res)
	var ps struct {
		Services []any `json:"services"`
	}
	if err := json.Unmarshal(b, &ps); err != nil {
		t.Fatalf("unmarshal privacy_status: %v", err)
	}
	if ps.Services == nil {
		t.Fatalf("expected non-nil services slice, got %s", b)
	}

	tmp := filepath.Join(t.TempDir(), "ok.txt")
	if err := os.WriteFile(tmp, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing.txt")
	payload, _ := json.Marshal(map[string]any{
		"files": []map[string]any{
			{"path": tmp, "token": "tok1"},
			{"path": missing, "token": "tok2"},
		},
	})
	res, err = r.Handle(context.Background(), srv, nil, "server.apple.grant_file_access", payload)
	if err != nil {
		t.Fatalf("server.apple.grant_file_access: %v", err)
	}
	b, _ = json.Marshal(res)
	var fa struct {
		Files []struct {
			Path   string `json:"path"`
			Access string `json:"access"`
		} `json:"files"`
	}
	if err := json.Unmarshal(b, &fa); err != nil {
		t.Fatalf("unmarshal grant_file_access: %v", err)
	}
	if len(fa.Files) != 2 {
		t.Fatalf("expected 2 file entries, got %d (%s)", len(fa.Files), b)
	}
	if fa.Files[0].Access != "readable" {
		t.Errorf("expected readable file to be readable, got %q", fa.Files[0].Access)
	}
	if fa.Files[1].Access != "denied" {
		t.Errorf("expected missing file to be denied, got %q", fa.Files[1].Access)
	}
}

func TestClientPerformAndReplyLifecycle(t *testing.T) {
	srv := server.New(server.Config{StateDir: t.TempDir()}, server.NewRegistry())

	// Calling perform against a nonexistent client should fail with a real error, not a stub.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := srv.PerformClientAction(ctx, "cli_nonexistent", "client.open", map[string]any{"url": "https://example.com"}, "cli", "")
	if err == nil {
		t.Fatal("expected error performing action on unknown client")
	}

	// Resolving an unknown reply ID should report an error.
	if err := srv.ResolveClientReply("req_missing", map[string]any{"ok": true}, "", ""); err == nil {
		t.Fatal("expected error resolving unknown client reply")
	}
}
