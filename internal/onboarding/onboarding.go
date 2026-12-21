// Package onboarding implements the com.superlogical.onboarding block creator.
package onboarding

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
)

// Creator implements server.Creator for com.superlogical.onboarding.
type Creator struct{}

func NewCreator() *Creator { return &Creator{} }

func (c *Creator) Name() string        { return brand.CreatorOnboarding }
func (c *Creator) Title() string       { return "Onboarding" }
func (c *Creator) Description() string { return "A walkthrough that helps set up Portal, shown by the client." }

func (c *Creator) Flavors() []server.FlavorInfo {
	return []server.FlavorInfo{{
		Name:        "onboarding",
		Flavor:      brand.FlavorOnboarding,
		Title:       "Onboarding",
		Description: "Steps for choosing how Portal looks and migrating an existing setup.",
		OptionsSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"step": {"type": "string", "description": "The step to start on. Empty starts at the beginning."}
			},
			"additionalProperties": false
		}`),
	}}
}

func (c *Creator) API() server.CreatorAPI {
	return creatorAPIFromSchema(brand.CreatorOnboarding)
}

func creatorAPIFromSchema(creatorName string) server.CreatorAPI {
	api := server.CreatorAPI{Events: map[string]json.RawMessage{}}
	cr, ok := schema.CreatorByName(creatorName)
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
			Name:        name,
			Description: m.Description,
			Invoke:      creatorName + "." + name,
			ArgsSchema:  m.InputSchema,
			OutSchema:   m.OutputSchema,
		})
	}
	return api
}

func (c *Creator) Create(flavor string, options json.RawMessage) (server.BlockImpl, error) {
	if flavor != brand.FlavorOnboarding {
		return nil, server.ErrNotFound("unknown flavor: " + flavor)
	}
	var opts struct {
		Step string `json:"step"`
	}
	if len(options) > 0 {
		_ = json.Unmarshal(options, &opts)
	}
	return &block{step: opts.Step}, nil
}

type block struct {
	mu         sync.Mutex
	step       string
	generation uint64
	emit       func(name string, payload any)
	onExit     func(exitCode int, err string)
}

func (b *block) Start(ctx context.Context, blockID string) error { return nil }
func (b *block) Close(reason string) error                       { return nil }
func (b *block) SetEmitter(emit func(name string, payload any))  { b.emit = emit }
func (b *block) SetExited(fn func(exitCode int, err string))     { b.onExit = fn }
func (b *block) DataRef(id string) (server.DataProvider, bool)   { return nil, false }

func (b *block) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	switch name {
	case "state":
		b.mu.Lock()
		defer b.mu.Unlock()
		return map[string]any{
			"generation": b.generation,
			"step":       b.step,
		}, nil
	case "set_step":
		var in struct {
			Step *string `json:"step"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if in.Step == nil {
			return nil, server.ErrBadRequest("input: validating: step is required")
		}
		b.mu.Lock()
		changed := b.step != *in.Step
		if changed {
			b.step = *in.Step
			b.generation++
		}
		gen, step := b.generation, b.step
		emit := b.emit
		b.mu.Unlock()
		if changed && emit != nil {
			emit("step_changed", map[string]any{
				"generation": gen,
				"step":       step,
			})
		}
		return map[string]any{
			"generation": gen,
			"step":       step,
		}, nil
	default:
		return nil, server.ErrNotFound("unknown method: " + name)
	}
}
