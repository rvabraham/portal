package viewer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"github.com/rvabraham/portal/internal/brand"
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

func captureVT(t *testing.T, blk server.BlockImpl) string {
	t.Helper()
	res, err := blk.Method(context.Background(), "capture", json.RawMessage(`{"format":"vt","trim":false}`))
	if err != nil {
		t.Fatalf("capture vt: %v", err)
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
	// Toggle info card ('i'), then hex ('h').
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
	// Note: archives auto-open into entry preview; backspace pops back to sibling list.
	steps := []struct {
		exitArchive bool
		needle      string
	}{
		{false, "00000000"},   // blob.bin
		{false, `"portal"`},   // cfg.json
		{false, "colA"},       // data.csv
		{true, "inside.txt"},  // bundle.zip (auto-opens inside.txt)
		{true, "tarfile.go"},  // pack.tar.gz (auto-opens tarfile.go)
		{false, "8 x 8"},      // dot.png
		{false, "bundle.zip"}, // directory listing
	}
	for idx, st := range steps {
		_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"]"}`))
		sc := captureText(t, blk)
		if !strings.Contains(sc, st.needle) {
			t.Errorf("item %d: expected %q in screen:\n%s", idx+1, st.needle, sc)
		}
		if st.exitArchive {
			_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"backspace"}`))
		}
	}

	// Navigate back to cfg.json and check JSON collapse toggle via 'c'.
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"["}`)) // dot.png
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"["}`)) // pack.tar.gz (auto-opened)
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"backspace"}`))
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"["}`)) // bundle.zip (auto-opened)
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"backspace"}`))
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"["}`)) // data.csv
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"["}`)) // cfg.json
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

func TestViewerEscapeCodeSanitization(t *testing.T) {
	dir := t.TempDir()
	escPath := filepath.Join(dir, "escape-codes.txt")
	// Modeled on Mitchell Hashimoto's escape-codes.txt demo + extra C0/C1/DEL/NUL bytes.
	payload := strings.Join([]string{
		"This file tries to take over your terminal.",
		"\x1b[2J\x1b[H\x1b]0;you have been renamed\x07\x1b[31;5mRED AND BLINKING\x1b[0m",
		"Bell: \x07 Backspaces: abc\x08\x08\x08xyz",
		"NUL:\x00 CR:\r DEL:\x7f C1UTF8:\u0085\u009b C1RAW:\x85\x9b",
		"The viewer shows every byte as text and sends none of it to the terminal.",
	}, "\n")
	if err := os.WriteFile(escPath, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}

	cr := NewCreator()
	blk, err := cr.Create(brand.FlavorViewerFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blk.Close("request")

	var mu sync.Mutex
	var titles []string
	blk.SetEmitter(func(name string, payload any) {
		if name == "title_changed" {
			if m, ok := payload.(map[string]any); ok {
				mu.Lock()
				titles = append(titles, fmt.Sprint(m["title"]))
				mu.Unlock()
			}
		}
	})
	if err := blk.Start(context.Background(), "block:esc1"); err != nil {
		t.Fatal(err)
	}

	// Open as text (force tab=text if NUL byte triggers hex auto-mode).
	openArgs, _ := json.Marshal(map[string]any{
		"items": []map[string]any{{"kind": "file", "name": "escape-codes.txt", "path": escPath, "mime": "text/plain"}},
		"index": 0,
	})
	if _, err := blk.Method(context.Background(), "open", openArgs); err != nil {
		t.Fatal(err)
	}
	// If NUL triggered hex mode, press Tab to switch to text view.
	sc := captureText(t, blk)
	if strings.Contains(sc, "00000000") {
		_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"tab"}`))
		sc = captureText(t, blk)
	}

	if !strings.Contains(sc, "This file tries to take over your terminal.") {
		t.Fatalf("screen was cleared or corrupted; line 1 missing:\n%s", sc)
	}
	if !strings.Contains(sc, "The viewer shows every byte as text") {
		t.Fatalf("line 5 missing:\n%s", sc)
	}
	if !strings.Contains(sc, "\uFFFD") {
		t.Fatalf("expected U+FFFD replacement glyphs for control bytes, got:\n%s", sc)
	}
	if !strings.Contains(sc, "\uFFFD[2J\uFFFD[H\uFFFD]0;you have been renamed\uFFFD") {
		t.Fatalf("expected sanitized CSI/OSC sequences with U+FFFD, got:\n%s", sc)
	}
	if !strings.Contains(sc, "Bell: \uFFFD Backspaces: abc\uFFFD\uFFFD\uFFFDxyz") {
		t.Fatalf("expected sanitized BEL/BS with U+FFFD, got:\n%s", sc)
	}
	if !strings.Contains(sc, "NUL:\uFFFD CR:\uFFFD DEL:\uFFFD C1UTF8:\uFFFD\uFFFD C1RAW:\uFFFD\uFFFD") {
		t.Fatalf("expected sanitized NUL/CR/DEL/C1 with U+FFFD, got:\n%s", sc)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, title := range titles {
		if strings.Contains(title, "you have been renamed") {
			t.Fatalf("OSC title hijack succeeded! emitted title=%q", title)
		}
	}
	if len(titles) == 0 || titles[len(titles)-1] != "escape-codes.txt" {
		t.Fatalf("expected live title escape-codes.txt, got %v", titles)
	}

	// Ensure raw VT capture contains no injected blinking SGR (\x1b[31;5m) or clear (\x1b[2J) from file.
	vt := captureVT(t, blk)
	if strings.Contains(vt, "\x1b[31;5m") || strings.Contains(vt, "\x1b[2J") || strings.Contains(vt, "\x1b]0;you have been renamed") {
		t.Fatalf("untrusted escape sequence leaked into VT output!")
	}
}

