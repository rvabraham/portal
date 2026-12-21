// Package forward implements client-side port forwarding (-L, -R, and
// ssh-agent socket forwarding) over Portal tunnel blocks and rex.data.bytes.v1.
package forward

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/coder/websocket"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/client"
	"github.com/rvabraham/portal/internal/protocol"
)

// Spec describes a parsed -L or -R forward specification.
type Spec struct {
	BindHost string // TCP bind address (empty if BindPath is set)
	BindPort int
	BindPath string // Unix socket bind path
	Target   string // host:port or Unix socket path
}

// ParseSpec parses ssh-style forward specs:
//   - [bind:]port:host:hostport
//   - port:/path/to.sock
//   - /local.sock:/remote.sock
//   - /local.sock:host:hostport
func ParseSpec(raw string) (Spec, error) {
	if raw == "" {
		return Spec{}, fmt.Errorf("empty forward spec")
	}
	// If it starts with / or ~/, the bind end is a Unix socket path.
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "~/") {
		idx := strings.IndexByte(raw, ':')
		if idx <= 0 || idx >= len(raw)-1 {
			return Spec{}, fmt.Errorf("invalid socket forward spec %q", raw)
		}
		return Spec{
			BindPath: raw[:idx],
			Target:   raw[idx+1:],
		}, nil
	}
	parts := strings.Split(raw, ":")
	switch len(parts) {
	case 2:
		port, err := strconv.Atoi(parts[0])
		if err != nil {
			return Spec{}, fmt.Errorf("invalid port in %q", raw)
		}
		return Spec{BindHost: "127.0.0.1", BindPort: port, Target: parts[1]}, nil
	case 3:
		port, err := strconv.Atoi(parts[0])
		if err == nil {
			return Spec{BindHost: "127.0.0.1", BindPort: port, Target: parts[1] + ":" + parts[2]}, nil
		}
		// bind:port:socket
		p2, err := strconv.Atoi(parts[1])
		if err != nil {
			return Spec{}, fmt.Errorf("invalid forward spec %q", raw)
		}
		return Spec{BindHost: parts[0], BindPort: p2, Target: parts[2]}, nil
	case 4:
		port, err := strconv.Atoi(parts[1])
		if err != nil {
			return Spec{}, fmt.Errorf("invalid port in %q", raw)
		}
		bind := parts[0]
		if bind == "*" {
			bind = "0.0.0.0"
		}
		return Spec{BindHost: bind, BindPort: port, Target: parts[2] + ":" + parts[3]}, nil
	default:
		return Spec{}, fmt.Errorf("invalid forward spec %q", raw)
	}
}

// RelayWSAndConn bridges a net.Conn with a rex.data.bytes.v1 WebSocket stream,
// using empty binary messages to mark end-of-input in each direction.
func RelayWSAndConn(ctx context.Context, ws *websocket.Conn, conn net.Conn) error {
	errCh := make(chan error, 2)
	// conn -> ws
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				if werr := ws.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
					errCh <- werr
					return
				}
			}
			if err != nil {
				_ = ws.Write(ctx, websocket.MessageBinary, []byte{})
				if err == io.EOF {
					errCh <- nil
				} else {
					errCh <- err
				}
				return
			}
		}
	}()
	// ws -> conn
	go func() {
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
					if tc, ok := conn.(*net.TCPConn); ok {
						_ = tc.CloseWrite()
					} else if uc, ok := conn.(*net.UnixConn); ok {
						_ = uc.CloseWrite()
					}
					errCh <- nil
					return
				}
				errCh <- err
				return
			}
			if len(data) == 0 {
				if tc, ok := conn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				} else if uc, ok := conn.(*net.UnixConn); ok {
					_ = uc.CloseWrite()
				}
				errCh <- nil
				return
			}
			if _, werr := conn.Write(data); werr != nil {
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

// OpenBytesDataStream calls data.connect for ref and completes the binary
// HELLO/WELCOME handshake over rex.data.bytes.v1.
func OpenBytesDataStream(ctx context.Context, c *client.Client, opts client.DialOptions, sessionID, blockID, ref string) (*websocket.Conn, error) {
	var resp struct {
		Ticket string `json:"ticket"`
	}
	if err := c.Call(ctx, "data.connect", map[string]any{
		"session_id":  sessionID,
		"block_id":    blockID,
		"data_ref_id": ref,
		"subprotocol": brand.SubprotocolBytes,
	}, &resp); err != nil {
		return nil, err
	}
	tok, err := protocol.ParseTicket(resp.Ticket)
	if err != nil {
		return nil, err
	}
	ws, err := client.DialDataWithOptions(ctx, opts, brand.SubprotocolBytes)
	if err != nil {
		return nil, err
	}
	if err := ws.Write(ctx, websocket.MessageBinary, protocol.EncodeHello(tok)); err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	_, welcome, err := ws.Read(ctx)
	if err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	if len(welcome) == 0 || welcome[0] != protocol.DataWelcome {
		_ = ws.CloseNow()
		return nil, fmt.Errorf("unexpected bytes handshake reply: %x", welcome)
	}
	return ws, nil
}

// LocalForwardHandle represents an active -L forward.
type LocalForwardHandle struct {
	BlockID string
	Addr    string
	ln      net.Listener
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func (h *LocalForwardHandle) Close() error {
	h.cancel()
	err := h.ln.Close()
	h.wg.Wait()
	return err
}

// StartLocalForward creates a server-side dial tunnel block, binds locally per
// spec, and relays each local connection over rex.data.bytes.v1.
func StartLocalForward(ctx context.Context, c *client.Client, dialOpts client.DialOptions, sessionID string, spec Spec, label string) (*LocalForwardHandle, error) {
	var ln net.Listener
	var err error
	if spec.BindPath != "" {
		_ = os.Remove(spec.BindPath)
		ln, err = net.Listen("unix", spec.BindPath)
	} else {
		ln, err = net.Listen("tcp", net.JoinHostPort(spec.BindHost, strconv.Itoa(spec.BindPort)))
	}
	if err != nil {
		return nil, err
	}
	if label == "" {
		label = fmt.Sprintf("fwd -L %s:%s", ln.Addr().String(), spec.Target)
	}
	var nb struct {
		BlockID string `json:"block_id"`
	}
	if err := c.Call(ctx, "session.new_block", map[string]any{
		"session_id": sessionID,
		"flavor":     brand.FlavorTunnelDial,
		"label":      label,
		"options": map[string]any{
			"target":         spec.Target,
			"client_address": ln.Addr().String(),
			"owner":          c.ClientID(),
		},
	}, &nb); err != nil {
		_ = ln.Close()
		return nil, err
	}

	fctx, cancel := context.WithCancel(ctx)
	h := &LocalForwardHandle{
		BlockID: nb.BlockID,
		Addr:    ln.Addr().String(),
		ln:      ln,
		cancel:  cancel,
	}
	seq := 0
	var seqMu sync.Mutex
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			seqMu.Lock()
			seq++
			ref := fmt.Sprintf("conn:l%d", seq)
			seqMu.Unlock()
			go func(cn net.Conn, r string) {
				defer cn.Close()
				ws, err := OpenBytesDataStream(fctx, c, dialOpts, sessionID, nb.BlockID, r)
				if err != nil {
					return
				}
				defer ws.Close(websocket.StatusNormalClosure, "")
				_ = RelayWSAndConn(fctx, ws, cn)
			}(conn, ref)
		}
	}()
	return h, nil
}

