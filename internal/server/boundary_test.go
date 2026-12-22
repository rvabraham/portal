package server_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var forbiddenImportSubstrings = []string{
	"internal/terminal",
	"internal/ghostty",
	"internal/viewer",
	"go.mitchellh.com/libghostty",
	"github.com/creack/pty",
}

var forbiddenTermRe = regexp.MustCompile(`(?i)\b(terminal|terminals|ghostty|libghostty|pty|ptys|vt|shell)\b`)

// TestGenericWindowServerBoundary enforces the core architectural invariant:
// internal/server is a pure generic window server with zero concept of a
// terminal, PTY, VT emulator, or libghostty.
func TestGenericWindowServerBoundary(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read internal/server: %v", err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		f, err := parser.ParseFile(fset, name, raw, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbiddenImportSubstrings {
				if strings.Contains(p, bad) {
					t.Errorf("%s imports forbidden package %q", filepath.Join("internal/server", name), p)
				}
			}
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if m := forbiddenTermRe.FindString(line); m != "" {
				t.Errorf("%s:%d contains forbidden terminal/pty/vt reference %q: %s",
					filepath.Join("internal/server", name), i+1, m, strings.TrimSpace(line))
			}
		}
	}
	if checked == 0 {
		t.Fatal("expected at least one non-test .go file in internal/server")
	}
}
