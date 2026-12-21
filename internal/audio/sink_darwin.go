//go:build darwin

package audio

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const macHALDriverPath = "/Library/Audio/Plug-Ins/HAL/Portal Microphone.driver"

type darwinSink struct {
	loop     *LoopbackSink
	pipePath string
}

func newPlatformSink() Sink {
	return &darwinSink{
		loop:     NewLoopbackSink("Portal macOS Audio"),
		pipePath: strings.TrimSpace(os.Getenv("PORTAL_AUDIO_PIPE")),
	}
}

type coreAudioProbe struct {
	DefaultInput  string
	DefaultOutput string
	DeviceCount   int
}

// probeCoreAudioDevices queries macOS CoreAudio devices via system_profiler
// with a short timeout so headless CI runners never block.
func probeCoreAudioDevices() coreAudioProbe {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "system_profiler", "SPAudioDataType", "-json").Output()
	if err != nil || len(out) == 0 {
		return coreAudioProbe{}
	}
	var parsed struct {
		SPAudioDataType []struct {
			Items []struct {
				Name          string `json:"_name"`
				DefaultInput  string `json:"coreaudio_default_audio_input_device"`
				DefaultOutput string `json:"coreaudio_default_audio_output_device"`
			} `json:"_items"`
		} `json:"SPAudioDataType"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return coreAudioProbe{}
	}
	var res coreAudioProbe
	for _, group := range parsed.SPAudioDataType {
		for _, item := range group.Items {
			res.DeviceCount++
			if item.DefaultInput == "spaudio_yes" && item.Name != "" {
				res.DefaultInput = item.Name
			}
			if item.DefaultOutput == "spaudio_yes" && item.Name != "" {
				res.DefaultOutput = item.Name
			}
		}
	}
	return res
}

// Probe checks for the signed CoreAudio HAL driver, probes CoreAudio devices
// via system_profiler, and falls back safely to pipe_source when the signed
// HAL driver is not installed (see R13).
func (s *darwinSink) Probe() ProbeResult {
	if strings.EqualFold(os.Getenv("PORTAL_AUDIO_BACKEND"), "pipe_source") {
		dev := "Portal Pipe Source"
		if p := strings.TrimSpace(s.pipePath); p != "" {
			dev = p
		}
		return ProbeResult{
			Backend: "pipe_source",
			Device:  dev,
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
	ca := probeCoreAudioDevices()
	msg := "CoreAudio HAL driver not installed; using pipe_source fallback."
	if ca.DefaultOutput != "" {
		msg = "CoreAudio HAL driver not installed (detected CoreAudio output: " + ca.DefaultOutput + "); using pipe_source fallback."
	} else if ca.DeviceCount > 0 {
		msg = "CoreAudio HAL driver not installed (CoreAudio devices detected); using pipe_source fallback."
	}
	dev := "Portal Pipe Source"
	if ca.DefaultOutput != "" {
		dev = ca.DefaultOutput
	}
	return ProbeResult{
		Backend: "pipe_source",
		Device:  dev,
		Ready:   false,
		Problems: []Problem{{
			Code:    "driver_not_installed",
			Message: msg,
		}},
	}
}

func (s *darwinSink) WritePCM(subprotocol string, data []byte) error {
	if p := strings.TrimSpace(s.pipePath); p != "" && len(data) > 0 {
		if f, err := os.OpenFile(p, os.O_WRONLY, 0o600); err == nil {
			_, werr := f.Write(data)
			_ = f.Close()
			if werr == nil {
				return nil
			}
		}
	}
	return s.loop.WritePCM(subprotocol, data)
}

func (s *darwinSink) ReadPCM(ctx context.Context, subprotocol string, w io.Writer) error {
	if p := strings.TrimSpace(s.pipePath); p != "" {
		if f, err := os.Open(p); err == nil {
			_, rerr := io.Copy(w, f)
			_ = f.Close()
			if rerr == nil {
				return nil
			}
		}
	}
	return s.loop.ReadPCM(ctx, subprotocol, w)
}
