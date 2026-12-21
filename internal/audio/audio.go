// Package audio implements the com.superlogical.audio block creator with
// live status RPC, status_changed events, PCM streaming over rex.data.audio.*,
// and platform sink probing (Linux ALSA / pipe_source fallback; macOS safe fallback).
package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
)

// ProbeResult describes the detected platform audio backend.
type ProbeResult struct {
	Backend  string
	Device   string
	Ready    bool
	Problems []Problem
}

// Problem describes why ready is false.
type Problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// SourceInfo describes the owning streaming client.
type SourceInfo struct {
	ClientID  string `json:"client_id"`
	Streaming bool   `json:"streaming"`
}

// Status matches the oracle com.superlogical.audio.status & status_changed schema.
type Status struct {
	Flavor    string      `json:"flavor"`
	Ready     bool        `json:"ready"`
	Backend   string      `json:"backend"` // "coreaudio_driver" | "pipe_source" | "none"
	Device    string      `json:"device,omitempty"`
	Listening bool        `json:"listening"`
	Playing   bool        `json:"playing,omitempty"`
	Source    *SourceInfo `json:"source,omitempty"`
	Problems  []Problem   `json:"problems,omitempty"`
}

// Sink receives microphone PCM bytes or supplies speaker PCM bytes.
type Sink interface {
	Probe() ProbeResult
	WritePCM(subprotocol string, data []byte) error
	ReadPCM(ctx context.Context, subprotocol string, w io.Writer) error
}

// LoopbackSink captures incoming microphone PCM bytes and echoes them for
// deterministic speaker playback testing.
type LoopbackSink struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	sub     string
	backend string
	device  string
}

// NewLoopbackSink creates an in-memory pipe_source loopback sink.
func NewLoopbackSink(device string) *LoopbackSink {
	if device == "" {
		device = "Portal Loopback"
	}
	return &LoopbackSink{
		backend: "pipe_source",
		device:  device,
	}
}

func (s *LoopbackSink) Probe() ProbeResult {
	return ProbeResult{
		Backend: s.backend,
		Device:  s.device,
		Ready:   true,
	}
}

func (s *LoopbackSink) WritePCM(subprotocol string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sub = subprotocol
	_, err := s.buf.Write(data)
	return err
}

func (s *LoopbackSink) ReadPCM(_ context.Context, _ string, w io.Writer) error {
	s.mu.Lock()
	data := append([]byte(nil), s.buf.Bytes()...)
	s.mu.Unlock()
	if len(data) == 0 {
		return nil
	}
	_, err := w.Write(data)
	return err
}

// Bytes returns a copy of all PCM bytes written to the loopback sink.
func (s *LoopbackSink) Bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.buf.Bytes()...)
}

// LastSubprotocol returns the most recent rex.data.audio.* subprotocol used.
func (s *LoopbackSink) LastSubprotocol() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sub
}

// SupportedSubprotocol reports whether sub is a valid Portal audio PCM subprotocol.
func SupportedSubprotocol(sub string) bool {
	switch sub {
	case brand.SubprotocolAudioMicPCM16k, brand.SubprotocolAudioSpeakerPCM24k, brand.SubprotocolAudioSpeakerPCM48kStereo,
		brand.SubprotocolAudioPCM16k, brand.SubprotocolAudioPCM24k, brand.SubprotocolAudioPCM48kStereo:
		return true
	default:
		return false
	}
}

// Creator implements server.Creator for com.superlogical.audio.
type Creator struct {
	Sink Sink
}

// NewCreator creates an audio block creator using the platform sink probe.
func NewCreator() *Creator { return &Creator{Sink: newPlatformSink()} }

// NewCreatorWithSink creates an audio block creator backed by a custom Sink.
func NewCreatorWithSink(sink Sink) *Creator { return &Creator{Sink: sink} }

func (c *Creator) Name() string        { return brand.CreatorAudio }
func (c *Creator) Title() string       { return "Audio" }
func (c *Creator) Description() string { return "Streams microphone input or speaker output between the server and a client." }

func (c *Creator) Flavors() []server.FlavorInfo {
	return []server.FlavorInfo{
		{Name: "microphone", Flavor: brand.FlavorAudioMic, Title: "Microphone", Description: "Plays the owner's audio into a microphone of this machine."},
		{Name: "speaker", Flavor: brand.FlavorAudioSpkr, Title: "Speaker", Description: "Sends what programs play into a speaker of this machine to the owner."},
	}
}

func (c *Creator) API() server.CreatorAPI {
	api := server.CreatorAPI{Events: map[string]json.RawMessage{}}
	cr, ok := schema.CreatorByName(brand.CreatorAudio)
	if !ok {
		return api
	}
	var parsed struct {
		Events  map[string]json.RawMessage `json:"events"`
		Methods map[string]struct {
			Description  string          `json:"description"`
			InputSchema  json.RawMessage `json:"input_schema"`
			OutputSchema json.RawMessage `json:"output_schema"`
		} `json:"methods"`
	}
	if err := json.Unmarshal(cr.API, &parsed); err != nil {
		return api
	}
	for k, v := range parsed.Events {
		api.Events[k] = v
	}
	for name, m := range parsed.Methods {
		api.Methods = append(api.Methods, server.CreatorMethod{
			Name: name, Description: m.Description, Invoke: brand.CreatorAudio + "." + name,
			ArgsSchema: m.InputSchema, OutSchema: m.OutputSchema,
		})
	}
	return api
}

