// Package tunnel implements the com.superlogical.tunnel block creator.
// Full TCP/Unix-socket relay forwarding lands in M4; M2 registers exact
// creator metadata and schemas and responds to info.
package tunnel

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
)

type Creator struct{}

func NewCreator() *Creator { return &Creator{} }

func (c *Creator) Name() string        { return brand.CreatorTunnel }
func (c *Creator) Title() string       { return "Tunnel" }
func (c *Creator) Description() string { return "Forwards TCP ports and Unix sockets between the server and a client." }

func (c *Creator) Flavors() []server.FlavorInfo {
	return []server.FlavorInfo{
		{Name: "dial", Flavor: brand.FlavorTunnelDial, Title: "Dial", Description: "Connects to a TCP host:port or Unix socket on the server side."},
		{Name: "listen", Flavor: brand.FlavorTunnelListen, Title: "Listen", Description: "Listens on a TCP address or Unix socket on the server side."},
	}
}

func (c *Creator) API() server.CreatorAPI {
	api := server.CreatorAPI{Events: map[string]json.RawMessage{}}
	cr, ok := schema.CreatorByName(brand.CreatorTunnel)
	if !ok {
		return api
	}
	var parsed struct {
		Events  map[string]json.RawMessage `json:"events"`
		Methods map[string]struct {
			Description  string          `json:"description"`
			InputSchema  json.RawMessage `json:"input_schema"`
			OutputSchema json.RawMessage `json:"output_schema"`
		} `json:"methods"`
	}
	if err := json.Unmarshal(cr.API, &parsed); err != nil {
		return api
	}
	for k, v := range parsed.Events {
		api.Events[k] = v
	}
	for name, m := range parsed.Methods {
		api.Methods = append(api.Methods, server.CreatorMethod{
			Name: name, Description: m.Description, Invoke: brand.CreatorTunnel + "." + name,
			ArgsSchema: m.InputSchema, OutSchema: m.OutputSchema,
		})
	}
	return api
}

func (c *Creator) Create(flavor string, options json.RawMessage) (server.BlockImpl, error) {
	short := "dial"
	switch flavor {
	case brand.FlavorTunnelDial:
		short = "dial"
	case brand.FlavorTunnelListen:
		short = "listen"
	default:
		return nil, server.ErrNotFound("unknown flavor: " + flavor)
	}
	var opts map[string]any
	if len(options) > 0 {
		_ = json.Unmarshal(options, &opts)
	}
	return &block{flavor: short, opts: opts}, nil
}

type block struct {
	flavor string
	opts   map[string]any
	emit   func(name string, payload any)
}

func (b *block) Start(ctx context.Context, blockID string) error { return nil }
func (b *block) Close(reason string) error                       { return nil }
func (b *block) SetEmitter(emit func(name string, payload any))  { b.emit = emit }
func (b *block) SetExited(fn func(exitCode int, err string))     {}
func (b *block) DataRef(id string) (server.DataProvider, bool)   { return nil, false }

func (b *block) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	if name != "info" {
		return nil, server.ErrNotFound("unknown method: " + name)
	}
	out := map[string]any{
		"flavor":      b.flavor,
		"connections": 0,
	}
	if b.opts != nil {
		if b.flavor == "listen" {
			if addr, ok := b.opts["address"].(string); ok {
				if port, ok := b.opts["port"].(float64); ok && port > 0 {
					out["address"] = fmt.Sprintf("%s:%d", addr, int(port))
				} else {
					out["address"] = addr
				}
			}
			if ct, ok := b.opts["client_target"].(string); ok && ct != "" {
				out["client_target"] = ct
			}
		} else {
			if target, ok := b.opts["target"].(string); ok && target != "" {
				out["target"] = target
			}
			if ca, ok := b.opts["client_address"].(string); ok && ca != "" {
				out["client_address"] = ca
			}
		}
	}
	return out, nil
}
