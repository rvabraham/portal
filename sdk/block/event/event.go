// Package event defines typed event descriptor helpers for custom blocks.
package event

import "encoding/json"

// EmptyObjectSchema is a minimal JSON Schema matching an empty event object.
var EmptyObjectSchema = json.RawMessage(`{"type":"object","additionalProperties":false}`)

// OpenObjectSchema is a JSON Schema matching any event payload object.
var OpenObjectSchema = json.RawMessage(`{"type":"object"}`)
