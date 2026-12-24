package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestRev69CompletionSubcommandsAndKeymapHelp(t *testing.T) {
	root := NewRootCommand()
	for _, sh := range []string{"bash", "fish", "nu", "powershell", "zsh"} {
		var buf bytes.Buffer
		root.SetOut(&buf)
		root.SetErr(&buf)
		root.SetArgs([]string{"completion", sh})
		if err := root.Execute(); err != nil {
			t.Fatalf("completion %s failed: %v", sh, err)
		}
		if buf.Len() == 0 {
			t.Fatalf("completion %s produced empty output", sh)
		}
	}

	var kmBuf bytes.Buffer
	root = NewRootCommand()
	root.SetOut(&kmBuf)
	root.SetErr(&kmBuf)
	root.SetArgs([]string{"keymap", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("keymap --help failed: %v", err)
	}
	if !strings.Contains(kmBuf.String(), "block type") {
		t.Fatalf("keymap --help missing block type documentation:\n%s", kmBuf.String())
	}
}

func TestRev69ResolveShadowedHost(t *testing.T) {
	gf := &GlobalFlags{}
	local := "unix:///tmp/test.sock"
	resolveShadowedHost(gf, &local, "block")
	if gf.Host != "unix:///tmp/test.sock" || local != "" {
		t.Fatalf("expected unix:// host promoted to gf.Host, got gf=%q local=%q", gf.Host, local)
	}

	origArgs := os.Args
	defer func() { os.Args = origArgs }()
	os.Args = []string{"portal", "--host", "myalias", "block", "new", "com.superlogical.terminal.shell"}
	gf2 := &GlobalFlags{}
	local2 := "myalias"
	resolveShadowedHost(gf2, &local2, "block")
	if gf2.Host != "myalias" || local2 != "" {
		t.Fatalf("expected global --host alias promoted to gf.Host, got gf=%q local=%q", gf2.Host, local2)
	}

	// Subcommand --host after "block" stays local.
	os.Args = []string{"portal", "block", "new", "--host", "peer1", "com.superlogical.terminal.shell"}
	gf3 := &GlobalFlags{}
	local3 := "peer1"
	resolveShadowedHost(gf3, &local3, "block")
	if gf3.Host != "" || local3 != "peer1" {
		t.Fatalf("expected subcommand --host to remain local, got gf=%q local=%q", gf3.Host, local3)
	}
}
