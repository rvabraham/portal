//go:build linux

package audio

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/rvabraham/portal/internal/brand"
)

type pcmFormat struct {
	Rate     int
	Channels int
}

func formatForSubprotocol(sub string) pcmFormat {
	switch sub {
	case brand.SubprotocolAudioSpeakerPCM24k, brand.SubprotocolAudioPCM24k:
		return pcmFormat{Rate: 24000, Channels: 1}
	case brand.SubprotocolAudioSpeakerPCM48kStereo, brand.SubprotocolAudioPCM48kStereo:
		return pcmFormat{Rate: 48000, Channels: 2}
	default:
		return pcmFormat{Rate: 16000, Channels: 1}
	}
}

type linuxBackendKind int

const (
	linuxBackendPipeSource linuxBackendKind = iota
	linuxBackendPipeWire
	linuxBackendPulseAudio
	linuxBackendALSA
)

type linuxSink struct {
	mu       sync.Mutex
	loop     *LoopbackSink
	pipePath string
}

func newPlatformSink() Sink {
	return &linuxSink{
		loop:     NewLoopbackSink("Portal Linux Audio"),
		pipePath: strings.TrimSpace(os.Getenv("PORTAL_AUDIO_PIPE")),
	}
}

func hasRuntimeSocket(rel string) bool {
	if rel == "" {
		return false
	}
	if filepath.IsAbs(rel) {
		_, err := os.Stat(rel)
		return err == nil
	}
	xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR"))
	if xdg == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(xdg, rel))
	return err == nil
}

func findALSAPCMDevice() string {
	entries, err := os.ReadDir("/dev/snd")
	if err != nil {
		return ""
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), "pcmC") {
			return filepath.Join("/dev/snd", ent.Name())
		}
	}
	return ""
}

func detectLinuxBackend() (linuxBackendKind, ProbeResult) {
	if strings.EqualFold(os.Getenv("PORTAL_AUDIO_BACKEND"), "pipe_source") {
		dev := "Portal Pipe Source"
		if p := strings.TrimSpace(os.Getenv("PORTAL_AUDIO_PIPE")); p != "" {
			dev = p
		}
		return linuxBackendPipeSource, ProbeResult{
			Backend: "pipe_source",
			Device:  dev,
			Ready:   true,
		}
	}
	if p := strings.TrimSpace(os.Getenv("PORTAL_AUDIO_PIPE")); p != "" {
		if _, err := os.Stat(p); err == nil {
			return linuxBackendPipeSource, ProbeResult{
				Backend: "pipe_source",
				Device:  p,
				Ready:   true,
			}
		}
	}
	// 1. PipeWire (pw-cat + live socket).
	if _, err := exec.LookPath("pw-cat"); err == nil && hasRuntimeSocket("pipewire-0") {
		return linuxBackendPipeWire, ProbeResult{
			Backend: "pipewire",
			Device:  "Portal PipeWire Audio",
			Ready:   true,
		}
	}
	// 2. PulseAudio (paplay + live socket/server).
	if _, err := exec.LookPath("paplay"); err == nil && (os.Getenv("PULSE_SERVER") != "" || hasRuntimeSocket("pulse/native")) {
		return linuxBackendPulseAudio, ProbeResult{
			Backend: "pulseaudio",
			Device:  "Portal PulseAudio",
			Ready:   true,
		}
	}
	// 3. ALSA (/dev/snd/pcmC* + aplay).
	if dev := findALSAPCMDevice(); dev != "" {
		if _, err := exec.LookPath("aplay"); err == nil {
			return linuxBackendALSA, ProbeResult{
				Backend: "alsa",
				Device:  dev,
				Ready:   true,
			}
		}
		return linuxBackendPipeSource, ProbeResult{
			Backend: "pipe_source",
			Device:  dev,
			Ready:   true,
		}
	}
	// Headless Linux containers lack PipeWire/PulseAudio/ALSA devices: fall back safely.
	return linuxBackendPipeSource, ProbeResult{
		Backend: "pipe_source",
		Device:  "Portal Pipe Source",
		Ready:   false,
		Problems: []Problem{{
			Code:    "alsa_device_unavailable",
			Message: "No PipeWire, PulseAudio, or ALSA PCM device found; using pipe_source fallback.",
		}},
	}
}

