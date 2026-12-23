package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/protocol"
)

// Config returns a copy of the server configuration.
func (s *Server) Config() Config { return s.cfg }

// Registry returns the server's block creator registry.
func (s *Server) Registry() *Registry { return s.registry }

// HostID returns the server's persistent host identifier.
func (s *Server) HostID() string { return s.hostID }

// InstanceID returns the server's per-process random identifier.
func (s *Server) InstanceID() string { return s.instanceID }

// StatusSnapshot builds the server.status wire payload.
type StatusSnapshot struct {
	PID               int              `json:"pid"`
	InstanceID        string           `json:"instance_id"`
	HostID            string           `json:"host_id,omitempty"`
	StartedAt         string           `json:"started_at"`
	ExitEmpty         bool             `json:"exit_empty"`
	SessionCount      int              `json:"session_count"`
	APIRevision       int              `json:"api_revision,omitempty"`
	APIMinRevision    int              `json:"api_min_revision,omitempty"`
	Config            StatusConfig     `json:"config"`
	Listeners         []StatusListener `json:"listeners,omitempty"`
	Plugins           []StatusPlugin   `json:"plugins,omitempty"`
	PluginsGeneration int              `json:"plugins_generation,omitempty"`
	Pairing           any              `json:"pairing,omitempty"`
	Tailscale         any              `json:"tailscale,omitempty"`
}

type StatusConfig struct {
	Generation int    `json:"generation"`
	Hash       string `json:"hash"`
}

type StatusListener struct {
	Endpoint  string   `json:"endpoint"`
	Addresses []string `json:"addresses,omitempty"`
	Transport string   `json:"transport"`
	Admission string   `json:"admission,omitempty"`
	Primary   bool     `json:"primary,omitempty"`
}

type StatusPluginAvailability struct {
	State   string `json:"state"`
	Reason  string `json:"reason"`
	Message string `json:"message,omitempty"`
	RetryAt string `json:"retry_at,omitempty"`
}

type StatusPluginError struct {
	Message       string `json:"message"`
	PluginMessage string `json:"plugin_message,omitempty"`
	At            string `json:"at,omitempty"`
}

type StatusPlugin struct {
	Name          string                    `json:"name"`
	Availability  *StatusPluginAvailability `json:"availability,omitempty"`
	PID           int                       `json:"pid,omitempty"`
	Version       string                    `json:"version,omitempty"`
	Restarts      int                       `json:"restarts,omitempty"`
	LastError     *StatusPluginError        `json:"last_error,omitempty"`
	Creators      []string                  `json:"creators,omitempty"`
	UpdatePending bool                      `json:"update_pending,omitempty"`
}

// Status returns the current server status snapshot.
func (s *Server) Status() StatusSnapshot {
	s.mu.RLock()
	sessCount := len(s.sessions)
	cfgFn := s.cfg.StatusConfigProvider
	plugFn := s.cfg.StatusPluginsProvider
	pairFn := s.cfg.StatusPairingProvider
	tsFn := s.cfg.StatusTailscaleProvider
	s.mu.RUnlock()
	cfgStatus := StatusConfig{Generation: 1, Hash: ""}
	if cfgFn != nil {
		cfgStatus = cfgFn()
	}
	snap := StatusSnapshot{
		PID:            os.Getpid(),
		InstanceID:     s.instanceID,
		HostID:         s.hostID,
		StartedAt:      s.startedAt.Format(time.RFC3339),
		ExitEmpty:      s.cfg.ExitEmpty,
		SessionCount:   sessCount,
		APIRevision:    brand.APIRevision,
		APIMinRevision: brand.APIMinRevision,
		Config:         cfgStatus,
	}
	if plugFn != nil {
		plugs, gen := plugFn()
		if len(plugs) > 0 {
			snap.Plugins = plugs
		}
		snap.PluginsGeneration = gen
	}
	if pairFn != nil {
		snap.Pairing = pairFn()
	}
	if tsFn != nil {
		snap.Tailscale = tsFn()
	}
	if s.cfg.Endpoint != "" {
		snap.Listeners = []StatusListener{{
			Endpoint:  s.cfg.Endpoint,
			Addresses: s.cfg.Addresses,
			Transport: s.cfg.Transport,
			Admission: s.cfg.Admission,
			Primary:   true,
		}}
	}
	return snap
}

