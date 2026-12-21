// Package tailscale implements Portal's Tailscale helper architecture,
// oracle-compatible server.tailscale.* status/control types, and the
// rex.tailnet.tcp.v1 helper/dialer protocol.
//
// This package is pure Go (CGO_ENABLED=0) so cmd/portal-net-tailscale compiles
// with zero cgo dependencies on Linux and macOS.
package tailscale

// HTTPSStatus reports the tailnet HTTPS listener readiness.
type HTTPSStatus struct {
	State string `json:"state"` // "pending" | "available"
	URL   string `json:"url,omitempty"`
}

// Account reports the Tailscale account signed into the node.
type Account struct {
	LoginName string `json:"login_name"`
}

// Status matches the oracle server.tailscale.* output schema.
type Status struct {
	Error               string       `json:"error,omitempty"`
	State               string       `json:"state"` // "disabled"|"starting"|"needs_login"|"needs_machine_approval"|"running"
	DNSName             string       `json:"dns_name,omitempty"`
	AuthURL             string       `json:"auth_url,omitempty"`
	Account             *Account     `json:"account,omitempty"`
	TailnetName         string       `json:"tailnet_name,omitempty"`
	AllowTailnetMembers bool         `json:"allow_tailnet_members"`
	Tags                []string     `json:"tags,omitempty"`
	HTTPS               *HTTPSStatus `json:"https,omitempty"`
	ControlURL          string       `json:"control_url,omitempty"`
	Outbound            bool         `json:"outbound,omitempty"`
}

// EnableRequest matches server.tailscale.enable input schema.
type EnableRequest struct {
	Hostname            string   `json:"hostname,omitempty"`
	AllowTailnetMembers bool     `json:"allow_tailnet_members"`
	AuthKey             string   `json:"auth_key,omitempty"`
	AdvertiseTags       []string `json:"advertise_tags,omitempty"`
	ControlURL          string   `json:"control_url,omitempty"`
	Outbound            bool     `json:"outbound,omitempty"`
}

// RenameRequest matches server.tailscale.rename input schema.
type RenameRequest struct {
	Hostname string `json:"hostname"`
}

// StatusResponse wraps Status as {"tailscale": ...}.
type StatusResponse struct {
	Tailscale Status `json:"tailscale"`
}
