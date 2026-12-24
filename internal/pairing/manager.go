package pairing

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Status matches the oracle server.pairing.* output schema.
type Status struct {
	State     string          `json:"state"` // "off" | "starting" | "on"
	Error     string          `json:"error,omitempty"`
	OpenUntil string          `json:"open_until,omitempty"`
	Request   *PairingRequest `json:"request,omitempty"`
	Devices   []PairedDevice  `json:"devices,omitempty"`
	Guests    []Guest         `json:"guests,omitempty"`
}

// PairingRequest represents a pending device waiting for confirm/reject.
type PairingRequest struct {
	DeviceID    string `json:"device_id"`
	Name        string `json:"name,omitempty"`
	Code        string `json:"code"`
	RequestedAt string `json:"requested_at"`
}

// PairedDevice represents an authorized paired device.
type PairedDevice struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	PairedAt  string `json:"paired_at,omitempty"`
	Connected bool   `json:"connected,omitempty"`
}

// OpenResponse matches server.pairing.open output schema.
type OpenResponse struct {
	Pairing Status `json:"pairing"`
	Link    string `json:"link"`
}

// StatusResponse wraps Status as {"pairing": ...}.
type StatusResponse struct {
	Pairing Status `json:"pairing"`
}

// PairHello is sent by a joining client over /relay/pair.
type PairHello struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"name"`
	IDPub    string `json:"id_pub"`
	XPub     string `json:"x_pub"`
	Token    string `json:"token"`
	Sig      string `json:"sig"`
}

// PairReply is sent back to the joining client with confirmation status.
type PairReply struct {
	Status   string `json:"status"` // "pending" | "accepted" | "rejected" | "error"
	Code     string `json:"code,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
	Error    string `json:"error,omitempty"`
}

// ConnectHello is sent by a paired client over /relay/connect.
type ConnectHello struct {
	DeviceID string `json:"device_id"`
	Nonce    string `json:"nonce"`
	EphXPub  string `json:"eph_x_pub"`
	Sig      string `json:"sig"`
}

// ConnectReply is sent by the host server accepting a paired client connection.
type ConnectReply struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	NonceEcho string `json:"nonce_echo,omitempty"`
	EphXPub   string `json:"eph_x_pub,omitempty"`
	Sig       string `json:"sig,omitempty"`
}

type pairedRecord struct {
	info      PairedDevice
	idPub     ed25519.PublicKey
	connected int
}

type pendingPair struct {
	req      PairingRequest
	idPub    ed25519.PublicKey
	streamID string
	done     chan PairReply
}

// Manager manages the host server's pairing state, relay uplink, and E2E
// encrypted incoming paired-device connections.
type Manager struct {
	id         *Identity
	relayURL   string
	onChange   func(Status)
	onAccepted func(conn net.Conn, device PairedDevice)

	mu         sync.Mutex
	state      string
	lastErr    string
	openToken  string
	openUntil  time.Time
	serverName string
	pending    *pendingPair
	devices    map[string]*pairedRecord
	devOrder   []string
	guests     map[string]*guestRecord
	guestOrder []string
	active     map[string]*relayStreamConn
	hostWS      *websocket.Conn
	hostToken   string
	hostWriteMu sync.Mutex
	cancelHost context.CancelFunc
	closed     bool
}

// NewManager creates a pairing Manager bound to identity id and relayURL.
func NewManager(id *Identity, relayURL string, onAccepted func(conn net.Conn, device PairedDevice)) *Manager {
	if id == nil {
		var err error
		id, err = GenerateIdentity()
		if err != nil {
			panic(err)
		}
	}
	return &Manager{
		id:         id,
		relayURL:   strings.TrimRight(relayURL, "/"),
		onAccepted: onAccepted,
		state:      "off",
		devices:    map[string]*pairedRecord{},
		guests:     map[string]*guestRecord{},
		active:     map[string]*relayStreamConn{},
	}
}

// Identity returns the host's cryptographic identity.
func (m *Manager) Identity() *Identity { return m.id }

// SetRelayURL updates the configured open self-hosted relay URL.
func (m *Manager) SetRelayURL(url string) {
	m.mu.Lock()
	m.relayURL = strings.TrimRight(url, "/")
	m.mu.Unlock()
}

// SetOnAccepted installs the handler called for each authenticated paired connection.
func (m *Manager) SetOnAccepted(fn func(conn net.Conn, device PairedDevice)) {
	m.mu.Lock()
	m.onAccepted = fn
	m.mu.Unlock()
}

