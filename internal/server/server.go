package server

import (
	"context"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/rvabraham/portal/internal/ids"
	"github.com/rvabraham/portal/internal/protocol"
)

// Config configures a server run.
type Config struct {
	// Endpoint is the listener endpoint as configured, e.g.
	// "unix:///run/user/1000/portal/server.sock".
	Endpoint string
	// Addresses are the bound addresses (socket path or host:port).
	Addresses []string
	// Transport is how callers are identified: "unix", "named_pipe", "tcp".
	Transport string
	// Admission: "peer_credentials", "anonymous", ...
	Admission string
	// StateDir is the server state directory ("" = none).
	StateDir string
	// ExitEmpty: stop soon after the last session and connection close.
	ExitEmpty bool
	// Autostarted reports whether a portal command started this server
	// (gates REX_SERVER injection into child blocks).
	Autostarted bool
	// OnStop is invoked before closing blocks during shutdown (e.g. to persist state).
	OnStop func(*Server)
	// StatusConfigProvider supplies the live config generation and hash for server.status.
	StatusConfigProvider func() StatusConfig
	// StatusPluginsProvider supplies live plugin status rows and generation for server.status.
	StatusPluginsProvider func() ([]StatusPlugin, int)
	// StatusPairingProvider supplies live pairing status for server.status.
	StatusPairingProvider func() any
	// StatusTailscaleProvider supplies live tailscale status for server.status.
	StatusTailscaleProvider func() any
	// MethodPolicy enforces device policy on control API method dispatch.
	// Return (false, reason) to refuse with HTTP 403.
	MethodPolicy func(principal protocol.Principal, method string) (bool, string)

	MaxSessions       int
	MaxWindowsPerSess int
	MaxPanesPerWindow int
	MaxBlocks         int
}

// Server is the window-server core.
type Server struct {
	cfg Config

	mu       sync.RWMutex
	sessions map[string]*Session
	order    []string // session creation order
	clients  map[string]*clientRec
	conns    map[*Conn]bool
	// tokenClients maps an outstanding reconnect token to its client.
	tokenClients map[string]*clientRec
	idemp        *idempotencyCache
	undo         []*undoEntry
	hosts        map[string]HostEntry
	focusHist    map[string][]focusPoint
	focusSeq     uint64
	pendingCalls *pendingCallStore

	registry *Registry
	// Router dispatches control requests; set before serving.
	Router Router

	// Event plumbing: every event is delivered to each connection's
	// outbound queue with its own seq.
	ordered chan func()

	startedAt  time.Time
	instanceID string
	hostID     string
	stopOnce   sync.Once
	stopped    chan struct{}
	baseCtx    context.Context
	baseCancel context.CancelFunc
}

type clientRec struct {
	id           string
	info         protocol.ClientInfo
	principal    protocol.Principal
	connectedAt  time.Time
	conns        map[*Conn]bool
	attached     map[string]bool // session ids
}

func New(cfg Config, registry *Registry) *Server {
	setDefault(&cfg.MaxSessions, protocol.MaxSessions)
	setDefault(&cfg.MaxWindowsPerSess, protocol.MaxWindowsPerSess)
	setDefault(&cfg.MaxPanesPerWindow, protocol.MaxPanesPerWindow)
	setDefault(&cfg.MaxBlocks, protocol.MaxBlocks)
	if cfg.Transport == "" {
		cfg.Transport = "unix"
	}
	if cfg.Admission == "" {
		cfg.Admission = "peer_credentials"
	}
	bctx, bcancel := context.WithCancel(context.Background())
	s := &Server{
		cfg:          cfg,
		sessions:     map[string]*Session{},
		clients:      map[string]*clientRec{},
		conns:        map[*Conn]bool{},
		tokenClients: map[string]*clientRec{},
		idemp:        newIdempotencyCache(),
		hosts:        map[string]HostEntry{},
		focusHist:    map[string][]focusPoint{},
		registry:     registry,
		ordered:      make(chan func(), 256),
		startedAt:    time.Now().UTC(),
		instanceID:   newUUID(),
		stopped:      make(chan struct{}),
		baseCtx:      bctx,
		baseCancel:   bcancel,
	}
	if cfg.StateDir != "" {
		s.hostID = loadOrCreateHostID(cfg.StateDir)
		s.loadHosts()
	}
	if registry != nil {
		registry.SetOnChange(func() {
			s.emitControl(map[string]any{"type": "block_creators_changed"}, false)
		})
	}
	go s.orderedLoop()
	return s
}

