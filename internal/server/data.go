package server

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/rvabraham/portal/internal/protocol"
)

// DataConfig is the per-listener data channel state.
type DataConfig struct{}

// TicketEntry is one issued data ticket.
type TicketEntry struct {
	Ticket      protocol.Ticket
	SessionID   string
	BlockID     string
	DataRefID   string
	Subprotocol string
	ClientID    string
	UID         *int // peer credential binding; nil = any user
	Expires     time.Time
	Used        bool
}

// TicketManager issues and burns single-use data tickets.
type TicketManager struct {
	mu      sync.Mutex
	tickets map[string]*TicketEntry // keyed by base64url ticket string
}

func NewTicketManager() *TicketManager {
	return &TicketManager{tickets: map[string]*TicketEntry{}}
}

func (tm *TicketManager) Issue(e *TicketEntry) protocol.Ticket {
	e.Ticket = protocol.NewTicket()
	e.Expires = time.Now().Add(protocol.TicketLifetimeMS * time.Millisecond)
	e.Used = false
	tm.mu.Lock()
	tm.tickets[e.Ticket.String()] = e
	tm.mu.Unlock()
	return e.Ticket
}

// take burns a ticket: it is single-use even on a failed handshake.
func (tm *TicketManager) take(ticketStr string) (*TicketEntry, bool) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	e, ok := tm.tickets[ticketStr]
	if !ok {
		return nil, false
	}
	delete(tm.tickets, ticketStr)
	if e.Used || time.Now().After(e.Expires) {
		return nil, false
	}
	e.Used = true
	return e, true
}

// streamRec is one live or retained-for-resume data stream.
type streamRec struct {
	token                                  protocol.Ticket
	nonce                                  uint64
	sessionID, blockID, dataRefID, clientID string
	provider                               DataProvider
	detach                                 DetachFunc
	sent                                   uint64
	live                                   bool
	expireTimer                            *time.Timer
	mu                                     sync.Mutex
}

// DataHub manages data connections: handshakes, streams, resumes.
type DataHub struct {
	srv *Server
	tm  *TicketManager

	mu      sync.Mutex
	streams map[string]*streamRec // keyed by resume token string
	active  map[string]*streamRec // keyed by clientID|blockID|dataRefID
}

func NewDataHub(srv *Server) *DataHub {
	return &DataHub{
		srv:     srv,
		tm:      NewTicketManager(),
		streams: map[string]*streamRec{},
		active:  map[string]*streamRec{},
	}
}

func activeKey(clientID, blockID, dataRefID string) string {
	return clientID + "|" + blockID + "|" + dataRefID
}

// IssueTicket handles the data.connect method.
func (h *DataHub) IssueTicket(clientID string, uid *int, sessionID, blockID, dataRefID, subprotocol string) (protocol.Ticket, error) {
	e := &TicketEntry{
		SessionID:   sessionID,
		BlockID:     blockID,
		DataRefID:   dataRefID,
		Subprotocol: subprotocol,
		ClientID:    clientID,
		UID:         uid,
	}
	return h.tm.Issue(e), nil
}

// ServeData runs one /api/data WebSocket connection. peerUID is the
// caller's Unix credential when the transport can determine it.
func (h *DataHub) ServeData(ctx context.Context, ws *websocket.Conn, subprotocol string, peerUID *int) {
	defer ws.CloseNow()
	typ, first, err := ws.Read(ctx)
	if err != nil {
		return
	}
	if typ != websocket.MessageBinary {
		rejectWithCode(ctx, ws, protocol.RejectMalformedHandshake, websocket.StatusProtocolError)
		return
	}

	if len(first) > 0 && first[0] == protocol.DataResume {
		h.serveResume(ctx, ws, first)
		return
	}
	t, err := protocol.DecodeHelloFrame(first)
	if err != nil {
		rejectWithCode(ctx, ws, protocol.RejectMalformedHandshake, websocket.StatusProtocolError)
		return
	}
	h.serveHello(ctx, ws, subprotocol, peerUID, t)
}

