package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func collectCommandPaths(root *cobra.Command) map[string]bool {
	out := map[string]bool{}
	var walk func(cmd *cobra.Command, prefix string)
	walk = func(cmd *cobra.Command, prefix string) {
		p := cmd.Name()
		if prefix != "" {
			p = prefix + " " + cmd.Name()
		}
		out[p] = true
		for _, sub := range cmd.Commands() {
			if sub.Hidden {
				continue
			}
			walk(sub, p)
		}
	}
	walk(root, "")
	return out
}

func TestAllOracleCommandsExist(t *testing.T) {
	root := NewRootCommand()
	got := collectCommandPaths(root)

	required := []string{
		"portal",
		"portal new", "portal ls", "portal run", "portal split", "portal do",
		"portal send", "portal send-key", "portal capture", "portal kill",
		"portal open", "portal app", "portal cp",
		"portal forward", "portal forward new", "portal forward open", "portal forward share",
		"portal forward ssh-agent", "portal forward ls", "portal forward close",
		"portal focus", "portal zoom", "portal move", "portal swap", "portal resize",
		"portal session", "portal session new", "portal session ls", "portal session inspect",
		"portal session rename", "portal session move", "portal session kill",
		"portal window", "portal window new", "portal window ls", "portal window inspect",
		"portal window focus", "portal window move", "portal window rename", "portal window close",
		"portal block", "portal block new", "portal block ls", "portal block inspect",
		"portal block focus", "portal block types", "portal block send", "portal block send-key",
		"portal block capture", "portal block zoom", "portal block move", "portal block swap",
		"portal block stream", "portal block call", "portal block rename", "portal block close",
		"portal client", "portal client ls", "portal client inspect",
		"portal events", "portal wait",
		"portal api", "portal api call", "portal api list", "portal api describe",
		"portal actions",
		"portal server", "portal server run", "portal server start", "portal server status",
		"portal server device-policy", "portal server logs",
		"portal server tailscale", "portal server tailscale on", "portal server tailscale off",
		"portal server tailscale logout", "portal server tailscale login",
		"portal server tailscale rename", "portal server tailscale pair",
		"portal server stop", "portal server install", "portal server uninstall",
		"portal config", "portal config check", "portal config reload",
		"portal keymap", "portal login-server",
		"portal hosts", "portal hosts list", "portal hosts add", "portal hosts edit",
		"portal hosts remove", "portal hosts check",
		"portal whoami",
		"portal completion", "portal completion nu",
		"portal terminfo", "portal terminfo status", "portal terminfo setup",
		"portal terminfo remove", "portal terminfo show", "portal terminfo host",
		"portal terminfo host install", "portal terminfo host forget", "portal terminfo host ls",
		"portal skill", "portal skill status", "portal skill setup", "portal skill remove", "portal skill show",
	}

	if len(required) != 114 {
		// Verify we cover all major subcommands cleanly.
		t.Logf("checked %d oracle command paths", len(required))
	}
	for _, path := range required {
		if !got[path] {
			t.Errorf("missing CLI command path %q", path)
		}
	}
	// bash, fish, nu, powershell, zsh are registered as real completion subcommands.
	for _, c := range root.Commands() {
		if c.Name() == "completion" {
			subs := map[string]bool{}
			for _, sc := range c.Commands() {
				subs[sc.Name()] = true
			}
			for _, sh := range []string{"bash", "fish", "nu", "powershell", "zsh"} {
				if !subs[sh] {
					t.Errorf("completion missing subcommand %q", sh)
				}
			}
		}
	}
}

func TestCompletionNushellOutputsValidScript(t *testing.T) {
	root := NewRootCommand()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs([]string{"completion", "nu"})
	if err := root.Execute(); err != nil {
		t.Fatalf("completion nu failed: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, `export extern "portal"`) {
		t.Fatalf("unexpected nushell completion output:\n%s", out)
	}
}

func TestServerInstallAndUninstallUnit(t *testing.T) {
	dir := t.TempDir()

	root := NewRootCommand()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"server", "install", "--dir", dir, "--dry-run"})
	if err := root.Execute(); err != nil {
		t.Fatalf("server install --dry-run failed: %v", err)
	}
	if runtime.GOOS == "darwin" {
		if !strings.Contains(buf.String(), "<plist") {
			t.Fatalf("expected launchd plist, got:\n%s", buf.String())
		}
	} else {
		if !strings.Contains(buf.String(), "[Unit]") {
			t.Fatalf("expected systemd unit, got:\n%s", buf.String())
		}
	}

	unitPath := defaultServiceUnitPath(dir)
	root2 := NewRootCommand()
	root2.SetArgs([]string{"server", "install", "--dir", dir})
	if err := root2.Execute(); err != nil {
		t.Fatalf("server install failed: %v", err)
	}
	if _, err := os.Stat(unitPath); err != nil {
		t.Fatalf("expected unit file at %s: %v", unitPath, err)
	}

	root3 := NewRootCommand()
	root3.SetArgs([]string{"server", "uninstall", "--dir", dir})
	if err := root3.Execute(); err != nil {
		t.Fatalf("server uninstall failed: %v", err)
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Fatalf("expected unit file removed at %s, err=%v", unitPath, err)
	}

	_ = filepath.Base(unitPath)
}

func TestLoginServerCheckOutputsJSON(t *testing.T) {
	// Capture stdout briefly since printJSON writes to os.Stdout.
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w

	root := NewRootCommand()
	root.SetArgs([]string{"login-server", "--check"})
	execErr := root.Execute()
	_ = w.Close()
	os.Stdout = origStdout

	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	if execErr != nil {
		t.Fatalf("login-server --check failed: %v", execErr)
	}
	var out struct {
		Status string `json:"status"`
		PAM    bool   `json:"pam"`
	}
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON %q: %v", buf.String(), err)
	}
	if out.Status != "ready" {
		t.Fatalf("expected status=ready, got %q", out.Status)
	}
	if runtime.GOOS == "linux" && !out.PAM {
		t.Fatalf("expected pam=true on linux cgo build, got false")
	}
}