func (s *Server) ctx() context.Context {
	if s.baseCtx != nil {
		return s.baseCtx
	}
	return context.Background()
}

func setDefault(p *int, v int) {
	if *p == 0 {
		*p = v
	}
}

// orderedLoop runs ordered methods one at a time in arrival order:
// block.close, block.event, client.* keys, and every session.* layout,
// focus, move, zoom and ownership method. Block methods run unordered.
func (s *Server) orderedLoop() {
	for fn := range s.ordered {
		fn()
	}
}

// RunOrdered executes fn on the serial executor and waits for it.
func (s *Server) RunOrdered(fn func()) {
	done := make(chan struct{})
	s.ordered <- func() { fn(); close(done) }
	<-done
}

// Stop shuts the server down.
func (s *Server) Stop() {
	s.stopOnce.Do(func() {
		if s.cfg.OnStop != nil {
			s.cfg.OnStop(s)
		}
		if s.baseCancel != nil {
			s.baseCancel()
		}
		close(s.stopped)
		var toClose []BlockImpl
		s.mu.Lock()
		for _, e := range s.undo {
			if e.timer != nil {
				e.timer.Stop()
			}
			for _, b := range e.blocks {
				if b.Impl != nil {
					toClose = append(toClose, b.Impl)
				}
			}
		}
		s.undo = nil
		for _, sess := range s.sessions {
			for _, b := range sess.Blocks {
				b.Closing = true
			}
			for _, b := range sess.Blocks {
				if b.Impl != nil {
					toClose = append(toClose, b.Impl)
				}
			}
		}
		s.mu.Unlock()
		for _, impl := range toClose {
			_ = impl.Close("request")
		}
	})
}

// Stopped reports when the server stopped.
func (s *Server) Stopped() <-chan struct{} { return s.stopped }

// ---- Event fanout ----

// emitEvent wraps payload as a control-level event and fans it out.
// isClientEvent: client_joined/client_left/client_changed → scope "all"
// only. session_created/session_destroyed → scope "session" and "all".
func (s *Server) emitControl(payload any, clientEvent bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	s.emitControlLocked(payload, clientEvent)
}

func (s *Server) emitControlLocked(payload any, clientEvent bool) {
	data, err := protocol.MarshalJSONBytes(payload)
	if err != nil {
		return
	}
	for c := range s.conns {
		if c.eventScope == "all" || (!clientEvent && c.eventScope == "session") {
			c.enqueueEvent(data)
		}
	}
}

// emitSession fans a session-scoped event to connections attached to the
// session, plus (for non-block events) every "session"-scoped
// connection, plus "all"-scoped connections.
func (s *Server) emitSession(sessionID string, innerType string, inner any, isBlockEvent bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	s.emitSessionLocked(sessionID, innerType, inner, isBlockEvent)
}

func (s *Server) emitSessionLocked(sessionID string, innerType string, inner any, isBlockEvent bool) {
	innerData, err := protocol.MarshalJSONBytes(inner)
	if err != nil {
		return
	}
	wrap := protocol.SessionEventPayload{
		Type:      "session_event",
		SessionID: sessionID,
		Event:     innerData,
	}
	data, err := protocol.MarshalJSONBytes(wrap)
	if err != nil {
		return
	}
	for c := range s.conns {
		if c.attachedSessions[sessionID] ||
			c.eventScope == "all" ||
			(!isBlockEvent && c.eventScope == "session") {
			c.enqueueEvent(data)
		}
	}
}