func (c *Creator) Create(flavor string, options json.RawMessage) (server.BlockImpl, error) {
	short := "microphone"
	switch flavor {
	case brand.FlavorAudioMic:
		short = "microphone"
	case brand.FlavorAudioSpkr:
		short = "speaker"
	default:
		return nil, server.ErrNotFound("unknown flavor: " + flavor)
	}
	sink := c.Sink
	if sink == nil {
		sink = newPlatformSink()
	}
	return &block{
		flavor: short,
		sink:   sink,
		probe:  sink.Probe(),
	}, nil
}

type block struct {
	flavor string
	sink   Sink
	emit   func(name string, payload any)

	mu        sync.Mutex
	probe     ProbeResult
	listening bool
	playing   bool
	source    *SourceInfo
}

func (b *block) Start(ctx context.Context, blockID string) error {
	b.emitStatus()
	return nil
}

func (b *block) Close(reason string) error {
	b.mu.Lock()
	b.listening = false
	b.playing = false
	b.source = nil
	b.mu.Unlock()
	b.emitStatus()
	return nil
}

func (b *block) SetEmitter(emit func(name string, payload any)) { b.emit = emit }
func (b *block) SetExited(fn func(exitCode int, err string))     {}

func (b *block) DataRef(id string) (server.DataProvider, bool) {
	if !strings.HasPrefix(id, "audio:") && id != "stream" && id != "microphone" && id != "speaker" {
		return nil, false
	}
	return &audioProvider{block: b}, true
}

func (b *block) statusLocked() Status {
	st := Status{
		Flavor:    b.flavor,
		Ready:     b.probe.Ready,
		Backend:   b.probe.Backend,
		Device:    b.probe.Device,
		Listening: b.listening,
		Problems:  b.probe.Problems,
	}
	if b.flavor == "speaker" && b.playing {
		st.Playing = true
	}
	if b.source != nil {
		cp := *b.source
		st.Source = &cp
	}
	return st
}

func (b *block) emitStatus() {
	b.mu.Lock()
	st := b.statusLocked()
	emit := b.emit
	b.mu.Unlock()
	if emit != nil {
		emit("status_changed", st)
	}
}

func (b *block) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	if name != "status" {
		return nil, server.ErrNotFound("unknown method: " + name)
	}
	b.mu.Lock()
	b.probe = b.sink.Probe()
	st := b.statusLocked()
	b.mu.Unlock()
	return st, nil
}

type audioProvider struct {
	block *block
}

func (p *audioProvider) Attach(server.DataSink, uint64, bool, bool, bool) (server.DetachFunc, error) {
	return nil, server.ErrBadRequest("audio uses rex.data.audio.* subprotocol")
}
func (p *audioProvider) TotalSent() uint64 { return 0 }
func (p *audioProvider) RingStart() uint64 { return 0 }

func (p *audioProvider) ServeAudio(ctx context.Context, subprotocol, clientID string, stream server.BytesStream) error {
	if !SupportedSubprotocol(subprotocol) {
		return server.ErrBadRequest("unsupported audio subprotocol: " + subprotocol)
	}
	b := p.block
	b.mu.Lock()
	b.source = &SourceInfo{ClientID: clientID, Streaming: true}
	if b.flavor == "microphone" {
		b.listening = true
	} else {
		b.playing = true
	}
	b.mu.Unlock()
	b.emitStatus()

	defer func() {
		b.mu.Lock()
		b.listening = false
		b.playing = false
		if b.source != nil {
			b.source.Streaming = false
		}
		b.mu.Unlock()
		b.emitStatus()
	}()

	if b.flavor == "microphone" {
		// Client streams PCM frames in; server writes exact bytes to sink until empty EOF.
		if err := stream.WriteEOF(); err != nil {
			return err
		}
		for {
			chunk, eof, err := stream.ReadChunk()
			if err != nil {
				return err
			}
			if eof {
				return nil
			}
			if err := b.sink.WritePCM(subprotocol, chunk); err != nil {
				return err
			}
		}
	}

	// Speaker flavor: stream PCM bytes from sink to client, ending with empty EOF.
	var buf bytes.Buffer
	if err := b.sink.ReadPCM(ctx, subprotocol, &buf); err != nil {
		return err
	}
	if buf.Len() > 0 {
		if err := stream.WriteChunk(buf.Bytes()); err != nil {
			return err
		}
	}
	return stream.WriteEOF()
}

// ProbePlatformAudio runs the platform audio sink probe directly.
func ProbePlatformAudio() ProbeResult {
	return newPlatformSink().Probe()
}
