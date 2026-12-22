package protocol

import "encoding/json"

// EnvPipes is the environment variable naming the host/plugin pipe FD pair ("rfd,wfd").
const EnvPipes = "REX_PLUGIN_PIPES"

// EnvBlock names the current block ID inside block contexts.
const EnvBlock = "REX_BLOCK"

// EnvPackageHost names the package host endpoint when applicable.
const EnvPackageHost = "REX_PACKAGE_HOST"

// Message type identifiers carried in Envelope.Type.
const (
	TypeHello          = "hello"
	TypeWelcome        = "welcome"
	TypeBye            = "bye"
	TypeAck            = "ack"
	TypePing           = "ping"
	TypeReply          = "reply"
	TypeCancel         = "cancel"
	TypeShutdown       = "shutdown"
	TypeStopping       = "stopping"
	TypeUnknown        = "unknown"
	TypeBlockCreate    = "block_create"
	TypeBlockRestore   = "block_restore"
	TypeBlockSnapshot  = "block_snapshot"
	TypeBlockClose     = "block_close"
	TypeBlockCall      = "block_call"
	TypeBlockAction    = "block_action"
	TypeBlockEvent     = "block_event"
	TypeBlockFault     = "block_fault"
	TypeDataOpen       = "data_open"
	TypeDataChunk      = "data_chunk"
	TypeDataInputEnd   = "data_input_end"
	TypeDataOutputEnd  = "data_output_end"
	TypeDataStopInput  = "data_stop_input"
	TypeDataCancel     = "data_cancel"
	TypeDataClosed     = "data_closed"
	TypeTerminalOpen   = "terminal_open"
	TypeTerminalFrame  = "terminal_frame"
	TypeTerminalResult = "terminal_result"
	TypeTerminalSize   = "terminal_size"
	TypeHostIssueTick  = "host_issue_ticket"
	TypeNetAccept      = "net_accept"
	TypeNetDial        = "net_dial"
	TypeNetState       = "net_state"
	TypeNetStatus      = "net_status"
	TypeNetWhoIs       = "net_who_is"
)

// Envelope is the top-level framed message carried on the plugin pipe pair.
type Envelope struct {
	Type   string          `json:"type"`
	Header RequestHeader   `json:"header,omitempty"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// RequestHeader correlates requests, replies, and cancellations.
type RequestHeader struct {
	ID      uint64 `json:"id,omitempty"`
	ReplyTo uint64 `json:"reply_to,omitempty"`
	Stream  uint64 `json:"stream,omitempty"`
	BlockID string `json:"block_id,omitempty"`
}

// OpenClaim advertises media types a flavor handles via session.open_items.
type OpenClaim struct {
	Types []string `json:"types"`
	Rank  string   `json:"rank,omitempty"`
	Many  bool     `json:"many,omitempty"`
}

// Flavor describes a block flavor exported by a plugin creator.
type Flavor struct {
	Name          string          `json:"name"`
	Flavor        string          `json:"flavor"`
	Title         string          `json:"title,omitempty"`
	Description   string          `json:"description,omitempty"`
	OptionsSchema json.RawMessage `json:"options_schema,omitempty"`
	UI            []string        `json:"ui,omitempty"`
	Drag          bool            `json:"drag,omitempty"`
	Drop          []string        `json:"drop,omitempty"`
	Open          []OpenClaim     `json:"open,omitempty"`
}

// MethodDesc describes one block RPC method exported by a creator.
type MethodDesc struct {
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema,omitempty"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
}

// Creator describes one block creator exported during the Hello handshake.
type Creator struct {
	Name        string                     `json:"name"`
	Title       string                     `json:"title,omitempty"`
	Description string                     `json:"description,omitempty"`
	Flavors     []Flavor                   `json:"flavors,omitempty"`
	Methods     []MethodDesc               `json:"methods,omitempty"`
	Events      map[string]json.RawMessage `json:"events,omitempty"`
}
