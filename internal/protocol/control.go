package protocol

import (
	"encoding/json"
	"strings"
)

// MarshalJSONBytes marshals v with struct fields in declaration order and
// without HTML escaping, matching the reference server's JSON layer.
// Map values are not allowed on the wire path; use ordered structs.
func MarshalJSONBytes(v any) ([]byte, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	s := b.String()
	return []byte(strings.TrimSuffix(s, "\n")), nil
}

// ---- Client identity ----

// ClientHello is the `client` object of the hello message. Field order is
// wire-visible: kind, platform, name, version, label.
type ClientHello struct {
	Kind     string `json:"kind,omitempty"`
	Platform string `json:"platform,omitempty"`
	Name     string `json:"name,omitempty"`
	Version  string `json:"version,omitempty"`
	Label    string `json:"label,omitempty"`
}

// Hello is the first message on a control connection.
type Hello struct {
	Type           string      `json:"type"`
	Client         ClientHello `json:"client"`
	APIRevision    *int        `json:"api_revision,omitempty"`
	APIMinRevision *int        `json:"api_min_revision,omitempty"`
	ReconnectToken string      `json:"reconnect_token,omitempty"`
	Features       []string    `json:"features,omitempty"`
}

// WelcomeClient is the `client` object of the welcome message.
type WelcomeClient struct {
	ID             string `json:"id"`
	ReconnectToken string `json:"reconnect_token"`
	Resumed        bool   `json:"resumed,omitempty"`
}

// WelcomeLimits advertises the control message limit.
type WelcomeLimits struct {
	MaxMessageBytes int `json:"max_message_bytes"`
}

// Welcome is the server's reply to a hello.
type Welcome struct {
	Type              string         `json:"type"`
	Protocol          string         `json:"protocol"`
	Limits            WelcomeLimits  `json:"limits"`
	Client            WelcomeClient  `json:"client"`
	Features          []string       `json:"features"`
	APIRevision       *int           `json:"api_revision,omitempty"`
	APIServerRevision int            `json:"api_server_revision"`
}

// Request is a client->server method call.
type Request struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Method  string          `json:"method"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// ResponseError is the error object of a response.
type ResponseError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

// Response is a server->client reply to a request. Exactly one of
// Payload and Error is set.
type Response struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Seq     uint64          `json:"seq"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *ResponseError  `json:"error,omitempty"`
}

// Event is a server->client event notification.
type Event struct {
	Type    string          `json:"type"`
	Seq     uint64          `json:"seq"`
	Payload json.RawMessage `json:"payload"`
}

// Ack is a client->server event acknowledgement.
type Ack struct {
	Type string `json:"type"`
	Seq  uint64 `json:"seq"`
}

// Envelope kinds.
const (
	TypeHello    = "hello"
	TypeWelcome  = "welcome"
	TypeRequest  = "request"
	TypeResponse = "response"
	TypeEvent    = "event"
	TypeAck      = "ack"
)

// ---- Event payload shapes (ordered per the wire traces) ----

// SessionCreated is the control-level session_created payload.
type SessionCreated struct {
	Type    string `json:"type"`
	Session struct {
		SessionID string `json:"session_id"`
		Label    string `json:"label"`
	} `json:"session"`
}

// SessionDestroyed is the control-level session_destroyed payload.
type SessionDestroyed struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
}

// ClientJoinedPayload is the client_joined payload.
type ClientJoinedPayload struct {
	Type   string       `json:"type"`
	Client ClientRecord `json:"client"`
}

// ClientLeftPayload is the client_left payload.
type ClientLeftPayload struct {
	Type     string       `json:"type"`
	ClientID string       `json:"client_id"`
}

// ClientChangedPayload is the client_changed payload.
type ClientChangedPayload struct {
	Type   string       `json:"type"`
	Client ClientRecord `json:"client"`
}

// ClientRecord is one entry of client.list and the client events.
type ClientRecord struct {
	ClientID        string      `json:"client_id"`
	Info            *ClientInfo `json:"info,omitempty"`
	Principal       Principal   `json:"principal"`
	ConnectedAt     string      `json:"connected_at"`
	ConnectionState string      `json:"connection_state"`
	SessionIDs      []string    `json:"session_ids,omitempty"`
}

// ClientInfo is what a client says about itself.
type ClientInfo struct {
	Kind     string `json:"kind,omitempty"`
	Platform string `json:"platform,omitempty"`
	Name     string `json:"name,omitempty"`
	Version  string `json:"version,omitempty"`
	Label    string `json:"label,omitempty"`
}

