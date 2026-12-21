package server

import (
	"context"
	"io"
	"time"

	"github.com/coder/websocket"

	"github.com/rvabraham/portal/internal/brand"
)

// BytesStream represents a bidirectional rex.data.bytes.v1 WebSocket stream.
// An empty (0-byte) binary message marks end-of-input for that direction.
type BytesStream interface {
	ReadChunk() (data []byte, eof bool, err error)
	WriteChunk(data []byte) error
	WriteEOF() error
	CloseNormal() error
}

// BytesDataProvider is implemented by DataProviders serving rex.data.bytes.v1.
type BytesDataProvider interface {
	ServeBytes(ctx context.Context, stream BytesStream) error
}

type wsBytesStream struct {
	ws  *websocket.Conn
	ctx context.Context
}

func (s *wsBytesStream) ReadChunk() ([]byte, bool, error) {
	_, data, err := s.ws.Read(s.ctx)
	if err != nil {
		if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			return nil, true, nil
		}
		return nil, false, err
	}
	if len(data) == 0 {
		return nil, true, nil
	}
	return data, false, nil
}

func (s *wsBytesStream) WriteChunk(data []byte) error {
	const maxChunk = 65536
	for len(data) > 0 {
		n := len(data)
		if n > maxChunk {
			n = maxChunk
		}
		wctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		err := s.ws.Write(wctx, websocket.MessageBinary, data[:n])
		cancel()
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func (s *wsBytesStream) WriteEOF() error {
	wctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	return s.ws.Write(wctx, websocket.MessageBinary, []byte{})
}

func (s *wsBytesStream) CloseNormal() error {
	return s.ws.Close(websocket.StatusNormalClosure, "")
}

// ReadAllBytes reads chunks from a BytesStream until the empty EOF marker.
// Returns io.ErrUnexpectedEOF if the peer disconnects before sending the marker.
func ReadAllBytes(s BytesStream, w io.Writer) (int64, error) {
	var total int64
	for {
		chunk, eof, err := s.ReadChunk()
		if err != nil {
			return total, io.ErrUnexpectedEOF
		}
		if eof {
			return total, nil
		}
		n, werr := w.Write(chunk)
		total += int64(n)
		if werr != nil {
			return total, werr
		}
	}
}

func isBytesSubprotocol(sub string) bool {
	return sub == brand.SubprotocolBytes
}

func isAudioSubprotocol(sub string) bool {
	switch sub {
	case brand.SubprotocolAudioMicPCM16k, brand.SubprotocolAudioSpeakerPCM24k, brand.SubprotocolAudioSpeakerPCM48kStereo,
		brand.SubprotocolAudioPCM16k, brand.SubprotocolAudioPCM24k, brand.SubprotocolAudioPCM48kStereo:
		return true
	}
	return false
}

// AudioDataProvider is implemented by DataProviders serving rex.data.audio.* PCM streams.
type AudioDataProvider interface {
	ServeAudio(ctx context.Context, subprotocol string, clientID string, stream BytesStream) error
}
