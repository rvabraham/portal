package blockplugin

import "github.com/rvabraham/portal/sdk/blockplugin/protocol"

// Ticket represents a single-use data stream ticket issued by the host.
type Ticket struct {
	Token       string `json:"ticket"`
	ExpiresInMS uint32 `json:"expires_in_ms"`
}

// Data describes an opened multiplexed data stream inside a plugin.
type Data struct {
	Header protocol.DataStreamHeader
}
