package restore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rvabraham/portal/internal/server"
)

const oracleConfigCheckBody = `path: /tmp/rex-sandbox/home/.config/rex/init.lua
exists: no
bindings: 0
removals: 0
modes: 0
actions: 0
settings: 0
resume rules: 8
  claude (built in)
    command: claude --resume <uuid>
    except: mcp, ultrareview, attach, agents
    flags: 44 kept, 12 dropped
    env: keeps CLAUDE_CONFIG_DIR
  codex (built in)
    command: codex resume <uuid>
    env: keeps CODEX_HOME
  copilot (built in)
    command: copilot --resume <uuid>
    except: init, workflow
    flags: 57 kept, 10 dropped
  crush (built in)
    command: crush --session <uuid>
    except: run, server
    flags: 8 kept, 6 dropped
    env: keeps CRUSH_DATA_DIR
  gemini (built in)
    command: gemini --resume <uuid>
    flags: 20 kept, 8 dropped
    env: keeps GEMINI_CLI_HOME
  opencode (built in)
    command: opencode --session <id>
    env: keeps OPENCODE_DB
  pi (built in)
    command: pi --session <uuid>
    env: keeps PI_CODING_AGENT_DIR
  vibe (built in)
    command: vibe --resume <uuid>
    flags: 9 kept, 7 dropped
plugins: 0
`

func TestConfigCheckByteEqualToOracle(t *testing.T) {
	got := FormatConfigCheck(ConfigCheckOptions{
		ConfigPath: "/tmp/rex-sandbox/home/.config/rex/init.lua",
		Exists:     false,
		Rules:      BuiltinRules(),
	})
	if got != oracleConfigCheckBody {
		t.Fatalf("config check output mismatch:\n--- GOT ---\n%s--- WANT ---\n%s", got, oracleConfigCheckBody)
	}
}

func TestTrustEngineRules(t *testing.T) {
	eng := NewEngine(true)

	// Trusted claude with dropped flag stripped.
	v := eng.Evaluate("claude", []string{"claude", "--resume", "11111111-2222-3333-4444-555555555555", "--print"}, map[string]string{"CLAUDE_CONFIG_DIR": "/x"})
	if !v.Trusted || v.Rule != "claude" {
		t.Fatalf("expected trusted claude, got %+v", v)
	}
	if len(v.FilteredCommand) != 3 {
		t.Fatalf("expected dropped --print flag stripped, got %v", v.FilteredCommand)
	}
	if len(v.KeptEnv) != 1 || v.KeptEnv[0] != "CLAUDE_CONFIG_DIR" {
		t.Fatalf("expected CLAUDE_CONFIG_DIR kept, got %v", v.KeptEnv)
	}

	// Excluded subcommand.
	v = eng.Evaluate("claude", []string{"claude", "mcp", "--resume", "11111111-2222-3333-4444-555555555555"}, nil)
	if v.Trusted || v.UntrustedReason != "subcommand_excluded" {
		t.Fatalf("expected subcommand_excluded, got %+v", v)
	}

	// Unknown flag.
	v = eng.Evaluate("claude", []string{"claude", "--resume", "11111111-2222-3333-4444-555555555555", "--totally-unknown"}, nil)
	if v.Trusted || v.UntrustedReason != "flag_not_listed" {
		t.Fatalf("expected flag_not_listed, got %+v", v)
	}

	// Unknown program -> no_rule.
	v = eng.Evaluate("curl", []string{"curl", "https://example.com"}, nil)
	if v.Trusted || v.UntrustedReason != "no_rule" {
		t.Fatalf("expected no_rule, got %+v", v)
	}

	// Disabled built-ins -> no_rule even for claude.
	off := NewEngine(false)
	v = off.Evaluate("claude", []string{"claude", "--resume", "11111111-2222-3333-4444-555555555555"}, nil)
	if v.Trusted || v.UntrustedReason != "no_rule" {
		t.Fatalf("expected no_rule when builtins disabled, got %+v", v)
	}
}

func TestSealedSnapshotRoundTripAndTamper(t *testing.T) {
	dir := t.TempDir()
	ep := "unix:///tmp/portal-test.sock"
	snap := server.ServerSnapshot{
		Version: 1,
		HostID:  "host-1",
		Sessions: []server.SessionSnapshot{{
			ID:    "session:abc",
			Label: "work",
		}},
	}
	if err := SaveSnapshot(dir, ep, snap); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	got, ok, err := LoadSnapshot(dir, ep)
	if err != nil || !ok {
		t.Fatalf("LoadSnapshot: ok=%v err=%v", ok, err)
	}
	if len(got.Sessions) != 1 || got.Sessions[0].ID != "session:abc" {
		t.Fatalf("snapshot mismatch: %+v", got)
	}
	// Tamper with ciphertext -> must fail auth tag verification.
	p := StateFilePath(dir, ep)
	raw, _ := os.ReadFile(p)
	raw[len(raw)-1] ^= 0xff
	_ = os.WriteFile(filepath.Clean(p), raw, 0o600)
	if _, _, err := LoadSnapshot(dir, ep); err == nil {
		t.Fatal("expected tampered sealfile to fail verification")
	}
}
