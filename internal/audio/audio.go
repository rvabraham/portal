// Package audio implements the com.superlogical.audio block creator.
// Full ALSA/CoreAudio sinks land in M4/M7; M2 registers exact creator
// metadata and schemas and responds to status.
package audio

import (
	"context"
	"encoding/json"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
)

type Creator struct{}

func NewCreator() *Creator { return &Creator{} }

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
	return &block{flavor: short}, nil
}

type block struct {
	flavor string
	emit   func(name string, payload any)
}

func (b *block) Start(ctx context.Context, blockID string) error { return nil }
func (b *block) Close(reason string) error                       { return nil }
func (b *block) SetEmitter(emit func(name string, payload any))  { b.emit = emit }
func (b *block) SetExited(fn func(exitCode int, err string))     {}
func (b *block) DataRef(id string) (server.DataProvider, bool)   { return nil, false }

func (b *block) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	if name != "status" {
		return nil, server.ErrNotFound("unknown method: " + name)
	}
	return map[string]any{
		"flavor":    b.flavor,
		"ready":     false,
		"backend":   "none",
		"listening": false,
		"problems": []map[string]any{{
			"code":    "driver_not_installed",
			"message": "Audio backend is not installed on this server.",
		}},
	}, nil
}
