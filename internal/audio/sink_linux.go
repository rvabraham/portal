//go:build linux

package audio

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type linuxSink struct {
	loop *LoopbackSink
}

func newPlatformSink() Sink {
	return &linuxSink{loop: NewLoopbackSink("Portal Linux Audio")}
}

// Probe checks /dev/snd for ALSA PCM devices and falls back to pipe_source
// when no hardware/virtual ALSA device is available.
func (s *linuxSink) Probe() ProbeResult {
	if os.Getenv("PORTAL_AUDIO_BACKEND") == "pipe_source" {
		return ProbeResult{
			Backend: "pipe_source",
			Device:  "Portal Pipe Source",
			Ready:   true,
		}
	}
	entries, err := os.ReadDir("/dev/snd")
	if err == nil {
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), "pcmC") {
				return ProbeResult{
					Backend: "pipe_source",
					Device:  filepath.Join("/dev/snd", ent.Name()),
					Ready:   true,
				}
			}
		}
	}
	// Headless Linux containers lack /dev/snd: safely report pipe_source fallback.
	return ProbeResult{
		Backend: "pipe_source",
		Device:  "Portal Pipe Source",
		Ready:   false,
		Problems: []Problem{{
			Code:    "alsa_device_unavailable",
			Message: "No ALSA PCM device found under /dev/snd; using pipe_source fallback.",
		}},
	}
}

func (s *linuxSink) WritePCM(subprotocol string, data []byte) error {
	return s.loop.WritePCM(subprotocol, data)
}

func (s *linuxSink) ReadPCM(ctx context.Context, subprotocol string, w io.Writer) error {
	return s.loop.ReadPCM(ctx, subprotocol, w)
}
