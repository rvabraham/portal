package fsbrowser

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFSBrowserVTGoldenHarness(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "alpha")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hi portal\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".secret"), []byte("hidden"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "inside.md"), []byte("# inside\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var opened []string
	var emitted []string
	var titles []string
	var closed atomic.Bool
	b, err := New(Options{
		Dir:  root,
		Cols: 90,
		Rows: 18,
		OpenFn: func(path string) error {
			opened = append(opened, path)
			return nil
		},
		EmitFn: func(name string, payload any) {
			emitted = append(emitted, name)
			if name == "title_changed" {
				if m, ok := payload.(map[string]any); ok {
					titles = append(titles, m["title"].(string))
				}
			}
		},
		CloseFn: func() {
			closed.Store(true)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	capText := func() string {
		t.Helper()
		raw, err := b.Capture("text", false, true)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	// Initial list view shows alpha and hello.txt, hides .secret, reports 1 hidden + footer hints.
	screen := capText()
	if !strings.Contains(screen, "alpha") || !strings.Contains(screen, "hello.txt") {
		t.Fatalf("expected alpha and hello.txt in screen:\n%s", screen)
	}
	if !strings.Contains(screen, "1/2 · 1 hidden") {
		t.Fatalf("expected hidden count in header:\n%s", screen)
	}
	if !strings.Contains(screen, "enter open") || !strings.Contains(screen, "/ filter") || !strings.Contains(screen, "q close") {
		t.Fatalf("expected minimal dotted footer hints:\n%s", screen)
	}
	if strings.Contains(screen, ".secret") {
		t.Fatalf("expected .secret hidden initially:\n%s", screen)
	}
	if len(titles) == 0 {
		t.Fatal("expected initial title_changed event")
	}

	// Toggle hidden files with '.'.
	b.HandleInput(".")
	if !strings.Contains(capText(), ".secret") {
		t.Fatalf("expected .secret after toggling hidden:\n%s", capText())
	}
	b.HandleInput(".")

	// Live filter with '/'.
	b.HandleInput("/hel")
	fScreen := capText()
	if !strings.Contains(fScreen, "hello.txt") || strings.Contains(fScreen, "alpha/") {
		t.Fatalf("expected live filter to keep only hello.txt:\n%s", fScreen)
	}
	// Esc clears filter.
	b.HandleInput("\x1b")
	if !strings.Contains(capText(), "alpha/") {
		t.Fatalf("expected alpha/ restored after clearing filter:\n%s", capText())
	}

	// Toggle column view with 'v' and verify preview column shows child directory.
	b.HandleInput("v")
	colScreen := capText()
	if !strings.Contains(colScreen, "columns") || !strings.Contains(colScreen, "inside.md") {
		t.Fatalf("expected column view with inside.md preview:\n%s", colScreen)
	}

	// Move down to hello.txt, yank path, and open with default program.
	b.HandleInput("j")
	sel, ok := b.Selected()
	if !ok || sel.Name != "hello.txt" {
		t.Fatalf("expected hello.txt selected, got %+v", sel)
	}
	b.HandleInput("y")
	foundClip := false
	for _, ev := range emitted {
		if ev == "terminal.clipboard_written" {
			foundClip = true
			break
		}
	}
	if !foundClip {
		t.Fatalf("expected clipboard_written event, got %v", emitted)
	}
	b.HandleInput("\r")
	if len(opened) != 1 || filepath.Base(opened[0]) != "hello.txt" {
		t.Fatalf("expected hello.txt opened, got %v", opened)
	}

	// Inline rename hello.txt -> renamed.txt.
	b.HandleInput("r")
	for range "hello.txt" {
		b.HandleInput("\x7f")
	}
	b.HandleInput("renamed.txt\r")
	if _, err := os.Stat(filepath.Join(root, "renamed.txt")); err != nil {
		t.Fatalf("expected renamed.txt to exist: %v", err)
	}

	// SGR mouse wheel up selects alpha; double-click enters alpha (row 1 = SGR row 2).
	b.HandleInput("\x1b[<64;10;2M")
	sel, _ = b.Selected()
	if sel.Name != "alpha" {
		t.Fatalf("expected alpha after mouse wheel up, got %+v", sel)
	}
	b.HandleInput("v") // back to list view for x=5 hit test
	titlesBefore := len(titles)
	b.HandleInput("\x1b[<0;5;2M")
	b.HandleInput("\x1b[<0;5;2M")
	if b.Dir() != sub {
		t.Fatalf("expected double-click to enter %s, got %s", sub, b.Dir())
	}
	if len(titles) <= titlesBefore || !strings.HasSuffix(titles[len(titles)-1], "alpha") {
		t.Fatalf("expected title_changed on cd into alpha, got %v", titles)
	}

	// Drag from row 1 (inside.md) returns file item.
	items := b.Drag(5, 1)
	if len(items) != 1 || items[0].Kind != "file" || items[0].Name != "inside.md" {
		t.Fatalf("unexpected drag items: %+v", items)
	}

	// Drop same-host file copies it into current directory (alpha).
	srcCopy := filepath.Join(t.TempDir(), "dropped.txt")
	if err := os.WriteFile(srcCopy, []byte("from drop"), 0o644); err != nil {
		t.Fatal(err)
	}
	sends, err := b.Drop([]DragItem{{Kind: "file", Name: "dropped.txt", Path: srcCopy}})
	if err != nil || len(sends) != 0 {
		t.Fatalf("Drop same-host sends=%v err=%v", sends, err)
	}
	if _, err := os.Stat(filepath.Join(sub, "dropped.txt")); err != nil {
		t.Fatalf("expected dropped.txt copied into %s: %v", sub, err)
	}

	// Drop remote item (no Path) returns upload send spec.
	sends, err = b.Drop([]DragItem{{Kind: "file", Name: "remote.bin"}})
	if err != nil || len(sends) != 1 || !strings.HasPrefix(sends[0].Ref, "upload:") {
		t.Fatalf("Drop remote sends=%+v err=%v", sends, err)
	}

	// Go back to parent with 'h'.
	b.HandleInput("h")
	if b.Dir() != root {
		t.Fatalf("expected parent dir %s, got %s", root, b.Dir())
	}

	// Pressing 'q' invokes CloseFn.
	b.HandleInput("q")
	deadline := time.Now().Add(time.Second)
	for !closed.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !closed.Load() {
		t.Fatal("expected 'q' to invoke CloseFn")
	}
}

func TestFSBrowserFormattingSymlinksAndEmpty(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "doc.docx"), make([]byte, 3400), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "pic.jpg"), make([]byte, 100), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "arc.zip"), make([]byte, 200), 0o644)
	_ = os.Symlink("doc.docx", filepath.Join(dir, "valid-link"))
	_ = os.Symlink("nowhere", filepath.Join(dir, "broken-link"))

	entries, hidden, err := ReadDirWithHiddenCount(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if hidden != 0 || len(entries) != 5 {
		t.Fatalf("unexpected entries=%d hidden=%d", len(entries), hidden)
	}
	if got := HumanSize(3400); got != "3.3k" {
		t.Fatalf("HumanSize(3400)=%q, want 3.3k", got)
	}
	var sawValid, sawBroken bool
	for _, e := range entries {
		switch e.Name {
		case "valid-link":
			sawValid = e.IsLink && !e.LinkBroken && Classify(e) == KindLink
		case "broken-link":
			sawBroken = e.IsLink && e.LinkBroken && Classify(e) == KindBrokenLink
		}
	}
	if !sawValid || !sawBroken {
		t.Fatalf("expected valid and broken symlink classification (valid=%v broken=%v)", sawValid, sawBroken)
	}

	b, err := New(Options{Dir: dir, Cols: 100, Rows: 15})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	raw, _ := b.Capture("text", false, true)
	sc := string(raw)
	if !strings.Contains(sc, "3.3k") || !strings.Contains(sc, "-> doc.docx") || !strings.Contains(sc, "-> nowhere") || !strings.Contains(sc, "rw-r--r--") {
		t.Fatalf("expected human size, symlink targets, and 9-char perms:\n%s", sc)
	}

	// Empty directory renders "(empty)" and "0/0".
	empty := t.TempDir()
	eb, err := New(Options{Dir: empty, Cols: 80, Rows: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer eb.Close()
	eraw, _ := eb.Capture("text", false, true)
	esc := string(eraw)
	if !strings.Contains(esc, "(empty)") || !strings.Contains(esc, "0/0") {
		t.Fatalf("expected (empty) and 0/0:\n%s", esc)
	}
}
