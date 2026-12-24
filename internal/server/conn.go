package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/protocol"
)

// Router dispatches control API requests. The api package implements it;
// the core only defines the interface (the core never imports handlers).
type Router interface {
	// Handle runs one request. It returns the result payload or an
	// error to serialize as a response error.
	Handle(ctx context.Context, srv *Server, conn *Conn, method string, payload []byte) (any, error)
	// MethodKnown reports whether the method exists (for
	// method_not_found shaping).
	MethodKnown(method string) bool
}

// Conn is one control connection.
type Conn struct {
	srv *Server
	ws  *websocket.Conn

	clientID        string
	principal       protocol.Principal
	helloInfo       protocol.ClientHello
	connectedAt     time.Time
	eventScope      string // "", "session", "all"
	attachedSessions map[string]bool
	apiRevision     int
	features        []string

	// outbound frames: events and responses, in queue order.
	out     chan []byte
	outUsed atomic.Int64 // bytes queued, for the 8 MiB backlog cap
	seq     atomic.Uint64
	lastAck uint64

	closeOnce sync.Once
	done      chan struct{}
}

func NewConn(srv *Server, ws *websocket.Conn, principal protocol.Principal) *Conn {
	return &Conn{
		srv:             srv,
		ws:              ws,
		principal:       principal,
		connectedAt:     time.Now().UTC(),
		attachedSessions: map[string]bool{},
		out:             make(chan []byte, 1024),
		done:            make(chan struct{}),
	}
}

func jsonUnmarshal(data []byte, v any) error {
	return json.Unmarshal(data, v)
}

// ClientID returns the connection's client id (after handshake).
func (c *Conn) ClientID() string { return c.clientID }

type ctxKeyForwardedFor struct{}

// WithForwardedFor attaches a forwarded_for client ID to ctx.
func WithForwardedFor(ctx context.Context, clientID string) context.Context {
	if clientID == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxKeyForwardedFor{}, clientID)
}

// ForwardedForFromContext extracts the forwarded_for client ID from ctx.
func ForwardedForFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(ctxKeyForwardedFor{}).(string); ok {
		return v
	}
	return ""
}

// CurrentSeq returns the last event seq enqueued on this connection.
func (c *Conn) CurrentSeq() uint64 { return c.seq.Load() }

// enqueueEvent appends an event frame; above the 8 MiB backlog cap the
// connection is closed with 1008.
func (c *Conn) enqueueEvent(payload []byte) {
	if c.outUsed.Load() > protocol.EventBacklogBytes {
		c.CloseNow(websocket.StatusPolicyViolation, protocol.ReasonEventBacklogExceeded)
		return
	}
	c.seq.Add(1)
	frame := protocol.Event{
		Type:   protocol.TypeEvent,
		Seq:    c.seq.Load(),
		Payload: payload,
	}
	data, err := protocol.MarshalJSONBytes(frame)
	if err != nil {
		return
	}
	c.outUsed.Add(int64(len(data)))
	select {
	case c.out <- data:
	case <-c.done:
	default:
		c.CloseNow(websocket.StatusPolicyViolation, protocol.ReasonEventBacklogExceeded)
	}
}

// sendResponse queues a response frame.
func (c *Conn) sendResponse(id string, seq uint64, payload []byte, rerr *protocol.ResponseError) {
	resp := protocol.Response{
		Type: protocol.TypeResponse,
		ID:  id,
		Seq: seq,
	}
	if rerr != nil {
		resp.Error = rerr
	} else {
		resp.Payload = payload
	}
	data, err := protocol.MarshalJSONBytes(resp)
	if err != nil {
		return
	}
	select {
	case c.out <- data:
	case <-c.done:
	}
}

// CloseNow closes the websocket with a status and reason.
func (c *Conn) CloseNow(status websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.ws.Close(status, reason)
	})
}

func (c *Conn) writer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case data := <-c.out:
			wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := c.ws.Write(wctx, websocket.MessageText, data)
			cancel()
			if err != nil {
				c.CloseNow(websocket.StatusInternalError, "write failed")
				return
			}
			c.outUsed.Add(-int64(len(data)))
		}
	}
}

