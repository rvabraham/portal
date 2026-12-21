package pairing

import (
	"context"
	"io"
	"net"
	"sync"
	"time"

	"github.com/coder/websocket"
)

type relayStreamConn struct {
	streamID string
	deviceID string
	sendFn   func([]byte) error
	closeFn  func()
	onDone   func()

	mu      sync.Mutex
	chunks  chan []byte
	buf     []byte
	closed  bool
	once    sync.Once
}

func newRelayStreamConn(streamID, deviceID string, sendFn func([]byte) error, closeFn func()) *relayStreamConn {
	return &relayStreamConn{
		streamID: streamID,
		deviceID: deviceID,
		sendFn:   sendFn,
		closeFn:  closeFn,
		chunks:   make(chan []byte, 256),
	}
}

func (c *relayStreamConn) feed(b []byte) {
	cp := append([]byte(nil), b...)
	select {
	case c.chunks <- cp:
	default:
		c.remoteClose()
	}
}

func (c *relayStreamConn) remoteClose() {
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.chunks)
		if c.onDone != nil {
			c.onDone()
		}
	})
}

func (c *relayStreamConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		c.mu.Unlock()
		return n, nil
	}
	c.mu.Unlock()
	chunk, ok := <-c.chunks
	if !ok {
		return 0, io.EOF
	}
	n := copy(p, chunk)
	if n < len(chunk) {
		c.mu.Lock()
		c.buf = append(c.buf, chunk[n:]...)
		c.mu.Unlock()
	}
	return n, nil
}

func (c *relayStreamConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	c.mu.Unlock()
	if err := c.sendFn(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *relayStreamConn) Close() error {
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.chunks)
		if c.closeFn != nil {
			c.closeFn()
		}
		if c.onDone != nil {
			c.onDone()
		}
	})
	return nil
}

func (c *relayStreamConn) LocalAddr() net.Addr                { return pairAddr("relay-host") }
func (c *relayStreamConn) RemoteAddr() net.Addr               { return pairAddr(c.deviceID) }
func (c *relayStreamConn) SetDeadline(t time.Time) error      { return nil }
func (c *relayStreamConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *relayStreamConn) SetWriteDeadline(t time.Time) error { return nil }

type wsStreamConn struct {
	ctx context.Context
	ws  *websocket.Conn
	mu  sync.Mutex
	buf []byte
}

func newWSStreamConn(ctx context.Context, ws *websocket.Conn) *wsStreamConn {
	return &wsStreamConn{ctx: ctx, ws: ws}
}

func (c *wsStreamConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		c.mu.Unlock()
		return n, nil
	}
	c.mu.Unlock()
	_, data, err := c.ws.Read(c.ctx)
	if err != nil {
		return 0, err
	}
	n := copy(p, data)
	if n < len(data) {
		c.mu.Lock()
		c.buf = append(c.buf, data[n:]...)
		c.mu.Unlock()
	}
	return n, nil
}

func (c *wsStreamConn) Write(p []byte) (int, error) {
	wctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
	defer cancel()
	if err := c.ws.Write(wctx, websocket.MessageBinary, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *wsStreamConn) Close() error {
	return c.ws.Close(websocket.StatusNormalClosure, "")
}

func (c *wsStreamConn) LocalAddr() net.Addr                { return pairAddr("relay-client") }
func (c *wsStreamConn) RemoteAddr() net.Addr               { return pairAddr("relay-server") }
func (c *wsStreamConn) SetDeadline(t time.Time) error      { return nil }
func (c *wsStreamConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *wsStreamConn) SetWriteDeadline(t time.Time) error { return nil }

type pairAddr string

func (a pairAddr) Network() string { return "pairing" }
func (a pairAddr) String() string  { return string(a) }
