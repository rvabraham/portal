// Package tunnel implements the com.superlogical.tunnel block creator with
// live TCP and Unix-socket dial/listen relaying over rex.data.bytes.v1.
package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
)

// Creator implements server.Creator for com.superlogical.tunnel.
type Creator struct {
	// OnSSHAgentSocket is called when an ssh_agent listen tunnel starts or closes.
	OnSSHAgentSocket func(blockID, sockPath string, active bool)
}

func NewCreator() *Creator { return &Creator{} }

func (c *Creator) Name() string        { return brand.CreatorTunnel }
func (c *Creator) Title() string       { return "Tunnel" }
func (c *Creator) Description() string { return "Forwards TCP ports and Unix sockets between the server and a client." }

func (c *Creator) Flavors() []server.FlavorInfo {
	return []server.FlavorInfo{
		{Name: "dial", Flavor: brand.FlavorTunnelDial, Title: "Dial", Description: "Connects to a TCP host:port or Unix socket on the server side."},
		{Name: "listen", Flavor: brand.FlavorTunnelListen, Title: "Listen", Description: "Listens on a TCP address or Unix socket on the server side."},
	}
}

func (c *Creator) API() server.CreatorAPI {
	api := server.CreatorAPI{Events: map[string]json.RawMessage{}}
	cr, ok := schema.CreatorByName(brand.CreatorTunnel)
	if !ok {
		return api
	}
	var parsed struct {
		Events  map[string]json.RawMessage `json:"events"`
		Methods map[string]struct {
			Description  string          `json:"description"`
			InputSchema  json.RawMessage `json:"input_schema"`
			OutputSchema json.RawMessage `json:"output_schema"`
		} `json:"methods"`
	}
	if err := json.Unmarshal(cr.API, &parsed); err != nil {
		return api
	}
	for k, v := range parsed.Events {
		api.Events[k] = v
	}
	for name, m := range parsed.Methods {
		api.Methods = append(api.Methods, server.CreatorMethod{
			Name: name, Description: m.Description, Invoke: brand.CreatorTunnel + "." + name,
			ArgsSchema: m.InputSchema, OutSchema: m.OutputSchema,
		})
	}
	return api
}

type tunnelOptions struct {
	// listen options
	Address      string `json:"address"`
	Port         int    `json:"port"`
	Path         string `json:"path"`
	ClientTarget string `json:"client_target"`
	SSHAgent     bool   `json:"ssh_agent"`
	// dial options
	Target        string `json:"target"`
	ClientAddress string `json:"client_address"`
	Owner         string `json:"owner"`
}

func (c *Creator) Create(flavor string, options json.RawMessage) (server.BlockImpl, error) {
	short := "dial"
	switch flavor {
	case brand.FlavorTunnelDial:
		short = "dial"
	case brand.FlavorTunnelListen:
		short = "listen"
	default:
		return nil, server.ErrNotFound("unknown flavor: " + flavor)
	}
	var opts tunnelOptions
	if len(options) > 0 {
		_ = json.Unmarshal(options, &opts)
	}
	return &block{
		flavor:           short,
		opts:             opts,
		pending:          map[string]net.Conn{},
		onSSHAgentSocket: c.OnSSHAgentSocket,
	}, nil
}

type block struct {
	flavor           string
	opts             tunnelOptions
	blockID          string
	emit             func(name string, payload any)
	onSSHAgentSocket func(blockID, sockPath string, active bool)

	mu            sync.Mutex
	ln            net.Listener
	boundAddress  string
	requestedPath string
	targetPath    string
	lastOwner     string
	pending       map[string]net.Conn
	activeConns   atomic.Int64
	closed        bool
}

func (b *block) SetEmitter(emit func(name string, payload any)) { b.emit = emit }
func (b *block) SetExited(fn func(exitCode int, err string))     {}