// Principal is how the server identified a connection.
type Principal struct {
	Kind        string   `json:"kind"`
	Transport   string   `json:"transport"`
	Display     string   `json:"display"`
	RemoteAddr  string   `json:"remote_addr,omitempty"`
	UID         *int     `json:"uid,omitempty"`
	GID         *int     `json:"gid,omitempty"`
	PID         *int     `json:"pid,omitempty"`
	SID         string   `json:"sid,omitempty"`
	UserID      string   `json:"user_id,omitempty"`
	LoginName   string   `json:"login_name,omitempty"`
	Node        string   `json:"node,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// SessionEventPayload wraps a session-scoped event.
type SessionEventPayload struct {
	Type      string          `json:"type"`
	SessionID string          `json:"session_id"`
	Event     json.RawMessage `json:"event"`
}

// BlockCreated is the session-level block_created event.
type BlockCreated struct {
	Type        string   `json:"type"`
	BlockID     string   `json:"block_id"`
	CreatorName string   `json:"creator_name"`
	Flavor      string   `json:"flavor"`
	Label       string   `json:"label"`
	WindowID    string   `json:"window_id,omitempty"`
	UI          []string `json:"ui,omitempty"`
	Drop        []string `json:"drop,omitempty"`
}

// BlockClosed is the session-level block_closed event.
type BlockClosed struct {
	Type        string `json:"type"`
	BlockID     string `json:"block_id"`
	CreatorName string `json:"creator_name"`
	Flavor      string `json:"flavor"`
	Label       string `json:"label"`
	WindowID    string `json:"window_id,omitempty"`
	Reason      string `json:"reason"`
}

// BlockOwnerChanged is the session-level block_owner_changed event.
type BlockOwnerChanged struct {
	Type    string  `json:"type"`
	BlockID string  `json:"block_id"`
	Owner   *string `json:"owner"`
	Reason  string  `json:"reason"`
}

// BlockEventPayload wraps a block's own event (terminal title_changed etc).
type BlockEventPayload struct {
	Type        string          `json:"type"`
	BlockID     string          `json:"block_id"`
	CreatorName string          `json:"creator_name"`
	Name        string          `json:"name"`
	Payload     json.RawMessage `json:"payload"`
}

// SessionViewChanged carries the new revision.
type SessionViewChanged struct {
	Type     string `json:"type"`
	Revision uint64 `json:"revision"`
}

// WindowCreated is the session-level window_created event.
type WindowCreated struct {
	Type      string `json:"type"`
	WindowID  string `json:"window_id"`
	Label     string `json:"label"`
	SessionID string `json:"session_id,omitempty"`
}

// WindowClosed is the session-level window_closed event.
type WindowClosed struct {
	Type      string `json:"type"`
	WindowID  string `json:"window_id"`
	SessionID string `json:"session_id,omitempty"`
}

// ActiveWindowChanged is the session-level active_window_changed event.
type ActiveWindowChanged struct {
	Type      string  `json:"type"`
	WindowID  *string `json:"window_id"`
	SessionID string  `json:"session_id,omitempty"`
}

// SessionLabelChanged is the session-level session_label_changed event.
type SessionLabelChanged struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
}

// WindowLabelChanged is the session-level window_label_changed event.
type WindowLabelChanged struct {
	Type      string `json:"type"`
	WindowID  string `json:"window_id"`
	Label     string `json:"label"`
}

// ClientConnectedPayload is the session-level client_connected event.
type ClientConnectedPayload struct {
	Type         string    `json:"type"`
	ClientID     string    `json:"client_id"`
	Principal    Principal `json:"principal"`
	ConnectedAt  string    `json:"connected_at"`
}

// ClientDisconnectedPayload is the session-level client_disconnected event.
type ClientDisconnectedPayload struct {
	Type      string    `json:"type"`
	ClientID  string    `json:"client_id"`
	Principal Principal `json:"principal"`
}

// ProcessInfo describes a process in a terminal.
type ProcessInfo struct {
	Pid         int    `json:"pid"`
	UserID      int    `json:"user_id,omitempty"`
	User        string `json:"user,omitempty"`
	Name        string `json:"name"`
	Path        string `json:"path,omitempty"`
	InvokedPath string `json:"invoked_path,omitempty"`
	Argv0       string `json:"argv0,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
}

// OwnerProcess is the pid+name pair used by title/pwd events and methods.
type OwnerProcess struct {
	Pid  int    `json:"pid"`
	Name string `json:"name"`
}
