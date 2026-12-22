package blockplugin

import "fmt"

// Terminal writes VT/ANSI frames and handles terminal metadata for a block.
type Terminal struct {
	host    *Host
	blockID string
}

// Write implements io.Writer by shipping VT bytes to the server replica.
func (t *Terminal) Write(p []byte) (int, error) {
	if err := t.host.WriteTerminal(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Clear clears the terminal viewport and homes the cursor.
func (t *Terminal) Clear() error {
	_, err := t.Write([]byte("\x1b[2J\x1b[H"))
	return err
}

// Printf writes formatted text to the terminal stream.
func (t *Terminal) Printf(format string, args ...any) error {
	_, err := t.Write([]byte(fmt.Sprintf(format, args...)))
	return err
}
