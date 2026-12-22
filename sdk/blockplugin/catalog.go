package blockplugin

import (
	"context"
	"encoding/json"

	"github.com/rvabraham/portal/sdk/blockplugin/protocol"
)

// Factory constructs a Block instance for a flavor and creator options.
type Factory func(ctx context.Context, host *Host, blockID, flavor string, options json.RawMessage) (Block, error)

// CreatorSpec describes one block creator registered in a Catalog.
type CreatorSpec struct {
	Creator protocol.Creator
	Factory Factory
}

// Catalog collects the creators and metadata a plugin advertises during Hello.
type Catalog struct {
	Name     string
	Version  string
	Creators []CreatorSpec
}

// NewCatalog creates a new plugin Catalog.
func NewCatalog(name, version string) *Catalog {
	return &Catalog{Name: name, Version: version}
}

// Register adds a creator and its block Factory to the catalog.
func (c *Catalog) Register(cr protocol.Creator, fn Factory) *Catalog {
	c.Creators = append(c.Creators, CreatorSpec{Creator: cr, Factory: fn})
	return c
}

func (c *Catalog) descriptors() []protocol.Creator {
	out := make([]protocol.Creator, 0, len(c.Creators))
	for _, s := range c.Creators {
		out = append(out, s.Creator)
	}
	return out
}

func (c *Catalog) factoryForFlavor(flavor string) (Factory, bool) {
	for _, s := range c.Creators {
		for _, fl := range s.Creator.Flavors {
			if fl.Flavor == flavor {
				return s.Factory, true
			}
		}
	}
	return nil, false
}
