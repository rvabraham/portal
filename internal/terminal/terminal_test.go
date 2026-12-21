package terminal

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/ghostty"
)

func TestParseKeyBinding(t *testing.T) {
	cases := []struct {
		spec     string
		wantMods ghostty.Mods
		wantKey  ghostty.Key
		wantText string
	}{
		{"ctrl+c", ghostty.ModCtrl, ghostty.KeyC, ""},
		{"enter", 0, ghostty.KeyEnter, "\r"},
		{"shift+left", ghostty.ModShift, ghostty.KeyArrowLeft, ""},
		{"alt+f", ghostty.ModAlt, ghostty.KeyF, ""},
		{"esc", 0, ghostty.KeyEscape, "\x1b"},
		{"f1", 0, ghostty.KeyF1, ""},
		{"ctrl++", ghostty.ModCtrl, ghostty.KeyEqual, ""},
		{"shift+a", ghostty.ModShift, ghostty.KeyA, "A"},
	}
	for _, tc := range cases {
		mods, key, text, err := ParseKeyBinding(tc.spec)
		if err != nil {
			t.Errorf("ParseKeyBinding(%q) error: %v", tc.spec, err)
			continue
		}
		if mods != tc.wantMods || key != tc.wantKey || text != tc.wantText {
			t.Errorf("ParseKeyBinding(%q) = (%v,%v,%q), want (%v,%v,%q)",
				tc.spec, mods, key, text, tc.wantMods, tc.wantKey, tc.wantText)
		}
	}
	if _, _, _, err := ParseKeyBinding(""); err == nil {
		t.Error("expected error for empty spec")
	}
	if _, _, _, err := ParseKeyBinding("bogus+a"); err == nil {
		t.Error("expected error for unknown modifier")
	}
}

func TestOutputRingWrapAndReadFrom(t *testing.T) {
	r := newOutputRing(10)
	r.Append([]byte("012345"))
	if r.Start() != 0 || r.Total() != 6 {
		t.Fatalf("got start=%d total=%d", r.Start(), r.Total())
	}
	r.Append([]byte("6789abcd"))
	// Total=14, retained="456789abcd" (start=4)
	if r.Start() != 4 || r.Total() != 14 {
		t.Fatalf("got start=%d total=%d", r.Start(), r.Total())
	}
	if _, ok := r.ReadFrom(3); ok {
		t.Fatal("expected offset 3 to be outside ring")
	}
	got, ok := r.ReadFrom(4)
	if !ok || string(got) != "456789abcd" {
		t.Fatalf("ReadFrom(4) = %q, %v", string(got), ok)
	}
	got, ok = r.ReadFrom(10)
	if !ok || string(got) != "abcd" {
		t.Fatalf("ReadFrom(10) = %q, %v", string(got), ok)
	}
	got, ok = r.ReadFrom(14)
	if !ok || len(got) != 0 {
		t.Fatalf("ReadFrom(14) = %q, %v", string(got), ok)
	}
	if _, ok := r.ReadFrom(15); ok {
		t.Fatal("expected offset 15 (> total) to fail")
	}
}

func TestBlockLifecycleAndOSCCallbacks(t *testing.T) {
	c := NewCreator()
	opts, _ := json.Marshal(map[string]any{
		"shell":   "none",
		"command": []string{"/bin/sh", "-c", `printf '\033]0;MY_TITLE\007\033]7;file:///tmp\007HELLO_PTY\n'; sleep 0.2`},
	})
	impl, err := c.Create(brand.FlavorTerminalShell, opts)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	events := make(chan string, 32)
	exited := make(chan int, 1)
	impl.SetEmitter(func(name string, _ any) {
		select {
		case events <- name:
		default:
		}
	})
	impl.SetExited(func(code int, _ string) {
		exited <- code
	})
	if err := impl.Start(context.Background(), "block:test-1"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer impl.Close("request")

	select {
	case code := <-exited:
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for child exit (possible OSC callback deadlock)")
	}

	b := impl.(*Block)
	txt, err := b.Capture("text", false, true)
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if !strings.Contains(string(txt), "HELLO_PTY") {
		t.Fatalf("capture missing output: %q", string(txt))
	}
	title, err := b.Method(context.Background(), "title", nil)
	if err != nil {
		t.Fatalf("title method: %v", err)
	}
	if m := title.(map[string]any); m["title"] != "MY_TITLE" {
		t.Fatalf("title = %v, want MY_TITLE", m)
	}
}