func resolveUserPath(p string) (string, error) {
	if strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

func (b *block) Start(ctx context.Context, blockID string) error {
	b.mu.Lock()
	b.blockID = blockID
	b.lastOwner = b.opts.Owner
	b.mu.Unlock()

	if b.flavor == "dial" {
		if b.opts.Target != "" && strings.Contains(b.opts.Target, "/") {
			b.requestedPath = b.opts.Target
			resolved, err := resolveUserPath(b.opts.Target)
			if err != nil {
				return err
			}
			b.targetPath = resolved
		} else {
			b.targetPath = b.opts.Target
		}
		return nil
	}

	// Listen flavor: bind Unix socket (explicit path or ssh_agent) or TCP port.
	var (
		ln        net.Listener
		err       error
		boundAddr string
	)
	if b.opts.SSHAgent && b.opts.Path == "" {
		dir, merr := os.MkdirTemp("", "portal-agent-*")
		if merr != nil {
			return merr
		}
		_ = os.Chmod(dir, 0o700)
		b.opts.Path = filepath.Join(dir, "agent.sock")
	}
	if b.opts.Path != "" || (b.opts.Address != "" && strings.Contains(b.opts.Address, "/")) {
		rawPath := b.opts.Path
		if rawPath == "" {
			rawPath = b.opts.Address
		}
		b.requestedPath = rawPath
		resolved, rerr := resolveUserPath(rawPath)
		if rerr != nil {
			return rerr
		}
		_ = os.MkdirAll(filepath.Dir(resolved), 0o700)
		_ = os.Remove(resolved)
		ln, err = net.Listen("unix", resolved)
		if err != nil {
			return fmt.Errorf("tunnel listen unix %s: %w", resolved, err)
		}
		_ = os.Chmod(resolved, 0o600)
		boundAddr = resolved
	} else {
		host := b.opts.Address
		if host == "" || host == "*" {
			if host == "*" {
				host = "0.0.0.0"
			} else {
				host = "127.0.0.1"
			}
		}
		addr := net.JoinHostPort(host, fmt.Sprintf("%d", b.opts.Port))
		ln, err = net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("tunnel listen tcp %s: %w", addr, err)
		}
		boundAddr = ln.Addr().String()
	}

	b.mu.Lock()
	b.ln = ln
	b.boundAddress = boundAddr
	b.mu.Unlock()

	if b.opts.SSHAgent && b.onSSHAgentSocket != nil {
		b.onSSHAgentSocket(blockID, boundAddr, true)
	}

	go b.acceptLoop(ln)
	return nil
}

func (b *block) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		ref := newConnRef()
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			_ = conn.Close()
			return
		}
		b.pending[ref] = conn
		owner := b.lastOwner
		b.mu.Unlock()

		if b.emit != nil {
			peer := ""
			if conn.RemoteAddr() != nil {
				peer = conn.RemoteAddr().String()
			}
			ev := map[string]any{
				"ref":  ref,
				"peer": peer,
			}
			if owner != "" {
				ev["client"] = owner
			}
			b.emit("connection_requested", ev)
		}

		// Reap unanswered pending connection after 30s so FDs never leak.
		go func(r string) {
			timer := time.NewTimer(30 * time.Second)
			defer timer.Stop()
			<-timer.C
			b.mu.Lock()
			if c, still := b.pending[r]; still {
				delete(b.pending, r)
				_ = c.Close()
			}
			b.mu.Unlock()
		}(ref)
	}
}

func (b *block) Close(reason string) error {
	b.mu.Lock()
	b.closed = true
	ln := b.ln
	b.ln = nil
	addr := b.boundAddress
	pending := b.pending
	b.pending = map[string]net.Conn{}
	b.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range pending {
		_ = c.Close()
	}
	if b.opts.SSHAgent && addr != "" {
		if b.onSSHAgentSocket != nil {
			b.onSSHAgentSocket(b.blockID, addr, false)
		}
		_ = os.Remove(addr)
	}
	return nil
}

func (b *block) DataRef(id string) (server.DataProvider, bool) {
	if !strings.HasPrefix(id, "conn:") {
		return nil, false
	}
	if b.flavor == "listen" {
		b.mu.Lock()
		conn, ok := b.pending[id]
		if ok {
			delete(b.pending, id)
		}
		b.mu.Unlock()
		if !ok {
			return nil, false
		}
		return &connBytesProvider{block: b, conn: conn}, true
	}
	// Dial flavor: dial server-side target when the stream connects.
	return &dialBytesProvider{block: b, target: b.targetPath}, true
}

