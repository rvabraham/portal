// Package auth implements fail-closed device policy evaluation for Portal
// listeners and control API dispatch.
package auth

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/rvabraham/portal/internal/protocol"
)

// Decision is the result of a policy evaluation.
type Decision struct {
	Allowed bool
	Reason  string
}

func allow() Decision          { return Decision{Allowed: true} }
func deny(r string) Decision   { return Decision{Allowed: false, Reason: r} }

// Policy configures listener admission and control API access rules.
// Network listeners fail closed by default: anonymous callers, unknown
// transports, and local-only methods over network transports are denied
// unless explicitly enabled.
type Policy struct {
	// Enabled activates policy enforcement. When false, listener admission
	// still enforces local-only method protection and explicit network flags.
	Enabled bool `json:"enabled"`

	// AllowNetwork permits non-local listeners to accept authenticated callers.
	// Defaults to false (fail closed).
	AllowNetwork bool `json:"allow_network"`
	// AllowAnonymous permits anonymous callers on network listeners.
	// Defaults to false (fail closed).
	AllowAnonymous bool `json:"allow_anonymous"`
	// AllowTailnet permits Tailscale tailnet connections.
	AllowTailnet bool `json:"allow_tailnet"`
	// AllowPairing permits pairing helper connections and server.pairing.*.
	AllowPairing bool `json:"allow_pairing"`
	// AllowSSH permits SSH-tunneled connections.
	AllowSSH bool `json:"allow_ssh"`
	// AllowLocalOnlyOverNetwork allows local-only methods over network links.
	// Defaults to false (fail closed).
	AllowLocalOnlyOverNetwork bool `json:"allow_local_only_over_network"`
	// AllowAudio enables com.superlogical.audio.* methods.
	AllowAudio bool `json:"allow_audio"`
	// AllowTunnels enables com.superlogical.tunnel.* methods.
	AllowTunnels bool `json:"allow_tunnels"`

	// AllowedTransports restricts network transports when non-empty.
	AllowedTransports []string `json:"allowed_transports,omitempty"`
	// AllowedPrincipals restricts caller display names/IDs when non-empty.
	AllowedPrincipals []string `json:"allowed_principals,omitempty"`
	// AllowedMethods restricts API methods when non-empty (exact or "prefix.*").
	AllowedMethods []string `json:"allowed_methods,omitempty"`
	// DeniedMethods explicitly blocks API methods (exact or "prefix.*").
	DeniedMethods []string `json:"denied_methods,omitempty"`

	// loadErr records a parse/read error so the evaluator fails closed.
	loadErr error
}

// DefaultPolicy returns the fail-closed default policy: local Unix peer
// credentials are permitted, while network access and local-only methods
// over network transports are denied unless explicitly enabled.
func DefaultPolicy() *Policy {
	return &Policy{
		Enabled:                   true,
		AllowNetwork:              false,
		AllowAnonymous:            false,
		AllowTailnet:              false,
		AllowPairing:              false,
		AllowSSH:                  false,
		AllowLocalOnlyOverNetwork: false,
		AllowAudio:                true,
		AllowTunnels:              true,
	}
}

// DenyAllPolicy returns a policy that rejects every connection and method.
func DenyAllPolicy(reason error) *Policy {
	return &Policy{
		Enabled: true,
		loadErr: reason,
	}
}

// LoadPolicyFile reads a JSON policy file. Missing file returns DefaultPolicy;
// symlinks, group/world-writable files, malformed or unreadable files fail
// closed via DenyAllPolicy.
func LoadPolicyFile(path string) (*Policy, error) {
	if path == "" {
		return DefaultPolicy(), nil
	}
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultPolicy(), nil
		}
		return DenyAllPolicy(fmt.Errorf("stat policy %s: %w", path, err)), err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		err := fmt.Errorf("policy %s must not be a symlink", path)
		return DenyAllPolicy(err), err
	}
	if fi.Mode().Perm()&0o022 != 0 {
		err := fmt.Errorf("policy %s is group/world-writable (mode %o)", path, fi.Mode().Perm())
		return DenyAllPolicy(err), err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return DenyAllPolicy(fmt.Errorf("read policy %s: %w", path, err)), err
	}
	var p Policy
	if err := json.Unmarshal(data, &p); err != nil {
		return DenyAllPolicy(fmt.Errorf("parse policy %s: %w", path, err)), err
	}
	return &p, nil
}

// IsLocalOnlyMethod reports whether method is restricted to local callers.
func IsLocalOnlyMethod(method string) bool {
	if strings.HasPrefix(method, "server.pairing.") ||
		strings.HasPrefix(method, "server.tailscale.") ||
		strings.HasPrefix(method, "server.apple.") {
		return true
	}
	switch method {
	case "server.config_reload", "server.plugin_restart", "server.stop":
		return true
	}
	return false
}

// IsNetworkPrincipal reports whether p arrived over a non-local listener.
func IsNetworkPrincipal(p protocol.Principal) bool {
	switch p.Transport {
	case "unix", "named_pipe":
		return p.Kind != "local_user"
	case "":
		// Missing transport metadata fails closed as network.
		return true
	default:
		return true
	}
}

