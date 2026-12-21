package server

import (
	"crypto/rand"
	"fmt"
)

// newUUID returns a random RFC 4122 v4 UUID string.
func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// crand returns a random index in [0,n).
func crand(n int) int {
	var b [1]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	return int(b[0]) % n
}

// issueToken records a reconnect token for a client's connections.
func (s *Server) issueToken(c *Conn, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.clients[c.clientID]; ok {
		s.tokenClients[token] = rec
	}
}
