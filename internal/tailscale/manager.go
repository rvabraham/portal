package tailscale

import (
	"context"
	"net"
	"os"
	"sync"
)

// Manager owns the server's Tailscale node state, delegating to either a
// running portal-net-tailscale helper subprocess or an in-process Backend.
type Manager struct {
	mu       sync.Mutex
	backend  Backend
	onChange func(Status)
}

// NewManager creates a Manager backed by b (or LoopbackBackend if nil).
func NewManager(b Backend, onChange func(Status)) *Manager {
	if b == nil {
		host, _ := os.Hostname()
		if ValidateHostname(host) != nil {
			host = "portal"
		}
		b = NewLoopbackBackend(host)
	}
	return &Manager{backend: b, onChange: onChange}
}

func (m *Manager) emit(st Status) {
	if m.onChange != nil {
		m.onChange(st)
	}
}

// Status returns the current Tailscale status.
func (m *Manager) Status() Status {
	m.mu.Lock()
	b := m.backend
	m.mu.Unlock()
	return b.Status()
}

func (m *Manager) Enable(ctx context.Context, req EnableRequest) (Status, error) {
	m.mu.Lock()
	b := m.backend
	m.mu.Unlock()
	st, err := b.Enable(ctx, req)
	if err == nil {
		m.emit(st)
	}
	return st, err
}

func (m *Manager) Disable(ctx context.Context) (Status, error) {
	m.mu.Lock()
	b := m.backend
	m.mu.Unlock()
	st, err := b.Disable(ctx)
	if err == nil {
		m.emit(st)
	}
	return st, err
}

func (m *Manager) Login(ctx context.Context) (Status, error) {
	m.mu.Lock()
	b := m.backend
	m.mu.Unlock()
	st, err := b.Login(ctx)
	if err == nil {
		m.emit(st)
	}
	return st, err
}

func (m *Manager) Logout(ctx context.Context) (Status, error) {
	m.mu.Lock()
	b := m.backend
	m.mu.Unlock()
	st, err := b.Logout(ctx)
	if err == nil {
		m.emit(st)
	}
	return st, err
}

func (m *Manager) Rename(ctx context.Context, hostname string) (Status, error) {
	m.mu.Lock()
	b := m.backend
	m.mu.Unlock()
	st, err := b.Rename(ctx, hostname)
	if err == nil {
		m.emit(st)
	}
	return st, err
}

func (m *Manager) ListenAddr(ctx context.Context, addr string) (string, error) {
	m.mu.Lock()
	b := m.backend
	m.mu.Unlock()
	return b.ListenAddr(ctx, addr)
}

func (m *Manager) DialTailnet(ctx context.Context, helperAddr, target, peer string) (net.Conn, error) {
	m.mu.Lock()
	b := m.backend
	m.mu.Unlock()
	return b.DialTailnet(ctx, helperAddr, target, peer)
}

func (m *Manager) Close() error {
	m.mu.Lock()
	b := m.backend
	m.mu.Unlock()
	return b.Close()
}
