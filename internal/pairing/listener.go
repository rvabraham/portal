package pairing

import (
	"net"
	"sync"
)

// ConnListener implements net.Listener backed by pushed net.Conn instances
// (used to feed authenticated E2E-encrypted pairing streams into transport.NewListener).
type ConnListener struct {
	ch     chan net.Conn
	done   chan struct{}
	once   sync.Once
	addr   net.Addr
}

// NewConnListener creates a ConnListener with the given local address label.
func NewConnListener(label string) *ConnListener {
	if label == "" {
		label = "pairing"
	}
	return &ConnListener{
		ch:   make(chan net.Conn, 64),
		done: make(chan struct{}),
		addr: pairAddr(label),
	}
}

// Push hands an authenticated net.Conn to Accept. Returns false if closed.
func (l *ConnListener) Push(c net.Conn) bool {
	select {
	case <-l.done:
		_ = c.Close()
		return false
	case l.ch <- c:
		return true
	}
}

func (l *ConnListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	case c := <-l.ch:
		return c, nil
	}
}

func (l *ConnListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *ConnListener) Addr() net.Addr { return l.addr }
