package fs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/server"
)

func TestBrowserBlockRelativeCPAndVTStream(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "docs")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "readme.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	cr := NewCreator()
	blk, err := cr.Create(brand.FlavorFSBrowser, json.RawMessage(`{"working_dir":"`+root+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := blk.Start(context.Background(), "block:fs-browser-1"); err != nil {
		t.Fatal(err)
	}
	defer blk.Close("request")

	// DataRef("terminal") must be exposed for rex.data.terminal.v1 streaming.
	if _, ok := blk.DataRef("terminal"); !ok {
		t.Fatal("expected terminal data ref on com.superlogical.fs.browser")
	}

	// Navigate into docs/ via Enter.
	if _, err := blk.Method(context.Background(), "input", json.RawMessage(`{"data":"\r"}`)); err != nil {
		t.Fatal(err)
	}

	// Capture should show readme.md inside docs/.
	capRes, err := blk.Method(context.Background(), "capture", json.RawMessage(`{"format":"text","trim":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(capRes.(map[string]any)["content"].(string), "readme.md") {
		t.Fatalf("expected readme.md in captured screen: %+v", capRes)
	}

	// download_begin with relative path "readme.md" must resolve inside docs/.
	ctx := server.WithCallInfo(context.Background(), server.CallInfo{
		Ticket: func(ref, subproto string) (string, uint32, error) {
			return "ticket-1", 5000, nil
		},
	})
	dlRes, err := blk.Method(ctx, "download_begin", json.RawMessage(`{"ref":"download:11111111-1111-1111-1111-111111111111","paths":["readme.md"]}`))
	if err != nil {
		t.Fatalf("download_begin relative path failed: %v", err)
	}
	dlMap := dlRes.(map[string]any)
	if dlMap["entries"].(int) != 1 || dlMap["size"].(int64) != 5 {
		t.Fatalf("unexpected download_begin result: %+v", dlMap)
	}

	// upload_begin with relative path must target docs/.
	upRes, err := blk.Method(ctx, "upload_begin", json.RawMessage(`{"ref":"upload:22222222-2222-2222-2222-222222222222","path":"uploaded.txt","roots":1,"entries":1,"size":4}`))
	if err != nil {
		t.Fatalf("upload_begin relative path failed: %v", err)
	}
	wantPath := filepath.Join(sub, "uploaded.txt")
	if got := upRes.(map[string]any)["path"].(string); got != wantPath {
		t.Fatalf("upload_begin path=%q, want %q", got, wantPath)
	}
}
