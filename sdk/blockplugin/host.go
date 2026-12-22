package blockplugin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"sync"
	"sync/atomic"

	"github.com/rvabraham/portal/sdk/blockplugin/protocol"
)

// Host provides plugin blocks with outbound communication back to the server.
type Host struct {
	w        *protocol.Writer
	blockID  string
	hostID   string
	instID   string
	settings json.RawMessage

	nextID atomic.Uint64
	mu     sync.Mutex
	wait   map[uint64]chan protocol.Envelope
}

func newHost(w *protocol.Writer, blockID string) *Host {
	return &Host{
		w:       w,
		blockID: blockID,
		wait:    map[uint64]chan protocol.Envelope{},
	}
}

func (h *Host) cloneForBlock(blockID string) *Host {
	return &Host{
		w:        h.w,
		blockID:  blockID,
		hostID:   h.hostID,
		instID:   h.instID,
		settings: h.settings,
		wait:     h.wait,
	}
}

// BlockID returns the block ID associated with this Host handle.
func (h *Host) BlockID() string { return h.blockID }

// HostID returns the server's host_id received during Welcome.
func (h *Host) HostID() string { return h.hostID }

// Settings returns the raw JSON settings supplied for this plugin in init.lua.
func (h *Host) Settings() json.RawMessage { return h.settings }

// Terminal returns a Terminal writer bound to this block.
func (h *Host) Terminal() *Terminal {
	return &Terminal{host: h, blockID: h.blockID}
}

// Emit sends a block_event notification to the server.
func (h *Host) Emit(event string, payload any) error {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	return h.w.WriteMessage(protocol.RequestHeader{BlockID: h.blockID}, protocol.TypeBlockEvent, protocol.BlockEvent{
		BlockID: h.blockID,
		Event:   event,
		Payload: raw,
	})
}

// WriteTerminal writes raw VT/ANSI output bytes for a terminal-mode block.
func (h *Host) WriteTerminal(data []byte) error {
	return h.w.WriteMessage(protocol.RequestHeader{BlockID: h.blockID}, protocol.TypeTerminalFrame, map[string]any{
		"block_id": h.blockID,
		"data":     base64.StdEncoding.EncodeToString(data),
	})
}

// Fault notifies the server of an unrecoverable block fault.
func (h *Host) Fault(exitCode int, message string) error {
	return h.w.WriteMessage(protocol.RequestHeader{BlockID: h.blockID}, protocol.TypeBlockFault, protocol.BlockFault{
		BlockID:  h.blockID,
		ExitCode: exitCode,
		Message:  message,
	})
}

// IssueTicket asks the host to issue a single-use data stream ticket.
func (h *Host) IssueTicket(ctx context.Context, dataRefID, subprotocol string) (Ticket, error) {
	id := h.nextID.Add(1)
	ch := make(chan protocol.Envelope, 1)
	h.mu.Lock()
	h.wait[id] = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.wait, id)
		h.mu.Unlock()
	}()
	if err := h.w.WriteMessage(protocol.RequestHeader{ID: id, BlockID: h.blockID}, protocol.TypeHostIssueTick, protocol.HostIssueTicket{
		BlockID:     h.blockID,
		DataRefID:   dataRefID,
		Subprotocol: subprotocol,
	}); err != nil {
		return Ticket{}, err
	}
	select {
	case <-ctx.Done():
		return Ticket{}, ctx.Err()
	case env, ok := <-ch:
		if !ok {
			return Ticket{}, context.Canceled
		}
		var rep protocol.Reply
		if err := json.Unmarshal(env.Body, &rep); err != nil {
			return Ticket{}, err
		}
		if rep.Error != nil {
			return Ticket{}, rep.Error
		}
		var tk Ticket
		if err := json.Unmarshal(rep.Result, &tk); err != nil {
			return Ticket{}, err
		}
		return tk, nil
	}
}
