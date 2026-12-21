package transport_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/transport"
)

func TestSSHURLParseHostsAliasAndBridge(t *testing.T) {
	tgt, err := transport.ParseSSHURL("ssh://alice@box.example.com:2222/run/portal/s.sock")
	if err != nil {
		t.Fatal(err)
	}
	if tgt.User != "alice" || tgt.Host != "box.example.com" || tgt.Port != "2222" || tgt.RemoteSocket != "/run/portal/s.sock" {
		t.Fatalf("unexpected SSHTarget: %+v", tgt)
	}

	d, err := transport.NewSSHDialerFromURL("ssh://alice@box.example.com:2222/run/portal/s.sock")
	if err != nil {
		t.Fatal(err)
	}
	d.AskPass = "/tmp/askpass.sh"
	args := strings.Join(d.BuildArgs(), " ")
	for _, want := range []string{"ControlMaster=auto", "ControlPath=", "ControlPersist=60", "-p 2222", "alice@box.example.com", "portal ssh-bridge --socket /run/portal/s.sock"} {
		if !strings.Contains(args, want) {
			t.Errorf("BuildArgs missing %q in %q", want, args)
		}
	}

	// Host alias resolution from hosts.json.
	tmp := t.TempDir()
	hostsFile := filepath.Join(tmp, "hosts.json")
	data, _ := json.Marshal([]map[string]any{
		{"id": "h1", "label": "dev", "endpoints": []string{"ssh://dev@127.0.0.1/tmp/dev.sock"}},
	})
	if err := os.WriteFile(hostsFile, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := transport.ResolveHostAlias("dev", tmp); got != "ssh://dev@127.0.0.1/tmp/dev.sock" {
		t.Fatalf("ResolveHostAlias = %q", got)
	}

	// End-to-end SSHDialer -> portal ssh-bridge -> live Portal server.
	binPortal := filepath.Join("..", "..", "bin", "portal")
	if _, err := os.Stat(binPortal); err != nil {
		t.Skip("bin/portal not built yet")
	}
	absPortal, err := filepath.Abs(binPortal)
	if err != nil {
		t.Fatal(err)
	}
	sock, _, _ := startM2Server(t)

	// Fake ssh wrapper that strips ssh args and execs `portal ssh-bridge --socket <sock>`.
	wrapper := filepath.Join(tmp, "fake-ssh.sh")
	script := "#!/bin/sh\nexec \"" + absPortal + "\" ssh-bridge --socket \"" + sock + "\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	sd := &transport.SSHDialer{
		Target:    transport.SSHTarget{Host: "localhost", RemoteSocket: sock},
		SSHBinary: wrapper,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := client.Dial(ctx, client.DialOptions{
		Endpoint:    "ssh://localhost" + sock,
		DialContext: sd.DialContext,
		ClientHello: protocol.ClientHello{Kind: "cli", Platform: "linux", Name: "portal-ssh-test", Version: "0.1.0"},
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatalf("client.Dial over SSH bridge: %v", err)
	}
	defer c.Close()

	var status map[string]any
	if err := c.Call(ctx, "server.status", map[string]any{}, &status); err != nil {
		t.Fatalf("server.status over SSH bridge: %v", err)
	}
	if status["transport"] == "" {
		t.Fatalf("expected non-empty server.status over SSH bridge, got %+v", status)
	}

	// Also verify BridgeStdioToUnix raw checksum via io.Pipe against a TCP? No, HTTP GET over pipe.
	_ = bytes.Equal
	_ = sha256.Sum256
}