// SetOnChange installs a status change callback.
func (m *Manager) SetOnChange(fn func(Status)) {
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

func (m *Manager) statusLocked() Status {
	st := Status{
		State: m.state,
		Error: m.lastErr,
	}
	if !m.openUntil.IsZero() && time.Now().Before(m.openUntil) {
		st.OpenUntil = m.openUntil.UTC().Format(time.RFC3339)
	}
	if m.pending != nil {
		cp := m.pending.req
		st.Request = &cp
	}
	for _, id := range m.devOrder {
		if rec, ok := m.devices[id]; ok {
			d := rec.info
			if rec.connected > 0 {
				d.Connected = true
			}
			st.Devices = append(st.Devices, d)
		}
	}
	for _, id := range m.guestOrder {
		if rec, ok := m.guests[id]; ok {
			g := rec.info
			if rec.connected > 0 {
				g.Connected = true
			}
			st.Guests = append(st.Guests, g)
		}
	}
	return st
}

// Status returns the current pairing status snapshot.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

// Open opens a 5-minute pairing window, ensures the host is connected to the
// configured relay, and returns a portal://pair?... link.
func (m *Manager) Open(ctx context.Context, name string) (OpenResponse, error) {
	m.mu.Lock()
	relay := m.relayURL
	if relay == "" {
		m.mu.Unlock()
		return OpenResponse{}, errors.New("pairing relay URL is not configured")
	}
	if len(name) > 64 {
		name = name[:64]
	}
	m.serverName = name
	tok := NewToken()
	m.openToken = tok
	m.openUntil = time.Now().Add(5 * time.Minute)
	m.pending = nil
	m.lastErr = ""
	needConnect := m.hostWS == nil
	m.mu.Unlock()

	if needConnect {
		if err := m.connectRelay(ctx, relay); err != nil {
			m.mu.Lock()
			m.lastErr = err.Error()
			m.state = "off"
			st := m.statusLocked()
			m.mu.Unlock()
			return OpenResponse{Pairing: st}, err
		}
	}

	m.mu.Lock()
	m.state = "on"
	link := FormatPairLink(relay, name, tok, m.id)
	st := m.statusLocked()
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(st)
	}
	return OpenResponse{Pairing: st, Link: link}, nil
}

// Close stops new devices from asking to pair while keeping paired devices connected.
func (m *Manager) CloseWindow() Status {
	m.mu.Lock()
	m.openToken = ""
	m.openUntil = time.Time{}
	if m.pending != nil {
		select {
		case m.pending.done <- PairReply{Status: "rejected", Error: "pairing window closed"}:
		default:
		}
		m.pending = nil
	}
	if len(m.devices) == 0 && len(m.guests) == 0 {
		m.state = "off"
	}
	st := m.statusLocked()
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(st)
	}
	return st
}

