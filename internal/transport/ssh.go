package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rvabraham/portal/internal/brand"
)

// SSHTarget represents a parsed ssh://[user@]host[:port][/remote/socket] URL.
type SSHTarget struct {
	User         string
	Host         string
	Port         string
	RemoteSocket string
}

// ParseSSHURL parses an ssh:// URL into its components.
func ParseSSHURL(raw string) (SSHTarget, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return SSHTarget{}, fmt.Errorf("invalid ssh URL %q: %w", raw, err)
	}
	if u.Scheme != "ssh" {
		return SSHTarget{}, fmt.Errorf("expected ssh:// URL, got %q", raw)
	}
	host := u.Hostname()
	if host == "" {
		return SSHTarget{}, fmt.Errorf("ssh URL missing host: %q", raw)
	}
	t := SSHTarget{
		Host: host,
		Port: u.Port(),
	}
	if u.User != nil {
		t.User = u.User.Username()
	}
	if p := u.Path; p != "" && p != "/" {
		t.RemoteSocket = p
	}
	return t, nil
}

// SSHDialer dials a remote Portal server over system ssh using ControlMaster
// multiplexing, an optional askpass helper, and a stdio-to-Unix-socket bridge.
type SSHDialer struct {
	Target              SSHTarget
	SSHBinary           string
	ControlPath         string
	ControlPersist      string
	AskPass             string
	RemoteCommand       []string
	KnownHostsFile      string
	StrictHostKeyCheck  string
	ExtraArgs           []string
	BatchMode           bool
	DisableControlMaster bool
}

// NewSSHDialerFromURL builds an SSHDialer with Portal defaults from an ssh:// URL.
func NewSSHDialerFromURL(raw string) (*SSHDialer, error) {
	t, err := ParseSSHURL(raw)
	if err != nil {
		return nil, err
	}
	cmDir := filepath.Join(RuntimeDir(), "ssh-cm")
	_ = os.MkdirAll(cmDir, 0o700)
	// Use a short socket path so sun_path limits are never hit.
	cmPath := filepath.Join(os.TempDir(), fmt.Sprintf("pcm-%d-%%C", os.Getuid()))
	return &SSHDialer{
		Target:         t,
		SSHBinary:      "ssh",
		ControlPath:    cmPath,
		ControlPersist: "60",
		AskPass:        os.Getenv("SSH_ASKPASS"),
	}, nil
}

// BuildArgs returns the ssh CLI arguments for opening a multiplexed bridge session.
func (d *SSHDialer) BuildArgs() []string {
	var args []string
	args = append(args, "-T")
	if !d.DisableControlMaster && d.ControlPath != "" {
		args = append(args, "-o", "ControlMaster=auto")
		args = append(args, "-o", "ControlPath="+d.ControlPath)
		if d.ControlPersist != "" {
			args = append(args, "-o", "ControlPersist="+d.ControlPersist)
		}
	}
	if d.BatchMode {
		args = append(args, "-o", "BatchMode=yes")
	}
	if d.KnownHostsFile != "" {
		args = append(args, "-o", "UserKnownHostsFile="+d.KnownHostsFile)
	}
	if d.StrictHostKeyCheck != "" {
		args = append(args, "-o", "StrictHostKeyChecking="+d.StrictHostKeyCheck)
	}
	if d.Target.Port != "" {
		args = append(args, "-p", d.Target.Port)
	}
	args = append(args, d.ExtraArgs...)

	dest := d.Target.Host
	if d.Target.User != "" {
		dest = d.Target.User + "@" + dest
	}
	args = append(args, dest)

	if len(d.RemoteCommand) > 0 {
		args = append(args, d.RemoteCommand...)
	} else {
		cmd := []string{brand.Binary, "ssh-bridge"}
		if d.Target.RemoteSocket != "" {
			cmd = append(cmd, "--socket", d.Target.RemoteSocket)
		}
		args = append(args, cmd...)
	}
	return args
}

