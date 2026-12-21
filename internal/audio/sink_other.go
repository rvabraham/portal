//go:build !linux && !darwin

package audio

import (
	"context"
	"io"
)

type otherSink struct {
	loop *LoopbackSink
}

func newPlatformSink() Sink {
	return &otherSink{loop: NewLoopbackSink("Portal Pipe Source")}
}

func (s *otherSink) Probe() ProbeResult {
	return ProbeResult{
		Backend: "none",
		Ready:   false,
		Problems: []Problem{{
			Code:    "driver_not_installed",
			Message: "Audio backend is not available on this platform.",
		}},
	}
}

func (s *otherSink) WritePCM(subprotocol string, data []byte) error {
	return s.loop.WritePCM(subprotocol, data)
}

func (s *otherSink) ReadPCM(ctx context.Context, subprotocol string, w io.Writer) error {
	return s.loop.ReadPCM(ctx, subprotocol, w)
}