func (h *DataHub) serveHello(ctx context.Context, ws *websocket.Conn, subprotocol string, peerUID *int, t protocol.Ticket) {
	entry, ok := h.tm.take(t.String())
	if !ok {
		rejectAndClose(ctx, ws, protocol.RejectUnknownTicket)
		return
	}
	// Ticket bound to another user: rejected as unknown and burned.
	if entry.UID != nil && peerUID != nil && *entry.UID != *peerUID {
		rejectAndClose(ctx, ws, protocol.RejectUnknownTicket)
		return
	}
	// Subprotocol binding: if the ticket names a subprotocol, the
	// connection must negotiate that exact subprotocol.
	if entry.Subprotocol != "" && entry.Subprotocol != subprotocol {
		rejectAndClose(ctx, ws, protocol.RejectWrongSubprotocol)
		return
	}
	// Duplicate stream: the same client already streams this ref.
	key := activeKey(entry.ClientID, entry.BlockID, entry.DataRefID)
	h.mu.Lock()
	if _, dup := h.active[key]; dup {
		h.mu.Unlock()
		rejectAndClose(ctx, ws, protocol.RejectDuplicateStream)
		return
	}
	h.mu.Unlock()

	sess, ok := h.srv.SessionByID(entry.SessionID)
	if !ok {
		ws.Close(websocket.StatusPolicyViolation, protocol.ReasonDataProviderUnavailable)
		return
	}
	b, ok := sess.blockByID(entry.BlockID)
	if !ok {
		ws.Close(websocket.StatusPolicyViolation, protocol.ReasonDataProviderUnavailable)
		return
	}
	provider, ok := b.Impl.DataRef(entry.DataRefID)
	if !ok {
		ws.Close(websocket.StatusPolicyViolation, protocol.ReasonDataProviderUnavailable)
		return
	}

	token := protocol.NewTicket()
	nonce := protocol.NewChannelNonce()
	welcome := protocol.EncodeWelcome(token, protocol.RetentionMS, nonce)
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := ws.Write(wctx, websocket.MessageBinary, welcome)
	cancel()
	if err != nil {
		return
	}

	// Bidirectional raw byte streams (rex.data.bytes.v1) use empty binary
	// messages to signal end-of-input in each direction and close 1000.
	if isBytesSubprotocol(subprotocol) {
		if bp, ok := provider.(BytesDataProvider); ok {
			stream := &wsBytesStream{ws: ws, ctx: ctx}
			if err := bp.ServeBytes(ctx, stream); err != nil {
				_ = ws.Close(websocket.StatusInternalError, err.Error())
				return
			}
			_ = stream.CloseNormal()
			return
		}
	}

	// PCM audio streams (rex.data.audio.*) reuse the binary chunk/empty-EOF framing.
	if isAudioSubprotocol(subprotocol) {
		if ap, ok := provider.(AudioDataProvider); ok {
			stream := &wsBytesStream{ws: ws, ctx: ctx}
			if err := ap.ServeAudio(ctx, subprotocol, entry.ClientID, stream); err != nil {
				_ = ws.Close(websocket.StatusInternalError, err.Error())
				return
			}
			_ = stream.CloseNormal()
			return
		}
	}

	rec := &streamRec{
		token:     token,
		nonce:     nonce,
		sessionID: entry.SessionID,
		blockID:   entry.BlockID,
		dataRefID: entry.DataRefID,
		clientID:  entry.ClientID,
		provider:  provider,
		live:      true,
	}
	h.mu.Lock()
	h.streams[token.String()] = rec
	h.active[key] = rec
	h.mu.Unlock()

	sink := &wsDataSink{ws: ws, ctx: ctx, nonce: nonce}
	detach, err := provider.Attach(sink, 0, false, ghostsnpOf(entry.ClientID, h.srv), kittyOf(entry.ClientID, h.srv))
	if err != nil {
		h.dropPermanent(rec)
		ws.Close(websocket.StatusPolicyViolation, protocol.ReasonDataProviderUnavailable)
		return
	}
	rec.mu.Lock()
	rec.detach = detach
	rec.sent = provider.TotalSent()
	rec.mu.Unlock()

	for {
		_, _, err := ws.Read(ctx)
		if err != nil {
			h.parkForResume(rec)
			return
		}
	}
}

