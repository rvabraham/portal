package protocol

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// Data channel frame opcodes (binary, little-endian).
const (
	DataHello   = 0x01 // C->S: 16 raw ticket bytes
	DataResume  = 0x02 // C->S: 16-byte token + u64 LE applied count
	DataWelcome = 0x81 // S->C: 16-byte token + 3 zero + u32 retention + u64 nonce
	DataReject  = 0x82 // S->C: reason byte
)

// REJECT reasons (observed 01/02/05/07; 03 documented).
const (
	RejectUnknownTicket     = 0x01 // unknown, used, or burned ticket
	RejectDuplicateStream   = 0x02 // same client duplicate stream
	RejectOffsetOutsideRing = 0x03 // resume offset outside the ring
	RejectMalformedHandshake = 0x05 // malformed handshake or count > sent
	RejectWrongSubprotocol   = 0x07 // ticket bound to another subprotocol
)

// Frame layout sizes.
const (
	HelloFrameLen   = 17
	ResumeFrameLen  = 25
	WelcomeFrameLen = 32
	RejectFrameLen  = 2
)

// Ticket is a 16-byte single-use data ticket.
type Ticket [16]byte

// NewTicket returns 16 random ticket bytes.
func NewTicket() Ticket {
	var t Ticket
	if _, err := rand.Read(t[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return t
}

// String returns the 22-character base64url (no padding) encoding used on
// the control channel.
func (t Ticket) String() string {
	return base64.RawURLEncoding.EncodeToString(t[:])
}

// ParseTicket decodes a base64url ticket string to raw bytes.
func ParseTicket(s string) (Ticket, error) {
	var t Ticket
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return t, err
	}
	if len(b) != 16 {
		return t, fmt.Errorf("ticket must be 16 bytes, got %d", len(b))
	}
	copy(t[:], b)
	return t, nil
}

// EncodeHello builds the 17-byte HELLO frame.
func EncodeHello(t Ticket) []byte {
	out := make([]byte, HelloFrameLen)
	out[0] = DataHello
	copy(out[1:], t[:])
	return out
}

// EncodeResume builds the 25-byte RESUME frame.
func EncodeResume(t Ticket, appliedCount uint64) []byte {
	out := make([]byte, ResumeFrameLen)
	out[0] = DataResume
	copy(out[1:], t[:])
	binary.LittleEndian.PutUint64(out[17:], appliedCount)
	return out
}

// EncodeWelcome builds the 32-byte WELCOME frame: opcode, resume token,
// three zero bytes, u32 LE retention, u64 LE channel nonce (never zero).
func EncodeWelcome(t Ticket, retentionMS uint32, nonce uint64) []byte {
	out := make([]byte, WelcomeFrameLen)
	out[0] = DataWelcome
	copy(out[1:], t[:])
	// out[17:20] are the three zero bytes
	binary.LittleEndian.PutUint32(out[20:], retentionMS)
	binary.LittleEndian.PutUint64(out[24:], nonce)
	return out
}

// EncodeReject builds the 2-byte REJECT frame.
func EncodeReject(reason byte) []byte {
	return []byte{DataReject, reason}
}

// DecodeHelloFrame parses a client HELLO frame.
func DecodeHelloFrame(b []byte) (Ticket, error) {
	var t Ticket
	if len(b) != HelloFrameLen || b[0] != DataHello {
		return t, errors.New("malformed HELLO frame")
	}
	copy(t[:], b[1:])
	return t, nil
}

// ResumeFrame is a parsed client RESUME frame.
type ResumeFrame struct {
	Token        Ticket
	AppliedCount uint64
}

// DecodeResumeFrame parses a client RESUME frame.
func DecodeResumeFrame(b []byte) (ResumeFrame, error) {
	var r ResumeFrame
	if len(b) != ResumeFrameLen || b[0] != DataResume {
		return r, errors.New("malformed RESUME frame")
	}
	copy(r.Token[:], b[1:17])
	r.AppliedCount = binary.LittleEndian.Uint64(b[17:])
	return r, nil
}

// WelcomeFrame is a parsed server WELCOME frame.
type WelcomeFrame struct {
	Token       Ticket
	RetentionMS uint32
	Nonce       uint64
}

// DecodeWelcomeFrame parses a server WELCOME frame.
func DecodeWelcomeFrame(b []byte) (WelcomeFrame, error) {
	var w WelcomeFrame
	if len(b) != WelcomeFrameLen || b[0] != DataWelcome {
		return w, errors.New("malformed WELCOME frame")
	}
	copy(w.Token[:], b[1:17])
	for _, z := range b[17:20] {
		if z != 0 {
			return w, errors.New("malformed WELCOME frame")
		}
	}
	w.RetentionMS = binary.LittleEndian.Uint32(b[20:24])
	w.Nonce = binary.LittleEndian.Uint64(b[24:])
	return w, nil
}

// DecodeRejectFrame parses a server REJECT frame.
func DecodeRejectFrame(b []byte) (byte, error) {
	if len(b) != RejectFrameLen || b[0] != DataReject {
		return 0, errors.New("malformed REJECT frame")
	}
	return b[1], nil
}

// NewChannelNonce returns a random nonzero channel nonce.
func NewChannelNonce() uint64 {
	var b [8]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			panic(fmt.Sprintf("crypto/rand failed: %v", err))
		}
		if n := binary.LittleEndian.Uint64(b[:]); n != 0 {
			return n
		}
	}
}

