package server

import (
	"sync"
	"time"

	"github.com/rvabraham/portal/internal/protocol"
)

type idempKey struct {
	principal string
	method    string
	key       string
}

type idempEntry struct {
	value     any
	expiresAt time.Time
}

type idempotencyCache struct {
	mu      sync.Mutex
	entries map[idempKey]idempEntry
}

func newIdempotencyCache() *idempotencyCache {
	return &idempotencyCache{entries: map[idempKey]idempEntry{}}
}

func (c *idempotencyCache) get(principal, method, key string) (any, bool) {
	if key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	k := idempKey{principal: principal, method: method, key: key}
	e, ok := c.entries[k]
	if !ok {
		return nil, false
	}
	if time.Now().After(e.expiresAt) {
		delete(c.entries, k)
		return nil, false
	}
	return e.value, true
}

func (c *idempotencyCache) put(principal, method, key string, val any) {
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for k, e := range c.entries {
		if now.After(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	c.entries[idempKey{principal: principal, method: method, key: key}] = idempEntry{
		value:     val,
		expiresAt: now.Add(protocol.IdempotencyHoldSecs * time.Second),
	}
}

// CheckIdempotency looks up a cached response for (principal, method, key).
// Returns an error if key exceeds 128 bytes.
func (s *Server) CheckIdempotency(principal, method, key string) (any, bool, error) {
	if key == "" {
		return nil, false, nil
	}
	if len(key) > 128 {
		return nil, false, errBadRequest("input: validating: idempotency_key must be at most 128 bytes")
	}
	v, ok := s.idemp.get(principal, method, key)
	return v, ok, nil
}

// StoreIdempotency saves a response for (principal, method, key) for 5 minutes.
func (s *Server) StoreIdempotency(principal, method, key string, val any) {
	if key == "" {
		return
	}
	s.idemp.put(principal, method, key, val)
}
