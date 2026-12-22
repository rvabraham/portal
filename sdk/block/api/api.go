// Package api provides helpers for describing custom block RPC methods.
package api

import (
	"encoding/json"

	"github.com/rvabraham/portal/sdk/blockplugin/protocol"
)

// Method builds a protocol.MethodDesc with optional JSON schemas.
func Method(name, description string, inputSchema, outputSchema json.RawMessage) protocol.MethodDesc {
	return protocol.MethodDesc{
		Name:         name,
		Description:  description,
		InputSchema:  inputSchema,
		OutputSchema: outputSchema,
	}
}
