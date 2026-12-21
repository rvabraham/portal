// Package client provides a minimal WebSocket control and data client for
// Portal's CLI, interactive attach, and end-to-end tests.
package client

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/transport"
)

// Client is a single control connection to a Portal server.
type Client struct {
	ws        *websocket.Conn
	endpoint  string
	clientID  string
	token     string
	apiRev    int
	serverRev int

	nextID atomic.Uint64

	mu        sync.Mutex
	pending   map[string]chan protocol.Response
	events    chan protocol.Event
	listeners map[int]func(protocol.Event)
	nextSubID int
	closed    chan struct{}
	once      sync.Once
	readErr   error
}

// SubscribeEvents registers a callback that receives every control event
// without competing with callers reading from Events(). Call the returned
// function to unsubscribe.
func (c *Client) SubscribeEvents(fn func(protocol.Event)) func() {
	c.mu.Lock()
	if c.listeners == nil {
		c.listeners = make(map[int]func(protocol.Event))
	}
	id := c.nextSubID
	c.nextSubID++
	c.listeners[id] = fn
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.listeners, id)
		c.mu.Unlock()
	}
}

// DialOptions configures a control connection handshake.
type DialOptions struct {
	Endpoint       string
	ClientHello    protocol.ClientHello
	APIRevision    *int
	APIMinRevision *int
	Features       []string
	ReconnectToken string
	Timeout        time.Duration
	TLSConfig      *tls.Config
	DialContext    func(ctx context.Context, network, addr string) (net.Conn, error)
}

func buildHTTPClient(endpoint string, tlsCfg *tls.Config, dialFn func(ctx context.Context, network, addr string) (net.Conn, error), path string) (string, *http.Client, error) {
	scheme, addr := transport.ParseEndpoint(endpoint)
	tr := &http.Transport{}
	if tlsCfg != nil {
		tr.TLSClientConfig = tlsCfg
	} else if strings.HasPrefix(addr, "https://") || strings.HasPrefix(addr, "wss://") {
		tr.TLSClientConfig = transport.NewClientTLSConfig(nil, "", false)
	}
	if dialFn != nil {
		tr.DialContext = dialFn
	}
	var wsURL string
	switch scheme {
	case "unix":
		wsURL = "ws://portal.local" + path
		if tr.DialContext == nil {
			tr.DialContext = func(dctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dctx, "unix", addr)
			}
		}
	case "ssh":
		wsURL = "ws://portal.local" + path
		if tr.DialContext == nil {
			sshDialer, err := transport.NewSSHDialerFromURL(addr)
			if err != nil {
				return "", nil, err
			}
			tr.DialContext = sshDialer.DialContext
		}
	case "ws":
		wsURL = strings.TrimRight(addr, "/") + path
	case "http":
		wsURL = "ws" + strings.TrimPrefix(strings.TrimRight(addr, "/"), "http") + path
	default:
		wsURL = "ws://" + addr + path
	}
	return wsURL, &http.Client{Transport: tr}, nil
}

// Dial opens a rex.control.v1 WebSocket to opts.Endpoint and completes
// the hello/welcome handshake.
func Dial(ctx context.Context, opts DialOptions) (*Client, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	wsURL, httpClient, err := buildHTTPClient(opts.Endpoint, opts.TLSConfig, opts.DialContext, protocol.ControlPath)
	if err != nil {
		return nil, err
	}

	dctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	ws, _, err := websocket.Dial(dctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{brand.SubprotocolControl},
		HTTPClient:   httpClient,
	})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(protocol.MaxMessageBytes)

	rev := brand.APIRevision
	if opts.APIRevision != nil {
		rev = *opts.APIRevision
	}
	hello := protocol.Hello{
		Type:           protocol.TypeHello,
		Client:         opts.ClientHello,
		APIRevision:    &rev,
		APIMinRevision: opts.APIMinRevision,
		ReconnectToken: opts.ReconnectToken,
		Features:       opts.Features,
	}
	if hello.Client.Kind == "" {
		hello.Client.Kind = "cli"
	}
	data, err := protocol.MarshalJSONBytes(hello)
	if err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	if err := ws.Write(dctx, websocket.MessageText, data); err != nil {
		_ = ws.CloseNow()
		return nil, err
	}

	_, wdata, err := ws.Read(dctx)
	if err != nil {
		_ = ws.CloseNow()
		return nil, fmt.Errorf("read welcome: %w", err)
	}
	var welcome protocol.Welcome
	if err := json.Unmarshal(wdata, &welcome); err != nil || welcome.Type != protocol.TypeWelcome {
		_ = ws.CloseNow()
		return nil, fmt.Errorf("invalid welcome: %s", string(wdata))
	}

	c := &Client{
		ws:        ws,
		endpoint:  opts.Endpoint,
		clientID:  welcome.Client.ID,
		token:     welcome.Client.ReconnectToken,
		serverRev: welcome.APIServerRevision,
		pending:   map[string]chan protocol.Response{},
		events:    make(chan protocol.Event, 256),
		closed:    make(chan struct{}),
	}
	if welcome.APIRevision != nil {
		c.apiRev = *welcome.APIRevision
	}
	go c.readLoop()
	return c, nil
}