// EvaluateConnection checks whether principal p may open a control connection.
func (p *Policy) EvaluateConnection(pr protocol.Principal, isNetwork bool) Decision {
	if p == nil {
		return deny("device policy unavailable (fail closed)")
	}
	if p.loadErr != nil {
		return deny("device policy load error (fail closed): " + p.loadErr.Error())
	}
	if !p.Enabled {
		return allow()
	}

	// Local Unix peer credentials are admitted on local listeners.
	if !isNetwork && pr.Kind == "local_user" && (pr.Transport == "unix" || pr.Transport == "named_pipe") {
		if len(p.AllowedPrincipals) > 0 && !slices.Contains(p.AllowedPrincipals, pr.Display) {
			return deny(fmt.Sprintf("principal %q not allowed by device policy", pr.Display))
		}
		return allow()
	}

	// Network listener path: fail closed by default.
	if !p.AllowNetwork {
		return deny("network access denied by device policy")
	}
	if pr.Kind == "" || pr.Kind == "anonymous" {
		if !p.AllowAnonymous {
			return deny("anonymous network callers denied by device policy")
		}
	}
	switch pr.Transport {
	case "tailnet":
		if !p.AllowTailnet {
			return deny("tailnet transport denied by device policy")
		}
	case "pairing":
		if !p.AllowPairing {
			return deny("pairing transport denied by device policy")
		}
	case "ssh":
		if !p.AllowSSH {
			return deny("ssh transport denied by device policy")
		}
	case "tls", "tcp", "http", "https":
		// Allowed when AllowNetwork is true and transport list permits.
	default:
		return deny(fmt.Sprintf("unknown transport %q denied by device policy", pr.Transport))
	}
	if len(p.AllowedTransports) > 0 && !slices.Contains(p.AllowedTransports, pr.Transport) {
		return deny(fmt.Sprintf("transport %q not in allowed_transports", pr.Transport))
	}
	if len(p.AllowedPrincipals) > 0 && !slices.Contains(p.AllowedPrincipals, pr.Display) {
		return deny(fmt.Sprintf("principal %q not allowed by device policy", pr.Display))
	}
	return allow()
}

// EvaluateMethod checks whether principal pr may invoke method.
func (p *Policy) EvaluateMethod(pr protocol.Principal, method string, isNetwork bool) Decision {
	if p == nil {
		return deny("device policy unavailable (fail closed)")
	}
	if p.loadErr != nil {
		return deny("device policy load error (fail closed): " + p.loadErr.Error())
	}
	if !p.Enabled {
		return allow()
	}
	if connDec := p.EvaluateConnection(pr, isNetwork); !connDec.Allowed {
		return connDec
	}
	if isNetwork && IsLocalOnlyMethod(method) && !p.AllowLocalOnlyOverNetwork {
		return deny(fmt.Sprintf("method %q is local-only and refused over %s", method, pr.Transport))
	}
	if strings.HasPrefix(method, "com.superlogical.audio.") && !p.AllowAudio {
		return deny("audio blocks denied by device policy")
	}
	if strings.HasPrefix(method, "com.superlogical.tunnel.") && !p.AllowTunnels {
		return deny("tunnel blocks denied by device policy")
	}
	for _, pat := range p.DeniedMethods {
		if matchMethod(pat, method) {
			return deny(fmt.Sprintf("method %q denied by device policy", method))
		}
	}
	if len(p.AllowedMethods) > 0 {
		matched := false
		for _, pat := range p.AllowedMethods {
			if matchMethod(pat, method) {
				matched = true
				break
			}
		}
		if !matched {
			return deny(fmt.Sprintf("method %q not in allowed_methods", method))
		}
	}
	return allow()
}

func matchMethod(pattern, method string) bool {
	if pattern == "*" || pattern == method {
		return true
	}
	if strings.HasSuffix(pattern, ".*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(method, prefix)
	}
	return false
}

// Enforcer holds an atomically updatable Policy for live servers.
type Enforcer struct {
	mu     sync.RWMutex
	policy *Policy
}

// NewEnforcer creates an Enforcer initialized with p (or DefaultPolicy if nil).
func NewEnforcer(p *Policy) *Enforcer {
	if p == nil {
		p = DefaultPolicy()
	}
	return &Enforcer{policy: p}
}

// Policy returns the active Policy snapshot.
func (e *Enforcer) Policy() *Policy {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.policy
}

// Set replaces the active Policy (nil fails closed with DenyAllPolicy).
func (e *Enforcer) Set(p *Policy) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if p == nil {
		e.policy = DenyAllPolicy(fmt.Errorf("nil policy"))
		return
	}
	e.policy = p
}

// AllowConnection evaluates admission for principal pr.
func (e *Enforcer) AllowConnection(pr protocol.Principal, isNetwork bool) Decision {
	return e.Policy().EvaluateConnection(pr, isNetwork)
}

// AllowMethod evaluates API method access for principal pr.
func (e *Enforcer) AllowMethod(pr protocol.Principal, method string, isNetwork bool) Decision {
	return e.Policy().EvaluateMethod(pr, method, isNetwork)
}