// DialContext launches ssh and returns a net.Conn bound to the remote bridge stdio.
func (d *SSHDialer) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	bin := d.SSHBinary
	if bin == "" {
		bin = "ssh"
	}
	cmd := exec.CommandContext(ctx, bin, d.BuildArgs()...)
	env := os.Environ()
	if d.AskPass != "" {
		env = append(env, "SSH_ASKPASS="+d.AskPass, "SSH_ASKPASS_REQUIRE=force")
	}
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start ssh: %w", err)
	}
	return &stdioConn{
		cmd:    cmd,
		stdin:  stdin,
		stdout: stdout,
		local:  sshAddr("local"),
		remote: sshAddr("ssh://" + d.Target.Host),
	}, nil
}

// BridgeStdioToUnix bridges stdin/stdout to a local Unix domain socket.
// Used by `portal ssh-bridge` on the remote host.
func BridgeStdioToUnix(ctx context.Context, sockPath string, r io.Reader, w io.Writer) error {
	if sockPath == "" {
		sockPath = DefaultSocketPath()
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return fmt.Errorf("connect local portal socket %s: %w", sockPath, err)
	}
	defer conn.Close()

	errCh := make(chan error, 2)
	go func() {
		_, cerr := io.Copy(conn, r)
		if uc, ok := conn.(*net.UnixConn); ok {
			_ = uc.CloseWrite()
		}
		errCh <- cerr
	}()
	go func() {
		_, cerr := io.Copy(w, conn)
		errCh <- cerr
	}()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-errCh:
		// Wait briefly for the reverse copy to flush.
		select {
		case <-errCh:
		case <-time.After(200 * time.Millisecond):
		}
		return err
	}
}

// ResolveHostAlias resolves a host alias from hosts.json (falling back to alias unchanged).
func ResolveHostAlias(alias, stateDir string) string {
	alias = strings.TrimSpace(alias)
	if alias == "" || strings.Contains(alias, "://") || strings.HasPrefix(alias, "/") || strings.Contains(alias, ":") {
		return alias
	}
	if stateDir == "" {
		stateDir = StateDir()
	}
	if data, err := os.ReadFile(filepath.Join(stateDir, "hosts.json")); err == nil {
		var hosts []struct {
			ID        string   `json:"id"`
			Label     string   `json:"label"`
			Endpoints []string `json:"endpoints"`
		}
		if err := json.Unmarshal(data, &hosts); err == nil {
			for _, h := range hosts {
				if (strings.EqualFold(h.Label, alias) || h.ID == alias) && len(h.Endpoints) > 0 {
					return h.Endpoints[0]
				}
			}
		}
	}
	if strings.EqualFold(alias, "local") {
		if v := strings.TrimSpace(os.Getenv(brand.EnvServer)); v != "" {
			return v
		}
		return "unix://" + DefaultSocketPath()
	}
	return alias
}

// NewAskPassScript writes a temporary executable askpass helper script that
// echoes the passphrase from the named environment variable.
func NewAskPassScript(dir, envVar string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, "portal-askpass.sh")
	body := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"${%s}\"\n", envVar)
	if err := os.WriteFile(p, []byte(body), 0o700); err != nil {
		return "", err
	}
	return p, nil
}

type sshAddr string

func (a sshAddr) Network() string { return "ssh" }
func (a sshAddr) String() string  { return string(a) }

type stdioConn struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	local  net.Addr
	remote net.Addr
	once   sync.Once
}

func (c *stdioConn) Read(p []byte) (int, error)  { return c.stdout.Read(p) }
func (c *stdioConn) Write(p []byte) (int, error) { return c.stdin.Write(p) }
func (c *stdioConn) Close() error {
	var err error
	c.once.Do(func() {
		_ = c.stdin.Close()
		_ = c.stdout.Close()
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		err = c.cmd.Wait()
	})
	return err
}
func (c *stdioConn) LocalAddr() net.Addr                { return c.local }
func (c *stdioConn) RemoteAddr() net.Addr               { return c.remote }
func (c *stdioConn) SetDeadline(t time.Time) error      { return nil }
func (c *stdioConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *stdioConn) SetWriteDeadline(t time.Time) error { return nil }