// BlockEvent emits a block's own event (title_changed, bell, ...) as a
// block_event inside the session's stream. Called from block emitters,
// which may run on any goroutine; enqueueing is non-blocking.
func (s *Server) BlockEvent(sessionID, blockID, creator, name string, payload any) {
	s.emitSession(sessionID, "block_event", protocol.BlockEventPayload{
		Type:        "block_event",
		BlockID:     blockID,
		CreatorName: creator,
		Name:        name,
		Payload:     mustRaw(payload),
	}, true)
}

func mustRaw(v any) []byte {
	if raw, ok := v.([]byte); ok {
		return raw
	}
	b, err := protocol.MarshalJSONBytes(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

// ---- Session lifecycle ----

// SessionLabels are the word halves of server-chosen session labels,
// such as quiet-meadow.
var sessionLabelAdj = []string{
	"quiet", "sunlit", "misty", "brave", "clever", "amber", "swift", "calm",
	"noble", "rustic", "silver", "cobalt", "gentle", "lucky", "proud", "urban",
	"cosy", "airy", "brisk", "mellow",
}

var sessionLabelNoun = []string{
	"meadow", "cliff", "harbor", "forest", "meadowlark", "canyon", "prairie",
	"ridge", "brook", "glade", "summit", "valley", "cove", "garden", "trail",
	"beach", "field", "grove", "hill", "lake",
}

var sessionLabelCounter int

// pickSessionLabel returns a label no existing session has.
func (s *Server) pickSessionLabel() string {
	for i := 0; i < 1000; i++ {
		cand := fmt.Sprintf("%s-%s", sessionLabelAdj[crand(len(sessionLabelAdj))], sessionLabelNoun[crand(len(sessionLabelNoun))])
		taken := false
		for _, sess := range s.sessions {
			if sess.Label == cand {
				taken = true
				break
			}
		}
		if !taken {
			return cand
		}
	}
	sessionLabelCounter++
	return fmt.Sprintf("session-%d", sessionLabelCounter)
}

// CreateSession creates a session (no windows) with an optional label.
func (s *Server) CreateSession(label string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sessions) >= s.cfg.MaxSessions {
		return nil, errConflict("session limit reached")
	}
	auto := s.pickSessionLabel()
	if label != "" {
		auto = label
	}
	sess := &Session{
		ID:        ids.New("session"),
		Label:     auto,
		AutoLabel: auto,
		Blocks:    map[string]*Block{},
		Clients:   map[string]bool{},
	}
	s.sessions[sess.ID] = sess
	s.order = append(s.order, sess.ID)
	return sess, nil
}

// CreateBlock makes a block from a creator flavor and registers it on
// the session (detached: placement happens through the layout calls).
func (s *Server) CreateBlock(sess *Session, flavor string, options []byte, label string) (*Block, error) {
	creator, ok := s.registry.CreatorForFlavor(flavor)
	if !ok {
		return nil, errNotFound(fmt.Sprintf("no creator provides flavor %s", flavor))
	}
	s.mu.Lock()
	total := 0
	for _, se := range s.sessions {
		total += len(se.Blocks)
	}
	s.mu.Unlock()
	if total >= s.cfg.MaxBlocks {
		return nil, errConflict("block limit reached")
	}
	impl, err := creator.Create(flavor, options)
	if err != nil {
		return nil, errInternal(err)
	}
	b := &Block{
		ID:          ids.New("block"),
		CreatorName: creator.Name(),
		Flavor:      flavor,
		Label:       DefaultBlockLabel(flavor),
		AutoLabel:   DefaultBlockLabel(flavor),
		HostID:      s.hostID,
		UIKinds:     creatorBlockUI(creator, flavor),
		DropKinds:   creatorBlockDrop(creator, flavor),
		Impl:        impl,
	}
	if label != "" {
		b.Label = label
	}
	impl.SetEmitter(func(name string, payload any) {
		s.BlockEvent(sess.ID, b.ID, creator.Name(), name, payload)
	})
	impl.SetExited(func(exitCode int, errMsg string) {
		s.handleBlockExit(sess.ID, b.ID, exitCode, errMsg)
	})
	if err := impl.Start(context.Background(), b.ID); err != nil {
		return nil, errInternal(err)
	}
	s.mu.Lock()
	sess.Blocks[b.ID] = b
	sess.blockOrder = append(sess.blockOrder, b.ID)
	s.mu.Unlock()
	s.emitSession(sess.ID, "block_created", protocol.BlockCreated{
		Type:        "block_created",
		BlockID:     b.ID,
		CreatorName: b.CreatorName,
		Flavor:      b.Flavor,
		Label:       b.Label,
		UI:          creatorBlockUI(creator, flavor),
		Drop:        creatorBlockDrop(creator, flavor),
	}, false)
	return b, nil
}

func creatorBlockUI(c Creator, flavor string) []string {
	for _, f := range c.Flavors() {
		if f.Flavor == flavor && f.UI != nil {
			return f.UI
		}
	}
	return nil
}

func creatorBlockDrop(c Creator, flavor string) []string {
	for _, f := range c.Flavors() {
		if f.Flavor == flavor && f.Drop != nil {
			return f.Drop
		}
	}
	return nil
}

// handleBlockExit is called when a block's process ends on its own: the
// block closes with reason "exit" and leaves the layout.
func (s *Server) handleBlockExit(sessionID, blockID string, exitCode int, errMsg string) {
	s.RunOrdered(func() {
		s.mu.Lock()
		sess, ok := s.sessions[sessionID]
		if !ok {
			s.mu.Unlock()
			return
		}
		b, ok := sess.Blocks[blockID]
		if !ok || b.Closing {
			s.mu.Unlock()
			return
		}
		b.Closing = true
		s.emitSessionLocked(sessionID, "block_event", protocol.BlockEventPayload{
			Type:        "block_event",
			BlockID:     blockID,
			CreatorName: b.CreatorName,
			Name:        "child_exited",
			Payload:     mustRaw(map[string]any{"exit_code": exitCode, "error": errMsg}),
		}, true)
		s.removeBlockLocked(sess, b, "exit")
		delete(sess.Blocks, blockID)
		s.mu.Unlock()
	})
}

// removeBlockLocked takes a closed block out of its window (if placed),
// closes windows left empty, and emits block_closed. mu must be held.
func (s *Server) removeBlockLocked(sess *Session, b *Block, reason string) {
	// Detach from the layout.
	if b.Window != nil {
		if w, ok := sess.windowByID(*b.Window); ok {
			for _, layer := range append([]*Layer{w.Tiled}, w.Floating...) {
				s.removeBlockFromLayer(layer, b.ID)
			}
			if w.Tiled.Root == nil {
				s.closeWindowLocked(sess, w)
			}
			s.fixFocusLocked(sess, w)
		}
	}
	owner := b.Owner
	_ = owner
	s.emitSessionLocked(sess.ID, "block_closed", protocol.BlockClosed{
		Type:        "block_closed",
		BlockID:     b.ID,
		CreatorName: b.CreatorName,
		Flavor:      b.Flavor,
		Label:       b.Label,
		WindowID:    deref(b.Window),
		Reason:      reason,
	}, false)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// removeBlockFromLayer prunes a block's leaf from a layer tree,
// collapsing single-child splits.
func (s *Server) removeBlockFromLayer(layer *Layer, blockID string) {
	node, ok := findBlockNode(layer.Root, blockID)
	if !ok {
		return
	}
	if node == layer.Root {
		layer.Root = nil
		return
	}
	side := findParent(layer.Root, node)
	if side == nil {
		layer.Root = nil
		return
	}
	// Replace the parent with the sibling.
	var sibling *Node
	if side.before {
		sibling = side.parent.Split.After
	} else {
		sibling = side.parent.Split.Before
	}
	replaceNode(side.parent, sibling)
	recomputeRects(layer)
}

// closeWindowLocked removes a window from the session and emits
// window_closed + active_window_changed. mu must be held.
func (s *Server) closeWindowLocked(sess *Session, w *Window) {
	for i, x := range sess.Windows {
		if x == w {
			sess.Windows = append(sess.Windows[:i], sess.Windows[i+1:]...)
			break
		}
	}
	s.emitSessionLocked(sess.ID, "window_closed", protocol.WindowClosed{
		Type:     "window_closed",
		WindowID: w.ID,
	}, false)
	if sess.ActiveWindow != nil && *sess.ActiveWindow == w.ID {
		sess.ActiveWindow = nil
		// The window after it becomes active, or the one before it if
		// it was last.
		for _, x := range sess.Windows {
			sess.ActiveWindow = &x.ID
			break
		}
		var activeID *string
		if sess.ActiveWindow != nil {
			activeID = sess.ActiveWindow
		}
		s.emitSessionLocked(sess.ID, "active_window_changed", protocol.ActiveWindowChanged{
			Type:     "active_window_changed",
			WindowID: activeID,
		}, false)
	}
}

// fixFocusLocked repairs focus after a layout change: if the focused or
// zoomed block is gone, move focus to the first remaining block of the
// window. mu must be held.
func (s *Server) fixFocusLocked(sess *Session, w *Window) {
	if w.Focused != nil {
		if _, ok := sess.Blocks[*w.Focused]; !ok {
			w.Focused = nil
		} else if b := sess.Blocks[*w.Focused]; b.Window == nil || *b.Window != w.ID {
			w.Focused = nil
		}
	}
	if w.TiledZoomed != nil {
		if _, ok := sess.Blocks[*w.TiledZoomed]; !ok {
			w.TiledZoomed = nil
		}
	}
	if w.FloatingZoomed != nil {
		if _, ok := sess.Blocks[*w.FloatingZoomed]; !ok {
			w.FloatingZoomed = nil
		}
	}
	if w.Focused == nil && w.Tiled.Root != nil {
		var blocks []*Block
		layoutBlocks(w.Tiled.Root, &blocks)
		if len(blocks) > 0 {
			id := blocks[0].ID
			w.Focused = &id
		}
	}
}

// SessionList returns sessions in creation order.
func (s *Server) SessionList() []*Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Session, 0, len(s.order))
	for _, id := range s.order {
		if sess, ok := s.sessions[id]; ok {
			out = append(out, sess)
		}
	}
	return out
}

