// Package blockplugin is the public Go SDK for building out-of-process Portal
// and Rex block plugins speaking the REX_PLUGIN_PIPES framed IPC protocol.
package blockplugin

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/rvabraham/portal/sdk/blockplugin/protocol"
)

// Pipes holds the bidirectional reader/writer pair connecting a plugin process
// to its host server.
type Pipes struct {
	R io.ReadCloser
	W io.WriteCloser
}

// Close closes both ends of the pipe pair.
func (p *Pipes) Close() error {
	var first error
	if p.R != nil {
		if err := p.R.Close(); err != nil && first == nil {
			first = err
		}
	}
	if p.W != nil {
		if err := p.W.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// OpenPipes opens the pipe pair specified by REX_PLUGIN_PIPES ("rfd,wfd").
// When REX_PLUGIN_PIPES is unset, it falls back to os.Stdin and os.Stdout.
func OpenPipes() (*Pipes, error) {
	raw := strings.TrimSpace(os.Getenv(protocol.EnvPipes))
	if raw == "" {
		return &Pipes{R: os.Stdin, W: os.Stdout}, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) != 2 {
		return nil, fmt.Errorf("blockplugin: invalid %s=%q (expected rfd,wfd)", protocol.EnvPipes, raw)
	}
	rfd, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || rfd < 0 {
		return nil, fmt.Errorf("blockplugin: invalid read fd in %s=%q", protocol.EnvPipes, raw)
	}
	wfd, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || wfd < 0 {
		return nil, fmt.Errorf("blockplugin: invalid write fd in %s=%q", protocol.EnvPipes, raw)
	}
	return &Pipes{
		R: os.NewFile(uintptr(rfd), "rex-plugin-read"),
		W: os.NewFile(uintptr(wfd), "rex-plugin-write"),
	}, nil
}