// ---- rex1 APC control frames ----
//
// rex1 frames ride the terminal stream in-band:
//
//	ESC _ rex1;<nonce>;<json> ESC \
//
// where <nonce> is the WELCOME channel nonce in decimal. Verified
// messages: resize, theme, child_exited.

const (
	apcStart = "\x1b_"
	apcEnd   = "\x1b\\"
)

// Rex1Resize is the resize frame, sent right after the snapshot and on
// every size change. JSON field order is wire-visible.
type Rex1Resize struct {
	Type         string `json:"type"`
	Cols         int    `json:"cols"`
	Rows         int    `json:"rows"`
	CellWidthPx  int    `json:"cell_width_px"`
	CellHeightPx int    `json:"cell_height_px"`
	Owner        string `json:"owner,omitempty"`
}

// Rex1Theme is the theme frame, sent after the first resize when the
// colors differ from built-ins and on set_theme.
type Rex1Theme struct {
	Type       string   `json:"type"`
	Foreground string   `json:"foreground"`
	Background string   `json:"background"`
	Cursor     string   `json:"cursor"`
	Palette    []string `json:"palette"`
	Scheme     string   `json:"scheme"`
}

// Rex1ChildExited is the child exit frame.
type Rex1ChildExited struct {
	Type     string `json:"type"`
	ExitCode int    `json:"exit_code"`
}

// EncodeRex1 frames a value as an APC control message.
func EncodeRex1(nonce uint64, v any) ([]byte, error) {
	body, err := MarshalJSONBytes(v)
	if err != nil {
		return nil, err
	}
	frame := apcStart + "rex1;" + strconv.FormatUint(nonce, 10) + ";"
	return append([]byte(frame), append(body, []byte(apcEnd)...)...), nil
}

// Rex1Message is a parsed rex1 frame from the stream.
type Rex1Message struct {
	Nonce uint64
	Type  string
	Body  []byte // raw JSON
}

// DecodeRex1 extracts a rex1 APC frame from b, returning ok=false when b
// does not begin with one. Any bytes after the frame's ST are returned in
// rest.
func DecodeRex1(b []byte) (msg Rex1Message, rest []byte, ok bool) {
	prefix := apcStart + "rex1;"
	if len(b) < len(prefix)+len(apcEnd) || string(b[:len(prefix)]) != prefix {
		return msg, nil, false
	}
	// Find the terminator.
	for i := len(prefix); i+len(apcEnd) <= len(b); i++ {
		if b[i] == 0x1b && b[i+1] == '\\' {
			head := string(b[len(prefix):i])
			semi := -1
			for j := 0; j < len(head); j++ {
				if head[j] == ';' {
					semi = j
					break
				}
			}
			if semi < 0 {
				return msg, nil, false
			}
			nonce, err := strconv.ParseUint(head[:semi], 10, 64)
			if err != nil {
				return msg, nil, false
			}
			msg.Nonce = nonce
			msg.Body = b[len(prefix)+semi+1 : i]
			// Peek the type out of the body without a full parse.
			var probe struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(msg.Body, &probe); err == nil {
				msg.Type = probe.Type
			}
			return msg, b[i+2:], true
		}
	}
	return msg, nil, false
}
