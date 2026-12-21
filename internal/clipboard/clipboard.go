// Package clipboard implements Portal's server-side clipboard store with
// chunked reads (256 KiB chunks matching U7), TTL retention, and revisions.
package clipboard

import (
	"sync"
	"time"
)

const (
	// DefaultChunkSize matches the 256 KiB chunked clipboard_read limit.
	DefaultChunkSize = 256 * 1024
	// DefaultMaxBytes caps stored clipboard entries at 16 MiB.
	DefaultMaxBytes = 16 * 1024 * 1024
)

// Entry holds the current clipboard contents and metadata.
type Entry struct {
	Data      []byte
	MIME      string
	Owner     string
	Revision  uint64
	UpdatedAt time.Time
}

// ReadResult is returned by ReadChunk.
type ReadResult struct {
	Data     string `json:"data"`
	MIME     string `json:"mime"`
	Total    int    `json:"total"`
	Offset   int    `json:"offset"`
	EOF      bool   `json:"eof"`
	Revision uint64 `json:"revision"`
}

// Store is a thread-safe server-side clipboard store.
type Store struct {
	mu       sync.RWMutex
	maxBytes int
	ttl      time.Duration
	entry    *Entry
	revision uint64
}

// NewStore creates a clipboard Store with optional maxBytes and ttl defaults.
func NewStore(maxBytes int, ttl time.Duration) *Store {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &Store{
		maxBytes: maxBytes,
		ttl:      ttl,
	}
}

// Write replaces the clipboard contents and returns the new revision.
func (s *Store) Write(data []byte, mime, owner string) (uint64, bool) {
	if len(data) > s.maxBytes {
		return 0, false
	}
	if mime == "" {
		mime = "text/plain;charset=utf-8"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	s.entry = &Entry{
		Data:      append([]byte(nil), data...),
		MIME:      mime,
		Owner:     owner,
		Revision:  s.revision,
		UpdatedAt: time.Now().UTC(),
	}
	return s.revision, true
}

// ReadChunk returns up to maxBytes starting at offset from the active clipboard entry.
func (s *Store) ReadChunk(offset, maxBytes int) ReadResult {
	if maxBytes <= 0 || maxBytes > DefaultChunkSize {
		maxBytes = DefaultChunkSize
	}
	if offset < 0 {
		offset = 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.entry == nil || (s.ttl > 0 && time.Since(s.entry.UpdatedAt) > s.ttl) {
		return ReadResult{EOF: true, Revision: s.revision}
	}
	total := len(s.entry.Data)
	if offset >= total {
		return ReadResult{
			MIME:     s.entry.MIME,
			Total:    total,
			Offset:   offset,
			EOF:      true,
			Revision: s.entry.Revision,
		}
	}
	end := offset + maxBytes
	eof := false
	if end >= total {
		end = total
		eof = true
	}
	return ReadResult{
		Data:     string(s.entry.Data[offset:end]),
		MIME:     s.entry.MIME,
		Total:    total,
		Offset:   offset,
		EOF:      eof,
		Revision: s.entry.Revision,
	}
}

// Clear empties the clipboard entry.
func (s *Store) Clear() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	s.entry = nil
	return s.revision
}
