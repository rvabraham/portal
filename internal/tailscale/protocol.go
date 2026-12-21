package tailscale

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rvabraham/portal/internal/brand"
)

// TailnetTCPHeader is sent as the first line on a rex.tailnet.tcp.v1 stream.
type TailnetTCPHeader struct {
	Protocol string `json:"protocol"` // "rex.tailnet.tcp.v1"
	Target   string `json:"target"`
	Peer     string `json:"peer,omitempty"`
}

// TailnetTCPAck is returned by the listener/helper accepting a rex.tailnet.tcp.v1 stream.
type TailnetTCPAck struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Node  string `json:"node,omitempty"`
}

// WriteTailnetHeader writes the rex.tailnet.tcp.v1 stream handshake header.
func WriteTailnetHeader(conn net.Conn, target, peer string) error {
	hdr := TailnetTCPHeader{
		Protocol: brand.SubprotocolTailnetTCP,
		Target:   target,
		Peer:     peer,
	}
	b, err := json.Marshal(hdr)
	if err != nil {
		return err
	}
	_, err = conn.Write(append(b, '\n'))
	return err
}

// ReadTailnetHeader reads and validates the rex.tailnet.tcp.v1 handshake header.
func ReadTailnetHeader(r *bufio.Reader) (TailnetTCPHeader, error) {
	line, err := r.ReadBytes('\n')
	if err != nil {
		return TailnetTCPHeader{}, err
	}
	var hdr TailnetTCPHeader
	if err := json.Unmarshal(line, &hdr); err != nil {
		return TailnetTCPHeader{}, fmt.Errorf("invalid tailnet header: %w", err)
	}
	if hdr.Protocol != brand.SubprotocolTailnetTCP {
		return TailnetTCPHeader{}, fmt.Errorf("unexpected tailnet subprotocol %q (want %q)", hdr.Protocol, brand.SubprotocolTailnetTCP)
	}
	return hdr, nil
}

// HelperRequest is one JSON-line RPC sent from portal server to portal-net-tailscale.
type HelperRequest struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// HelperResponse is one JSON-line RPC reply from portal-net-tailscale.
type HelperResponse struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// FindHelperBinary locates portal-net-tailscale in REX_BIN_DIR, next to the
// current executable, or in PATH.
func FindHelperBinary() (string, error) {
	name := brand.HelperTailscale
	if dir := strings.TrimSpace(os.Getenv(brand.EnvBinDir)); dir != "" {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("helper binary %s not found", name)
}

// ServeHelper runs the stdio JSON-line RPC loop backed by backend.
func ServeHelper(ctx context.Context, r io.Reader, w io.Writer, backend Backend) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)
	var writeMu sync.Mutex
	send := func(resp HelperResponse) {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = enc.Encode(resp)
	}
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		var req HelperRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			send(HelperResponse{Error: "decode request: " + err.Error()})
			continue
		}
		var (
			res any
			err error
		)
		switch req.Method {
		case "status":
			res = backend.Status()
		case "enable":
			var p EnableRequest
			if len(req.Params) > 0 {
				if derr := json.Unmarshal(req.Params, &p); derr != nil {
					err = derr
					break
				}
			}
			res, err = backend.Enable(ctx, p)
		case "disable":
			res, err = backend.Disable(ctx)
		case "login":
			res, err = backend.Login(ctx)
		case "logout":
			res, err = backend.Logout(ctx)
		case "rename":
			var p RenameRequest
			if derr := json.Unmarshal(req.Params, &p); derr != nil {
				err = derr
				break
			}
			res, err = backend.Rename(ctx, p.Hostname)
		case "listen":
			var p struct {
				Addr string `json:"addr"`
			}
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params, &p)
			}
			addr, lerr := backend.ListenAddr(ctx, p.Addr)
			if lerr != nil {
				err = lerr
			} else {
				res = map[string]string{"addr": addr, "protocol": brand.SubprotocolTailnetTCP}
			}
		case "ping":
			res = map[string]any{"ok": true, "protocol": brand.SubprotocolTailnetTCP, "time": time.Now().UTC().Format(time.RFC3339)}
		default:
			err = fmt.Errorf("unknown helper method %q", req.Method)
		}
		if err != nil {
			send(HelperResponse{ID: req.ID, Error: err.Error()})
			continue
		}
		raw, _ := json.Marshal(res)
		send(HelperResponse{ID: req.ID, Result: raw})
	}
	return scanner.Err()
}

// HelperClient speaks JSON-line RPC to a running portal-net-tailscale subprocess.
type HelperClient struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	mu     sync.Mutex
	nextID int
}

// SpawnHelper launches portal-net-tailscale with extraArgs and attaches stdio RPC.
func SpawnHelper(ctx context.Context, binPath string, extraArgs ...string) (*HelperClient, error) {
	if binPath == "" {
		var err error
		binPath, err = FindHelperBinary()
		if err != nil {
			return nil, err
		}
	}
	cmd := exec.CommandContext(ctx, binPath, extraArgs...)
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
		return nil, fmt.Errorf("spawn %s: %w", binPath, err)
	}
	return &HelperClient{
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewReader(stdout),
	}, nil
}

// Call invokes one helper RPC method.
func (c *HelperClient) Call(method string, params any, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	req := HelperRequest{ID: c.nextID, Method: method}
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		req.Params = b
	}
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if _, err := c.stdin.Write(append(data, '\n')); err != nil {
		return err
	}
	line, err := c.stdout.ReadBytes('\n')
	if err != nil {
		return err
	}
	var resp HelperResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return err
	}
	if resp.Error != "" {
		return fmt.Errorf("tailscale helper: %s", resp.Error)
	}
	if out != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
}

// Close shuts down the helper subprocess.
func (c *HelperClient) Close() error {
	_ = c.stdin.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	_ = c.cmd.Wait()
	return nil
}
