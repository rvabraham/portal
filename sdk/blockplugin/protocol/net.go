package protocol

// NetState describes the lifecycle state of a network plugin transport.
type NetState string

const (
	NetStateStarting NetState = "starting"
	NetStateReady    NetState = "ready"
	NetStateStopped  NetState = "stopped"
	NetStateError    NetState = "error"
)

// NetStatus reports current health and address state for a network plugin.
type NetStatus struct {
	Scheme    string   `json:"scheme"`
	State     NetState `json:"state"`
	Addresses []string `json:"addresses,omitempty"`
	Message   string   `json:"message,omitempty"`
}

// NetAccept notifies the host that a network plugin accepted an inbound connection.
type NetAccept struct {
	StreamID uint64 `json:"stream_id"`
	Remote   string `json:"remote,omitempty"`
	Local    string `json:"local,omitempty"`
}

// NetDial asks a network plugin to dial an outbound address.
type NetDial struct {
	StreamID uint64 `json:"stream_id"`
	Address  string `json:"address"`
}

// NetWhoIs queries peer identity metadata for an accepted connection.
type NetWhoIs struct {
	Remote    string `json:"remote"`
	Principal string `json:"principal,omitempty"`
	Display   string `json:"display,omitempty"`
}
