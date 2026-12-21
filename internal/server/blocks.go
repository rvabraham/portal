package server

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
)

// BlockImpl is what the core needs from a block creator's instance.
// Concrete block packages implement it; the core never imports them.
type BlockImpl interface {
	// Start brings the block's backing resource up. The block is not
	// visible to API calls until Start returns (or fails).
	Start(ctx context.Context, blockID string) error
	// Close ends the block; reason is "exit" or "request".
	Close(reason string) error
	// Method invokes a block method by short name. Unknown method ->
	// ErrMethodNotFound.
	Method(ctx context.Context, name string, args json.RawMessage) (any, error)
	// SetEmitter wires the block's event output into the session event
	// stream. Called once, before Start.
	SetEmitter(emit func(name string, payload any))
	// SetExited is called with the block's final exit status once the
	// block finishes on its own: the core emits block_closed reason
	// "exit" and reaps the record.
	SetExited(fn func(exitCode int, err string))
	// DataRef returns the block's stream for a data ref id, if any.
	DataRef(id string) (DataProvider, bool)
}

// DataRef is a stream a block serves on the data channel.
type DataRef struct {
	ID          string
	Subprotocol string
}

// DataSink is what a block writes onto one attached data stream. The
// data connection owns the channel nonce and frame filtering; the
// block only produces bytes.
type DataSink interface {
	// WriteSnapshot sends the initial state snapshot.
	WriteSnapshot(b []byte) error
	// WriteControl sends a rex1 in-band control frame, wrapped with
	// the channel nonce.
	WriteControl(v any) error
	// WriteRaw sends raw stream bytes.
	WriteRaw(b []byte) error
}

// DataProvider is a block's stream for one data ref.
type DataProvider interface {
	// Attach starts streaming to the sink. When resume is false it
	// sends a fresh snapshot followed by initial control frames and
	// live bytes. When resume is true it replays retained bytes from
	// resumeOffset without sending a snapshot, then continues live.
	Attach(sink DataSink, resumeOffset uint64, resume bool, wantsFullSnapshot, wantsRichFrames bool) (DetachFunc, error)
	// TotalSent is the number of stream bytes produced so far (for
	// RESUME validation).
	TotalSent() uint64
	// RingStart is the absolute offset of the oldest retained byte (for
	// RESUME validation).
	RingStart() uint64
}

// DetachFunc stops a stream consumer.
type DetachFunc func()

// DataRefInfo reports a block's data refs for stream opening.
type DataRefInfo struct {
	ID          string
	Subprotocol string
}

// Creator makes blocks of one registered kind.
type Creator interface {
	Name() string
	Title() string
	Description() string
	Flavors() []FlavorInfo
	// Create builds a block instance for a flavor with creator options.
	Create(flavor string, options json.RawMessage) (BlockImpl, error)
	// API describes the creator's methods and events (help metadata).
	API() CreatorAPI
}

// FlavorInfo describes one flavor of a creator.
type FlavorInfo struct {
	Name          string // short name
	Flavor        string // fully qualified name
	Title         string
	Description   string
	OptionsSchema json.RawMessage
	UI            []string
	Drag          bool
	Drop          []string
}

// CreatorAPI is the help metadata for a creator's blocks.
type CreatorAPI struct {
	Methods []CreatorMethod
	Events  map[string]json.RawMessage // name -> event schema
}

// CreatorMethod describes a block method for help.all and describe.
type CreatorMethod struct {
	Name        string
	Description string
	Invoke      string // full method name
	ArgsSchema  json.RawMessage
	OutSchema   json.RawMessage
}

// Registry holds the server's creators.
type Registry struct {
	mu       sync.RWMutex
	creators map[string]Creator
	flavors  map[string]string // flavor full name -> creator name
}

func NewRegistry() *Registry {
	return &Registry{creators: map[string]Creator{}, flavors: map[string]string{}}
}

func (r *Registry) Add(c Creator) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creators[c.Name()] = c
	for _, f := range c.Flavors() {
		r.flavors[f.Flavor] = c.Name()
	}
}

func (r *Registry) Remove(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.creators, name)
	for fl, cn := range r.flavors {
		if cn == name {
			delete(r.flavors, fl)
		}
	}
}

func (r *Registry) Creator(name string) (Creator, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.creators[name]
	return c, ok
}

func (r *Registry) CreatorForFlavor(flavor string) (Creator, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	name, ok := r.flavors[flavor]
	if !ok {
		return nil, false
	}
	c, ok := r.creators[name]
	return c, ok
}

// Names returns creator names in sorted order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.creators))
	for n := range r.creators {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
