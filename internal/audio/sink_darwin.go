//go:build darwin

package audio

import (
	"context"
	"io"
	"os"
)

const macHALDriverPath = "/Library/Audio/Plug-Ins/HAL/Portal Microphone.driver"

type darwinSink struct {
	loop *LoopbackSink
}

func newPlatformSink() Sink {
	return &darwinSink{loop: NewLoopbackSink("Portal macOS Audio")}
}

// Probe checks for the signed CoreAudio HAL driver and falls back safely to
// pipe_source when it is not installed (signed driver lands in M7).
func (s *darwinSink) Probe() ProbeResult {
	if os.Getenv("PORTAL_AUDIO_BACKEND") == "pipe_source" {
		return ProbeResult{
			Backend: "pipe_source",
			Device:  "Portal Pipe Source",
			Ready:   true,
		}
	}
	if _, err := os.Stat(macHALDriverPath); err == nil {
		return ProbeResult{
			Backend: "coreaudio_driver",
			Device:  "Portal Microphone",
			Ready:   true,
		}
	}
	return ProbeResult{
		Backend: "pipe_source",
		Device:  "Portal Pipe Source",
		Ready:   false,
		Problems: []Problem{{
			Code:    "driver_not_installed",
			Message: "CoreAudio HAL driver not installed; using pipe_source fallback.",
		}},
	}
}

func (s *darwinSink) WritePCM(subprotocol string, data []byte) error {
	return s.loop.WritePCM(subprotocol, data)
}

func (s *darwinSink) ReadPCM(ctx context.Context, subprotocol string, w io.Writer) error {
	return s.loop.ReadPCM(ctx, subprotocol, w)
}