// Confirm approves a pending pairing request, persists the device, and closes the window.
func (m *Manager) Confirm(deviceID string) (Status, error) {
	m.mu.Lock()
	if m.pending == nil || m.pending.req.DeviceID != deviceID {
		m.mu.Unlock()
		return m.Status(), fmt.Errorf("no pending pairing request for device %q", deviceID)
	}
	pend := m.pending
	m.pending = nil
	m.openToken = ""
	m.openUntil = time.Time{}

	dev := PairedDevice{
		ID:       pend.req.DeviceID,
		Name:     pend.req.Name,
		PairedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if _, exists := m.devices[dev.ID]; !exists {
		m.devOrder = append(m.devOrder, dev.ID)
	}
	m.devices[dev.ID] = &pairedRecord{info: dev, idPub: pend.idPub}
	m.state = "on"
	st := m.statusLocked()
	cb := m.onChange
	m.mu.Unlock()

	select {
	case pend.done <- PairReply{Status: "accepted", DeviceID: dev.ID}:
	default:
	}
	if cb != nil {
		cb(st)
	}
	return st, nil
}

// Reject declines a pending pairing request.
func (m *Manager) Reject(deviceID string) (Status, error) {
	m.mu.Lock()
	if m.pending == nil || m.pending.req.DeviceID != deviceID {
		m.mu.Unlock()
		return m.Status(), fmt.Errorf("no pending pairing request for device %q", deviceID)
	}
	pend := m.pending
	m.pending = nil
	st := m.statusLocked()
	cb := m.onChange
	m.mu.Unlock()

	select {
	case pend.done <- PairReply{Status: "rejected", Error: "pairing rejected by host"}:
	default:
	}
	if cb != nil {
		cb(st)
	}
	return st, nil
}

// Remove unpairs deviceID and disconnects any active streams for it.
func (m *Manager) Remove(deviceID string) Status {
	m.mu.Lock()
	delete(m.devices, deviceID)
	filtered := m.devOrder[:0]
	for _, id := range m.devOrder {
		if id != deviceID {
			filtered = append(filtered, id)
		}
	}
	m.devOrder = filtered
	var toClose []*relayStreamConn
	for sid, sc := range m.active {
		if sc.deviceID == deviceID {
			toClose = append(toClose, sc)
			delete(m.active, sid)
		}
	}
	if len(m.devices) == 0 && len(m.guests) == 0 && m.openToken == "" {
		m.state = "off"
	}
	st := m.statusLocked()
	cb := m.onChange
	m.mu.Unlock()

	for _, sc := range toClose {
		_ = sc.Close()
	}
	if cb != nil {
		cb(st)
	}
	return st
}

// Shutdown closes the relay connection and all active paired streams.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	cancel := m.cancelHost
	ws := m.hostWS
	m.hostWS = nil
	streams := m.active
	m.active = map[string]*relayStreamConn{}
	var guestDrops []func()
	for id, rec := range m.guests {
		if rec.timer != nil {
			rec.timer.Stop()
		}
		if rec.onDrop != nil {
			guestDrops = append(guestDrops, rec.onDrop)
		}
		delete(m.guests, id)
	}
	m.guestOrder = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if ws != nil {
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}
	for _, sc := range streams {
		_ = sc.Close()
	}
	for _, fn := range guestDrops {
		fn()
	}
}

func (m *Manager) sendEnvelope(env RelayEnvelope) error {
	m.mu.Lock()
	ws := m.hostWS
	m.mu.Unlock()
	if ws == nil {
		return errors.New("relay not connected")
	}
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	m.hostWriteMu.Lock()
	defer m.hostWriteMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return ws.Write(ctx, websocket.MessageText, b)
}

func (m *Manager) connectRelay(ctx context.Context, relay string) error {
	u := RelayURLToWS(relay) + "/relay/host?server=" + url.QueryEscape(m.id.ServerKeyHex())
	m.mu.Lock()
	if m.hostToken == "" {
		m.hostToken = NewToken()
	}
	hostToken := m.hostToken
	m.mu.Unlock()
	opts := &websocket.DialOptions{
		HTTPHeader: http.Header{
			"X-Relay-Host-Token": []string{hostToken},
		},
	}
	ws, _, err := websocket.Dial(ctx, u, opts)
	if err != nil {
		return fmt.Errorf("connect pairing relay %s: %w", relay, err)
	}
	ws.SetReadLimit(4 << 20)
	hctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.hostWS = ws
	m.cancelHost = cancel
	m.mu.Unlock()
	go m.relayReadLoop(hctx, ws)
	return nil
}

func (m *Manager) relayReadLoop(ctx context.Context, ws *websocket.Conn) {
	defer func() {
		m.mu.Lock()
		if m.hostWS == ws {
			m.hostWS = nil
		}
		m.mu.Unlock()
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var env RelayEnvelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		switch env.Type {
		case "stream_open":
			sc := newRelayStreamConn(env.StreamID, env.DeviceID, func(b []byte) error {
				return m.sendEnvelope(RelayEnvelope{
					Type:     "stream_data",
					StreamID: env.StreamID,
					Data:     base64.StdEncoding.EncodeToString(b),
				})
			}, func() {
				_ = m.sendEnvelope(RelayEnvelope{
					Type:     "stream_close",
					StreamID: env.StreamID,
				})
			})
			m.mu.Lock()
			m.active[env.StreamID] = sc
			m.mu.Unlock()
			if env.Kind == "pair" {
				go m.handlePairStream(sc)
			} else if env.Kind == "connect" {
				go m.handleConnectStream(sc)
			} else {
				_ = sc.Close()
			}
		case "stream_data":
			raw, err := base64.StdEncoding.DecodeString(env.Data)
			if err != nil {
				continue
			}
			m.mu.Lock()
			sc := m.active[env.StreamID]
			m.mu.Unlock()
			if sc != nil {
				sc.feed(raw)
			}
		case "stream_close":
			m.mu.Lock()
			sc := m.active[env.StreamID]
			delete(m.active, env.StreamID)
			m.mu.Unlock()
			if sc != nil {
				sc.remoteClose()
			}
		}
	}
}

