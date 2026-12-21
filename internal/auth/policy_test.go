package auth

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/rvabraham/portal/internal/protocol"
)

func TestDefaultPolicyFailClosedOnNetwork(t *testing.T) {
	p := DefaultPolicy()
	uid := 1000
	local := protocol.Principal{Kind: "local_user", Transport: "unix", UID: &uid, Display: "alice"}
	anonNet := protocol.Principal{Kind: "anonymous", Transport: "tcp", Display: "anonymous"}
	tlsUser := protocol.Principal{Kind: "tls_cert", Transport: "tls", Display: "bob"}
	tailnet := protocol.Principal{Kind: "tailnet_user", Transport: "tailnet", Display: "alice@example"}
	paired := protocol.Principal{Kind: "paired_device", Transport: "pairing", Display: "laptop"}
	empty := protocol.Principal{}

	if !p.EvaluateConnection(local, false).Allowed {
		t.Fatal("expected local unix peer_credentials to be allowed")
	}
	for name, pr := range map[string]protocol.Principal{
		"anonymous_tcp": anonNet,
		"tls_user":      tlsUser,
		"tailnet":       tailnet,
		"paired":        paired,
		"empty":         empty,
	} {
		if d := p.EvaluateConnection(pr, true); d.Allowed {
			t.Errorf("%s should be denied by default fail-closed policy", name)
		}
	}
	// Missing transport metadata fails closed even if caller passes isNetwork=false.
	if IsNetworkPrincipal(empty) != true {
		t.Fatal("empty transport must classify as network (fail closed)")
	}
	if d := p.EvaluateMethod(local, "server.stop", false); !d.Allowed {
		t.Fatalf("local server.stop should be allowed: %s", d.Reason)
	}
	if d := p.EvaluateMethod(tlsUser, "server.pairing.open", true); d.Allowed {
		t.Fatal("network server.pairing.open must be denied")
	}
}

func TestPolicyNetworkAllowAndLocalOnlyEnforcement(t *testing.T) {
	p := DefaultPolicy()
	p.AllowNetwork = true
	p.AllowTailnet = true
	p.AllowPairing = true
	p.AllowSSH = true
	p.AllowedPrincipals = []string{"alice", "laptop"}
	p.DeniedMethods = []string{"session.destroy"}

	aliceTLS := protocol.Principal{Kind: "tls_cert", Transport: "tls", Display: "alice"}
	eveTLS := protocol.Principal{Kind: "tls_cert", Transport: "tls", Display: "eve"}
	anon := protocol.Principal{Kind: "anonymous", Transport: "tls", Display: "alice"}

	if !p.EvaluateConnection(aliceTLS, true).Allowed {
		t.Fatal("expected alice over tls to be allowed")
	}
	if p.EvaluateConnection(eveTLS, true).Allowed {
		t.Fatal("expected eve to be denied by allowed_principals")
	}
	if p.EvaluateConnection(anon, true).Allowed {
		t.Fatal("expected anonymous to be denied even with AllowNetwork=true")
	}
	if p.EvaluateMethod(aliceTLS, "server.tailscale.enable", true).Allowed {
		t.Fatal("local-only method must be denied over network")
	}
	if p.EvaluateMethod(aliceTLS, "server.stop", true).Allowed {
		t.Fatal("server.stop must be denied over network")
	}
	if p.EvaluateMethod(aliceTLS, "session.destroy", true).Allowed {
		t.Fatal("explicitly denied method must be rejected")
	}
	if !p.EvaluateMethod(aliceTLS, "session.list", true).Allowed {
		t.Fatal("session.list should be allowed for alice")
	}
}

func TestPolicyNilAndLoadErrorFailClosed(t *testing.T) {
	var nilPol *Policy
	if nilPol.EvaluateConnection(protocol.Principal{Kind: "local_user", Transport: "unix"}, false).Allowed {
		t.Fatal("nil policy must fail closed")
	}
	bad := DenyAllPolicy(errors.New("corrupt"))
	if bad.EvaluateMethod(protocol.Principal{Kind: "local_user", Transport: "unix"}, "server.status", false).Allowed {
		t.Fatal("corrupt policy must fail closed")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPolicyFile(path)
	if err == nil {
		t.Fatal("expected error loading invalid json")
	}
	if p.EvaluateConnection(protocol.Principal{Kind: "local_user", Transport: "unix"}, false).Allowed {
		t.Fatal("invalid policy file must return fail-closed policy")
	}
}

func TestPolicyAllowAudioTunnelsAndWildcard(t *testing.T) {
	p := DefaultPolicy()
	p.AllowAudio = false
	p.AllowTunnels = false
	p.AllowedMethods = []string{"session.*", "server.status"}
	uid := 1000
	local := protocol.Principal{Kind: "local_user", Transport: "unix", UID: &uid, Display: "alice"}

	if p.EvaluateMethod(local, "com.superlogical.audio.status", false).Allowed {
		t.Fatal("audio method should be denied when AllowAudio=false")
	}
	if p.EvaluateMethod(local, "com.superlogical.tunnel.info", false).Allowed {
		t.Fatal("tunnel method should be denied when AllowTunnels=false")
	}
	if !p.EvaluateMethod(local, "session.list", false).Allowed {
		t.Fatal("session.list should match session.*")
	}
	if p.EvaluateMethod(local, "block_creator.list", false).Allowed {
		t.Fatal("method outside allowed_methods should be denied")
	}
}

func TestEnforcerSetNilFailsClosed(t *testing.T) {
	e := NewEnforcer(DefaultPolicy())
	e.Set(nil)
	if e.AllowConnection(protocol.Principal{Kind: "local_user", Transport: "unix"}, false).Allowed {
		t.Fatal("Enforcer.Set(nil) must fail closed")
	}
}
