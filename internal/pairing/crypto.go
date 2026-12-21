// Package pairing implements Portal's E2E-encrypted device pairing protocol,
// open self-hosted blind relay server/client, and server.pairing.* manager.
//
// This package is pure Go (CGO_ENABLED=0) so cmd/portal-net-pair compiles with
// zero cgo dependencies on Linux and macOS.
package pairing

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Identity holds a device's long-term Ed25519 identity keypair and X25519 key.
type Identity struct {
	EdPriv ed25519.PrivateKey
	EdPub  ed25519.PublicKey
	XPriv  *ecdh.PrivateKey
	XPub   *ecdh.PublicKey
}

// DeviceID returns the canonical "nodekey:<hex>" identifier.
func (id *Identity) DeviceID() string {
	return "nodekey:" + hex.EncodeToString(id.EdPub)
}

// ServerKeyHex returns the hex-encoded public key used in relay routing.
func (id *Identity) ServerKeyHex() string {
	return hex.EncodeToString(id.EdPub)
}

// GenerateIdentity creates a fresh Ed25519 + X25519 device identity.
func GenerateIdentity() (*Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	xp, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Identity{
		EdPriv: priv,
		EdPub:  pub,
		XPriv:  xp,
		XPub:   xp.PublicKey(),
	}, nil
}

type storedIdentity struct {
	EdPriv string `json:"ed_priv"`
	XPriv  string `json:"x_priv"`
}

// LoadOrCreateIdentity persists a device identity at path (mode 0600).
func LoadOrCreateIdentity(path string) (*Identity, error) {
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			var s storedIdentity
			if err := json.Unmarshal(data, &s); err == nil {
				edBytes, e1 := base64.RawURLEncoding.DecodeString(s.EdPriv)
				xBytes, e2 := base64.RawURLEncoding.DecodeString(s.XPriv)
				if e1 == nil && e2 == nil && len(edBytes) == ed25519.PrivateKeySize {
					xp, err := ecdh.X25519().NewPrivateKey(xBytes)
					if err == nil {
						priv := ed25519.PrivateKey(edBytes)
						return &Identity{
							EdPriv: priv,
							EdPub:  priv.Public().(ed25519.PublicKey),
							XPriv:  xp,
							XPub:   xp.PublicKey(),
						}, nil
					}
				}
			}
		}
	}
	id, err := GenerateIdentity()
	if err != nil {
		return nil, err
	}
	if path != "" {
		_ = os.MkdirAll(filepath.Dir(path), 0o700)
		b, _ := json.Marshal(storedIdentity{
			EdPriv: base64.RawURLEncoding.EncodeToString(id.EdPriv),
			XPriv:  base64.RawURLEncoding.EncodeToString(id.XPriv.Bytes()),
		})
		_ = os.WriteFile(path, b, 0o600)
	}
	return id, nil
}

// DeriveSASCode returns a 6-digit Short Authentication String bound to the
// ECDH shared secret, both identity keys, and the pairing token.
func DeriveSASCode(shared, serverIDPub, clientIDPub, token []byte) string {
	mac := hmac.New(sha256.New, shared)
	mac.Write([]byte("portal-sas-v1"))
	mac.Write(serverIDPub)
	mac.Write(clientIDPub)
	mac.Write(token)
	sum := mac.Sum(nil)
	n := binary.BigEndian.Uint32(sum[:4]) % 1_000_000
	return fmt.Sprintf("%06d", n)
}

// DeriveKey derives a 32-byte key via HKDF-Extract/Expand using HMAC-SHA256.
func DeriveKey(secret, salt []byte, info string) []byte {
	ext := hmac.New(sha256.New, salt)
	ext.Write(secret)
	prk := ext.Sum(nil)

	exp := hmac.New(sha256.New, prk)
	exp.Write([]byte(info))
	exp.Write([]byte{0x01})
	return exp.Sum(nil)[:32]
}

// PairLink holds parsed components of a portal://pair?... URL.
type PairLink struct {
	RelayURL    string
	Name        string
	Token       string
	ServerIDPub []byte
	ServerXPub  []byte
}

// FormatPairLink builds a portal://pair?... URL.
func FormatPairLink(relayURL, name, token string, id *Identity) string {
	q := url.Values{}
	q.Set("a", relayURL)
	if name != "" {
		q.Set("n", name)
	}
	q.Set("t", token)
	q.Set("pk", base64.RawURLEncoding.EncodeToString(id.EdPub))
	q.Set("x", base64.RawURLEncoding.EncodeToString(id.XPub.Bytes()))
	return "portal://pair?" + q.Encode()
}

