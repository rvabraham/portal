// Package terminfo manages Portal's xterm-portal terminfo entry (content
// byte-identical to xterm-rex) and SSH fallback guard files.
package terminfo

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/rvabraham/portal/internal/brand"
)

//go:embed xterm-portal.ti
var source []byte

// Source returns the exact xterm-portal terminfo source bytes.
func Source() string {
	return string(source)
}

// CapabilityBody returns the capability lines after the entry header line.
func CapabilityBody() []byte {
	idx := bytes.Index(source, []byte("\nxterm-portal|"))
	if idx < 0 {
		return source
	}
	rest := source[idx+1:]
	nl := bytes.IndexByte(rest, '\n')
	if nl < 0 {
		return nil
	}
	return rest[nl+1:]
}

// UserTerminfoDir returns ~/.terminfo.
func UserTerminfoDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".terminfo")
}

// SSHGuardPath returns ~/.config/portal/ssh_config.
func SSHGuardPath() string {
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		if h, err := os.UserHomeDir(); err == nil {
			cfg = filepath.Join(h, ".config")
		}
	}
	return filepath.Join(cfg, brand.ConfigDirName, "ssh_config")
}

// SystemSSHGuardPath returns /etc/ssh/ssh_config.d/50-portal.conf.
func SystemSSHGuardPath() string {
	return "/etc/ssh/ssh_config.d/50-" + brand.Binary + ".conf"
}

// IsInstalled reports whether xterm-portal is installed in the system/user terminfo database.
func IsInstalled() bool {
	if env := os.Getenv("TERMINFO"); env != "" {
		if entryExists(env) {
			return true
		}
	}
	for _, dir := range searchedDirs() {
		if entryExists(dir) {
			return true
		}
	}
	return false
}

func entryExists(dir string) bool {
	if dir == "" {
		return false
	}
	for _, sub := range []string{"x", "78"} {
		if fi, err := os.Stat(filepath.Join(dir, sub, brand.TerminfoName)); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

func searchedDirs() []string {
	var dirs []string
	if env := os.Getenv("TERMINFO"); env != "" {
		dirs = append(dirs, env)
	}
	if u := UserTerminfoDir(); u != "" {
		dirs = append(dirs, u)
	}
	dirs = append(dirs,
		"/usr/local/share/terminfo",
		"/usr/share/terminfo",
		"/etc/terminfo",
		"/lib/terminfo",
	)
	return dirs
}

// StatusInfo reports terminfo installation state.
type StatusInfo struct {
	Name         string   `json:"name"`
	Installed    bool     `json:"installed"`
	SearchedDirs []string `json:"searched_dirs"`
	SSHGuard     string   `json:"ssh_guard"`
	SSHGuardOK   bool     `json:"ssh_guard_installed"`
	Hosts        []string `json:"hosts"`
}

// Status returns the current terminfo and SSH guard status.
func Status() StatusInfo {
	guard := SSHGuardPath()
	_, gerr := os.Stat(guard)
	return StatusInfo{
		Name:         brand.TerminfoName,
		Installed:    IsInstalled(),
		SearchedDirs: searchedDirs(),
		SSHGuard:     guard,
		SSHGuardOK:   gerr == nil,
		Hosts:        HostList(),
	}
}

// Setup compiles and installs xterm-portal into targetDir (defaults to ~/.terminfo)
// and writes the injection-safe SSH guard file.
func Setup(targetDir string) error {
	if targetDir == "" {
		targetDir = UserTerminfoDir()
	}
	if targetDir == "" {
		return errors.New("cannot determine user home directory")
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "xterm-portal-*.ti")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(source); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	cmd := exec.Command("tic", "-x", "-o", targetDir, tmpPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("tic failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return writeSSHGuard(SSHGuardPath())
}

// Remove deletes the user-installed xterm-portal terminfo entry and SSH guard.
func Remove(targetDir string) error {
	if targetDir == "" {
		targetDir = UserTerminfoDir()
	}
	for _, sub := range []string{"x", "78"} {
		p := filepath.Join(targetDir, sub, brand.TerminfoName)
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(SSHGuardPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SSHGuardContent renders an injection-safe SSH config snippet that downgrades
// TERM=xterm-portal to xterm-256color when connecting to unknown hosts.
func SSHGuardContent(knownHosts []string) string {
	var b strings.Builder
	b.WriteString("# Managed by portal terminfo setup.\n")
	b.WriteString("# Falls back to xterm-256color for remote hosts without xterm-portal installed.\n")
	if len(knownHosts) > 0 {
		var safe []string
		for _, h := range knownHosts {
			h = sanitizeSSHHost(h)
			if h != "" {
				safe = append(safe, "!"+h)
			}
		}
		if len(safe) > 0 {
			fmt.Fprintf(&b, "Match host %s\n", strings.Join(safe, ","))
			b.WriteString("    SetEnv TERM=xterm-256color\n")
			return b.String()
		}
	}
	b.WriteString("Match host *\n")
	b.WriteString("    SetEnv TERM=xterm-256color\n")
	return b.String()
}

func sanitizeSSHHost(h string) string {
	h = strings.TrimSpace(h)
	// Strip characters that could inject SSH config directives or patterns.
	var out strings.Builder
	for _, r := range h {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '.' || r == '-' || r == '_' || r == ':' {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func writeSSHGuard(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	content := SSHGuardContent(HostList())
	return os.WriteFile(path, []byte(content), 0o600)
}

func hostsFilePath() string {
	return filepath.Join(filepath.Dir(SSHGuardPath()), "terminfo-hosts.json")
}

// HostList returns remote hosts marked as having xterm-portal installed.
func HostList() []string {
	raw, err := os.ReadFile(hostsFilePath())
	if err != nil {
		return nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil
	}
	return list
}

// HostInstall records host as having xterm-portal installed and refreshes the SSH guard.
func HostInstall(host string) error {
	safe := sanitizeSSHHost(host)
	if safe == "" {
		return fmt.Errorf("invalid host %q", host)
	}
	list := HostList()
	found := false
	for _, h := range list {
		if h == safe {
			found = true
			break
		}
	}
	if !found {
		list = append(list, safe)
	}
	if err := saveHostsList(list); err != nil {
		return err
	}
	return writeSSHGuard(SSHGuardPath())
}

// HostForget removes host from the known terminfo hosts list and refreshes the SSH guard.
func HostForget(host string) error {
	safe := sanitizeSSHHost(host)
	list := HostList()
	var next []string
	for _, h := range list {
		if h != safe {
			next = append(next, h)
		}
	}
	if err := saveHostsList(next); err != nil {
		return err
	}
	return writeSSHGuard(SSHGuardPath())
}

func saveHostsList(list []string) error {
	p := hostsFilePath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}