// ---- Clients ----

func (s *Server) addConn(c *Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conns[c] = true
}

func (s *Server) removeConn(c *Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	for sid := range c.attachedSessions {
		if rec, ok := s.clients[c.clientID]; ok {
			delete(rec.attached, sid)
		}
		if sess, ok := s.sessions[sid]; ok {
			delete(sess.Clients, c.clientID)
		}
	}
	if rec, ok := s.clients[c.clientID]; ok {
		delete(rec.conns, c)
		if len(rec.conns) == 0 {
			// Hold the client for the reconnect window, then client_left.
			go s.clientLost(rec)
		}
	}
	s.mu.Unlock()
}

func (s *Server) clientLost(rec *clientRec) {
	select {
	case <-s.stopped:
	case <-time.After(protocol.ReconnectHoldSecs * time.Second):
	}
	s.mu.Lock()
	_, stillHere := s.clients[rec.id]
	if !stillHere {
		s.mu.Unlock()
		return
	}
	// Reconnected?
	if len(rec.conns) > 0 {
		s.mu.Unlock()
		return
	}
	delete(s.clients, rec.id)
	for sid := range rec.attached {
		if sess, ok := s.sessions[sid]; ok {
			delete(sess.Clients, rec.id)
		}
	}
	s.mu.Unlock()
	s.emitControl(protocol.ClientLeftPayload{Type: "client_left", ClientID: rec.id}, true)
	// Ownership of blocks the lost client owned is released.
	s.mu.Lock()
	for _, sess := range s.sessions {
		for _, b := range sess.Blocks {
			if b.Owner != nil && *b.Owner == rec.id {
				b.Owner = nil
				s.emitSessionLocked(sess.ID, "block_owner_changed", protocol.BlockOwnerChanged{
					Type:    "block_owner_changed",
					BlockID: b.ID,
					Owner:   nil,
					Reason:  "lost",
				}, false)
			}
		}
	}
	s.mu.Unlock()
}

