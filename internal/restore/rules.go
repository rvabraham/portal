// Package restore implements the config-owned resume trust engine, the 8
// exact built-in resume rules, config check formatting, and sealed state
// persistence across server restarts.
package restore

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rvabraham/portal/internal/brand"
)

// TrustRule defines one built-in or user-configured resume rule.
type TrustRule struct {
	Name        string
	Builtin     bool
	Program     string
	CommandDesc string // exact line printed by `portal config check`
	ResumeFlag  string // "--resume", "resume", "--session"
	IDKind      string // "uuid" or "id"
	Except      []string
	KeptCount   int // exact count reported in config check
	DropCount   int // exact count reported in config check
	KeptEnv     []string
	KeptFlags   map[string]bool // flags explicitly allowed (optional allowlist check)
	DropFlags   map[string]bool // flags dropped (not forwarded)
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
var idRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// BuiltinRules returns the 8 exact built-in resume rules matching
// `rex config check` on rex 1.1.0-preview.1.
func BuiltinRules() []TrustRule {
	return []TrustRule{
		{
			Name:        "claude",
			Builtin:     true,
			Program:     "claude",
			CommandDesc: "claude --resume <uuid>",
			ResumeFlag:  "--resume",
			IDKind:      "uuid",
			Except:      []string{"mcp", "ultrareview", "attach", "agents"},
			KeptCount:   44,
			DropCount:   12,
			KeptEnv:     []string{"CLAUDE_CONFIG_DIR"},
			KeptFlags: map[string]bool{
				"--resume": true, "--continue": true, "--model": true, "--effort": true,
				"--permission-mode": true, "--dangerously-skip-permissions": true,
				"--add-dir": true, "--allowedTools": true, "--disallowedTools": true,
				"--append-system-prompt": true, "--system-prompt": true, "--mcp-config": true,
				"--strict-mcp-config": true, "--settings": true, "--setting-sources": true,
				"--debug": true, "--verbose": true, "--fallback-model": true,
				"--max-turns": true, "--output-format": true, "--input-format": true,
				"--chrome": true, "--no-chrome": true, "--ide": true, "--worktree": true,
				"--agent": true, "--agents": true, "--betas": true, "--fork-session": true,
				"--session-id": true, "--plugin-dir": true, "--json-schema": true,
				"--include-partial-messages": true, "--replay-user-messages": true,
				"--max-budget-usd": true, "--disable-slash-commands": true,
				"--allow-dangerously-skip-permissions": true, "--tools": true,
				"--name": true, "--file": true, "--from-pr": true, "--teammate-mode": true,
				"--tmux": true, "--brief": true,
			},
			DropFlags: map[string]bool{
				"-p": true, "--print": true, "-c": true, "--version": true, "-v": true,
				"-h": true, "--help": true, "--init": true, "--init-only": true,
				"--maintenance": true, "--bare": true, "--remote": true,
			},
		},
		{
			Name:        "codex",
			Builtin:     true,
			Program:     "codex",
			CommandDesc: "codex resume <uuid>",
			ResumeFlag:  "resume",
			IDKind:      "uuid",
			KeptEnv:     []string{"CODEX_HOME"},
		},
		{
			Name:        "copilot",
			Builtin:     true,
			Program:     "copilot",
			CommandDesc: "copilot --resume <uuid>",
			ResumeFlag:  "--resume",
			IDKind:      "uuid",
			Except:      []string{"init", "workflow"},
			KeptCount:   57,
			DropCount:   10,
			KeptFlags: map[string]bool{
				"--resume": true, "--model": true, "--add-dir": true, "--allow-all-tools": true,
				"--allow-tool": true, "--deny-tool": true, "--agent": true, "--banner": true,
				"--no-color": true, "--log-level": true, "--log-dir": true, "--screen-reader": true,
				"--config-dir": true, "--additional-mcp-config": true, "--disable-builtin-mcps": true,
				"--disable-mcp-server": true, "--available-tools": true, "--excluded-tools": true,
				"--stream": true, "--share": true, "--share-gist": true, "--allow-all-paths": true,
				"--disallow-temp-dir": true, "--allow-url": true, "--deny-url": true,
				"--allow-all-urls": true, "--effort": true, "--reasoning-effort": true,
				"--enable-all-github-mcp-tools": true, "--add-github-mcp-tool": true,
				"--add-github-mcp-toolset": true, "--context": true, "--experimental": true,
				"--no-experimental": true, "--no-custom-instructions": true, "--no-auto-update": true,
				"--no-bash-env": true, "--no-ask-user": true, "--yolo": true, "--allow-all": true,
				"--alt-screen": true, "--mouse": true, "--no-mouse": true, "--autopilot": true,
				"--max-autopilot-continues": true, "--fleet": true, "--plan": true,
				"--mode": true, "--output-format": true, "--plugin-dir": true,
				"--secret-env-vars": true, "--bash-env": true, "--remote": true,
				"--acp": true, "--server": true, "--port": true, "--stdio": true,
			},
			DropFlags: map[string]bool{
				"-p": true, "--prompt": true, "-h": true, "--help": true,
				"-v": true, "--version": true, "-c": true, "--continue": true,
				"-i": true, "--interactive": true,
			},
		},
		{
			Name:        "crush",
			Builtin:     true,
			Program:     "crush",
			CommandDesc: "crush --session <uuid>",
			ResumeFlag:  "--session",
			IDKind:      "uuid",
			Except:      []string{"run", "server"},
			KeptCount:   8,
			DropCount:   6,
			KeptEnv:     []string{"CRUSH_DATA_DIR"},
			KeptFlags: map[string]bool{
				"--session": true, "-s": true, "--cwd": true, "-c": true,
				"--debug": true, "-d": true, "--data-dir": true, "--yolo": true,
			},
			DropFlags: map[string]bool{
				"-h": true, "--help": true, "-v": true, "--version": true,
				"--quiet": true, "-q": true,
			},
		},
		{
			Name:        "gemini",
			Builtin:     true,
			Program:     "gemini",
			CommandDesc: "gemini --resume <uuid>",
			ResumeFlag:  "--resume",
			IDKind:      "uuid",
			KeptCount:   20,
			DropCount:   8,
			KeptEnv:     []string{"GEMINI_CLI_HOME"},
			KeptFlags: map[string]bool{
				"--resume": true, "-r": true, "--model": true, "-m": true,
				"--debug": true, "-d": true, "--sandbox": true, "-s": true,
				"--yolo": true, "-y": true, "--approval-mode": true,
				"--allowed-mcp-server-names": true, "--allowed-tools": true,
				"--extensions": true, "-e": true, "--include-directories": true,
				"--screen-reader": true, "--experimental-acp": true,
				"--output-format": true, "--policy": true,
			},
			DropFlags: map[string]bool{
				"-p": true, "--prompt": true, "-i": true, "--prompt-interactive": true,
				"-h": true, "--help": true, "-v": true, "--version": true,
			},
		},
		{
			Name:        "opencode",
			Builtin:     true,
			Program:     "opencode",
			CommandDesc: "opencode --session <id>",
			ResumeFlag:  "--session",
			IDKind:      "id",
			KeptEnv:     []string{"OPENCODE_DB"},
		},
		{
			Name:        "pi",
			Builtin:     true,
			Program:     "pi",
			CommandDesc: "pi --session <uuid>",
			ResumeFlag:  "--session",
			IDKind:      "uuid",
			KeptEnv:     []string{"PI_CODING_AGENT_DIR"},
		},
		{
			Name:        "vibe",
			Builtin:     true,
			Program:     "vibe",
			CommandDesc: "vibe --resume <uuid>",
			ResumeFlag:  "--resume",
			IDKind:      "uuid",
			KeptCount:   9,
			DropCount:   7,
			KeptFlags: map[string]bool{
				"--resume": true, "--model": true, "--agent": true, "--workdir": true,
				"--max-turns": true, "--max-price": true, "--enabled-tools": true,
				"--output": true, "--auto-approve": true,
			},
			DropFlags: map[string]bool{
				"-p": true, "--prompt": true, "-h": true, "--help": true,
				"-v": true, "--version": true, "--setup": true,
			},
		},
	}
}

// ConfigCheckOptions controls `portal config check` output formatting.
type ConfigCheckOptions struct {
	ConfigPath string
	Exists     bool
	Bindings   int
	Removals   int
	Modes      int
	Actions    int
	Settings   int
	Plugins    int
	Rules      []TrustRule
}

// DefaultConfigPath returns ~/.config/portal/init.lua.
func DefaultConfigPath() string {
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		if h, err := os.UserHomeDir(); err == nil {
			cfg = filepath.Join(h, ".config")
		}
	}
	return filepath.Join(cfg, brand.ConfigDirName, "init.lua")
}