// Serve runs the connection: handshake, then the request loop, until the
// client disconnects or the server stops.
func (c *Conn) Serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.srv.addConn(c)
	defer c.srv.removeConn(c)

	go c.writer(ctx)
	go c.keepalive(ctx)

	if err := c.handshake(ctx); err != nil {
		c.CloseNow(websocket.StatusProtocolError, protocol.ReasonProtocolError)
		return err
	}

	for {
		msgType, data, err := c.ws.Read(ctx)
		if err != nil {
			return err
		}
		if msgType == websocket.MessageBinary {
			c.CloseNow(websocket.StatusUnsupportedData, protocol.ReasonProtocolError)
			return fmt.Errorf("binary message on control channel")
		}
		if !utf8.Valid(data) {
			c.CloseNow(websocket.StatusInvalidFramePayloadData, "invalid UTF-8")
			return fmt.Errorf("non-utf8 text on control channel")
		}
		var env struct {
			Type         string          `json:"type"`
			ID           any             `json:"id"`
			Method       string          `json:"method"`
			Payload      json.RawMessage `json:"payload"`
			ForwardedFor string          `json:"forwarded_for"`
		}
		if err := jsonUnmarshal(data, &env); err != nil {
			c.CloseNow(websocket.StatusProtocolError, protocol.ReasonProtocolError)
			return fmt.Errorf("invalid JSON on control channel")
		}
		switch env.Type {
		case protocol.TypeRequest:
			// A request id must be a client-chosen string; a numeric id
			// closes the connection with 1002.
			idStr, ok := env.ID.(string)
			if !ok {
				c.CloseNow(websocket.StatusProtocolError, protocol.ReasonProtocolError)
				return fmt.Errorf("request id is not a string")
			}
			c.handleRequest(WithForwardedFor(ctx, env.ForwardedFor), idStr, env.Method, env.Payload)
		case protocol.TypeAck:
			var ack protocol.Ack
			if err := jsonUnmarshal(data, &ack); err == nil && ack.Seq > c.lastAck {
				c.lastAck = ack.Seq
			}
		default:
			// Unknown message types are skipped; a following request
			// still succeeds.
		}
	}
}

func (c *Conn) handshake(ctx context.Context) error {
	hctx, cancel := context.WithTimeout(ctx, protocol.HelloTimeout*time.Second)
	defer cancel()
	msgType, data, err := c.ws.Read(hctx)
	if err != nil {
		return err
	}
	if msgType == websocket.MessageBinary {
		c.CloseNow(websocket.StatusUnsupportedData, protocol.ReasonProtocolError)
		return errors.New("binary first message")
	}
	if !utf8.Valid(data) {
		c.CloseNow(websocket.StatusInvalidFramePayloadData, "invalid UTF-8")
		return errors.New("non-utf8 first message")
	}
	var probe struct {
		Type   string `json:"type"`
		Method string `json:"method"`
	}
	if err := jsonUnmarshal(data, &probe); err != nil {
		c.CloseNow(websocket.StatusProtocolError, protocol.ReasonProtocolError)
		return errors.New("first message is not JSON")
	}
	if probe.Type != protocol.TypeHello {
		// A request first closes 1002.
		c.CloseNow(websocket.StatusProtocolError, protocol.ReasonProtocolError)
		return errors.New("first message is not hello")
	}

	var hello protocol.Hello
	if err := jsonUnmarshal(data, &hello); err != nil {
		c.CloseNow(websocket.StatusProtocolError, protocol.ReasonProtocolError)
		return errors.New("invalid hello")
	}

	// Sanitize per the reference: label <= 64 bytes (truncate), name and
	// version <= 256 bytes; unknown kinds count as "other".
	info := hello.Client
	if len(info.Label) > 64 {
		info.Label = info.Label[:64]
	}
	if len(info.Name) > 256 {
		info.Name = info.Name[:256]
	}
	if len(info.Version) > 256 {
		info.Version = info.Version[:256]
	}
	switch info.Kind {
	case "app", "cli", "agent":
	default:
		if info.Kind != "" {
			info.Kind = "other"
		}
	}
	c.helloInfo = protocol.ClientHello{
		Kind: info.Kind, Platform: info.Platform,
		Name: info.Name, Version: info.Version, Label: info.Label,
	}

	// Revision negotiation. The server speaks 0..57.
	clientMin := 0
	if hello.APIMinRevision != nil {
		clientMin = *hello.APIMinRevision
	}
	clientMax := 999
	if hello.APIRevision != nil {
		clientMax = *hello.APIRevision
	} else if clientMin > 0 {
		// The reference formats an unset client max as the top of the
		// min's century ("client needs 900 to 999").
		clientMax = (clientMin/100)*100 + 99
	}
	if clientMin > brand.APIRevision || clientMax < brand.APIMinRevision {
		msg := fmt.Sprintf(protocol.ReasonNoCommonRevision, brand.APIMinRevision, brand.APIRevision, clientMin, clientMax)
		c.CloseNow(websocket.StatusPolicyViolation, msg)
		return errors.New("no common API revision")
	}
	c.apiRevision = 0
	if hello.APIRevision != nil {
		c.apiRevision = *hello.APIRevision
	}

	resumed := c.srv.registerClient(c, hello.ReconnectToken)

	// Track ghostsnp/kitty features advertised by this client.
	if hasFeature(hello.Features, "kitty_graphics") {
		c.features = append(c.features, "kitty_graphics")
	}
	if hasFeature(hello.Features, "ghostsnp:1") {
		c.features = append(c.features, "ghostsnp:1")
	}

	token := newToken22()
	c.srv.issueToken(c, token)

	welcome := protocol.Welcome{
		Type:              protocol.TypeWelcome,
		Protocol:          brand.SubprotocolControl,
		Limits:            protocol.WelcomeLimits{MaxMessageBytes: protocol.MaxMessageBytes},
		Client:            protocol.WelcomeClient{ID: c.clientID, ReconnectToken: token, Resumed: resumed},
		Features:          protocol.ServerFeatures(),
		APIServerRevision: brand.APIRevision,
	}
	if c.apiRevision > 0 {
		rev := c.apiRevision
		welcome.APIRevision = &rev
	}
	data, err = protocol.MarshalJSONBytes(welcome)
	if err != nil {
		return err
	}
	wctx, cancel2 := context.WithTimeout(ctx, 10*time.Second)
	defer cancel2()
	if err := c.ws.Write(wctx, websocket.MessageText, data); err != nil {
		return err
	}

	if !resumed {
		// Announce the client to "all"-scoped connections.
		go c.srv.emitControl(protocol.ClientJoinedPayload{
			Type:   "client_joined",
			Client: c.record(),
		}, true)
	} else {
		go c.srv.emitControl(protocol.ClientChangedPayload{
			Type:   "client_changed",
			Client: c.record(),
		}, true)
	}
	return nil
}