// EmitControlEvent broadcasts a control-level event to matching connections.
func (s *Server) EmitControlEvent(payload any, clientEvent bool) {
	s.emitControl(payload, clientEvent)
}

// EnqueueClientEvent delivers a control-level event payload to all live
// connections belonging to clientID. Returns true if at least one connection received it.
func (s *Server) EnqueueClientEvent(clientID string, payload any) bool {
	data, err := protocol.MarshalJSONBytes(payload)
	if err != nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.clients[clientID]
	if !ok {
		return false
	}
	sent := false
	for c := range rec.conns {
		c.enqueueEvent(data)
		sent = true
	}
	return sent
}

// FocusedBlockID returns the focused block ID in sess's active window, or "".
func (s *Server) FocusedBlockID(sess *Session) string {
	if sess == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if sess.ActiveWindow == nil {
		return ""
	}
	w, ok := sess.windowByID(*sess.ActiveWindow)
	if !ok || w == nil || w.Focused == nil {
		return ""
	}
	return *w.Focused
}

// SetStatusProviders installs live config and plugin status callbacks.
func (s *Server) SetStatusProviders(cfgFn func() StatusConfig, plugFn func() ([]StatusPlugin, int)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.StatusConfigProvider = cfgFn
	s.cfg.StatusPluginsProvider = plugFn
}

// SetNetworkStatusProviders installs live pairing and tailscale status callbacks.
func (s *Server) SetNetworkStatusProviders(pairFn func() any, tsFn func() any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.StatusPairingProvider = pairFn
	s.cfg.StatusTailscaleProvider = tsFn
}

// SetMethodPolicy installs a control API method policy evaluator.
func (s *Server) SetMethodPolicy(fn func(protocol.Principal, string) (bool, string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.MethodPolicy = fn
}

// Attach connects c to sess for event delivery and ownership.
func (s *Server) Attach(c *Conn, sess *Session) {
	s.attach(c, sess)
	s.emitSession(sess.ID, "client_connected", protocol.ClientConnectedPayload{
		Type:     "client_connected",
		ClientID: c.clientID,
	}, false)
}

// Detach removes c from sess without closing c or sess.
func (s *Server) Detach(c *Conn, sess *Session) {
	s.mu.RLock()
	wasAttached := c.attachedSessions[sess.ID]
	s.mu.RUnlock()
	if !wasAttached {
		return
	}
	s.detach(c, sess)
	s.emitSession(sess.ID, "client_disconnected", protocol.ClientDisconnectedPayload{
		Type:     "client_disconnected",
		ClientID: c.clientID,
	}, false)
}

// SetEventScope sets c's server-wide event scope ("session" or "all").
func (s *Server) SetEventScope(c *Conn, scope string) {
	s.mu.Lock()
	c.eventScope = scope
	s.mu.Unlock()
}

// IsAttached reports whether c is directly attached to sessionID.
func (s *Server) IsAttached(c *Conn, sessionID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return c.attachedSessions[sessionID]
}

// HasSessionAccess reports whether c can call session-scoped methods on
// sessionID (either attached directly or via attach_all).
func (s *Server) HasSessionAccess(c *Conn, sessionID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return c.attachedSessions[sessionID] || c.eventScope != ""
}

// EmitSessionCreated announces a fully initialized session.
func (s *Server) EmitSessionCreated(sess *Session) {
	ev := protocol.SessionCreated{Type: "session_created"}
	ev.Session.SessionID = sess.ID
	ev.Session.Label = sess.Label
	s.emitControl(ev, false)
}

// BlockByID looks up a live block inside sess.
func (s *Server) BlockByID(sess *Session, blockID string) (*Block, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return sess.blockByID(blockID)
}

// FindBlock locates a live block across all sessions (for target/block calls).
func (s *Server) FindBlock(blockID string) (*Session, *Block, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, sid := range s.order {
		sess := s.sessions[sid]
		if sess == nil {
			continue
		}
		if b, ok := sess.blockByID(blockID); ok {
			return sess, b, true
		}
	}
	return nil, nil, false
}

// BlockDataRef checks whether a block exposes a given data ref id.
func (s *Server) BlockDataRef(sess *Session, blockID, dataRefID string) bool {
	s.mu.RLock()
	b, ok := sess.blockByID(blockID)
	s.mu.RUnlock()
	if !ok {
		return false
	}
	_, exists := b.Impl.DataRef(dataRefID)
	return exists
}

// CallBlockMethod invokes a short method name on a block instance.
func (s *Server) CallBlockMethod(ctx context.Context, sess *Session, blockID, shortMethod string, args json.RawMessage) (any, error) {
	s.mu.RLock()
	b, ok := sess.blockByID(blockID)
	s.mu.RUnlock()
	if !ok {
		return nil, errBlockNotFound(blockID)
	}
	info, _ := CallInfoFromContext(ctx)
	if info.OpenItems == nil {
		if info.SessionID == "" {
			info.SessionID = sess.ID
		}
		if info.BlockID == "" {
			info.BlockID = blockID
		}
		info.OpenItems = func(callCtx context.Context, req OpenItemsRequest) (OpenItemsResult, error) {
			if req.Opener == "" {
				req.Opener = blockID
			}
			if req.OwnerID == "" {
				req.OwnerID = info.ClientID
			}
			return s.OpenItems(callCtx, sess, req)
		}
		ctx = WithCallInfo(ctx, info)
	}
	res, err := b.Impl.Method(ctx, shortMethod, args)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return nil, apiErr
		}
		if err.Error() == "method not found" {
			return nil, ErrMethodNotFound(b.CreatorName + "." + shortMethod)
		}
		return nil, errBadRequest(err.Error())
	}
	return res, nil
}

