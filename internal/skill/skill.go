// Package skill manages installation of the Portal agent skill guide for
// coding agents (Claude Code, Codex, OpenCode, Pi, etc.).
package skill

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const skillName = "portal"

// Guide returns the Portal agent skill Markdown guide.
func Guide() string {
	return `---
name: portal
description: Use the portal CLI to manage terminal sessions, windows, split panes, commands, output capture, file copies, and OSC 7501/7577 integration.
---

# Portal CLI Guide

Portal is a terminal window server compatible with the Rex wire protocol (API revision 57).

## Common Commands

- Create a session: ` + "`portal new <label> [-- command...]`" + `
- List sessions: ` + "`portal ls [--json]`" + `
- Run a command in a split/window: ` + "`portal run --split right -- <cmd>`" + `
- Send input: ` + "`portal send -s <session> -b <block> \"text\" --newline`" + `
- Send keys: ` + "`portal send-key -s <session> -b <block> enter`" + `
- Capture output: ` + "`portal capture -s <session> -b <block> [--trim]`" + `
- Copy files: ` + "`portal cp <src> <dst>`" + `
- Inspect API: ` + "`portal api list` / `portal api call <method> <json>`" + `
- Check config & resume trust rules: ` + "`portal config check`" + `
- Manage terminfo: ` + "`portal terminfo status|setup|remove|show`" + `

## Environment Variables Inside Portal Terminals

- ` + "`REX`" + `: absolute path to the portal binary
- ` + "`REX_BIN_DIR`" + `: directory containing portal
- ` + "`REX_BLOCK`" + `: this terminal's ` + "`block:<uuid>`" + ` ID
- ` + "`REX_SERVER`" + `: server endpoint (when launched by a portal command)
- ` + "`TERM_PROGRAM=rex`" + `, ` + "`TERM_PROGRAM_VERSION=1.1.0-preview.1`" + `
- ` + "`OSC7577_TOKEN`" + `: per-PTY token for OSC 7577 resume reporting

## OSC 7501 Program Status

Query support: ` + "`ESC ] 7501 ; ? ST`" + `
Reply: ` + "`ESC ] 7501 ; ? : states=idle,working,done,blocked,error : kinds=permission,question,auth ST`" + `

## OSC 7577 Program Resume

Report resumable commands with HMAC verified by ` + "`OSC7577_TOKEN`" + `. Only commands allowed by the configured trust rules are automatically resumed after server restart.
`
}

// Target represents one coding agent skill install path.
type Target struct {
	Agent     string `json:"agent"`
	Path      string `json:"path"`
	Installed bool   `json:"installed"`
}

func targets() []Target {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	candidates := []struct {
		agent string
		dir   string
	}{
		{"claude", filepath.Join(home, ".claude", "skills", skillName, "SKILL.md")},
		{"codex", filepath.Join(home, ".codex", "skills", skillName, "SKILL.md")},
		{"opencode", filepath.Join(home, ".config", "opencode", "skills", skillName, "SKILL.md")},
		{"pi", filepath.Join(home, ".pi", "agent", "skills", skillName, "SKILL.md")},
	}
	out := make([]Target, 0, len(candidates))
	for _, c := range candidates {
		_, err := os.Stat(c.dir)
		out = append(out, Target{
			Agent:     c.agent,
			Path:      c.dir,
			Installed: err == nil,
		})
	}
	return out
}

// Status returns install status across known agent skill directories.
func Status() []Target {
	return targets()
}

// Setup installs the Portal agent skill into the specified agent dir(s)
// (or all targets when agentFilter is empty).
func Setup(agentFilter string) ([]string, error) {
	ts := targets()
	var written []string
	content := []byte(Guide())
	for _, t := range ts {
		if agentFilter != "" && !strings.EqualFold(t.Agent, agentFilter) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(t.Path), 0o755); err != nil {
			return written, err
		}
		if err := os.WriteFile(t.Path, content, 0o644); err != nil {
			return written, err
		}
		written = append(written, t.Path)
	}
	if len(written) == 0 && agentFilter != "" {
		return nil, errors.New("unknown agent: " + agentFilter)
	}
	return written, nil
}

// Remove deletes the Portal agent skill from the specified agent dir(s)
// (or all targets when agentFilter is empty).
func Remove(agentFilter string) ([]string, error) {
	ts := targets()
	var removed []string
	for _, t := range ts {
		if agentFilter != "" && !strings.EqualFold(t.Agent, agentFilter) {
			continue
		}
		if err := os.Remove(t.Path); err == nil {
			removed = append(removed, t.Path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return removed, err
		}
	}
	return removed, nil
}
