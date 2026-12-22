package protocol

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
)

// TerminalSize describes terminal dimensions in character cells and pixels.
type TerminalSize struct {
	Columns      uint16 `json:"columns"`
	Rows         uint16 `json:"rows"`
	CellWidthPX  uint16 `json:"cell_width_px,omitempty"`
	CellHeightPX uint16 `json:"cell_height_px,omitempty"`
}

// TerminalOpen opens a terminal-mode VT output stream for a block.
type TerminalOpen struct {
	BlockID string       `json:"block_id"`
	Size    TerminalSize `json:"size"`
}

// TerminalResult reports the outcome of a terminal stream or operation.
type TerminalResult struct {
	BlockID string `json:"block_id"`
	OK      bool   `json:"ok"`
	Error   *Error `json:"error,omitempty"`
}

// TerminalFrame carries base64-encoded VT bytes for a block.
type terminalFrameWire struct {
	BlockID string `json:"block_id"`
	Data    string `json:"data"`
}

// TerminalFrameReader reads VT bytes decoded from a terminal_frame envelope body.
type TerminalFrameReader struct {
	BlockID string
	buf     *bytes.Reader
}

// NewTerminalFrameReader parses raw JSON from a terminal_frame envelope.
func NewTerminalFrameReader(raw json.RawMessage) (*TerminalFrameReader, error) {
	var f terminalFrameWire
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	b, err := base64.StdEncoding.DecodeString(f.Data)
	if err != nil {
		return nil, err
	}
	return &TerminalFrameReader{
		BlockID: f.BlockID,
		buf:     bytes.NewReader(b),
	}, nil
}

// Read implements io.Reader over the decoded VT frame bytes.
func (r *TerminalFrameReader) Read(p []byte) (int, error) {
	if r == nil || r.buf == nil {
		return 0, io.EOF
	}
	return r.buf.Read(p)
}
