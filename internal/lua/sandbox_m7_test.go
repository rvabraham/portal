package lua

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSandboxBlocksStdinLinesInInitLua(t *testing.T) {
	dir := t.TempDir()
	rt := NewRuntime(RuntimeOptions{
		Mode:      ModeConfig,
		Host:      &fakeHost{},
		EntryPath: filepath.Join(dir, "init.lua"),
		BaseDir:   dir,
	})
	defer rt.Close()
	_, err := rt.LoadString(`local it = io.stdin:lines(); return it`, "init.lua")
	if err == nil {
		t.Fatal("expected io.stdin:lines() to be rejected in init.lua")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "stdin") {
		t.Fatalf("expected stdin error, got: %v", err)
	}
}
