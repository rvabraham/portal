package viewer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRev69Viewer30Actions(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "alpha.txt")
	f2 := filepath.Join(dir, "beta.csv")
	if err := os.WriteFile(f1, []byte("line1\nline2\nline3\nline4\nline5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("a,b\n1,2\n3,4\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cr := NewCreator()
	if got := len(cr.API().Keys); got != 45 {
		t.Fatalf("expected 45 viewer default keys, got %d", got)
	}
	actionCount := 0
	for _, m := range cr.API().Methods {
		if m.Action != nil {
			actionCount++
		}
	}
	if actionCount != 30 {
		t.Fatalf("expected 30 viewer action methods, got %d", actionCount)
	}

	impl, err := cr.Create("com.superlogical.viewer.file", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := impl.Start(context.Background(), "block:vtest"); err != nil {
		t.Fatal(err)
	}
	defer impl.Close("request")

	openArgs, _ := json.Marshal(map[string]any{
		"items": []map[string]any{
			{"kind": "file", "name": "alpha.txt", "path": f1},
			{"kind": "file", "name": "beta.csv", "path": f2},
		},
		"index": 0,
	})
	if _, err := impl.Method(context.Background(), "open", openArgs); err != nil {
		t.Fatalf("open: %v", err)
	}

	// Exercise every state-transitioning action method.
	for _, tc := range []struct {
		method string
		args   string
	}{
		{"select_next", `{}`},
		{"select_previous", `{}`},
		{"select_last", `{}`},
		{"select_first", `{}`},
		{"toggle_navigator", `{}`},
		{"filter", `{"text":"beta"}`},
		{"clear_filter", `{}`},
		{"next_view", `{}`},
		{"previous_view", `{}`},
		{"show_view", `{"view":"hex"}`},
		{"show_view", `{"view":"info"}`},
		{"show_view", `{"view":"text"}`},
		{"toggle_hex", `{}`},
		{"toggle_inspector", `{}`},
		{"toggle_wrap", `{}`},
		{"toggle_line_numbers", `{}`},
		{"toggle_header", `{}`},
		{"scroll_down", `{}`},
		{"scroll_up", `{}`},
		{"scroll_right", `{}`},
		{"scroll_left", `{}`},
		{"page_down", `{}`},
		{"page_up", `{}`},
		{"half_page_down", `{}`},
		{"half_page_up", `{}`},
		{"scroll_to_bottom", `{}`},
		{"scroll_to_top", `{}`},
		{"reload", `{}`},
	} {
		if _, err := impl.Method(context.Background(), tc.method, json.RawMessage(tc.args)); err != nil {
			t.Errorf("viewer.%s(%s) failed: %v", tc.method, tc.args, err)
		}
	}

	sc, err := impl.Method(context.Background(), "shortcuts", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("shortcuts: %v", err)
	}
	acts := sc.(map[string]any)["actions"].([]shortcutEntry)
	if len(acts) < 20 {
		t.Fatalf("expected >= 20 shortcuts, got %d", len(acts))
	}
}

func TestViewerFilterValidatesTextBeforeConflict(t *testing.T) {
	cr := NewCreator()
	impl, err := cr.Create("com.superlogical.viewer.file", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := impl.Start(context.Background(), "block:vfilter"); err != nil {
		t.Fatal(err)
	}
	defer impl.Close("request")

	// Empty object on a viewer with no list must fail schema validation before conflict.
	if _, err := impl.Method(context.Background(), "filter", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected bad_request error for filter {}")
	} else if got, want := err.Error(), `validating input: validating root: required: missing properties: ["text"]`; got != want {
		t.Fatalf("unexpected error for filter {}: got %q, want %q", got, want)
	}

	// Empty string text is valid per schema and then reaches conflict: no list to filter.
	if _, err := impl.Method(context.Background(), "filter", json.RawMessage(`{"text":""}`)); err == nil {
		t.Fatal("expected conflict error for filter {\"text\":\"\"} with no list")
	} else if got, want := err.Error(), "no list to filter"; got != want {
		t.Fatalf("unexpected error for empty list filter: got %q, want %q", got, want)
	}
}