// ParsePairLink parses a portal://pair?... URL.
func ParsePairLink(raw string) (*PairLink, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("parse pair link: %w", err)
	}
	if u.Scheme != "portal" && u.Scheme != "rex" {
		return nil, fmt.Errorf("unsupported pair link scheme %q", u.Scheme)
	}
	if u.Host != "pair" {
		return nil, fmt.Errorf("expected pair host in link, got %q", u.Host)
	}
	q := u.Query()
	relay := q.Get("a")
	tok := q.Get("t")
	pkStr := q.Get("pk")
	xStr := q.Get("x")
	if relay == "" || tok == "" || pkStr == "" || xStr == "" {
		return nil, fmt.Errorf("pair link missing required parameters (a, t, pk, x)")
	}
	pk, err := base64.RawURLEncoding.DecodeString(pkStr)
	if err != nil || len(pk) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid server public key in pair link")
	}
	xp, err := base64.RawURLEncoding.DecodeString(xStr)
	if err != nil || len(xp) != 32 {
		return nil, fmt.Errorf("invalid server x25519 key in pair link")
	}
	return &PairLink{
		RelayURL:    relay,
		Name:        q.Get("n"),
		Token:       tok,
		ServerIDPub: pk,
		ServerXPub:  xp,
	}, nil
}

// NewToken returns a 16-byte random base64url (unpadded) pairing token.
func NewToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// EncryptedConn wraps a reliable net.Conn with forward-secret AES-256-GCM
// framing and monotonic 96-bit sequence nonces per direction.
type EncryptedConn struct {
	net.Conn
	sendAEAD cipher.AEAD
	recvAEAD cipher.AEAD
	sendSeq  uint64
	recvSeq  uint64
	sendMu   sync.Mutex
	recvMu   sync.Mutex
	readBuf  []byte
}

// NewEncryptedConn creates an EncryptedConn with directional 32-byte AES keys.
func NewEncryptedConn(conn net.Conn, sendKey, recvKey []byte) (*EncryptedConn, error) {
	sb, err := aes.NewCipher(sendKey)
	if err != nil {
		return nil, err
	}
	sa, err := cipher.NewGCM(sb)
	if err != nil {
		return nil, err
	}
	rb, err := aes.NewCipher(recvKey)
	if err != nil {
		return nil, err
	}
	ra, err := cipher.NewGCM(rb)
	if err != nil {
		return nil, err
	}
	return &EncryptedConn{
		Conn:     conn,
		sendAEAD: sa,
		recvAEAD: ra,
	}, nil
}

func makeNonce(seq uint64) []byte {
	n := make([]byte, 12)
	binary.BigEndian.PutUint64(n[4:], seq)
	return n
}

func (c *EncryptedConn) Write(p []byte) (int, error) {
	const maxFrame = 32 * 1024
	total := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > maxFrame {
			chunk = chunk[:maxFrame]
		}
		c.sendMu.Lock()
		seq := c.sendSeq
		c.sendSeq++
		ct := c.sendAEAD.Seal(nil, makeNonce(seq), chunk, nil)
		hdr := make([]byte, 4)
		binary.BigEndian.PutUint32(hdr, uint32(len(ct)))
		_, err := c.Conn.Write(append(hdr, ct...))
		c.sendMu.Unlock()
		if err != nil {
			return total, err
		}
		total += len(chunk)
		p = p[len(chunk):]
	}
	return total, nil
}

func (c *EncryptedConn) Read(p []byte) (int, error) {
	c.recvMu.Lock()
	defer c.recvMu.Unlock()
	if len(c.readBuf) > 0 {
		n := copy(p, c.readBuf)
		c.readBuf = c.readBuf[n:]
		return n, nil
	}
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(c.Conn, hdr); err != nil {
		return 0, err
	}
	fl := binary.BigEndian.Uint32(hdr)
	if fl == 0 || fl > 1<<20 {
		return 0, fmt.Errorf("invalid encrypted frame length %d", fl)
	}
	ct := make([]byte, fl)
	if _, err := io.ReadFull(c.Conn, ct); err != nil {
		return 0, err
	}
	seq := c.recvSeq
	c.recvSeq++
	pt, err := c.recvAEAD.Open(nil, makeNonce(seq), ct, nil)
	if err != nil {
		return 0, fmt.Errorf("decrypt frame: %w", err)
	}
	n := copy(p, pt)
	if n < len(pt) {
		c.readBuf = pt[n:]
	}
	return n, nil
}

// RelayURLToWS converts an http(s):// or ws(s):// URL into a ws(s):// base URL.
func RelayURLToWS(raw string) string {
	raw = strings.TrimRight(raw, "/")
	switch {
	case strings.HasPrefix(raw, "https://"):
		return "wss://" + strings.TrimPrefix(raw, "https://")
	case strings.HasPrefix(raw, "http://"):
		return "ws://" + strings.TrimPrefix(raw, "http://")
	default:
		return raw
	}
}
