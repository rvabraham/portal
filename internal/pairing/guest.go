package pairing

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	// GuestIdleTTL drops an admitted guest after 5 minutes without a connected data stream.
	GuestIdleTTL = 5 * time.Minute
	// GuestKeyIdleTTL forgets a local guest key after 10 minutes with no open dial connection.
	GuestKeyIdleTTL = 10 * time.Minute
	// GuestNameMaxBytes is the maximum length of the ?name= query parameter.
	GuestNameMaxBytes = 128
	// PairingAddressHeader carries the secret pairing address on /api/pairing/guest/dial.
	PairingAddressHeader = "Rex-Pairing-Address"
	// GuestDialUpgradeProto is the HTTP Upgrade token for /api/pairing/guest/dial.
	GuestDialUpgradeProto = "rex.bytes.v1"
)

var (
	// ErrGuestAlreadyPaired is returned when admitting a device key that is already paired.
	ErrGuestAlreadyPaired = errors.New("device is already paired")
	// ErrGuestOwnedByOther is returned when admitting a key that belongs to another caller's guest.
	ErrGuestOwnedByOther = errors.New("device key belongs to another caller's guest")
	// ErrGuestNotFound is returned when dialing with a name that has no active key.
	ErrGuestNotFound = errors.New("guest key not found")
	// ErrGuestShuttingDown is returned when the guest pool is shutting down.
	ErrGuestShuttingDown = errors.New("server is shutting down")
	// ErrInvalidPairingAddress is returned when a pairing address cannot be decoded.
	ErrInvalidPairingAddress = errors.New("invalid pairing address")
)

// Guest describes an admitted guest device in pairing status responses (API rev 66).
type Guest struct {
	ID         string `json:"id"`
	ClientID   string `json:"client_id"`
	AdmittedAt string `json:"admitted_at"`
	Connected  bool   `json:"connected,omitempty"`
}

type guestRecord struct {
	info      Guest
	connected int
	timer     *time.Timer
	onDrop    func()
}

// ValidateNodeKey checks that deviceID is a valid "nodekey:<hex>" public key string.
func ValidateNodeKey(deviceID string) error {
	if !strings.HasPrefix(deviceID, "nodekey:") {
		return fmt.Errorf("invalid device_id: must start with nodekey:")
	}
	raw := strings.TrimPrefix(deviceID, "nodekey:")
	if len(raw) == 0 || len(raw)%2 != 0 {
		return fmt.Errorf("invalid device_id: empty or odd-length hex key")
	}
	if _, err := hex.DecodeString(raw); err != nil {
		return fmt.Errorf("invalid device_id: %w", err)
	}
	return nil
}

// EncodePairingAddress builds an opaque base64url secret pairing address string
// (without a pairing token) that identifies the server's relay/endpoint and public key.
func EncodePairingAddress(endpoint string, id *Identity) string {
	payload := struct {
		E string `json:"e"`
		K string `json:"k,omitempty"`
	}{
		E: endpoint,
	}
	if id != nil {
		payload.K = id.ServerKeyHex()
	}
	b, _ := json.Marshal(payload)
	return "rx" + base64.RawURLEncoding.EncodeToString(b)
}