func (b *block) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	if name != "info" {
		return nil, server.ErrNotFound("unknown method: " + name)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]any{
		"flavor":      b.flavor,
		"connections": b.activeConns.Load(),
	}
	if b.lastOwner != "" {
		out["last_owner"] = b.lastOwner
	}
	if b.flavor == "listen" {
		if b.boundAddress != "" {
			out["address"] = b.boundAddress
		}
		if b.requestedPath != "" {
			out["requested_path"] = b.requestedPath
		}
		if b.opts.SSHAgent {
			out["ssh_agent"] = true
		}
		if b.opts.ClientTarget != "" {
			out["client_target"] = b.opts.ClientTarget
		}
	} else {
		if b.targetPath != "" {
			out["target"] = b.targetPath
		}
		if b.requestedPath != "" {
			out["requested_path"] = b.requestedPath
		}
		if b.opts.ClientAddress != "" {
			out["client_address"] = b.opts.ClientAddress
		}
	}
	return out, nil
}

type connBytesProvider struct {
	block *block
	conn  net.Conn
}

func (p *connBytesProvider) Attach(server.DataSink, uint64, bool, bool, bool) (server.DetachFunc, error) {
	return nil, server.ErrBadRequest("tunnel uses " + brand.SubprotocolBytes)
}
func (p *connBytesProvider) TotalSent() uint64 { return 0 }
func (p *connBytesProvider) RingStart() uint64 { return 0 }

func (p *connBytesProvider) ServeBytes(ctx context.Context, stream server.BytesStream) error {
	p.block.activeConns.Add(1)
	defer p.block.activeConns.Add(-1)
	defer p.conn.Close()
	return RelayConnAndBytesStream(ctx, p.conn, stream)
}

type dialBytesProvider struct {
	block  *block
	target string
}

func (p *dialBytesProvider) Attach(server.DataSink, uint64, bool, bool, bool) (server.DetachFunc, error) {
	return nil, server.ErrBadRequest("tunnel uses " + brand.SubprotocolBytes)
}
func (p *dialBytesProvider) TotalSent() uint64 { return 0 }
func (p *dialBytesProvider) RingStart() uint64 { return 0 }

func (p *dialBytesProvider) ServeBytes(ctx context.Context, stream server.BytesStream) error {
	network := "tcp"
	if strings.HasPrefix(p.target, "/") {
		network = "unix"
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, network, p.target)
	if err != nil {
		return fmt.Errorf("tunnel dial %s %s: %w", network, p.target, err)
	}
	p.block.activeConns.Add(1)
	defer p.block.activeConns.Add(-1)
	defer conn.Close()
	return RelayConnAndBytesStream(ctx, conn, stream)
}

// RelayConnAndBytesStream copies bidirectionally between conn and a
// rex.data.bytes.v1 stream using empty binary messages for half-close EOF.
func RelayConnAndBytesStream(ctx context.Context, conn net.Conn, stream server.BytesStream) error {
	errCh := make(chan error, 2)
	// conn -> stream
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				if werr := stream.WriteChunk(buf[:n]); werr != nil {
					errCh <- werr
					return
				}
			}
			if err != nil {
				_ = stream.WriteEOF()
				if err == io.EOF {
					errCh <- nil
				} else {
					errCh <- err
				}
				return
			}
		}
	}()
	// stream -> conn
	go func() {
		for {
			chunk, eof, err := stream.ReadChunk()
			if err != nil {
				errCh <- err
				return
			}
			if eof {
				if tc, ok := conn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				} else if uc, ok := conn.(*net.UnixConn); ok {
					_ = uc.CloseWrite()
				}
				errCh <- nil
				return
			}
			if _, werr := conn.Write(chunk); werr != nil {
				errCh <- werr
				return
			}
		}
	}()

	var firstErr error
	for i := 0; i < 2; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-errCh:
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

var refEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

func newConnRef() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return "conn:" + strings.ToLower(refEnc.EncodeToString(raw[:]))
}
