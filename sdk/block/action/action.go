// Package action defines typed keymap action descriptors for custom blocks.
package action

import "encoding/json"

// Spec describes an action exposed by a block method.
type Spec struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Category    string          `json:"category,omitempty"`
	Keywords    string          `json:"keywords,omitempty"`
	ArgsSchema  json.RawMessage `json:"args_schema,omitempty"`
}
