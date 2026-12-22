package protocol

import "encoding/json"

// Hello is sent by the plugin to initiate the session and advertise its catalog.
type Hello struct {
	Version  int             `json:"version"`
	Name     string          `json:"name"`
	PluginV  string          `json:"plugin_version,omitempty"`
	Creators []Creator       `json:"creators,omitempty"`
	Settings json.RawMessage `json:"settings,omitempty"`
}

// Welcome is sent by the host in response to Hello.
type Welcome struct {
	Version    int             `json:"version"`
	HostID     string          `json:"host_id,omitempty"`
	InstanceID string          `json:"instance_id,omitempty"`
	Settings   json.RawMessage `json:"settings,omitempty"`
}

// Bye announces an orderly disconnect.
type Bye struct {
	Reason string `json:"reason,omitempty"`
}

// Ack acknowledges a non-RPC notification or lifecycle transition.
type Ack struct {
	ID uint64 `json:"id,omitempty"`
}

// Ping checks liveness of the peer.
type Ping struct {
	Nonce uint64 `json:"nonce,omitempty"`
}

// Reply carries the result or error of a prior request.
type Reply struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// CancelCause classifies why a request or operation was canceled.
type CancelCause string

const (
	CancelCaller   CancelCause = "caller"
	CancelTimeout  CancelCause = "timeout"
	CancelShutdown CancelCause = "shutdown"
)

// Cancel requests cancellation of an in-flight request ID.
type Cancel struct {
	TargetID uint64      `json:"target_id"`
	Cause    CancelCause `json:"cause,omitempty"`
	Message  string      `json:"message,omitempty"`
}

// Shutdown asks the plugin to drain and exit cleanly.
type Shutdown struct {
	Reason     string `json:"reason,omitempty"`
	DeadlineMS int64  `json:"deadline_ms,omitempty"`
}

// Stopping notifies the host that the plugin is shutting down.
type Stopping struct {
	Reason string `json:"reason,omitempty"`
}

// Unknown represents an unrecognized message type received over the wire.
type Unknown struct {
	OriginalType string          `json:"original_type"`
	Payload      json.RawMessage `json:"payload,omitempty"`
}

// BlockCreate requests creation of a new block instance.
type BlockCreate struct {
	BlockID string          `json:"block_id"`
	Creator string          `json:"creator,omitempty"`
	Flavor  string          `json:"flavor"`
	Options json.RawMessage `json:"options,omitempty"`
}

// BlockRestore restores a block from a previously captured snapshot.
type BlockRestore struct {
	BlockID  string          `json:"block_id"`
	Creator  string          `json:"creator,omitempty"`
	Flavor   string          `json:"flavor"`
	Snapshot json.RawMessage `json:"snapshot,omitempty"`
}

// BlockSnapshot requests a serializable snapshot of block state.
type BlockSnapshot struct {
	BlockID string `json:"block_id"`
}

// BlockClose closes a block instance.
type BlockClose struct {
	BlockID string `json:"block_id"`
	Reason  string `json:"reason,omitempty"`
}

// BlockCall invokes a named RPC method on a block instance.
type BlockCall struct {
	BlockID string          `json:"block_id"`
	Method  string          `json:"method"`
	Args    json.RawMessage `json:"args,omitempty"`
}

// BlockAction delivers a UI/keymap action to a block instance.
type BlockAction struct {
	BlockID string          `json:"block_id"`
	Action  string          `json:"action"`
	Args    json.RawMessage `json:"args,omitempty"`
}

// BlockEvent emits a block event from plugin to host (or delivers host event to block).
type BlockEvent struct {
	BlockID string          `json:"block_id"`
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// BlockFault reports an unrecoverable block-level fault to the host.
type BlockFault struct {
	BlockID  string `json:"block_id"`
	ExitCode int    `json:"exit_code,omitempty"`
	Message  string `json:"message,omitempty"`
}

// HostIssueTicket requests a single-use data stream ticket from the host.
type HostIssueTicket struct {
	SessionID   string `json:"session_id,omitempty"`
	BlockID     string `json:"block_id"`
	DataRefID   string `json:"data_ref_id"`
	Subprotocol string `json:"subprotocol"`
}
