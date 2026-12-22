// Package protocol defines the framed IPC protocol shared by Portal/Rex
// servers and out-of-process block and network plugins over REX_PLUGIN_PIPES.
package protocol

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// ProtocolVersion is the current blockplugin IPC protocol version.
const ProtocolVersion = 1

// MaxFrameSize bounds a single framed message to 16 MiB.
const MaxFrameSize = 16 * 1024 * 1024

// Reader decodes length-prefixed JSON envelopes from an io.Reader.
type Reader struct {
	r  io.Reader
	mu sync.Mutex
}

// NewReader wraps r in a framed protocol Reader.
func NewReader(r io.Reader) *Reader { return &Reader{r: r} }

// ReadEnvelope reads the next framed Envelope from the stream.
func (r *Reader) ReadEnvelope() (Envelope, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var lenBuf [4]byte
	if _, err := io.ReadFull(r.r, lenBuf[:]); err != nil {
		return Envelope{}, err
	}
	n := binary.BigEndian.Uint32(lenBuf[:])
	if n == 0 || n > MaxFrameSize {
		return Envelope{}, &BadMessageError{Message: fmt.Sprintf("invalid frame length %d", n)}
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r.r, payload); err != nil {
		return Envelope{}, err
	}
	var env Envelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return Envelope{}, &BadMessageError{Message: "decode envelope", Err: err}
	}
	if env.Type == "" {
		return Envelope{}, &BadMessageError{Message: "missing message type"}
	}
	return env, nil
}

// Writer encodes length-prefixed JSON envelopes to an io.Writer safely across goroutines.
type Writer struct {
	w  io.Writer
	mu sync.Mutex
}

// NewWriter wraps w in a framed protocol Writer.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// WriteEnvelope frames and writes env.
func (w *Writer) WriteEnvelope(env Envelope) error {
	if env.Type == "" {
		return errors.New("protocol: envelope type is required")
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if len(payload) > MaxFrameSize {
		return fmt.Errorf("protocol: frame size %d exceeds max %d", len(payload), MaxFrameSize)
	}
	frame := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(payload)))
	copy(frame[4:], payload)

	w.mu.Lock()
	defer w.mu.Unlock()
	_, err = w.w.Write(frame)
	return err
}

// WriteMessage marshals body under msgType and writes it as a framed Envelope.
func (w *Writer) WriteMessage(hdr RequestHeader, msgType string, body any) error {
	var raw json.RawMessage
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		raw = b
	}
	return w.WriteEnvelope(Envelope{
		Type:   msgType,
		Header: hdr,
		Body:   raw,
	})
}
