// Package blockplugin implements Portal's out-of-process block plugin
// protocol: newline-delimited JSON over the plugin's stdin/stdout, optional
// server-side libghostty-vt terminal replica with rex.data.terminal.v1
// streaming, crash handling (availability: plugin_crashed + plugins_changed),
// and lifecycle management driven by init.lua rex.plugin declarations.
package blockplugin

import (
	"encoding/json"

	"github.com/rvabraham/portal/internal/server"
)

// FlavorDecl describes a block flavor advertised by a plugin in its register message.
type FlavorDecl struct {
	Name          string             `json:"name"`
	Flavor        string             `json:"flavor"`
	Title         string             `json:"title,omitempty"`
	Description   string             `json:"description,omitempty"`
	OptionsSchema json.RawMessage    `json:"options_schema,omitempty"`
	UI            []string           `json:"ui,omitempty"`
	Drag          bool               `json:"drag,omitempty"`
	Drop          []string           `json:"drop,omitempty"`
	Open          []server.OpenClaim `json:"open,omitempty"`
}

// MethodDecl describes a method advertised by a plugin in its register message.
type MethodDecl struct {
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema,omitempty"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
}

// HostMsg is sent from the server to the plugin on stdin (one JSON object per line).
type HostMsg struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"` // "create_block", "call", "event", "close_block"
	BlockID string          `json:"block_id,omitempty"`
	Flavor  string          `json:"flavor,omitempty"`
	Options json.RawMessage `json:"options,omitempty"`
	Method  string          `json:"method,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
	Event   string          `json:"event,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Reason  string          `json:"reason,omitempty"`
}

// PluginMsg is received from the plugin on stdout (one JSON object per line).
type PluginMsg struct {
	ID      string                     `json:"id,omitempty"`
	Type    string                     `json:"type"` // "register", "reply", "emit_event", "log", "terminal_output"
	Creator string                     `json:"creator,omitempty"`
	Title   string                     `json:"title,omitempty"`
	Desc    string                     `json:"description,omitempty"`
	Version string                     `json:"version,omitempty"`
	Flavors []FlavorDecl               `json:"flavors,omitempty"`
	Methods []MethodDecl               `json:"methods,omitempty"`
	Events  map[string]json.RawMessage `json:"events,omitempty"`

	// reply fields
	OK        bool            `json:"ok,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	ErrorCode string          `json:"error_code,omitempty"`

	// emit_event / terminal_output fields
	BlockID string `json:"block_id,omitempty"`
	Event   string `json:"event,omitempty"`
	Payload any    `json:"payload,omitempty"`
	Data    string `json:"data,omitempty"` // raw UTF-8/VT bytes for terminal_output

	// log fields
	Level   string `json:"level,omitempty"`
	Message string `json:"message,omitempty"`
}
