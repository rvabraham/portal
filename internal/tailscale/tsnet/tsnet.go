// Package tsnet implements Portal's production tailscale.com/tsnet backend for
// portal-net-tailscale. It lives in a subpackage so the main portal server
// binary does not link the Tailscale networking stack.
package tsnet

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	tnet "tailscale.com/tsnet"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/tailscale"
)

func init() {
	tailscale.TsnetFactory = func(cfg tailscale.TsnetConfig) (tailscale.Backend, error) {
		return NewBackend(cfg)
	}
}

// Backend wraps a real tailscale.com/tsnet.Server to implement tailscale.Backend.
type Backend struct {
	mu        sync.Mutex
	cfg       tailscale.TsnetConfig
	srv       *tnet.Server
	lc        *local.Client
	status    tailscale.Status
	listeners []net.Listener
	logf      func(string, ...any)
}

// NewBackend validates cfg and constructs a real tsnet-backed Backend without
// starting network I/O until Enable or ListenAddr is called.
func NewBackend(cfg tailscale.TsnetConfig) (*Backend, error) {
	if cfg.Hostname == "" {
		host, err := os.Hostname()
		if err != nil || tailscale.ValidateHostname(host) != nil {
			host = "portal"
		}
		cfg.Hostname = host
	}
	if err := tailscale.ValidateHostname(cfg.Hostname); err != nil {
		return nil, err
	}
	if cfg.StateDir == "" {
		if base, err := os.UserConfigDir(); err == nil && base != "" {
			cfg.StateDir = filepath.Join(base, brand.ConfigDirName, "tailscale")
		} else {
			cfg.StateDir = filepath.Join(os.TempDir(), brand.Binary+"-tailscale")
		}
	}
	return &Backend{
		cfg: cfg,
		status: tailscale.Status{
			State:      "disabled",
			ControlURL: cfg.ControlURL,
			Tags:       append([]string(nil), cfg.Tags...),
		},
		logf: func(string, ...any) {},
	}, nil
}

// SetLogger configures diagnostic logging for the underlying tsnet.Server.
func (b *Backend) SetLogger(logf func(string, ...any)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if logf == nil {
		logf = func(string, ...any) {}
	}
	b.logf = logf
}

// Config returns a copy of the configured TsnetConfig.
func (b *Backend) Config() tailscale.TsnetConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := b.cfg
	cp.Tags = append([]string(nil), b.cfg.Tags...)
	return cp
}

// Status returns the current node status, refreshing from tsnet when active.
func (b *Backend) Status() tailscale.Status {
	b.mu.Lock()
	lc := b.lc
	cur := cloneStatus(b.status)
	b.mu.Unlock()
	if lc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if st, err := lc.StatusWithoutPeers(ctx); err == nil && st != nil {
			b.mu.Lock()
			b.applyIPNStatusLocked(st)
			cur = cloneStatus(b.status)
			b.mu.Unlock()
		}
	}
	return cur
}

func cloneStatus(in tailscale.Status) tailscale.Status {
	cp := in
	if in.Account != nil {
		acc := *in.Account
		cp.Account = &acc
	}
	if in.HTTPS != nil {
		h := *in.HTTPS
		cp.HTTPS = &h
	}
	if len(in.Tags) > 0 {
		cp.Tags = append([]string(nil), in.Tags...)
	}
	return cp
}

func (b *Backend) ensureServerLocked() (*tnet.Server, *local.Client, error) {
	if b.srv != nil && b.lc != nil {
		return b.srv, b.lc, nil
	}
	if err := os.MkdirAll(b.cfg.StateDir, 0o700); err != nil {
		return nil, nil, fmt.Errorf("create tsnet state dir %s: %w", b.cfg.StateDir, err)
	}
	srv := &tnet.Server{
		Dir:        b.cfg.StateDir,
		Hostname:   b.cfg.Hostname,
		AuthKey:    b.cfg.AuthKey,
		ControlURL: b.cfg.ControlURL,
		Logf:       b.logf,
		UserLogf:   b.logf,
	}
	if err := srv.Start(); err != nil {
		return nil, nil, fmt.Errorf("tsnet start: %w", err)
	}
	lc, err := srv.LocalClient()
	if err != nil {
		_ = srv.Close()
		return nil, nil, fmt.Errorf("tsnet local client: %w", err)
	}
	b.srv = srv
	b.lc = lc
	return srv, lc, nil
}

func (b *Backend) applyIPNStatusLocked(st *ipnstate.Status) {
	switch st.BackendState {
	case "Running":
		b.status.State = "running"
		b.status.AuthURL = ""
	case "NeedsLogin":
		b.status.State = "needs_login"
	case "NeedsMachineAuth":
		b.status.State = "needs_machine_approval"
	case "Starting":
		b.status.State = "starting"
	case "Stopped":
		b.status.State = "disabled"
	default:
		if st.BackendState != "" {
			b.status.State = strings.ToLower(st.BackendState)
		}
	}
	if st.AuthURL != "" {
		b.status.AuthURL = st.AuthURL
	}
	if st.CurrentTailnet != nil {
		b.status.TailnetName = st.CurrentTailnet.Name
	}
	if st.Self != nil {
		dns := strings.TrimSuffix(st.Self.DNSName, ".")
		if dns != "" {
			b.status.DNSName = dns
			if b.status.State == "running" {
				b.status.HTTPS = &tailscale.HTTPSStatus{
					State: "available",
					URL:   "https://" + dns,
				}
			}
		}
		if st.User != nil {
			if up, ok := st.User[st.Self.UserID]; ok && up.LoginName != "" {
				b.status.Account = &tailscale.Account{LoginName: up.LoginName}
			}
		}
	}
}

