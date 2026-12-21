package tailscale

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/rvabraham/portal/internal/brand"
)

var validHostnameRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// ValidateHostname enforces Tailscale's DNS-label rule (1-63 ASCII alnum/hyphen).
func ValidateHostname(name string) error {
	if !validHostnameRe.MatchString(name) {
		return fmt.Errorf("invalid hostname %q: must be 1 to 63 ASCII letters, digits, or hyphens, not starting or ending with a hyphen", name)
	}
	return nil
}

// Backend defines the node lifecycle and rex.tailnet.tcp.v1 listener interface.
// Implementations include LoopbackBackend (deterministic offline/CI mode) and
// TsnetAdapter (plug-in point for tailscale.com/tsnet).
type Backend interface {
	Status() Status
	Enable(ctx context.Context, req EnableRequest) (Status, error)
	Disable(ctx context.Context) (Status, error)
	Login(ctx context.Context) (Status, error)
	Logout(ctx context.Context) (Status, error)
	Rename(ctx context.Context, hostname string) (Status, error)
	ListenAddr(ctx context.Context, addr string) (string, error)
	DialTailnet(ctx context.Context, helperAddr, target, peer string) (net.Conn, error)
	Close() error
}

// TsnetConfig holds configuration for a real tailscale.com/tsnet node adapter.
type TsnetConfig struct {
	Hostname   string
	StateDir   string
	ControlURL string
	AuthKey    string
	Tags       []string
}

// TsnetFactory allows embedding a real tailscale.com/tsnet Backend when built
// with tsnet support, without forcing heavy tsnet dependencies into pure-Go CI.
var TsnetFactory func(cfg TsnetConfig) (Backend, error)

// LoopbackBackend provides a deterministic, zero-network Tailscale implementation
// for offline CI and local testing of the rex.tailnet.tcp.v1 protocol.
type LoopbackBackend struct {
	mu       sync.Mutex
	status   Status
	hostname string
	enrolled bool
	listeners []net.Listener
	upstream string
}

// NewLoopbackBackend creates a loopback/mock Tailscale backend.
func NewLoopbackBackend(defaultHostname string) *LoopbackBackend {
	if defaultHostname == "" {
		defaultHostname = "portal"
	}
	return &LoopbackBackend{
		hostname: defaultHostname,
		status: Status{
			State:               "disabled",
			AllowTailnetMembers: false,
		},
	}
}

func (b *LoopbackBackend) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := b.status
	if b.status.Account != nil {
		acc := *b.status.Account
		cp.Account = &acc
	}
	if b.status.HTTPS != nil {
		h := *b.status.HTTPS
		cp.HTTPS = &h
	}
	if len(b.status.Tags) > 0 {
		cp.Tags = append([]string(nil), b.status.Tags...)
	}
	return cp
}

func (b *LoopbackBackend) Enable(_ context.Context, req EnableRequest) (Status, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if req.Hostname != "" {
		if err := ValidateHostname(req.Hostname); err != nil {
			return b.status, err
		}
		b.hostname = req.Hostname
	}
	b.status.AllowTailnetMembers = req.AllowTailnetMembers
	b.status.Outbound = req.Outbound
	b.status.ControlURL = req.ControlURL
	if len(req.AdvertiseTags) > 0 {
		b.status.Tags = append([]string(nil), req.AdvertiseTags...)
	}
	b.status.Error = ""
	if req.AuthKey != "" || b.enrolled {
		b.enrolled = true
		dns := strings.ToLower(b.hostname) + ".loopback.ts.net"
		b.status.State = "running"
		b.status.DNSName = dns
		b.status.TailnetName = "loopback.ts.net"
		b.status.AuthURL = ""
		b.status.Account = &Account{LoginName: "local@portal.test"}
		b.status.HTTPS = &HTTPSStatus{State: "available", URL: "https://" + dns}
	} else {
		b.status.State = "needs_login"
		b.status.AuthURL = "https://login.loopback.ts.net/a/" + strings.ToLower(b.hostname)
		b.status.HTTPS = &HTTPSStatus{State: "pending"}
	}
	return b.status, nil
}

func (b *LoopbackBackend) Disable(_ context.Context) (Status, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.status.State = "disabled"
	b.status.AuthURL = ""
	b.status.HTTPS = nil
	return b.status, nil
}

func (b *LoopbackBackend) Login(_ context.Context) (Status, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.status.State == "disabled" {
		b.status.State = "needs_login"
	}
	b.status.AuthURL = "https://login.loopback.ts.net/a/" + strings.ToLower(b.hostname)
	if b.status.HTTPS == nil {
		b.status.HTTPS = &HTTPSStatus{State: "pending"}
	}
	return b.status, nil
}

func (b *LoopbackBackend) Logout(_ context.Context) (Status, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.enrolled = false
	b.status = Status{
		State:               "disabled",
		AllowTailnetMembers: false,
	}
	return b.status, nil
}

func (b *LoopbackBackend) Rename(_ context.Context, hostname string) (Status, error) {
	if err := ValidateHostname(hostname); err != nil {
		return b.Status(), err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hostname = hostname
	if b.status.State == "running" {
		dns := strings.ToLower(hostname) + ".loopback.ts.net"
		b.status.DNSName = dns
		b.status.HTTPS = &HTTPSStatus{State: "available", URL: "https://" + dns}
	}
	return b.status, nil
}

// ListenAddr starts a local TCP listener speaking rex.tailnet.tcp.v1 that
// proxies accepted connections to the target requested in TailnetTCPHeader.
func (b *LoopbackBackend) ListenAddr(ctx context.Context, addr string) (string, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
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
			go b.handleTailnetConn(ctx, c)
		}
	}()
	return ln.Addr().String(), nil
}

func (b *LoopbackBackend) handleTailnetConn(ctx context.Context, c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	hdr, err := ReadTailnetHeader(br)
	if err != nil {
		_ = json.NewEncoder(c).Encode(TailnetTCPAck{OK: false, Error: err.Error()})
		return
	}
	var d net.Dialer
	targetConn, err := d.DialContext(ctx, "tcp", hdr.Target)
	if err != nil {
		_ = json.NewEncoder(c).Encode(TailnetTCPAck{OK: false, Error: err.Error()})
		return
	}
	defer targetConn.Close()
	if err := json.NewEncoder(c).Encode(TailnetTCPAck{OK: true, Node: b.hostname + ".loopback.ts.net"}); err != nil {
		return
	}
	bridgeConns(br, c, targetConn)
}

// DialTailnet connects to a rex.tailnet.tcp.v1 helper listener and negotiates
// forwarding to target.
func (b *LoopbackBackend) DialTailnet(ctx context.Context, helperAddr, target, peer string) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", helperAddr)
	if err != nil {
		return nil, err
	}
	if err := WriteTailnetHeader(conn, target, peer); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	line, err := br.ReadBytes('\n')
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	var ack TailnetTCPAck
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

func (b *LoopbackBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, ln := range b.listeners {
		_ = ln.Close()
	}
	b.listeners = nil
	return nil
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
		if tc, ok := dstConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(srcConn, dstConn)
		if tc, ok := srcConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}