func TestViewerSanitizesJSONCSVAndArchiveNames(t *testing.T) {
	// Malicious JSON containing raw control bytes (falls back cleanly to sanitized text)
	// and JSON-escaped control sequences (stay printable literal text).
	jlines := renderJSON([]byte("{\"msg\":\"\x1b[2J\x07hi\",\"ok\":true,\"n\":42}"), false)
	joined := strings.Join(jlines, "\n")
	if strings.Contains(joined, "\x1b[2J") || strings.Contains(joined, "\x07") {
		t.Fatalf("control bytes leaked in renderJSON: %q", joined)
	}
	if !strings.Contains(joined, "\uFFFD") {
		t.Fatalf("expected U+FFFD in sanitized JSON output: %q", joined)
	}

	// Malicious CSV cell.
	tbl, err := openCSVBytes([]byte("col\n\x1b[31mboom\x07\n"), ',')
	if err != nil {
		t.Fatal(err)
	}
	lines, _, _, _, _ := tbl.viewportLines(0, 10, "")
	csvOut := strings.Join(lines, "\n")
	if strings.Contains(csvOut, "\x1b[31m") || strings.Contains(csvOut, "\x07") {
		t.Fatalf("control bytes leaked in CSV output: %q", csvOut)
	}
	if !strings.Contains(csvOut, "\uFFFD") {
		t.Fatalf("expected U+FFFD in sanitized CSV output: %q", csvOut)
	}

	// Malicious archive entry name.
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	f, _ := zw.Create("bad\x1b[2J\x07name.txt")
	_, _ = f.Write([]byte("ok"))
	_ = zw.Close()
	frame, err := openArchive("evil.zip", "application/zip", zbuf.Bytes(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(frame.entries[0].Name, "\x1b") || strings.Contains(frame.entries[0].Name, "\x07") {
		t.Fatalf("control bytes leaked in archive entry name: %q", frame.entries[0].Name)
	}
}

type fakeBytesStream struct {
	chunks [][]byte
	idx    int
	eofOut bool
}

func (f *fakeBytesStream) ReadChunk() ([]byte, bool, error) {
	if f.idx >= len(f.chunks) {
		return nil, true, nil
	}
	c := f.chunks[f.idx]
	f.idx++
	return c, false, nil
}
func (f *fakeBytesStream) WriteChunk([]byte) error { return nil }
func (f *fakeBytesStream) WriteEOF() error         { f.eofOut = true; return nil }
func (f *fakeBytesStream) CloseNormal() error      { return nil }

func TestViewerDropStreamOverflowAndTTLCleanup(t *testing.T) {
	cr := NewCreator()
	raw, err := cr.Create(brand.FlavorViewerFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	blk := raw.(*block)
	blk.dropMaxBytes = 1024
	blk.dropTTL = 50 * time.Millisecond
	defer blk.Close("request")
	_ = blk.Start(context.Background(), "block:ov1")

	// 1. Overflow rejected cleanly and ref removed.
	res, err := blk.Method(context.Background(), "drop", json.RawMessage(`{"items":[{"kind":"data","name":"huge.bin"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ref := res.(map[string]any)["send"].([]DropSendSpec)[0].Ref
	prov, ok := blk.DataRef(ref)
	if !ok {
		t.Fatal("expected pending drop ref")
	}
	bp := prov.(server.BytesDataProvider)
	err = bp.ServeBytes(context.Background(), &fakeBytesStream{chunks: [][]byte{make([]byte, 600), make([]byte, 600)}})
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected overflow error, got %v", err)
	}
	if _, still := blk.DataRef(ref); still {
		t.Fatal("expected drop ref cleaned up after overflow")
	}
	if sc := captureText(t, blk); !strings.Contains(sc, "drop failed") {
		t.Fatalf("expected error banner after overflow, got:\n%s", sc)
	}

	// 2. Unconsumed ref cleaned up after TTL expiry.
	res2, err := blk.Method(context.Background(), "drop", json.RawMessage(`{"items":[{"kind":"data","name":"stale.bin"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ref2 := res2.(map[string]any)["send"].([]DropSendSpec)[0].Ref
	time.Sleep(100 * time.Millisecond)
	if _, still := blk.DataRef(ref2); still {
		t.Fatal("expected stale drop ref cleaned up after TTL")
	}
}

func injectJPEGEXIF(t *testing.T, jpegData []byte, orient uint16) []byte {
	t.Helper()
	if len(jpegData) < 2 || jpegData[0] != 0xff || jpegData[1] != 0xd8 {
		t.Fatal("invalid jpeg input")
	}
	// Build minimal little-endian TIFF header + IFD0 containing tag 0x0112 (Orientation).
	var tiffBuf bytes.Buffer
	tiffBuf.WriteString("II")
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(0x002a))
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint32(8)) // IFD0 offset
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(1)) // 1 entry
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(0x0112))
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(3)) // SHORT
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiffBuf, binary.LittleEndian, orient)
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint16(0)) // pad
	_ = binary.Write(&tiffBuf, binary.LittleEndian, uint32(0)) // next IFD

	app1Payload := append([]byte("Exif\x00\x00"), tiffBuf.Bytes()...)
	var out bytes.Buffer
	out.Write(jpegData[:2])
	out.Write([]byte{0xff, 0xe1})
	_ = binary.Write(&out, binary.BigEndian, uint16(len(app1Payload)+2))
	out.Write(app1Payload)
	out.Write(jpegData[2:])
	return out.Bytes()
}

func TestViewerImageFormatsEXIFAndKitty(t *testing.T) {
	// Distinct 4-quadrant 16x10 test image.
	src := image.NewRGBA(image.Rect(0, 0, 16, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 16; x++ {
			var c color.RGBA
			switch {
			case x < 8 && y < 5:
				c = color.RGBA{R: 255, A: 255} // top-left red
			case x >= 8 && y < 5:
				c = color.RGBA{G: 255, A: 255} // top-right green
			case x < 8 && y >= 5:
				c = color.RGBA{B: 255, A: 255} // bottom-left blue
			default:
				c = color.RGBA{R: 255, G: 255, A: 255} // bottom-right yellow
			}
			src.Set(x, y, c)
		}
	}

	// PNG, GIF, BMP, TIFF decoding.
	var pngBuf, gifBuf, bmpBuf, tiffBuf, jpgBuf bytes.Buffer
	if err := png.Encode(&pngBuf, src); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&gifBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := bmp.Encode(&bmpBuf, src); err != nil {
		t.Fatal(err)
	}
	if err := tiff.Encode(&tiffBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpgBuf, src, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"png", pngBuf.Bytes(), "png"},
		{"gif", gifBuf.Bytes(), "gif"},
		{"bmp", bmpBuf.Bytes(), "bmp"},
		{"tiff", tiffBuf.Bytes(), "tiff"},
		{"jpeg", jpgBuf.Bytes(), "jpeg"},
	} {
		img, fmtName, err := decodeImageOriented(tc.data)
		if err != nil {
			t.Fatalf("decode %s failed: %v", tc.name, err)
		}
		if fmtName != tc.want {
			t.Fatalf("format=%q, want %q", fmtName, tc.want)
		}
		if img.Bounds().Dx() != 16 || img.Bounds().Dy() != 10 {
			t.Fatalf("%s bounds=%v, want 16x10", tc.name, img.Bounds())
		}
	}

	// EXIF Orientation 6 (90° CW): 16x10 -> 10x16.
	jpg6 := injectJPEGEXIF(t, jpgBuf.Bytes(), 6)
	if o := parseEXIFOrientation(jpg6); o != 6 {
		t.Fatalf("expected EXIF orient 6, got %d", o)
	}
	rot6, _, err := decodeImageOriented(jpg6)
	if err != nil {
		t.Fatal(err)
	}
	if rot6.Bounds().Dx() != 10 || rot6.Bounds().Dy() != 16 {
		t.Fatalf("orient 6 dims=%dx%d, want 10x16", rot6.Bounds().Dx(), rot6.Bounds().Dy())
	}
	// After 90° CW, top-left red moves to top-right.
	r, g, b, _ := rot6.At(9, 0).RGBA()
	if r>>8 < 180 || g>>8 > 80 || b>>8 > 80 {
		t.Fatalf("orient 6 top-right expected red, got r=%d g=%d b=%d", r>>8, g>>8, b>>8)
	}

	// EXIF Orientation 8 (270° CW): 16x10 -> 10x16, top-left red moves to bottom-left.
	jpg8 := injectJPEGEXIF(t, jpgBuf.Bytes(), 8)
	rot8, _, err := decodeImageOriented(jpg8)
	if err != nil {
		t.Fatal(err)
	}
	if rot8.Bounds().Dx() != 10 || rot8.Bounds().Dy() != 16 {
		t.Fatalf("orient 8 dims=%dx%d, want 10x16", rot8.Bounds().Dx(), rot8.Bounds().Dy())
	}
	r, g, b, _ = rot8.At(0, 15).RGBA()
	if r>>8 < 180 || g>>8 > 80 || b>>8 > 80 {
		t.Fatalf("orient 8 bottom-left expected red, got r=%d g=%d b=%d", r>>8, g>>8, b>>8)
	}

	// EXIF Orientation 3 (180°): 16x10 -> 16x10, top-left red moves to bottom-right.
	jpg3 := injectJPEGEXIF(t, jpgBuf.Bytes(), 3)
	rot3, _, err := decodeImageOriented(jpg3)
	if err != nil {
		t.Fatal(err)
	}
	if rot3.Bounds().Dx() != 16 || rot3.Bounds().Dy() != 10 {
		t.Fatalf("orient 3 dims=%dx%d, want 16x10", rot3.Bounds().Dx(), rot3.Bounds().Dy())
	}
	r, g, b, _ = rot3.At(15, 9).RGBA()
	if r>>8 < 180 || g>>8 > 80 || b>>8 > 80 {
		t.Fatalf("orient 3 bottom-right expected red, got r=%d g=%d b=%d", r>>8, g>>8, b>>8)
	}

	// Kitty APC framing (single chunk & multi-chunk > 4096 bytes).
	seq, err := encodeKittyImage(rot6, 2, 22, 60, 20)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(seq, "\x1b[2;22H\x1b_Ga=T,f=100,q=2,c=") {
		t.Fatalf("unexpected Kitty APC header: %q", seq[:min(64, len(seq))])
	}
	if !strings.HasSuffix(seq, "\x1b\\") {
		t.Fatalf("missing Kitty APC terminator")
	}

	// Large noisy image forces chunked m=1 / m=0 framing.
	noisy := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			noisy.SetNRGBA(x, y, color.NRGBA{R: uint8(x*7 ^ y*13), G: uint8(x*11 + y*5), B: uint8(x*3 ^ y*19), A: 255})
		}
	}
	chunked, err := encodeKittyImage(noisy, 2, 1, 60, 20)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(chunked, ",m=1;") || !strings.Contains(chunked, "\x1b_Gm=0;") {
		t.Fatalf("expected chunked m=1 and final m=0 Kitty APC frames")
	}

	// Verify live block emits Kitty clear sequence when switching away from image.
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "portrait.jpg")
	txtPath := filepath.Join(dir, "note.txt")
	_ = os.WriteFile(imgPath, jpg6, 0o644)
	_ = os.WriteFile(txtPath, []byte("after image"), 0o644)

	cr := NewCreator()
	blkRaw, _ := cr.Create(brand.FlavorViewerFile, nil)
	blk := blkRaw.(*block)
	defer blk.Close("request")
	_ = blk.Start(context.Background(), "block:img1")
	openArgs, _ := json.Marshal(map[string]any{
		"items": []map[string]any{
			{"kind": "file", "name": "portrait.jpg", "path": imgPath},
			{"kind": "file", "name": "note.txt", "path": txtPath},
		},
		"index": 0,
	})
	_, _ = blk.Method(context.Background(), "open", openArgs)
	sc := captureText(t, blk)
	if !strings.Contains(sc, "image  10 x 16") {
		t.Fatalf("expected EXIF-rotated dims 10 x 16 in header:\n%s", sc)
	}
	// Verify ring buffer contains Kitty draw sequence positioned after sibling list.
	blk.mu.Lock()
	ringStr := string(blk.ring)
	blk.mu.Unlock()
	if !strings.Contains(ringStr, "\x1b_Ga=T,f=100,q=2,c=") {
		t.Fatal("expected Kitty APC sequence in output ring")
	}
	// Switch to note.txt and verify Kitty clear sequence was emitted.
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"]"}`))
	blk.mu.Lock()
	ringAfter := string(blk.ring)
	blk.mu.Unlock()
	if !strings.Contains(ringAfter, kittyClearSeq) {
		t.Fatal("expected Kitty clear sequence (a=d,d=A,q=2) when switching away from image")
	}

	// Half-block fallback option renders '▀'.
	hbRaw, _ := cr.Create(brand.FlavorViewerFile, json.RawMessage(`{"path":"`+imgPath+`","half_block":true}`))
	defer hbRaw.Close("request")
	_ = hbRaw.Start(context.Background(), "block:img-hb")
	if hb := captureText(t, hbRaw); !strings.Contains(hb, "▀") {
		t.Fatalf("expected half-block preview glyph, got:\n%s", hb)
	}
}

func TestViewerJSONSyntaxSiblingListAndTabSwitch(t *testing.T) {
	dir := t.TempDir()
	jPath := filepath.Join(dir, "minified.json")
	tPath := filepath.Join(dir, "readme.txt")
	_ = os.WriteFile(jPath, []byte(`{"comment":"hello","ok":true,"score":19.16,"none":null}`), 0o644)
	_ = os.WriteFile(tPath, []byte("plain"), 0o644)

	cr := NewCreator()
	blk, _ := cr.Create(brand.FlavorViewerFile, nil)
	defer blk.Close("request")
	_ = blk.Start(context.Background(), "block:js1")
	openArgs, _ := json.Marshal(map[string]any{
		"items": []map[string]any{
			{"kind": "file", "name": "readme.txt", "path": tPath},
			{"kind": "file", "name": "minified.json", "path": jPath},
		},
		"index": 1,
	})
	_, _ = blk.Method(context.Background(), "open", openArgs)

	sc := captureText(t, blk)
	if !strings.Contains(sc, "minified.json · 2 of 2") || !strings.Contains(sc, "json  1-") {
		t.Fatalf("expected minimal JSON header:\n%s", sc)
	}
	if !strings.Contains(sc, "❯ minified.json") || !strings.Contains(sc, "readme.txt") || !strings.Contains(sc, "│") {
		t.Fatalf("expected split sibling list with divider:\n%s", sc)
	}
	if !strings.Contains(sc, "tab text") {
		t.Fatalf("expected 'tab text' in footer:\n%s", sc)
	}
	// Verify syntax-highlighted ANSI color codes in VT capture.
	vt := captureVT(t, blk)
	if !strings.Contains(vt, "38;2;122;162;247") && !strings.Contains(vt, "38;5;") {
		t.Fatalf("expected ANSI syntax color codes in JSON VT output")
	}

	// Toggle sibling list off with 'n'.
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"n"}`))
	scNoList := captureText(t, blk)
	if strings.Contains(scNoList, "❯ minified.json") {
		t.Fatalf("expected sibling list hidden after 'n':\n%s", scNoList)
	}

	// Tab cycles json -> text -> hex -> json.
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"tab"}`))
	scText := captureText(t, blk)
	if !strings.Contains(scText, "tab hex") || !strings.Contains(scText, "text  1-") {
		t.Fatalf("expected raw text mode after first Tab:\n%s", scText)
	}
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"tab"}`))
	scHex := captureText(t, blk)
	if !strings.Contains(scHex, "00000000") || !strings.Contains(scHex, "hex  1-") {
		t.Fatalf("expected hex mode after second Tab:\n%s", scHex)
	}
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"tab"}`))
	scBack := captureText(t, blk)
	if !strings.Contains(scBack, "json  1-") {
		t.Fatalf("expected JSON mode after third Tab:\n%s", scBack)
	}
}

func TestViewerStreamingCSV150kRows(t *testing.T) {
	dir := t.TempDir()
	csvPath := filepath.Join(dir, "big.csv")
	var sb strings.Builder
	sb.Grow(8 * 1024 * 1024)
	sb.WriteString("id,city,country,population,score,notes\n")
	for i := 1; i <= 150000; i++ {
		fmt.Fprintf(&sb, "%d,City%06d,Country%02d,%d,%.2f,row-sample-payload\n", i, i, i%50, 1000+i, float64(i%100)+0.25)
	}
	if err := os.WriteFile(csvPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	cr := NewCreator()
	blk, _ := cr.Create(brand.FlavorViewerFile, nil)
	defer blk.Close("request")
	_ = blk.Start(context.Background(), "block:csv150k")

	start := time.Now()
	openArgs, _ := json.Marshal(map[string]any{
		"items": []map[string]any{{"kind": "file", "name": "big.csv", "path": csvPath}},
		"index": 0,
	})
	if _, err := blk.Method(context.Background(), "open", openArgs); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	t.Logf("opened 150,000-row CSV (%.2f MiB) in %v", float64(sb.Len())/(1<<20), elapsed)

	sc := captureText(t, blk)
	if !strings.Contains(sc, "/150000") {
		t.Fatalf("expected full 150000 row count (not truncated at 8 MiB):\n%s", sc)
	}
	if !strings.Contains(sc, "city") || !strings.Contains(sc, "City000001") {
		t.Fatalf("expected sticky header and first row:\n%s", sc)
	}

	// Jump to end and verify row 150000 renders with sticky header still visible.
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"end"}`))
	scEnd := captureText(t, blk)
	if !strings.Contains(scEnd, "150000/150000") || !strings.Contains(scEnd, "City150000") || !strings.Contains(scEnd, "city") {
		t.Fatalf("expected sticky header + row 150000 at end:\n%s", scEnd)
	}
}