// DecodePairingAddress decodes a secret pairing address produced by EncodePairingAddress.
func DecodePairingAddress(addr string) (endpoint string, serverKeyHex string, err error) {
	if !strings.HasPrefix(addr, "rx") || len(addr) < 4 {
		return "", "", ErrInvalidPairingAddress
	}
	raw, decErr := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(addr, "rx"))
	if decErr != nil {
		return "", "", ErrInvalidPairingAddress
	}
	var payload struct {
		E string `json:"e"`
		K string `json:"k"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.E == "" {
		return "", "", ErrInvalidPairingAddress
	}
	return payload.E, payload.K, nil
}

// AdmitGuest admits deviceID for clientID as a temporary guest able to open /api/data
// streams directly without full pairing. Re-admitting the same client with the same
// key refreshes admitted_at and invalidates old streams if onInvalidate is provided.
// Admitting a second key for the same client drops the first.
func (m *Manager) AdmitGuest(deviceID, clientID string, onDrop func()) (string, error) {
	if err := ValidateNodeKey(deviceID); err != nil {
		return "", err
	}
	if clientID == "" {
		return "", errors.New("forwarded_for client_id is required")
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return "", ErrGuestShuttingDown
	}
	if _, paired := m.devices[deviceID]; paired {
		m.mu.Unlock()
		return "", ErrGuestAlreadyPaired
	}
	if existing, ok := m.guests[deviceID]; ok && existing.info.ClientID != clientID {
		m.mu.Unlock()
		return "", ErrGuestOwnedByOther
	}

	// Admitting a second key for the same client drops the first.
	var toDrop []*guestRecord
	for id, rec := range m.guests {
		if rec.info.ClientID == clientID && id != deviceID {
			toDrop = append(toDrop, rec)
			if rec.timer != nil {
				rec.timer.Stop()
			}
			delete(m.guests, id)
			m.removeGuestOrderLocked(id)
		}
	}

	// If re-admitting same key for same client, stop old timer and refresh.
	if prev, ok := m.guests[deviceID]; ok {
		if prev.timer != nil {
			prev.timer.Stop()
		}
		prev.info.AdmittedAt = time.Now().UTC().Format(time.RFC3339)
		prev.onDrop = onDrop
		m.scheduleGuestExpiryLocked(deviceID, prev)
	} else {
		rec := &guestRecord{
			info: Guest{
				ID:         deviceID,
				ClientID:   clientID,
				AdmittedAt: time.Now().UTC().Format(time.RFC3339),
			},
			onDrop: onDrop,
		}
		m.guests[deviceID] = rec
		m.guestOrder = append(m.guestOrder, deviceID)
		m.scheduleGuestExpiryLocked(deviceID, rec)
	}
	m.state = "on"
	ep := m.relayURL
	if ep == "" {
		ep = "local"
	}
	addr := EncodePairingAddress(ep, m.id)
	st := m.statusLocked()
	cb := m.onChange
	m.mu.Unlock()

	for _, rec := range toDrop {
		if rec.onDrop != nil {
			rec.onDrop()
		}
	}
	if cb != nil {
		cb(st)
	}
	return addr, nil
}

func (m *Manager) removeGuestOrderLocked(id string) {
	kept := m.guestOrder[:0]
	for _, g := range m.guestOrder {
		if g != id {
			kept = append(kept, g)
		}
	}
	m.guestOrder = kept
}

func (m *Manager) scheduleGuestExpiryLocked(deviceID string, rec *guestRecord) {
	if rec.connected > 0 {
		return
	}
	rec.timer = time.AfterFunc(GuestIdleTTL, func() {
		m.mu.Lock()
		cur, ok := m.guests[deviceID]
		if !ok || cur != rec || cur.connected > 0 {
			m.mu.Unlock()
			return
		}
		delete(m.guests, deviceID)
		m.removeGuestOrderLocked(deviceID)
		if len(m.devices) == 0 && len(m.guests) == 0 && m.openToken == "" {
			m.state = "off"
		}
		dropFn := cur.onDrop
		st := m.statusLocked()
		cb := m.onChange
		m.mu.Unlock()
		if dropFn != nil {
			dropFn()
		}
		if cb != nil {
			cb(st)
		}
	})
}

// SetGuestConnected updates active data-stream connection count for a guest.
func (m *Manager) SetGuestConnected(deviceID string, delta int) {
	m.mu.Lock()
	rec, ok := m.guests[deviceID]
	if !ok {
		m.mu.Unlock()
		return
	}
	rec.connected += delta
	if rec.connected < 0 {
		rec.connected = 0
	}
	if rec.connected > 0 {
		if rec.timer != nil {
			rec.timer.Stop()
			rec.timer = nil
		}
	} else {
		m.scheduleGuestExpiryLocked(deviceID, rec)
	}
	st := m.statusLocked()
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(st)
	}
}

// IsGuestAdmitted reports whether deviceID is currently an admitted guest.
func (m *Manager) IsGuestAdmitted(deviceID string) (Guest, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.guests[deviceID]
	if !ok {
		return Guest{}, false
	}
	g := rec.info
	g.Connected = rec.connected > 0
	return g, true
}

// GuestKeyEntry holds an ephemeral local guest key created by GET /api/pairing/guest.
type GuestKeyEntry struct {
	Name      string
	DeviceID  string
	pub       ed25519.PublicKey
	priv      ed25519.PrivateKey
	active    int
	lastUsed  time.Time
	timer     *time.Timer
}

// GuestPool holds ephemeral in-memory guest keys for local-only /api/pairing/guest{,/dial}.
type GuestPool struct {
	mu      sync.Mutex
	keys    map[string]*GuestKeyEntry
	closed  bool
	idleTTL time.Duration
	dialFn  func(ctx context.Context, entry *GuestKeyEntry, address string) (net.Conn, error)
}

// NewGuestPool creates a new ephemeral guest key pool.
func NewGuestPool() *GuestPool {
	return &GuestPool{
		keys:    map[string]*GuestKeyEntry{},
		idleTTL: GuestKeyIdleTTL,
	}
}

// SetDialer overrides the outbound tunnel dialer (used by tests and relay integrations).
func (p *GuestPool) SetDialer(fn func(ctx context.Context, entry *GuestKeyEntry, address string) (net.Conn, error)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dialFn = fn
}

// SetIdleTTL overrides the idle key expiry duration (primarily for tests).
func (p *GuestPool) SetIdleTTL(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d > 0 {
		p.idleTTL = d
	}
}

// GetOrCreate returns the nodekey device_id for name, creating an ephemeral key if absent.
func (p *GuestPool) GetOrCreate(name string) (string, error) {
	if len(name) < 1 || len(name) > GuestNameMaxBytes {
		return "", fmt.Errorf("name must be 1 to %d bytes", GuestNameMaxBytes)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return "", ErrGuestShuttingDown
	}
	if ent, ok := p.keys[name]; ok {
		ent.lastUsed = time.Now()
		p.resetTimerLocked(ent)
		return ent.DeviceID, nil
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(pub)
	ent := &GuestKeyEntry{
		Name:     name,
		DeviceID: "nodekey:" + hex.EncodeToString(sum[:]),
		pub:      pub,
		priv:     priv,
		lastUsed: time.Now(),
	}
	p.keys[name] = ent
	p.resetTimerLocked(ent)
	return ent.DeviceID, nil
}

// Lookup returns the active key entry for name without creating one.
func (p *GuestPool) Lookup(name string) (*GuestKeyEntry, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, false
	}
	ent, ok := p.keys[name]
	return ent, ok
}

// Dial connects to address using the ephemeral key associated with name.
func (p *GuestPool) Dial(ctx context.Context, name, address string) (net.Conn, func(), error) {
	if len(name) < 1 || len(name) > GuestNameMaxBytes {
		return nil, nil, fmt.Errorf("name must be 1 to %d bytes", GuestNameMaxBytes)
	}
	endpoint, _, err := DecodePairingAddress(address)
	if err != nil {
		return nil, nil, err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, nil, ErrGuestShuttingDown
	}
	ent, ok := p.keys[name]
	if !ok {
		p.mu.Unlock()
		return nil, nil, ErrGuestNotFound
	}
	ent.active++
	ent.lastUsed = time.Now()
	if ent.timer != nil {
		ent.timer.Stop()
		ent.timer = nil
	}
	dialFn := p.dialFn
	p.mu.Unlock()

	release := func() {
		p.mu.Lock()
		ent.active--
		if ent.active <= 0 {
			ent.active = 0
			ent.lastUsed = time.Now()
			p.resetTimerLocked(ent)
		}
		p.mu.Unlock()
	}

	var conn net.Conn
	if dialFn != nil {
		conn, err = dialFn(ctx, ent, address)
	} else {
		var d net.Dialer
		conn, err = d.DialContext(ctx, "tcp", endpoint)
	}
	if err != nil {
		release()
		return nil, nil, err
	}
	return conn, release, nil
}

func (p *GuestPool) resetTimerLocked(ent *GuestKeyEntry) {
	if ent.timer != nil {
		ent.timer.Stop()
	}
	if ent.active > 0 || p.closed {
		return
	}
	ttl := p.idleTTL
	if ttl <= 0 {
		ttl = GuestKeyIdleTTL
	}
	ent.timer = time.AfterFunc(ttl, func() {
		p.mu.Lock()
		if cur, ok := p.keys[ent.Name]; ok && cur == ent && cur.active == 0 {
			delete(p.keys, ent.Name)
		}
		p.mu.Unlock()
	})
}

// Close shuts down the guest pool and forgets all ephemeral keys.
func (p *GuestPool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for name, ent := range p.keys {
		if ent.timer != nil {
			ent.timer.Stop()
		}
		delete(p.keys, name)
	}
}
