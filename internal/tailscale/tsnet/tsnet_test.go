package tsnet

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/tailscale"
)

func TestTsnetBackendConfigAndValidation(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "ts-state")
	if tailscale.TsnetFactory == nil {
		t.Fatal("expected init() to register tailscale.TsnetFactory")
	}

	if _, err := NewBackend(tailscale.TsnetConfig{Hostname: "-invalid-"}); err == nil {
		t.Fatal("expected invalid hostname to be rejected")
	}

	b, err := NewBackend(tailscale.TsnetConfig{
		Hostname:   "portal-m8-node",
		StateDir:   stateDir,
		ControlURL: "https://headscale.example.invalid",
		AuthKey:    "tskey-test-offline",
		Tags:       []string{"tag:portal"},
	})
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}
	defer b.Close()

	cfg := b.Config()
	if cfg.Hostname != "portal-m8-node" || cfg.StateDir != stateDir || cfg.ControlURL != "https://headscale.example.invalid" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	st := b.Status()
	if st.State != "disabled" || st.ControlURL != "https://headscale.example.invalid" {
		t.Fatalf("unexpected initial status: %+v", st)
	}
	if _, err := b.Rename(context.Background(), "bad name"); err == nil {
		t.Fatal("expected invalid rename hostname to fail")
	}
}

func TestTsnetBackendStartAndCloseWithMockControl(t *testing.T) {
	// Local mock control endpoint ensures tsnet never contacts the public internet.
	mockControl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "offline mock control server", http.StatusServiceUnavailable)
	}))
	defer mockControl.Close()

	stateDir := filepath.Join(t.TempDir(), "ts-live")
	b, err := NewBackend(tailscale.TsnetConfig{
		Hostname:   "portal-ci-offline",
		StateDir:   stateDir,
		ControlURL: mockControl.URL,
	})
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Enable with short context against offline mock control; must not hang or panic.
	_, _ = b.Enable(ctx, tailscale.EnableRequest{
		Hostname:   "portal-ci-offline",
		ControlURL: mockControl.URL,
	})
	if _, err := os.Stat(stateDir); err != nil {
		t.Fatalf("expected tsnet state dir %s to be created: %v", stateDir, err)
	}

	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if st := b.Status(); st.State != "disabled" {
		t.Fatalf("expected state disabled after Close, got %q", st.State)
	}
}
