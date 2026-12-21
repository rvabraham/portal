// Package ids generates the prefixed UUIDv7 identifiers used across the
// server: session:, window:, block:, client:, split:, layer:, host:.
package ids

import (
	"fmt"

	"github.com/google/uuid"
)

// New returns a fresh prefixed UUIDv7 identifier, such as "block:0198…".
func New(prefix string) string {
	return prefix + ":" + uuid.NewString()
}

// Short returns the last six hexadecimal digits of an ID's UUID part,
// the "short ID" used by the CLI and target completion.
func Short(id string) string {
	// IDs are "<kind>:<uuid>"; tolerate a bare UUID too.
	for i := len(id) - 1; i >= 0; i-- {
		if id[i] == ':' {
			id = id[i+1:]
			break
		}
	}
	if len(id) > 6 {
		return id[len(id)-6:]
	}
	return id
}

// Kind returns the prefix of a well-formed ID ("session" for
// "session:<uuid>") and ok=false when the value is not a prefixed ID.
func Kind(id string) (string, bool) {
	for i := 0; i < len(id); i++ {
		if id[i] == ':' {
			if i == 0 {
				return "", false
			}
			return id[:i], true
		}
	}
	return "", false
}

// AutoWindowLabel builds the default label for a window, such as
// "Window 76aee1e3" (the last six of the window UUID).
func AutoWindowLabel(windowID string) string {
	return fmt.Sprintf("Window %s", Short(windowID))
}
