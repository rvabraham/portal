// Package input defines keyboard and pointer input payloads for terminal-mode blocks.
package input

// KeyEvent represents a logical or raw key press delivered to a block.
type KeyEvent struct {
	Key  string `json:"key,omitempty"`
	Data string `json:"data,omitempty"`
	Text string `json:"text,omitempty"`
}