func (h *DataHub) serveResume(ctx context.Context, ws *websocket.Conn, frame []byte) {
	res, err := protocol.DecodeResumeFrame(frame)
	if err != nil {
		rejectWithCode(ctx, ws, protocol.RejectMalformedHandshake, websocket.StatusProtocolError)
		return
	}
	h.mu.Lock()
	rec, ok := h.streams[res.Token.String()]
	if !ok {
		h.mu.Unlock()
		rejectAndClose(ctx, ws, protocol.RejectMalformedHandshake)
		return
	}
	provider := rec.provider
	totalSent := provider.TotalSent()
	ringStart := provider.RingStart()
	clientID, blockID, dataRefID := rec.clientID, rec.blockID, rec.dataRefID
	nonce := rec.nonce
	h.mu.Unlock()

	// A RESUME claiming more bytes than were sent is malformed.
	if res.AppliedCount > totalSent {
		rejectAndClose(ctx, ws, protocol.RejectMalformedHandshake)
		return
	}
	// Outside the ring: the client must start over.
	if res.AppliedCount < ringStart {
		rejectAndClose(ctx, ws, protocol.RejectOffsetOutsideRing)
		return
	}

	key := activeKey(clientID, blockID, dataRefID)
	h.mu.Lock()
	if other, dup := h.active[key]; dup && other != rec {
		h.mu.Unlock()
		rejectAndClose(ctx, ws, protocol.RejectDuplicateStream)
		return
	}
	if rec.expireTimer != nil {
		rec.expireTimer.Stop()
		rec.expireTimer = nil
	}
	h.mu.Unlock()

	// Detach any prior connection still holding this stream before
	// replaying from the ring.
	rec.mu.Lock()
	if rec.detach != nil {
		rec.detach()
		rec.detach = nil
	}
	rec.mu.Unlock()

	newToken := protocol.NewTicket()
	welcome := protocol.EncodeWelcome(newToken, protocol.RetentionMS, nonce)
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = ws.Write(wctx, websocket.MessageBinary, welcome)
	cancel()
	if err != nil {
		h.parkForResume(rec)
		return
	}

	h.mu.Lock()
	delete(h.streams, res.Token.String())
	rec.token = newToken
	h.streams[newToken.String()] = rec
	h.active[key] = rec
	h.mu.Unlock()

	sink := &wsDataSink{ws: ws, ctx: ctx, nonce: nonce}
	detach, err := provider.Attach(sink, res.AppliedCount, true, ghostsnpOf(clientID, h.srv), kittyOf(clientID, h.srv))
	if err != nil {
		h.dropPermanent(rec)
		ws.Close(websocket.StatusPolicyViolation, protocol.ReasonDataProviderUnavailable)
		return
	}
	rec.mu.Lock()
	rec.detach = detach
	rec.live = true
	rec.sent = provider.TotalSent()
	rec.mu.Unlock()

	for {
		_, _, err := ws.Read(ctx)
		if err != nil {
			h.parkForResume(rec)
			return
		}
	}
}

// parkForResume detaches the dead connection and keeps the stream record
// alive until the retention window expires so a RESUME frame can replay
// missed bytes from the provider's ring.
func (h *DataHub) parkForResume(rec *streamRec) {
	rec.mu.Lock()
	if rec.detach != nil {
		rec.detach()
		rec.detach = nil
	}
	rec.live = false
	rec.mu.Unlock()

	h.mu.Lock()
	if cur, ok := h.active[activeKey(rec.clientID, rec.blockID, rec.dataRefID)]; ok && cur == rec {
		delete(h.active, activeKey(rec.clientID, rec.blockID, rec.dataRefID))
	}
	if rec.expireTimer != nil {
		rec.expireTimer.Stop()
	}
	tok := rec.token.String()
	rec.expireTimer = time.AfterFunc(protocol.RetentionMS*time.Millisecond, func() {
		h.mu.Lock()
		if cur, ok := h.streams[tok]; ok && cur == rec && !cur.live {
			delete(h.streams, tok)
		}
		h.mu.Unlock()
	})
	h.mu.Unlock()
}

// dropPermanent detaches and immediately removes the stream record.
func (h *DataHub) dropPermanent(rec *streamRec) {
	rec.mu.Lock()
	if rec.detach != nil {
		rec.detach()
		rec.detach = nil
	}
	rec.live = false
	rec.mu.Unlock()

	h.mu.Lock()
	if rec.expireTimer != nil {
		rec.expireTimer.Stop()
		rec.expireTimer = nil
	}
	delete(h.active, activeKey(rec.clientID, rec.blockID, rec.dataRefID))
	delete(h.streams, rec.token.String())
	h.mu.Unlock()
}

func rejectAndClose(ctx context.Context, ws *websocket.Conn, reason byte) {
	rejectWithCode(ctx, ws, reason, websocket.StatusPolicyViolation)
}

func rejectWithCode(ctx context.Context, ws *websocket.Conn, reason byte, code websocket.StatusCode) {
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = ws.Write(wctx, websocket.MessageBinary, protocol.EncodeReject(reason))
	ws.Close(code, protocol.ReasonDataHandshakeRejected)
}

func ghostsnpOf(clientID string, srv *Server) bool { return clientFeature(srv, clientID, "ghostsnp:1") }
func kittyOf(clientID string, srv *Server) bool   { return clientFeature(srv, clientID, "kitty_graphics") }

func clientFeature(srv *Server, clientID, feature string) bool {
	srv.mu.RLock()
	defer srv.mu.RUnlock()
	for c := range srv.conns {
		if c.clientID == clientID && c.HasFeature(feature) {
			return true
		}
	}
	return false
}

// wsDataSink writes one data stream to its WebSocket, serialized by mu.
type wsDataSink struct {
	mu    sync.Mutex
	ws    *websocket.Conn
	ctx   context.Context
	nonce uint64
}

func (s *wsDataSink) write(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	wctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	return s.ws.Write(wctx, websocket.MessageBinary, b)
}

func (s *wsDataSink) WriteSnapshot(b []byte) error { return s.write(b) }

func (s *wsDataSink) WriteControl(v any) error {
	frame, err := protocol.EncodeRex1(s.nonce, v)
	if err != nil {
		return err
	}
	return s.write(frame)
}

func (s *wsDataSink) WriteRaw(b []byte) error { return s.write(b) }
