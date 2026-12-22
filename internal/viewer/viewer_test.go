package viewer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rvabraham/portal/internal/server"
)

func captureText(t *testing.T, blk server.BlockImpl) string {
	t.Helper()
	res, err := blk.Method(context.Background(), "capture", json.RawMessage(`{"format":"text","trim":true}`))
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	return res.(map[string]any)["content"].(string)
}

func TestViewerAllModesAndNavigation(t *testing.T) {
	dir := t.TempDir()

	// Text file
	txtPath := filepath.Join(dir, "hello.txt")
	_ = os.WriteFile(txtPath, []byte("alpha line\nbeta line\ngamma line\n"), 0o644)

	// Binary file (hex)
	binPath := filepath.Join(dir, "blob.bin")
	_ = os.WriteFile(binPath, []byte{0x00, 0x01, 0x41, 0x42, 0x43, 0xff}, 0o644)

	// JSON file
	jsonPath := filepath.Join(dir, "cfg.json")
	_ = os.WriteFile(jsonPath, []byte(`{"name":"portal","rev":64}`), 0o644)

	// CSV file
	csvPath := filepath.Join(dir, "data.csv")
	_ = os.WriteFile(csvPath, []byte("colA,colB\n1,two\n3,four\n"), 0o644)

	// ZIP archive
	zipPath := filepath.Join(dir, "bundle.zip")
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	zf, _ := zw.Create("inside.txt")
	_, _ = zf.Write([]byte("zip content"))
	_ = zw.Close()
	_ = os.WriteFile(zipPath, zbuf.Bytes(), 0o644)

	// tar.gz archive
	tgzPath := filepath.Join(dir, "pack.tar.gz")
	var gbuf bytes.Buffer
	gzw := gzip.NewWriter(&gbuf)
	tw := tar.NewWriter(gzw)
	_ = tw.WriteHeader(&tar.Header{Name: "tarfile.go", Mode: 0o644, Size: 5})
	_, _ = tw.Write([]byte("hello"))
	_ = tw.Close()
	_ = gzw.Close()
	_ = os.WriteFile(tgzPath, gbuf.Bytes(), 0o644)

	// PNG image
	imgPath := filepath.Join(dir, "dot.png")
	im := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			im.Set(x, y, color.RGBA{R: 255, G: uint8(x * 30), B: uint8(y * 30), A: 255})
		}
	}
	var ibuf bytes.Buffer
	_ = png.Encode(&ibuf, im)
	_ = os.WriteFile(imgPath, ibuf.Bytes(), 0o644)

	cr := NewCreator()
	blk, err := cr.Create("com.superlogical.viewer.file", nil)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer blk.Close("request")
	if err := blk.Start(context.Background(), "block:v1"); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Open all items at once and navigate with ']' and '['.
	items := []map[string]any{
		{"kind": "file", "name": "hello.txt", "path": txtPath},
		{"kind": "file", "name": "blob.bin", "path": binPath},
		{"kind": "file", "name": "cfg.json", "path": jsonPath},
		{"kind": "file", "name": "data.csv", "path": csvPath},
		{"kind": "file", "name": "bundle.zip", "path": zipPath},
		{"kind": "file", "name": "pack.tar.gz", "path": tgzPath},
		{"kind": "file", "name": "dot.png", "path": imgPath},
		{"kind": "directory", "name": filepath.Base(dir), "path": dir},
	}
	openArgs, _ := json.Marshal(map[string]any{"items": items, "index": 0})
	if _, err := blk.Method(context.Background(), "open", openArgs); err != nil {
		t.Fatalf("open: %v", err)
	}

	// 0: Text
	screen := captureText(t, blk)
	if !strings.Contains(screen, "alpha line") {
		t.Fatalf("expected text view, got:\n%s", screen)
	}
	// Filter with '/'
	_, _ = blk.Method(context.Background(), "input", json.RawMessage(`{"data":"/beta\r"}`))
	screen = captureText(t, blk)
	if !strings.Contains(screen, "beta line") || strings.Contains(screen, "alpha line") {
		t.Fatalf("expected filtered text view, got:\n%s", screen)
	}
	// Clear filter, toggle info card ('i'), then hex ('h').
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"i"}`))
	screen = captureText(t, blk)
	if !strings.Contains(screen, "SHA-256:") || !strings.Contains(screen, "Permissions:") {
		t.Fatalf("expected info card, got:\n%s", screen)
	}
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"h"}`))
	screen = captureText(t, blk)
	if !strings.Contains(screen, "00000000") || !strings.Contains(screen, "alpha") {
		t.Fatalf("expected hex dump, got:\n%s", screen)
	}

	// Advance through all items and verify each renderer.
	expect := []string{"00000000", `"portal"`, "colA", "inside.txt", "tarfile.go", "8x8", "bundle.zip"}
	for idx, needle := range expect {
		_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"]"}`))
		sc := captureText(t, blk)
		if !strings.Contains(sc, needle) {
			t.Errorf("item %d: expected %q in screen:\n%s", idx+1, needle, sc)
		}
	}

	// Check JSON collapse toggle via 'c'.
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"["}`)) // img
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"["}`)) // tgz
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"["}`)) // zip
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"["}`)) // csv
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"["}`)) // json
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"c"}`))
	sc := captureText(t, blk)
	if !strings.Contains(sc, "collapsed") {
		t.Errorf("expected collapsed JSON view, got:\n%s", sc)
	}
}

func TestViewerOpenDeclineRefuseAndDrop(t *testing.T) {
	cr := NewCreator()
	blk, err := cr.Create("com.superlogical.viewer.file", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blk.Close("request")
	_ = blk.Start(context.Background(), "block:v2")

	// Decline unknown kind.
	res, err := blk.Method(context.Background(), "open", json.RawMessage(`{"items":[{"kind":"widget","path":"/tmp/x"}],"index":0}`))
	if err != nil {
		t.Fatalf("unexpected error on decline: %v", err)
	}
	if !res.(map[string]any)["declined"].(bool) {
		t.Fatalf("expected declined:true, got %+v", res)
	}

	// Refuse missing file.
	_, err = blk.Method(context.Background(), "open", json.RawMessage(`{"items":[{"kind":"file","path":"/nonexistent/portal-missing-xyz"}],"index":0}`))
	var apiErr *server.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "refused" {
		t.Fatalf("expected refused error, got %v", err)
	}

	// Drop inline data.
	b64 := base64.StdEncoding.EncodeToString([]byte("dropped hello"))
	dropArgs, _ := json.Marshal(map[string]any{
		"items": []map[string]any{{"kind": "data", "name": "note.txt", "data": b64}},
	})
	if _, err := blk.Method(context.Background(), "drop", dropArgs); err != nil {
		t.Fatalf("drop inline: %v", err)
	}
	if sc := captureText(t, blk); !strings.Contains(sc, "dropped hello") {
		t.Fatalf("expected dropped text, got:\n%s", sc)
	}

	// Reject forwarded source ref.
	if _, err := blk.Method(context.Background(), "drop", json.RawMessage(`{"items":[{"kind":"data","ref":"src:1"}]}`)); err == nil {
		t.Fatal("expected error rejecting forwarded ref")
	}

	// Reject inline data > 64 KiB.
	big := base64.StdEncoding.EncodeToString(make([]byte, 64*1024+1))
	bigArgs, _ := json.Marshal(map[string]any{
		"items": []map[string]any{{"kind": "data", "data": big}},
	})
	if _, err := blk.Method(context.Background(), "drop", bigArgs); err == nil {
		t.Fatal("expected error rejecting >64 KiB inline data")
	}

	// Request stream ref when neither path nor inline data is provided.
	sendRes, err := blk.Method(context.Background(), "drop", json.RawMessage(`{"items":[{"kind":"data","name":"big.txt"}]}`))
	if err != nil {
		t.Fatalf("drop stream request: %v", err)
	}
	sends := sendRes.(map[string]any)["send"].([]DropSendSpec)
	if len(sends) != 1 || !strings.HasPrefix(sends[0].Ref, "drop:") {
		t.Fatalf("expected drop ref send spec, got %+v", sends)
	}
}