// FormatConfigCheck formats the config check output byte-identical to
// `rex config check` (matching config-check-preview.txt).
func FormatConfigCheck(opts ConfigCheckOptions) string {
	rules := opts.Rules
	if rules == nil {
		rules = BuiltinRules()
	}
	exists := "no"
	if opts.Exists {
		exists = "yes"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "path: %s\n", opts.ConfigPath)
	fmt.Fprintf(&b, "exists: %s\n", exists)
	fmt.Fprintf(&b, "bindings: %d\n", opts.Bindings)
	fmt.Fprintf(&b, "removals: %d\n", opts.Removals)
	fmt.Fprintf(&b, "modes: %d\n", opts.Modes)
	fmt.Fprintf(&b, "actions: %d\n", opts.Actions)
	fmt.Fprintf(&b, "settings: %d\n", opts.Settings)
	fmt.Fprintf(&b, "resume rules: %d\n", len(rules))
	for _, r := range rules {
		kind := ""
		if r.Builtin {
			kind = " (built in)"
		}
		fmt.Fprintf(&b, "  %s%s\n", r.Name, kind)
		fmt.Fprintf(&b, "    command: %s\n", r.CommandDesc)
		if len(r.Except) > 0 {
			fmt.Fprintf(&b, "    except: %s\n", strings.Join(r.Except, ", "))
		}
		if r.KeptCount > 0 || r.DropCount > 0 {
			fmt.Fprintf(&b, "    flags: %d kept, %d dropped\n", r.KeptCount, r.DropCount)
		}
		if len(r.KeptEnv) > 0 {
			fmt.Fprintf(&b, "    env: keeps %s\n", strings.Join(r.KeptEnv, ", "))
		}
	}
	fmt.Fprintf(&b, "plugins: %d\n", opts.Plugins)
	return b.String()
}

