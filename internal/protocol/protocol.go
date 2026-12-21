// Package protocol defines the Portal wire protocol: the control channel
// envelopes (rex.control.v1) and the data channel frames
// (rex.data.terminal.v1 and rex.data.bytes.v1).
//
// The wire format is byte-compatible with the captured reference server.
// JSON structs in this package marshal with fields in declaration order so
// the bytes on the wire match the reference exactly.
package protocol

// WebSocket close codes used by both channels.
const (
	CloseProtocolError  = 1002 // wrong subprotocol, non-hello first message, bad request id
	CloseDataTypeError   = 1003 // binary message on the control channel
	CloseInvalidPayload = 1007 // non-UTF-8 text
	ClosePolicyViolation = 1008 // revision mismatch, event backlog, data handshake rejected
	CloseGoingAway       = 1001 // keepalive timeout
	CloseNormal          = 1000 // data transfer complete
)

// Close reasons, byte-exact with the reference.
const (
	ReasonProtocolError         = "protocol error"
	ReasonNoCommonRevision      = "no common API revision: server speaks %d to %d, client needs %d to %d; update the server"
	ReasonEventBacklogExceeded  = "event backlog exceeded"
	ReasonKeepaliveTimeout      = "keepalive timeout"
	ReasonDataHandshakeRejected = "data handshake rejected"
	ReasonDataProviderUnavailable = "data provider unavailable"
)

// Server limits, verified against the reference.
const (
	MaxMessageBytes    = 1 << 20 // 1 MiB control messages (welcome.limits.max_message_bytes)
	EventBacklogBytes  = 8 << 20 // 8 MiB outbound event queue cap per connection
	TicketLifetimeMS   = 60000   // data ticket lifetime
	ResumeRingBytes    = 8 << 20 // 8 MiB output ring per terminal
	RetentionMS        = 60000   // WELCOME retention field
	MaxSessions        = 64
	MaxWindowsPerSess  = 64
	MaxPanesPerWindow  = 64
	MaxBlocks          = 1024
	MaxUndoEntries     = 32
	MaxUndoHoldSecs    = 600
	HelloTimeout       = 5 // seconds to receive the hello
	PingEvery          = 120
	PingWait           = 60
	PingMaxMisses      = 3
	ReconnectHoldSecs  = 60
	IdempotencyHoldSecs = 300
	MaxStreamMessage   = 65536 // per data stream message (1..65536 bytes)
	ScrollbackBytes    = 64 << 20 // 64 MiB per terminal
)

// Control paths.
const (
	ControlPath = "/api/control"
	DataPath    = "/api/data"
	HelpPath    = "/api/help"
	LLMSTxtPath = "/llms.txt"
	LLMSHTMLPath = "/llms.html"
)

// ServerFeatures is the exact feature list the server advertises in its
// welcome: reference parity is ["device_policy"].
func ServerFeatures() []string { return []string{"device_policy"} }