// SessionClientRecords returns ClientRecords for clients attached to sess.
func (s *Server) SessionClientRecords(sess *Session) []protocol.ClientRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []protocol.ClientRecord
	for cid := range sess.Clients {
		rec, ok := s.clients[cid]
		if !ok {
			continue
		}
		out = append(out, clientRecordOf(rec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectedAt < out[j].ConnectedAt })
	return out
}

// ClientRecords returns all known connected clients.
func (s *Server) ClientRecords() []protocol.ClientRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]protocol.ClientRecord, 0, len(s.clients))
	for _, rec := range s.clients {
		out = append(out, clientRecordOf(rec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectedAt < out[j].ConnectedAt })
	return out
}

// ClientRecordByID looks up a single client record by ID.
func (s *Server) ClientRecordByID(id string) (protocol.ClientRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.clients[id]
	if !ok {
		return protocol.ClientRecord{}, false
	}
	return clientRecordOf(rec), true
}

// SetClientLabel updates a client's label and emits client_changed.
func (s *Server) SetClientLabel(id, label string) (protocol.ClientRecord, error) {
	if len(label) > 64 {
		return protocol.ClientRecord{}, errBadRequest("input: validating: label must be at most 64 bytes")
	}
	s.mu.Lock()
	rec, ok := s.clients[id]
	if !ok {
		s.mu.Unlock()
		return protocol.ClientRecord{}, errNotFound(fmt.Sprintf("client %s not found", id))
	}
	rec.info.Label = label
	for c := range rec.conns {
		c.helloInfo.Label = label
	}
	out := clientRecordOf(rec)
	s.mu.Unlock()
	s.emitControl(protocol.ClientChangedPayload{
		Type:   "client_changed",
		Client: out,
	}, true)
	return out, nil
}

// View returns a locked snapshot of sess's view.
func (s *Server) View(sess *Session) ViewResponse {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return BuildView(sess)
}