// Probe detects PipeWire, PulseAudio, or ALSA audio backends on Linux and
// falls back seamlessly to pipe_source on headless hosts.
func (s *linuxSink) Probe() ProbeResult {
	_, res := detectLinuxBackend()
	return res
}

func (s *linuxSink) WritePCM(subprotocol string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	kind, _ := detectLinuxBackend()
	pf := formatForSubprotocol(subprotocol)
	switch kind {
	case linuxBackendPipeWire:
		if err := pipeBytesToCmd("pw-cat", []string{
			"--playback", "--raw",
			"--format=s16",
			"--rate=" + strconv.Itoa(pf.Rate),
			"--channels=" + strconv.Itoa(pf.Channels),
			"-",
		}, data); err == nil {
			return nil
		}
	case linuxBackendPulseAudio:
		if err := pipeBytesToCmd("paplay", []string{
			"--raw",
			"--format=s16le",
			"--rate=" + strconv.Itoa(pf.Rate),
			"--channels=" + strconv.Itoa(pf.Channels),
		}, data); err == nil {
			return nil
		}
	case linuxBackendALSA:
		if err := pipeBytesToCmd("aplay", []string{
			"-q", "-t", "raw",
			"-f", "S16_LE",
			"-r", strconv.Itoa(pf.Rate),
			"-c", strconv.Itoa(pf.Channels),
		}, data); err == nil {
			return nil
		}
	}
	if p := strings.TrimSpace(s.pipePath); p != "" {
		f, err := os.OpenFile(p, os.O_WRONLY, 0o600)
		if err == nil {
			_, werr := f.Write(data)
			_ = f.Close()
			if werr == nil {
				return nil
			}
		}
	}
	return s.loop.WritePCM(subprotocol, data)
}

func (s *linuxSink) ReadPCM(ctx context.Context, subprotocol string, w io.Writer) error {
	kind, _ := detectLinuxBackend()
	pf := formatForSubprotocol(subprotocol)
	switch kind {
	case linuxBackendPipeWire:
		if err := streamCmdToWriter(ctx, "pw-cat", []string{
			"--record", "--raw",
			"--format=s16",
			"--rate=" + strconv.Itoa(pf.Rate),
			"--channels=" + strconv.Itoa(pf.Channels),
			"-",
		}, w); err == nil {
			return nil
		}
	case linuxBackendPulseAudio:
		if _, err := exec.LookPath("parec"); err == nil {
			if err := streamCmdToWriter(ctx, "parec", []string{
				"--raw",
				"--format=s16le",
				"--rate=" + strconv.Itoa(pf.Rate),
				"--channels=" + strconv.Itoa(pf.Channels),
			}, w); err == nil {
				return nil
			}
		}
	case linuxBackendALSA:
		if _, err := exec.LookPath("arecord"); err == nil {
			if err := streamCmdToWriter(ctx, "arecord", []string{
				"-q", "-t", "raw",
				"-f", "S16_LE",
				"-r", strconv.Itoa(pf.Rate),
				"-c", strconv.Itoa(pf.Channels),
			}, w); err == nil {
				return nil
			}
		}
	}
	if p := strings.TrimSpace(s.pipePath); p != "" {
		f, err := os.Open(p)
		if err == nil {
			_, rerr := io.Copy(w, f)
			_ = f.Close()
			if rerr == nil {
				return nil
			}
		}
	}
	return s.loop.ReadPCM(ctx, subprotocol, w)
}

func pipeBytesToCmd(name string, args []string, data []byte) error {
	cmd := exec.Command(name, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return err
	}
	_, werr := stdin.Write(data)
	_ = stdin.Close()
	cerr := cmd.Wait()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return fmt.Errorf("%s: %w", name, cerr)
	}
	return nil
}

func streamCmdToWriter(ctx context.Context, name string, args []string, w io.Writer) error {
	cmd := exec.CommandContext(ctx, name, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		return err
	}
	_, cerr := io.Copy(w, stdout)
	_ = cmd.Wait()
	return cerr
}