// RemoteForwardHandle represents an active -R (or ssh-agent) forward.
type RemoteForwardHandle struct {
	BlockID string
	Address string
	cancel  context.CancelFunc
	unsub   func()
}

func (h *RemoteForwardHandle) Close() {
	if h.unsub != nil {
		h.unsub()
	}
	h.cancel()
}

// StartRemoteForward creates a server-side listen tunnel block (or ssh_agent
// tunnel when sshAgent is true) and relays every connection_requested event to
// localTarget over rex.data.bytes.v1.
func StartRemoteForward(ctx context.Context, c *client.Client, dialOpts client.DialOptions, sessionID string, spec Spec, sshAgent bool, label string) (*RemoteForwardHandle, error) {
	opts := map[string]any{
		"client_target": spec.Target,
		"owner":         c.ClientID(),
	}
	if sshAgent {
		opts["ssh_agent"] = true
		if spec.BindPath != "" {
			opts["path"] = spec.BindPath
		}
	} else if spec.BindPath != "" {
		opts["path"] = spec.BindPath
	} else {
		host := spec.BindHost
		if host == "" {
			host = "127.0.0.1"
		}
		opts["address"] = host
		opts["port"] = spec.BindPort
	}
	if label == "" {
		if sshAgent {
			label = "fwd ssh-agent"
		} else {
			label = fmt.Sprintf("fwd -R %s:%s", spec.Target, spec.BindHost)
		}
	}
	var nb struct {
		BlockID string `json:"block_id"`
	}
	if err := c.Call(ctx, "session.new_block", map[string]any{
		"session_id": sessionID,
		"flavor":     brand.FlavorTunnelListen,
		"label":      label,
		"options":    opts,
	}, &nb); err != nil {
		return nil, err
	}
	var info struct {
		Address string `json:"address"`
	}
	_ = c.Call(ctx, "block.method", map[string]any{
		"session_id": sessionID,
		"block_id":   nb.BlockID,
		"method":     "info",
		"args":       map[string]any{},
	}, &info)

	fctx, cancel := context.WithCancel(ctx)
	unsub := c.SubscribeEvents(func(ev protocol.Event) {
		ref, matched := extractConnRequestedRef(ev.Payload, nb.BlockID)
		if !matched {
			return
		}
		go func(r string) {
			network := "tcp"
			if strings.HasPrefix(spec.Target, "/") {
				network = "unix"
			}
			var d net.Dialer
			conn, derr := d.DialContext(fctx, network, spec.Target)
			if derr != nil {
				return
			}
			defer conn.Close()
			ws, err := OpenBytesDataStream(fctx, c, dialOpts, sessionID, nb.BlockID, r)
			if err != nil {
				return
			}
			defer ws.Close(websocket.StatusNormalClosure, "")
			_ = RelayWSAndConn(fctx, ws, conn)
		}(ref)
	})
	return &RemoteForwardHandle{
		BlockID: nb.BlockID,
		Address: info.Address,
		cancel:  cancel,
		unsub:   unsub,
	}, nil
}

func extractConnRequestedRef(raw json.RawMessage, blockID string) (string, bool) {
	var env struct {
		Type  string `json:"type"`
		Event struct {
			Type    string `json:"type"`
			BlockID string `json:"block_id"`
			Name    string `json:"name"`
			Payload struct {
				Ref string `json:"ref"`
			} `json:"payload"`
		} `json:"event"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return "", false
	}
	if env.Type == "session_event" && env.Event.Type == "block_event" && env.Event.BlockID == blockID && env.Event.Name == "connection_requested" && env.Event.Payload.Ref != "" {
		return env.Event.Payload.Ref, true
	}
	return "", false
}