func (m *Manager) handlePairStream(sc *relayStreamConn) {
	defer func() {
		m.mu.Lock()
		delete(m.active, sc.streamID)
		m.mu.Unlock()
		_ = sc.Close()
	}()
	msg, err := readLengthPrefixed(sc)
	if err != nil {
		return
	}
	var hello PairHello
	if err := json.Unmarshal(msg, &hello); err != nil {
		_ = writeJSONFrame(sc, PairReply{Status: "error", Error: "invalid pair hello"})
		return
	}
	idPubBytes, err := base64.RawURLEncoding.DecodeString(hello.IDPub)
	if err != nil || len(idPubBytes) != ed25519.PublicKeySize {
		_ = writeJSONFrame(sc, PairReply{Status: "error", Error: "invalid client id_pub"})
		return
	}
	if hello.DeviceID != "nodekey:"+hex.EncodeToString(idPubBytes) {
		_ = writeJSONFrame(sc, PairReply{Status: "error", Error: "device_id mismatch"})
		return
	}
	xPubBytes, err := base64.RawURLEncoding.DecodeString(hello.XPub)
	if err != nil || len(xPubBytes) != 32 {
		_ = writeJSONFrame(sc, PairReply{Status: "error", Error: "invalid client x_pub"})
		return
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(hello.Sig)
	if err != nil {
		_ = writeJSONFrame(sc, PairReply{Status: "error", Error: "invalid signature"})
		return
	}
	signedPayload := append(append([]byte(hello.Token), m.id.EdPub...), xPubBytes...)
	if !ed25519.Verify(ed25519.PublicKey(idPubBytes), signedPayload, sigBytes) {
		_ = writeJSONFrame(sc, PairReply{Status: "error", Error: "signature verification failed"})
		return
	}

	m.mu.Lock()
	if m.openToken == "" || time.Now().After(m.openUntil) || hello.Token != m.openToken {
		m.mu.Unlock()
		_ = writeJSONFrame(sc, PairReply{Status: "error", Error: "pairing window closed or invalid token"})
		return
	}
	clientXPub, err := ecdh.X25519().NewPublicKey(xPubBytes)
	if err != nil {
		m.mu.Unlock()
		_ = writeJSONFrame(sc, PairReply{Status: "error", Error: "invalid curve25519 key"})
		return
	}
	shared, err := m.id.XPriv.ECDH(clientXPub)
	if err != nil {
		m.mu.Unlock()
		_ = writeJSONFrame(sc, PairReply{Status: "error", Error: "ecdh failed"})
		return
	}
	code := DeriveSASCode(shared, m.id.EdPub, idPubBytes, []byte(hello.Token))
	pend := &pendingPair{
		req: PairingRequest{
			DeviceID:    hello.DeviceID,
			Name:        hello.Name,
			Code:        code,
			RequestedAt: time.Now().UTC().Format(time.RFC3339),
		},
		idPub:    ed25519.PublicKey(idPubBytes),
		streamID: sc.streamID,
		done:     make(chan PairReply, 1),
	}
	m.pending = pend
	st := m.statusLocked()
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(st)
	}

	// Tell client the SAS code immediately so both sides can verify it.
	if err := writeJSONFrame(sc, PairReply{Status: "pending", Code: code, DeviceID: hello.DeviceID}); err != nil {
		return
	}

	select {
	case reply := <-pend.done:
		_ = writeJSONFrame(sc, reply)
	case <-time.After(5 * time.Minute):
		_ = writeJSONFrame(sc, PairReply{Status: "error", Error: "pairing timed out"})
	}
}