// ClientID returns the server-assigned client ID.
func (c *Client) ClientID() string { return c.clientID }

// ReconnectToken returns the server-issued reconnect token.
func (c *Client) ReconnectToken() string { return c.token }

// ServerRevision returns the server's newest API revision.
func (c *Client) ServerRevision() int { return c.serverRev }

// Events returns the incoming event channel (closed when connection ends).
func (c *Client) Events() <-chan protocol.Event { return c.events }

// Close closes the WebSocket connection cleanly.
func (c *Client) Close() error {
	c.once.Do(func() {
		close(c.closed)
		_ = c.ws.Close(websocket.StatusNormalClosure, "")
	})
	return nil
}

// Call invokes a control method and unmarshals the response payload into out.
func (c *Client) Call(ctx context.Context, method string, payload any, out any) error {
	id := strconv.FormatUint(c.nextID.Add(1), 10)
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	req := protocol.Request{
		Type:    protocol.TypeRequest,
		ID:      id,
		Method:  method,
		Payload: raw,
	}
	data, err := protocol.MarshalJSONBytes(req)
	if err != nil {
		return err
	}
	ch := make(chan protocol.Response, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()

	if err := c.ws.Write(ctx, websocket.MessageText, data); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return &RPCError{
				Code:    resp.Error.Code,
				Message: resp.Error.Message,
				Status:  resp.Error.Status,
			}
		}
		if out != nil && len(resp.Payload) > 0 {
			if err := json.Unmarshal(resp.Payload, out); err != nil {
				return fmt.Errorf("decode %s response: %w", method, err)
			}
		}
		return nil
	case <-c.closed:
		c.mu.Lock()
		err := c.readErr
		c.mu.Unlock()
		if err != nil {
			return err
		}
		return fmt.Errorf("connection closed")
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// RPCError is a structured control-channel error returned by the server.
type RPCError struct {
	Code    string
	Message string
	Status  int
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (c *Client) readLoop() {
	defer func() {
		c.once.Do(func() {
			close(c.closed)
		})
		close(c.events)
	}()
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			c.mu.Lock()
			c.readErr = err
			c.mu.Unlock()
			return
		}
		var env struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		switch env.Type {
		case protocol.TypeResponse:
			var resp protocol.Response
			if json.Unmarshal(data, &resp) != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[resp.ID]
			delete(c.pending, resp.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- resp
			}
		case protocol.TypeEvent:
			var ev protocol.Event
			if json.Unmarshal(data, &ev) != nil {
				continue
			}
			c.mu.Lock()
			var subs []func(protocol.Event)
			for _, fn := range c.listeners {
				subs = append(subs, fn)
			}
			c.mu.Unlock()
			for _, fn := range subs {
				fn(ev)
			}
			select {
			case c.events <- ev:
			default:
			}
		}
	}
}

// DialData opens a /api/data WebSocket with subprotocol against endpoint.
func DialData(ctx context.Context, endpoint, subprotocol string) (*websocket.Conn, error) {
	return DialDataWithOptions(ctx, DialOptions{Endpoint: endpoint}, subprotocol)
}

// DialDataWithOptions opens a /api/data WebSocket using full DialOptions (TLS, SSH, custom dialer).
func DialDataWithOptions(ctx context.Context, opts DialOptions, subprotocol string) (*websocket.Conn, error) {
	wsURL, httpClient, err := buildHTTPClient(opts.Endpoint, opts.TLSConfig, opts.DialContext, protocol.DataPath)
	if err != nil {
		return nil, err
	}
	var subs []string
	if subprotocol != "" {
		subs = []string{subprotocol}
	}
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: subs,
		HTTPClient:   httpClient,
	})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(16 << 20)
	return ws, nil
}