// registerClient creates or updates the client record for a new
// connection and returns whether the connection resumed.
func (s *Server) registerClient(c *Conn, reconnectToken string) (resumed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if reconnectToken != "" {
		if cli, ok := s.tokenClients[reconnectToken]; ok && cli.id != "" {
			// Resume: same client id, new token.
			delete(s.tokenClients, reconnectToken)
			c.clientID = cli.id
			cli.conns[c] = true
			c.attachedSessions = map[string]bool{}
			for sid := range cli.attached {
				c.attachedSessions[sid] = true
				if sess, ok := s.sessions[sid]; ok {
					sess.Clients[cli.id] = true
				}
			}
			return true
		}
	}
	rec := &clientRec{
		id: ids.New("client"),
		info: protocol.ClientInfo{
			Kind:     c.helloInfo.Kind,
			Platform: c.helloInfo.Platform,
			Name:     c.helloInfo.Name,
			Version:  c.helloInfo.Version,
			Label:    c.helloInfo.Label,
		},
		principal:   c.principal,
		connectedAt: c.connectedAt,
		conns:       map[*Conn]bool{c: true},
		attached:    map[string]bool{},
	}
	c.clientID = rec.id
	s.clients[rec.id] = rec
	return false
}

// attach connects a connection to a session for events and ownership.
func (s *Server) attach(c *Conn, sess *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.attachedSessions[sess.ID] = true
	if rec, ok := s.clients[c.clientID]; ok {
		rec.attached[sess.ID] = true
	}
	sess.Clients[c.clientID] = true
}