// Engine evaluates OSC 7577 resume records against config-owned trust rules.
type Engine struct {
	BuiltinsEnabled bool
	Rules           []TrustRule
}

// NewEngine creates a trust engine with built-in rules enabled/disabled per config.
func NewEngine(builtinsEnabled bool) *Engine {
	return &Engine{
		BuiltinsEnabled: builtinsEnabled,
		Rules:           BuiltinRules(),
	}
}

// Verdict is the trust evaluation result for one resume record.
type Verdict struct {
	Trusted         bool
	Rule            string
	ProgramPath     string
	FilteredCommand []string
	KeptEnv         []string
	UntrustedReason string
}

// Evaluate validates command argv against the engine's rules.
func (e *Engine) Evaluate(program string, argv []string, env map[string]string) Verdict {
	if os.Geteuid() == 0 {
		return Verdict{UntrustedReason: "root_user"}
	}
	if len(argv) == 0 {
		return Verdict{UntrustedReason: "no_rule"}
	}
	if program == "" {
		program = filepath.Base(argv[0])
	}
	var matched *TrustRule
	for i := range e.Rules {
		r := &e.Rules[i]
		if r.Program == program || r.Name == program {
			matched = r
			break
		}
	}
	if matched == nil {
		return Verdict{UntrustedReason: "no_rule"}
	}
	if matched.Builtin && !e.BuiltinsEnabled {
		return Verdict{UntrustedReason: "no_rule"}
	}

	// Check excluded subcommands.
	if len(argv) > 1 {
		sub := argv[1]
		for _, ex := range matched.Except {
			if sub == ex {
				return Verdict{UntrustedReason: "subcommand_excluded"}
			}
		}
	}

	// Validate resume flag and id.
	filtered := []string{argv[0]}
	foundResumeID := false
	for i := 1; i < len(argv); i++ {
		tok := argv[i]
		if matched.ResumeFlag == "resume" && i == 1 && tok == "resume" {
			filtered = append(filtered, tok)
			if i+1 < len(argv) {
				id := argv[i+1]
				if !validResumeID(id, matched.IDKind) {
					return Verdict{UntrustedReason: "invalid_resume_id"}
				}
				filtered = append(filtered, id)
				foundResumeID = true
				i++
			}
			continue
		}
		if tok == matched.ResumeFlag {
			if i+1 >= len(argv) || !validResumeID(argv[i+1], matched.IDKind) {
				return Verdict{UntrustedReason: "invalid_resume_id"}
			}
			filtered = append(filtered, tok, argv[i+1])
			foundResumeID = true
			i++
			continue
		}
		if strings.HasPrefix(tok, matched.ResumeFlag+"=") {
			id := strings.TrimPrefix(tok, matched.ResumeFlag+"=")
			if !validResumeID(id, matched.IDKind) {
				return Verdict{UntrustedReason: "invalid_resume_id"}
			}
			filtered = append(filtered, tok)
			foundResumeID = true
			continue
		}
		if strings.HasPrefix(tok, "-") {
			flagName := strings.SplitN(tok, "=", 2)[0]
			if matched.DropFlags != nil && matched.DropFlags[flagName] {
				continue
			}
			if matched.KeptFlags != nil && !matched.KeptFlags[flagName] {
				return Verdict{UntrustedReason: "flag_not_listed"}
			}
			filtered = append(filtered, tok)
			// If flag has separate value token (not --flag=val), include it.
			if !strings.Contains(tok, "=") && i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
				i++
				filtered = append(filtered, argv[i])
			}
			continue
		}
		filtered = append(filtered, tok)
	}
	if !foundResumeID {
		return Verdict{UntrustedReason: "invalid_resume_id"}
	}

	progPath, err := exec.LookPath(argv[0])
	if err != nil {
		progPath = argv[0]
	}
	var keptEnv []string
	for _, k := range matched.KeptEnv {
		if env != nil {
			if _, ok := env[k]; ok {
				keptEnv = append(keptEnv, k)
			}
		} else {
			keptEnv = append(keptEnv, k)
		}
	}
	return Verdict{
		Trusted:         true,
		Rule:            matched.Name,
		ProgramPath:     progPath,
		FilteredCommand: filtered,
		KeptEnv:         keptEnv,
	}
}

func validResumeID(id, kind string) bool {
	if kind == "uuid" {
		return uuidRe.MatchString(id)
	}
	return idRe.MatchString(id)
}
