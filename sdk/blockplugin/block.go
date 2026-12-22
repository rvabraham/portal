package blockplugin

import (
	"context"
	"encoding/json"
)

// Block is implemented by each custom block instance created by a plugin.
type Block interface {
	Call(ctx context.Context, method string, args json.RawMessage) (any, error)
	Close(ctx context.Context, reason string) error
}

// EventHandler is an optional interface for blocks that receive host events
// such as keyboard input or resize notifications.
type EventHandler interface {
	OnEvent(ctx context.Context, event string, payload json.RawMessage) error
}

// ActionHandler is an optional interface for blocks that handle keymap actions.
type ActionHandler interface {
	OnAction(ctx context.Context, action string, args json.RawMessage) (any, error)
}

// Snapshotter is an optional interface for blocks that support snapshot/restore.
type Snapshotter interface {
	Snapshot(ctx context.Context) (json.RawMessage, error)
	Restore(ctx context.Context, data json.RawMessage) error
}