func (s *Server) detach(c *Conn, sess *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(c.attachedSessions, sess.ID)
	if rec, ok := s.clients[c.clientID]; ok {
		delete(rec.attached, sess.ID)
	}
	if len(s.connsAttachedTo(c, sess.ID)) == 0 {
		delete(sess.Clients, c.clientID)
	}
}

func (s *Server) connsAttachedTo(c *Conn, sessionID string) []*Conn {
	// Other connections of the same client still attached?
	var out []*Conn
	for x := range s.conns {
		if x.clientID == c.clientID && x.attachedSessions[sessionID] {
			out = append(out, x)
		}
	}
	return out
}

// ClientList returns client records in connect order.
func (s *Server) ClientList() []*clientRec {
	s.mu.RLock()
	defer s.mu.RUnlock()
	recs := make([]*clientRec, 0, len(s.clients))
	for _, r := range s.clients {
		recs = append(recs, r)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].connectedAt.Before(recs[j].connectedAt) })
	return recs
}

func shortID(id string) string { return ids.Short(id) }

func loadOrCreateHostID(stateDir string) string {
	path := stateDir + "/host-id"
	if b, err := os.ReadFile(path); err == nil {
		v := string(b)
		for i := 0; i < len(v); i++ {
			if v[i] == '\n' {
				v = v[:i]
				break
			}
		}
		if len(v) >= 8 {
			return v
		}
	}
	v := newUUID()
	_ = os.MkdirAll(stateDir, 0o755)
	_ = os.WriteFile(path, []byte(v), 0o600)
	return v
}
