package fs_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/fs"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/viewer"
)

func TestFSBrowserEnterDispatchesOpenItems(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("ALPHA_FILE"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "b.json"), []byte(`{"hello":"world"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "c.csv"), []byte("k,v\n1,2\n"), 0o644)

	reg := server.NewRegistry()
	reg.Add(fs.NewCreator())
	reg.Add(viewer.NewCreator())
	srv := server.New(server.Config{
		Endpoint:  "unix:///tmp/test-open-items.sock",
		Transport: "unix",
		Admission: "peer_credentials",
		MaxBlocks: 16,
	}, reg)
	defer srv.Stop()

	sess, err := srv.CreateSession("open-items-e2e")
	if err != nil {
		t.Fatal(err)
	}
	layout, _ := json.Marshal(map[string]any{
		"block": map[string]any{
			"flavor":  brand.FlavorFSBrowser,
			"options": map[string]any{"working_dir": dir},
		},
	})
	_, bids, _, err := srv.NewWindow(sess, "files", layout, nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	brID := bids[0]

	// Move down to b.json and press Enter.
	ctx := context.Background()
	if _, err := srv.CallBlockMethod(ctx, sess, brID, "send_key", json.RawMessage(`{"key":"j"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.CallBlockMethod(ctx, sess, brID, "send_key", json.RawMessage(`{"key":"enter"}`)); err != nil {
		t.Fatal(err)
	}

	// Verify a sibling com.superlogical.viewer.file split block was created.
	var viewerID string
	for _, b := range sess.Blocks {
		if b.Flavor == brand.FlavorViewerFile {
			viewerID = b.ID
			break
		}
	}
	if viewerID == "" {
		t.Fatal("expected Enter in fs.browser to spawn com.superlogical.viewer.file via session.open_items")
	}

	// Verify viewer opened b.json with all 3 sibling items preloaded.
	capRes, err := srv.CallBlockMethod(ctx, sess, viewerID, "capture", json.RawMessage(`{"format":"text","trim":true}`))
	if err != nil {
		t.Fatal(err)
	}
	sc := capRes.(map[string]any)["content"].(string)
	if !strings.Contains(sc, "b.json · 2 of 3") || !strings.Contains(sc, `"hello"`) || !strings.Contains(sc, "a.txt") || !strings.Contains(sc, "c.csv") {
		t.Fatalf("expected viewer opened on b.json with sibling list:\n%s", sc)
	}

	// Pressing ']' in viewer advances to c.csv sibling.
	_, _ = srv.CallBlockMethod(ctx, sess, viewerID, "send_key", json.RawMessage(`{"key":"]"}`))
	capRes, _ = srv.CallBlockMethod(ctx, sess, viewerID, "capture", json.RawMessage(`{"format":"text","trim":true}`))
	sc = capRes.(map[string]any)["content"].(string)
	if !strings.Contains(sc, "c.csv · 3 of 3") {
		t.Fatalf("expected ']' to advance to c.csv:\n%s", sc)
	}

	// Pressing 'q' in fs.browser closes the browser block cleanly.
	_, _ = srv.CallBlockMethod(ctx, sess, brID, "send_key", json.RawMessage(`{"key":"q"}`))
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, ok := srv.BlockByID(sess, brID); !ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected 'q' in fs.browser to close block")
}