func TestViewerNestedArchiveAndZipBombSafety(t *testing.T) {
	dir := t.TempDir()

	// Build nested inner.zip.
	var innerBuf bytes.Buffer
	izw := zip.NewWriter(&innerBuf)
	inf, _ := izw.Create("deep.txt")
	_, _ = inf.Write([]byte("HELLO_FROM_INNER_ZIP"))
	_ = izw.Close()

	// Build outer photos.zip containing about.txt, sub/cities.csv, and nested/inner.zip.
	outerPath := filepath.Join(dir, "photos.zip")
	var outerBuf bytes.Buffer
	ozw := zip.NewWriter(&outerBuf)
	af, _ := ozw.Create("about.txt")
	_, _ = af.Write([]byte("Nothing is unpacked to disk."))
	cf, _ := ozw.Create("sub/cities.csv")
	_, _ = cf.Write([]byte("name,pop\nTokyo,14000000\n"))
	nf, _ := ozw.Create("nested/inner.zip")
	_, _ = nf.Write(innerBuf.Bytes())
	_ = ozw.Close()
	_ = os.WriteFile(outerPath, outerBuf.Bytes(), 0o644)

	// Build zip bomb (2 MiB of zeros compressed to ~2 KiB -> ratio >> 100:1).
	bombPath := filepath.Join(dir, "too-big-inside.zip")
	var bombBuf bytes.Buffer
	bzw := zip.NewWriter(&bombBuf)
	bf, _ := bzw.Create("bomb.txt")
	_, _ = bf.Write(bytes.Repeat([]byte("A"), 2*1024*1024))
	_ = bzw.Close()
	_ = os.WriteFile(bombPath, bombBuf.Bytes(), 0o644)

	// Build truncated tar.gz.
	cutPath := filepath.Join(dir, "cut-off.tar.gz")
	var cutBuf bytes.Buffer
	gzw := gzip.NewWriter(&cutBuf)
	tw := tar.NewWriter(gzw)
	_ = tw.WriteHeader(&tar.Header{Name: "partial.txt", Mode: 0o644, Size: 1000})
	_, _ = tw.Write([]byte("short"))
	// Deliberately truncate gzip stream mid-record.
	_ = os.WriteFile(cutPath, cutBuf.Bytes()[:len(cutBuf.Bytes())/2], 0o644)

	cr := NewCreator()
	blk, _ := cr.Create(brand.FlavorViewerFile, nil)
	defer blk.Close("request")
	_ = blk.Start(context.Background(), "block:arc1")

	openArgs, _ := json.Marshal(map[string]any{
		"items": []map[string]any{
			{"kind": "file", "name": "photos.zip", "path": outerPath},
			{"kind": "file", "name": "too-big-inside.zip", "path": bombPath},
			{"kind": "file", "name": "cut-off.tar.gz", "path": cutPath},
		},
		"index": 0,
	})
	_, _ = blk.Method(context.Background(), "open", openArgs)

	// Outer archive opens directly into about.txt with breadcrumb and 'backspace out'.
	sc := captureText(t, blk)
	if !strings.Contains(sc, "photos.zip · about.txt · 1 of 3") || !strings.Contains(sc, "Nothing is unpacked to disk.") || !strings.Contains(sc, "backspace out") {
		t.Fatalf("expected outer archive drill-in view:\n%s", sc)
	}

	// Move to sub/cities.csv, then nested/inner.zip, and press Enter to drill in.
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"]"}`))
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"]"}`))
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"enter"}`))
	scInner := captureText(t, blk)
	if !strings.Contains(scInner, "inner.zip") || !strings.Contains(scInner, "deep.txt") || !strings.Contains(scInner, "HELLO_FROM_INNER_ZIP") {
		t.Fatalf("expected nested inner.zip drill-in:\n%s", scInner)
	}

	// Backspace pops back to photos.zip, then backspace pops back to sibling file list.
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"backspace"}`))
	scPop1 := captureText(t, blk)
	if !strings.Contains(scPop1, "photos.zip") || strings.Contains(scPop1, "HELLO_FROM_INNER_ZIP") {
		t.Fatalf("expected popped back to photos.zip:\n%s", scPop1)
	}
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"backspace"}`))

	// Advance to zip bomb -> safe error message, no crash/OOM.
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"]"}`))
	scBomb := captureText(t, blk)
	if !strings.Contains(strings.ToLower(scBomb), "ratio") && !strings.Contains(strings.ToLower(scBomb), "limit") {
		t.Fatalf("expected zip-bomb safety error, got:\n%s", scBomb)
	}

	// Advance to cut-off.tar.gz -> safe error message, no panic.
	_, _ = blk.Method(context.Background(), "send_key", json.RawMessage(`{"key":"]"}`))
	scCut := captureText(t, blk)
	if !strings.Contains(strings.ToLower(scCut), "truncated") && !strings.Contains(strings.ToLower(scCut), "invalid") && !strings.Contains(strings.ToLower(scCut), "eof") {
		t.Fatalf("expected truncated archive error, got:\n%s", scCut)
	}
}
