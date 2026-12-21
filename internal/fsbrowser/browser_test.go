package fsbrowser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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

	// Initial list view shows alpha and hello.txt, hides .secret.
	screen := capText()
	if !strings.Contains(screen, "alpha") || !strings.Contains(screen, "hello.txt") {
		t.Fatalf("expected alpha and hello.txt in screen:\n%s", screen)
	}
	if strings.Contains(screen, ".secret") {
		t.Fatalf("expected .secret hidden initially:\n%s", screen)
	}

	// Toggle hidden files with '.'.
	b.HandleInput(".")
	if !strings.Contains(capText(), ".secret") {
		t.Fatalf("expected .secret after toggling hidden:\n%s", capText())
	}
	b.HandleInput(".")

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
	if len(emitted) == 0 || emitted[0] != "terminal.clipboard_written" {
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

	// SGR mouse wheel up selects alpha; double-click enters alpha.
	b.HandleInput("\x1b[<64;10;3M")
	sel, _ = b.Selected()
	if sel.Name != "alpha" {
		t.Fatalf("expected alpha after mouse wheel up, got %+v", sel)
	}
	b.HandleInput("v") // back to list view for x=5 hit test
	b.HandleInput("\x1b[<0;5;3M")
	b.HandleInput("\x1b[<0;5;3M")
	if b.Dir() != sub {
		t.Fatalf("expected double-click to enter %s, got %s", sub, b.Dir())
	}

	// Drag from row 2 (inside.md) returns file item.
	items := b.Drag(5, 2)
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
}