func hasFeature(list []string, want string) bool {
	for _, f := range list {
		if f == want {
			return true
		}
	}
	return false
}

// HasFeature reports whether the client advertised a hello feature
// (kitty_graphics, ghostsnp:1).
func (c *Conn) HasFeature(name string) bool { return hasFeature(c.features, name) }

// WantsGhostsnp reports whether the client advertised full snapshot
// support; otherwise it gets a fallback replay.
func (c *Conn) WantsGhostsnp() bool { return c.HasFeature("ghostsnp:1") }

// WantsKittyGraphics reports whether the client accepts Kitty graphics
// APCs; otherwise its stream is filtered.
func (c *Conn) WantsKittyGraphics() bool { return c.HasFeature("kitty_graphics") }

// record builds the client's ClientRecord for list/inspect/events.
func (c *Conn) record() protocol.ClientRecord {
	info := c.helloInfo
	rec := protocol.ClientRecord{
		ClientID:        c.clientID,
		Principal:       c.principal,
		ConnectedAt:     c.connectedAt.Format(time.RFC3339Nano),
		ConnectionState: "connected",
	}
	if info != (protocol.ClientHello{}) {
		p := &protocol.ClientInfo{
			Kind: info.Kind, Platform: info.Platform,
			Name: info.Name, Version: info.Version, Label: info.Label,
		}
		rec.Info = p
	}
	sids := make([]string, 0, len(c.attachedSessions))
	for sid := range c.attachedSessions {
		sids = append(sids, sid)
	}
	sortStrings(sids)
	if len(sids) > 0 {
		rec.SessionIDs = sids
	}
	return rec
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// orderedMethods run one at a time in arrival order; block methods run
// unordered (spec §4.1 / oracle llms.txt Order of Requests).
func isOrderedMethod(method string) bool {
	if method == "session.open_items" {
		// Candidate probing calls block open methods unordered and only enters
		// RunOrdered to place the accepted block into the layout.
		return false
	}
	switch method {
	case "block.close", "block.event", "client.action", "client.key",
		"client.undo_close", "focus_history.reverse", "server.focus_history.reverse":
		return true
	}
	if len(method) >= 8 && method[:8] == "session." {
		return true
	}
	return false
}

func (c *Conn) handleRequest(ctx context.Context, id, method string, payload []byte) {
	seq := c.CurrentSeq()
	run := func() {
		if pol := c.srv.Config().MethodPolicy; pol != nil {
			if ok, reason := pol(c.principal, method); !ok {
				c.sendResponse(id, seq, nil, asResponseError(errRefused(reason)))
				return
			}
		}
		result, err := c.srv.Router.Handle(ctx, c.srv, c, method, payload)
		if err != nil {
			rerr := asResponseError(err)
			c.sendResponse(id, seq, nil, rerr)
			return
		}
		data, merr := protocol.MarshalJSONBytes(result)
		if merr != nil {
			c.sendResponse(id, seq, nil, asResponseError(errInternal(merr)))
			return
		}
		c.sendResponse(id, seq, data, nil)
	}
	if isOrderedMethod(method) {
		c.srv.RunOrdered(run)
	} else {
		go run()
	}
}

// keepalive pings every 120 s; after 3 unanswered pings (60 s apart) it
// closes 1001.
func (c *Conn) keepalive(ctx context.Context) {
	ticker := time.NewTicker(protocol.PingEvery * time.Second)
	defer ticker.Stop()
	misses := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case <-ticker.C:
			pctx, cancel := context.WithTimeout(ctx, protocol.PingWait*time.Second)
			err := c.ws.Ping(pctx)
			cancel()
			if err != nil {
				misses++
				if misses >= protocol.PingMaxMisses {
					c.CloseNow(websocket.StatusGoingAway, protocol.ReasonKeepaliveTimeout)
					return
				}
			} else {
				misses = 0
			}
		}
	}
}

// newToken22 returns a 22-char base64url reconnect token string.
func newToken22() string {
	t := protocol.NewTicket()
	return t.String()
}
