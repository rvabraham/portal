package cli

import (
	"bytes"
	"encoding/json"
	"io"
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

func TestRev69ActionsJSONKeysAndMicrophoneFromFlag(t *testing.T) {
	// Capture os.Stdout because printJSON writes to stdout directly.
	// Drain the pipe concurrently so output larger than the pipe buffer never blocks.
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	outCh := make(chan []byte, 1)
	errCh := make(chan error, 1)
	go func() {
		data, rerr := io.ReadAll(r)
		outCh <- data
		errCh <- rerr
	}()

	root := NewRootCommand()
	root.SetArgs([]string{"actions", "--json"})
	execErr := root.Execute()
	_ = w.Close()
	os.Stdout = origStdout

	out := <-outCh
	readErr := <-errCh
	_ = r.Close()
	if execErr != nil {
		t.Fatalf("actions --json failed: %v", execErr)
	}
	if readErr != nil {
		t.Fatal(readErr)
	}
	var parsed struct {
		Actions []struct {
			Name string `json:"name"`
			Keys []struct {
				Key   string `json:"key"`
				Title string `json:"title"`
			} `json:"keys"`
		} `json:"actions"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("invalid actions --json output: %v", err)
	}
	if len(parsed.Actions) != 84 {
		t.Fatalf("expected 84 actions, got %d", len(parsed.Actions))
	}
	withKeys := 0
	for _, a := range parsed.Actions {
		if len(a.Keys) > 0 {
			withKeys++
		}
	}
	if withKeys != 49 {
		t.Fatalf("expected 49 actions with keys projected, got %d", withKeys)
	}

	var helpBuf bytes.Buffer
	root = NewRootCommand()
	root.SetOut(&helpBuf)
	root.SetErr(&helpBuf)
	root.SetArgs([]string{"microphone", "install", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("microphone install --help failed: %v", err)
	}
	if !strings.Contains(helpBuf.String(), "--from") {
		t.Fatalf("microphone install --help missing --from flag:\n%s", helpBuf.String())
	}
}