// ListBlocks returns a locked snapshot of sess's blocks.
func (s *Server) ListBlocks(sess *Session) ListBlocksResponse {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return BuildListBlocks(sess)
}

// DescribeBlock returns metadata for one block in sess.
func (s *Server) DescribeBlock(sess *Session, blockID string) (map[string]any, error) {
	s.mu.RLock()
	b, ok := sess.blockByID(blockID)
	s.mu.RUnlock()
	if !ok {
		return nil, errBlockNotFound(blockID)
	}
	creator, _ := s.registry.Creator(b.CreatorName)
	desc := map[string]any{
		"block_id":     b.ID,
		"label":        b.Label,
		"creator_name": b.CreatorName,
		"flavor":       b.Flavor,
		"host_id":      b.HostID,
	}
	if b.Owner != nil {
		desc["owner"] = *b.Owner
	}
	if creator != nil {
		api := creator.API()
		methods := make([]map[string]any, 0, len(api.Methods))
		for _, m := range api.Methods {
			methods = append(methods, map[string]any{
				"name":        m.Name,
				"description": m.Description,
				"invoke":      m.Invoke,
			})
		}
		desc["methods"] = methods
	}
	return desc, nil
}

// Principal returns the connection's authenticated principal.
func (c *Conn) Principal() protocol.Principal { return c.principal }

// APIRevision returns the negotiated API revision for c.
func (c *Conn) APIRevision() int { return c.apiRevision }

// EventScope returns the connection's server-wide event scope.
func (c *Conn) EventScope() string { return c.eventScope }

// SetRouter wires the control API router before accepting connections.
func (s *Server) SetRouter(r Router) { s.Router = r }

// ResolveSession resolves an exact session ID or unique label/short-ID.
func (s *Server) ResolveSession(ref string) (*Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if ref == "" {
		return nil, errBadRequest("session reference is required")
	}
	if sess, ok := s.sessions[ref]; ok {
		return sess, nil
	}
	var matches []*Session
	for _, sid := range s.order {
		sess := s.sessions[sid]
		if sess == nil {
			continue
		}
		if sess.Label == ref || shortID(sess.ID) == ref {
			matches = append(matches, sess)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return nil, errSessionNotFound(ref)
	default:
		return nil, errConflict(fmt.Sprintf("ambiguous session reference %q", ref))
	}
}

func clientRecordOf(rec *clientRec) protocol.ClientRecord {
	info := rec.info
	cr := protocol.ClientRecord{
		ClientID:        rec.id,
		Principal:       rec.principal,
		ConnectedAt:     rec.connectedAt.Format(time.RFC3339Nano),
		ConnectionState: "connected",
	}
	if len(rec.conns) == 0 {
		cr.ConnectionState = "disconnected"
	}
	if info != (protocol.ClientInfo{}) {
		cr.Info = &info
	}
	if len(rec.attached) > 0 {
		sids := make([]string, 0, len(rec.attached))
		for sid := range rec.attached {
			sids = append(sids, sid)
		}
		sort.Strings(sids)
		cr.SessionIDs = sids
	}
	return cr
}

// Exported error helpers for external router packages.
func ErrBadRequest(msg string) error     { return errBadRequest(msg) }
func ErrNotFound(msg string) error       { return errNotFound(msg) }
func ErrSessionNotFound(id string) error { return errSessionNotFound(id) }
func ErrBlockNotFound(id string) error   { return errBlockNotFound(id) }
func ErrConflict(msg string) error       { return errConflict(msg) }
func ErrRefused(msg string) error        { return errRefused(msg) }
func ErrNotSupported(msg string) error   { return errNotSupported(msg) }
func ErrInternal(err error) error        { return errInternal(err) }

// RemoveFailedSession removes a session whose initial windows failed during
// session.create so no half-built session is ever visible.
func (s *Server) RemoveFailedSession(sess *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, b := range sess.Blocks {
		b.Closing = true
		_ = b.Impl.Close("request")
		delete(sess.Blocks, id)
	}
	delete(s.sessions, sess.ID)
	for i, sid := range s.order {
		if sid == sess.ID {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}
