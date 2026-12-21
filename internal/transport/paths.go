package transport

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/rvabraham/portal/internal/brand"
)

// RuntimeDir returns the directory for the local server socket and lock file.
// Respects REX_RUNTIME_DIR, then XDG_RUNTIME_DIR, then os.TempDir().
func RuntimeDir() string {
	if v := strings.TrimSpace(os.Getenv(brand.EnvRuntimeDir)); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); v != "" {
		return filepath.Join(v, brand.RuntimeDirName)
	}
	return filepath.Join(os.TempDir(), brand.RuntimeDirName+"-"+uidSuffix())
}

// DefaultSocketPath returns the default local Unix socket path.
func DefaultSocketPath() string {
	return filepath.Join(RuntimeDir(), "server.sock")
}

// StateDir returns the persistent server state directory.
func StateDir() string {
	if v := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); v != "" {
		return filepath.Join(v, brand.StateDirName)
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		return filepath.Join(home, ".local", "state", brand.StateDirName)
	}
	return filepath.Join(os.TempDir(), brand.StateDirName+"-state")
}

// ConfigDir returns the user configuration directory.
func ConfigDir() string {
	if v := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); v != "" {
		return filepath.Join(v, brand.ConfigDirName)
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		return filepath.Join(home, ".config", brand.ConfigDirName)
	}
	return filepath.Join(os.TempDir(), brand.ConfigDirName+"-config")
}

// ParseEndpoint turns a user/env endpoint string into a unix socket path.
// Accepts "/path/to/sock" or "unix:///path/to/sock".
func ParseEndpoint(ep string) (scheme, addr string) {
	ep = strings.TrimSpace(ep)
	if ep == "" {
		return "unix", DefaultSocketPath()
	}
	if strings.HasPrefix(ep, "unix://") {
		return "unix", strings.TrimPrefix(ep, "unix://")
	}
	if strings.HasPrefix(ep, "/") || strings.HasPrefix(ep, "./") || strings.HasPrefix(ep, "../") {
		return "unix", ep
	}
	if strings.HasPrefix(ep, "ws://") || strings.HasPrefix(ep, "wss://") {
		return "ws", ep
	}
	if strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://") {
		return "http", ep
	}
	if strings.HasPrefix(ep, "ssh://") {
		return "ssh", ep
	}
	if strings.HasPrefix(ep, "tailnet://") {
		return "tailnet", ep
	}
	if strings.HasPrefix(ep, "pair://") || strings.HasPrefix(ep, "portal://pair") || strings.HasPrefix(ep, "paired-server://") {
		return "pair", ep
	}
	return "tcp", ep
}