func (m *Manager) handleConnectStream(sc *relayStreamConn) {
	cleanup := func() {
		m.mu.Lock()
		delete(m.active, sc.streamID)
		m.mu.Unlock()
		_ = sc.Close()
	}
	msg, err := readLengthPrefixed(sc)
	if err != nil {
		cleanup()
		return
	}
	var hello ConnectHello
	if err := json.Unmarshal(msg, &hello); err != nil {
		_ = writeJSONFrame(sc, ConnectReply{OK: false, Error: "invalid connect hello"})
		cleanup()
		return
	}

	m.mu.Lock()
	rec, ok := m.devices[hello.DeviceID]
	cb := m.onAccepted
	m.mu.Unlock()
	if !ok {
		_ = writeJSONFrame(sc, ConnectReply{OK: false, Error: "device not paired"})
		cleanup()
		return
	}
	ephClientBytes, err := base64.RawURLEncoding.DecodeString(hello.EphXPub)
	if err != nil || len(ephClientBytes) != 32 {
		_ = writeJSONFrame(sc, ConnectReply{OK: false, Error: "invalid ephemeral key"})
		cleanup()
		return
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(hello.Sig)
	if err != nil {
		_ = writeJSONFrame(sc, ConnectReply{OK: false, Error: "invalid signature"})
		cleanup()
		return
	}
	verifyMsg := append(append([]byte(hello.Nonce), m.id.EdPub...), ephClientBytes...)
	if !ed25519.Verify(rec.idPub, verifyMsg, sigBytes) {
		_ = writeJSONFrame(sc, ConnectReply{OK: false, Error: "authentication failed"})
		cleanup()
		return
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		cleanup()
		return
	}
	ephClientPub, err := ecdh.X25519().NewPublicKey(ephClientBytes)
	if err != nil {
		cleanup()
		return
	}
	shared, err := ephPriv.ECDH(ephClientPub)
	if err != nil {
		cleanup()
		return
	}
	srvSigMsg := append(append([]byte(hello.Nonce), rec.idPub...), ephPriv.PublicKey().Bytes()...)
	srvSig := ed25519.Sign(m.id.EdPriv, srvSigMsg)
	if err := writeJSONFrame(sc, ConnectReply{
		OK:        true,
		NonceEcho: hello.Nonce,
		EphXPub:   base64.RawURLEncoding.EncodeToString(ephPriv.PublicKey().Bytes()),
		Sig:       base64.RawURLEncoding.EncodeToString(srvSig),
	}); err != nil {
		cleanup()
		return
	}
	salt := []byte(hello.Nonce)
	recvKey := DeriveKey(shared, salt, "portal-pair-c2s")
	sendKey := DeriveKey(shared, salt, "portal-pair-s2c")
	encConn, err := NewEncryptedConn(sc, sendKey, recvKey)
	if err != nil {
		cleanup()
		return
	}

	m.mu.Lock()
	rec.connected++
	devInfo := rec.info
	m.mu.Unlock()
	sc.onDone = func() {
		m.mu.Lock()
		if r, exists := m.devices[devInfo.ID]; exists && r.connected > 0 {
			r.connected--
		}
		delete(m.active, sc.streamID)
		m.mu.Unlock()
	}
	if cb != nil {
		cb(encConn, devInfo)
	} else {
		_ = encConn.Close()
	}
}

// ClientPair initiates pairing against a portal://pair?... link and invokes
// onCode with the 6-digit SAS verification code once computed.
func ClientPair(ctx context.Context, clientID *Identity, deviceName, pairLink string, onCode func(code string)) (*PairLink, error) {
	pl, err := ParsePairLink(pairLink)
	if err != nil {
		return nil, err
	}
	serverHex := hex.EncodeToString(pl.ServerIDPub)
	u := RelayURLToWS(pl.RelayURL) + "/relay/pair?server=" + url.QueryEscape(serverHex) + "&token=" + url.QueryEscape(pl.Token)
	ws, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		return nil, fmt.Errorf("dial relay for pairing: %w", err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	ws.SetReadLimit(4 << 20)

	sc := newWSStreamConn(ctx, ws)
	signedPayload := append(append([]byte(pl.Token), pl.ServerIDPub...), clientID.XPub.Bytes()...)
	sig := ed25519.Sign(clientID.EdPriv, signedPayload)
	if err := writeJSONFrame(sc, PairHello{
		DeviceID: clientID.DeviceID(),
		Name:     deviceName,
		IDPub:    base64.RawURLEncoding.EncodeToString(clientID.EdPub),
		XPub:     base64.RawURLEncoding.EncodeToString(clientID.XPub.Bytes()),
		Token:    pl.Token,
		Sig:      base64.RawURLEncoding.EncodeToString(sig),
	}); err != nil {
		return nil, err
	}
	// Independently compute expected SAS code.
	serverXPub, err := ecdh.X25519().NewPublicKey(pl.ServerXPub)
	if err != nil {
		return nil, err
	}
	shared, err := clientID.XPriv.ECDH(serverXPub)
	if err != nil {
		return nil, err
	}
	expectedCode := DeriveSASCode(shared, pl.ServerIDPub, clientID.EdPub, []byte(pl.Token))

	for {
		msg, err := readLengthPrefixed(sc)
		if err != nil {
			return nil, err
		}
		var reply PairReply
		if err := json.Unmarshal(msg, &reply); err != nil {
			return nil, err
		}
		switch reply.Status {
		case "pending":
			if reply.Code != expectedCode {
				return nil, fmt.Errorf("SAS code mismatch: server=%s expected=%s", reply.Code, expectedCode)
			}
			if onCode != nil {
				onCode(expectedCode)
			}
		case "accepted":
			return pl, nil
		case "rejected":
			return nil, fmt.Errorf("pairing rejected: %s", reply.Error)
		default:
			return nil, fmt.Errorf("pairing error: %s", reply.Error)
		}
	}
}

// ClientConnect opens an E2E-encrypted forward-secret net.Conn to a paired
// host through the open self-hosted relay.
func ClientConnect(ctx context.Context, clientID *Identity, pl *PairLink) (net.Conn, error) {
	serverHex := hex.EncodeToString(pl.ServerIDPub)
	u := RelayURLToWS(pl.RelayURL) + "/relay/connect?server=" + url.QueryEscape(serverHex) + "&device=" + url.QueryEscape(clientID.DeviceID())
	ws, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		return nil, fmt.Errorf("dial relay connect: %w", err)
	}
	ws.SetReadLimit(4 << 20)
	sc := newWSStreamConn(ctx, ws)

	nonce := NewToken()
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	sigMsg := append(append([]byte(nonce), pl.ServerIDPub...), ephPriv.PublicKey().Bytes()...)
	sig := ed25519.Sign(clientID.EdPriv, sigMsg)
	if err := writeJSONFrame(sc, ConnectHello{
		DeviceID: clientID.DeviceID(),
		Nonce:    nonce,
		EphXPub:  base64.RawURLEncoding.EncodeToString(ephPriv.PublicKey().Bytes()),
		Sig:      base64.RawURLEncoding.EncodeToString(sig),
	}); err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	msg, err := readLengthPrefixed(sc)
	if err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	var reply ConnectReply
	if err := json.Unmarshal(msg, &reply); err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	if !reply.OK {
		_ = ws.CloseNow()
		return nil, fmt.Errorf("paired connect refused: %s", reply.Error)
	}
	if reply.NonceEcho != nonce {
		_ = ws.CloseNow()
		return nil, errors.New("paired connect nonce mismatch")
	}
	srvEphBytes, err := base64.RawURLEncoding.DecodeString(reply.EphXPub)
	if err != nil || len(srvEphBytes) != 32 {
		_ = ws.CloseNow()
		return nil, errors.New("invalid server ephemeral key")
	}
	srvSigBytes, err := base64.RawURLEncoding.DecodeString(reply.Sig)
	if err != nil {
		_ = ws.CloseNow()
		return nil, errors.New("invalid server signature")
	}
	srvVerifyMsg := append(append([]byte(nonce), clientID.EdPub...), srvEphBytes...)
	if !ed25519.Verify(ed25519.PublicKey(pl.ServerIDPub), srvVerifyMsg, srvSigBytes) {
		_ = ws.CloseNow()
		return nil, errors.New("server signature verification failed")
	}
	srvEphPub, err := ecdh.X25519().NewPublicKey(srvEphBytes)
	if err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	shared, err := ephPriv.ECDH(srvEphPub)
	if err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	salt := []byte(nonce)
	sendKey := DeriveKey(shared, salt, "portal-pair-c2s")
	recvKey := DeriveKey(shared, salt, "portal-pair-s2c")
	return NewEncryptedConn(sc, sendKey, recvKey)
}

func writeJSONFrame(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	hdr := []byte{byte(len(b) >> 24), byte(len(b) >> 16), byte(len(b) >> 8), byte(len(b))}
	_, err = w.Write(append(hdr, b...))
	return err
}

func readLengthPrefixed(r io.Reader) ([]byte, error) {
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, err
	}
	n := int(hdr[0])<<24 | int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])
	if n <= 0 || n > 1<<20 {
		return nil, fmt.Errorf("invalid pairing frame size %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}