// Enable configures and starts the real tsnet.Server node. If an auth key is
// supplied, Up() runs to bring the node online; otherwise Start() runs and the
// backend briefly polls for an AuthURL so interactive login does not block.
func (b *Backend) Enable(ctx context.Context, req tailscale.EnableRequest) (tailscale.Status, error) {
	b.mu.Lock()
	if req.Hostname != "" {
		if err := tailscale.ValidateHostname(req.Hostname); err != nil {
			cur := cloneStatus(b.status)
			b.mu.Unlock()
			return cur, err
		}
		b.cfg.Hostname = req.Hostname
	}
	if req.ControlURL != "" {
		b.cfg.ControlURL = req.ControlURL
	}
	if req.AuthKey != "" {
		b.cfg.AuthKey = req.AuthKey
	}
	if len(req.AdvertiseTags) > 0 {
		b.cfg.Tags = append([]string(nil), req.AdvertiseTags...)
	}
	b.status.AllowTailnetMembers = req.AllowTailnetMembers
	b.status.Outbound = req.Outbound
	b.status.ControlURL = b.cfg.ControlURL
	b.status.Tags = append([]string(nil), b.cfg.Tags...)
	b.status.Error = ""
	b.status.State = "starting"

	srv, lc, err := b.ensureServerLocked()
	if err != nil {
		b.status.State = "disabled"
		b.status.Error = err.Error()
		cur := cloneStatus(b.status)
		b.mu.Unlock()
		return cur, err
	}
	authKey := b.cfg.AuthKey
	b.mu.Unlock()

	if authKey != "" {
		st, err := srv.Up(ctx)
		b.mu.Lock()
		defer b.mu.Unlock()
		if err != nil {
			b.status.Error = err.Error()
			return cloneStatus(b.status), fmt.Errorf("tsnet up: %w", err)
		}
		if st != nil {
			b.applyIPNStatusLocked(st)
		}
		return cloneStatus(b.status), nil
	}

	// Interactive mode: trigger login and wait briefly for AuthURL/state change.
	_ = lc.StartLoginInteractive(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for {
		st, err := lc.StatusWithoutPeers(ctx)
		if err == nil && st != nil {
			b.mu.Lock()
			b.applyIPNStatusLocked(st)
			cur := cloneStatus(b.status)
			b.mu.Unlock()
			if cur.State == "running" || cur.AuthURL != "" {
				return cur, nil
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
	return b.Status(), nil
}

// Disable stops and closes the active tsnet.Server node.
func (b *Backend) Disable(_ context.Context) (tailscale.Status, error) {
	return b.shutdownNode(false)
}

// Login triggers interactive Tailscale login and returns updated status.
func (b *Backend) Login(ctx context.Context) (tailscale.Status, error) {
	b.mu.Lock()
	_, lc, err := b.ensureServerLocked()
	b.mu.Unlock()
	if err != nil {
		return b.Status(), err
	}
	if err := lc.StartLoginInteractive(ctx); err != nil {
		return b.Status(), fmt.Errorf("tsnet login: %w", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		st, err := lc.StatusWithoutPeers(ctx)
		if err == nil && st != nil {
			b.mu.Lock()
			b.applyIPNStatusLocked(st)
			cur := cloneStatus(b.status)
			b.mu.Unlock()
			if cur.AuthURL != "" || cur.State == "running" {
				return cur, nil
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
	return b.Status(), nil
}

// Logout signs out of the tailnet and shuts down the tsnet node.
func (b *Backend) Logout(ctx context.Context) (tailscale.Status, error) {
	b.mu.Lock()
	lc := b.lc
	b.mu.Unlock()
	if lc != nil {
		if err := lc.Logout(ctx); err != nil {
			return b.Status(), fmt.Errorf("tsnet logout: %w", err)
		}
	}
	return b.shutdownNode(true)
}

// Rename validates hostname and updates the node's Tailscale hostname prefs.
func (b *Backend) Rename(ctx context.Context, hostname string) (tailscale.Status, error) {
	if err := tailscale.ValidateHostname(hostname); err != nil {
		return b.Status(), err
	}
	b.mu.Lock()
	b.cfg.Hostname = hostname
	lc := b.lc
	srv := b.srv
	b.mu.Unlock()
	if srv != nil {
		srv.Hostname = hostname
	}
	if lc != nil {
		mp := &ipn.MaskedPrefs{
			Prefs:       ipn.Prefs{Hostname: hostname},
			HostnameSet: true,
		}
		if _, err := lc.EditPrefs(ctx, mp); err != nil {
			return b.Status(), fmt.Errorf("tsnet rename: %w", err)
		}
	}
	return b.Status(), nil
}

// ListenAddr opens a TCP listener on the tailnet via tsnet.Server.Listen and
// serves the rex.tailnet.tcp.v1 protocol, checking WhoIs against policy.
func (b *Backend) ListenAddr(ctx context.Context, addr string) (string, error) {
	if addr == "" {
		addr = ":0"
	}
	b.mu.Lock()
	srv, lc, err := b.ensureServerLocked()
	b.mu.Unlock()
	if err != nil {
		return "", err
	}
	ln, err := srv.Listen("tcp", addr)
	if err != nil {
		return "", fmt.Errorf("tsnet listen %s: %w", addr, err)
	}
	b.mu.Lock()
	b.listeners = append(b.listeners, ln)
	b.mu.Unlock()

	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go b.handleTailnetConn(ctx, lc, c)
		}
	}()
	return ln.Addr().String(), nil
}

func (b *Backend) handleTailnetConn(ctx context.Context, lc *local.Client, c net.Conn) {
	defer c.Close()
	peer := ""
	if lc != nil && c.RemoteAddr() != nil {
		if wi, err := lc.WhoIs(ctx, c.RemoteAddr().String()); err == nil && wi != nil && wi.UserProfile != nil {
			peer = wi.UserProfile.LoginName
			b.mu.Lock()
			allowMembers := b.status.AllowTailnetMembers
			owner := ""
			if b.status.Account != nil {
				owner = b.status.Account.LoginName
			}
			b.mu.Unlock()
			if !allowMembers && owner != "" && peer != "" && peer != owner {
				_ = json.NewEncoder(c).Encode(tailscale.TailnetTCPAck{OK: false, Error: "tailnet caller not permitted by policy"})
				return
			}
		}
	}
	br := bufio.NewReader(c)
	hdr, err := tailscale.ReadTailnetHeader(br)
	if err != nil {
		_ = json.NewEncoder(c).Encode(tailscale.TailnetTCPAck{OK: false, Error: err.Error()})
		return
	}
	var d net.Dialer
	targetConn, err := d.DialContext(ctx, "tcp", hdr.Target)
	if err != nil {
		_ = json.NewEncoder(c).Encode(tailscale.TailnetTCPAck{OK: false, Error: err.Error()})
		return
	}
	defer targetConn.Close()
	node := b.Config().Hostname
	if st := b.Status(); st.DNSName != "" {
		node = st.DNSName
	}
	if err := json.NewEncoder(c).Encode(tailscale.TailnetTCPAck{OK: true, Node: node}); err != nil {
		return
	}
	bridgeConns(br, c, targetConn)
}

// DialTailnet connects to a rex.tailnet.tcp.v1 listener over the tailnet using
// tsnet.Server.Dial and negotiates forwarding to target.
func (b *Backend) DialTailnet(ctx context.Context, helperAddr, target, peer string) (net.Conn, error) {
	b.mu.Lock()
	srv, _, err := b.ensureServerLocked()
	b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if srv == nil {
		return nil, errors.New("tsnet server not initialized")
	}
	conn, err := srv.Dial(ctx, "tcp", helperAddr)
	if err != nil {
		return nil, fmt.Errorf("tsnet dial %s: %w", helperAddr, err)
	}
	if err := tailscale.WriteTailnetHeader(conn, target, peer); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	line, err := br.ReadBytes('\n')
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	var ack tailscale.TailnetTCPAck
	if err := json.Unmarshal(line, &ack); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("invalid tailnet ack: %w", err)
	}
	if !ack.OK {
		_ = conn.Close()
		return nil, fmt.Errorf("%s dial refused: %s", brand.SubprotocolTailnetTCP, ack.Error)
	}
	return &bufferedConn{Conn: conn, br: br}, nil
}

func (b *Backend) shutdownNode(clearAuth bool) (tailscale.Status, error) {
	b.mu.Lock()
	listeners := b.listeners
	b.listeners = nil
	srv := b.srv
	b.srv = nil
	b.lc = nil
	if clearAuth {
		b.cfg.AuthKey = ""
		b.status = tailscale.Status{
			State:      "disabled",
			ControlURL: b.cfg.ControlURL,
		}
	} else {
		b.status.State = "disabled"
		b.status.AuthURL = ""
		b.status.HTTPS = nil
	}
	cur := cloneStatus(b.status)
	b.mu.Unlock()

	for _, ln := range listeners {
		_ = ln.Close()
	}
	var err error
	if srv != nil {
		err = srv.Close()
	}
	return cur, err
}

// Close shuts down listeners and the underlying tsnet.Server.
func (b *Backend) Close() error {
	_, err := b.shutdownNode(false)
	return err
}

type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (bc *bufferedConn) Read(p []byte) (int, error) { return bc.br.Read(p) }

func (bc *bufferedConn) CloseWrite() error {
	if cw, ok := bc.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func bridgeConns(srcReader io.Reader, srcConn, dstConn net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(dstConn, srcReader)
		if cw, ok := dstConn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(srcConn, dstConn)
		if cw, ok := srcConn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}
