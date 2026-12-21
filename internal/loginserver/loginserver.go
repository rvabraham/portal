// Package loginserver implements Portal's multi-user shared/login server
// architecture: account mapping, PAM authenticator interface, AF_UNIX
// SCM_RIGHTS file-descriptor hand-off, and utmp/wtmp session recording hooks.
package loginserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"
)

// AccountRule maps a caller principal identifier to allowed OS accounts.
type AccountRule struct {
	Caller   string   `json:"caller"`
	Accounts []string `json:"accounts"`
}

// AccountsFile configures caller-to-account authorization.
type AccountsFile struct {
	Rules []AccountRule `json:"rules"`
}

// LoadAccountsFile reads a JSON accounts configuration file.
func LoadAccountsFile(path string) (*AccountsFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var af AccountsFile
	if err := json.Unmarshal(data, &af); err != nil {
		return nil, fmt.Errorf("parse accounts file %s: %w", path, err)
	}
	return &af, nil
}

// Allows reports whether caller may access account.
func (a *AccountsFile) Allows(caller, account string) bool {
	if a == nil {
		return false
	}
	for _, r := range a.Rules {
		if r.Caller == caller || r.Caller == "*" {
			if slices.Contains(r.Accounts, account) || slices.Contains(r.Accounts, "*") {
				return true
			}
		}
	}
	return false
}

// AuthResult describes a verified authenticated user.
type AuthResult struct {
	Username string
	UID      int
	GID      int
	HomeDir  string
}

// Authenticator abstracts PAM authentication.
type Authenticator interface {
	Authenticate(ctx context.Context, username, password string) (*AuthResult, error)
}

// MockAuthenticator supports deterministic multi-user unit/integration testing.
type MockAuthenticator struct {
	Users map[string]struct {
		Password string
		UID      int
		GID      int
		HomeDir  string
	}
}

func (m *MockAuthenticator) Authenticate(_ context.Context, username, password string) (*AuthResult, error) {
	u, ok := m.Users[username]
	if !ok || u.Password != password {
		return nil, errors.New("authentication failed")
	}
	return &AuthResult{
		Username: username,
		UID:      u.UID,
		GID:      u.GID,
		HomeDir:  u.HomeDir,
	}, nil
}

// SessionRecord captures a utmp/wtmp login/logout audit event.
type SessionRecord struct {
	Event     string // "login" | "logout"
	SessionID string
	Username  string
	UID       int
	At        time.Time
}

// SessionRecorder defines the utmp/wtmp recording hook.
type SessionRecorder interface {
	RecordLogin(rec SessionRecord) error
	RecordLogout(rec SessionRecord) error
}

// MemoryRecorder captures SessionRecords in memory for tests and audit inspection.
type MemoryRecorder struct {
	mu      sync.Mutex
	Records []SessionRecord
}

func (r *MemoryRecorder) RecordLogin(rec SessionRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec.Event = "login"
	if rec.At.IsZero() {
		rec.At = time.Now().UTC()
	}
	r.Records = append(r.Records, rec)
	return nil
}

func (r *MemoryRecorder) RecordLogout(rec SessionRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec.Event = "logout"
	if rec.At.IsZero() {
		rec.At = time.Now().UTC()
	}
	r.Records = append(r.Records, rec)
	return nil
}

func (r *MemoryRecorder) Snapshot() []SessionRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]SessionRecord(nil), r.Records...)
}

// UserSession represents an isolated per-user session slot managed by LoginServer.
type UserSession struct {
	ID       string
	Username string
	UID      int
	Caller   string
	OpenedAt time.Time
}

// LoginServer authenticates callers, enforces account authorization rules,
// isolates per-user sessions, and invokes utmp/wtmp hooks.
type LoginServer struct {
	auth     Authenticator
	recorder SessionRecorder

	mu       sync.RWMutex
	accounts *AccountsFile
	sessions map[string]*UserSession
	nextSeq  int
}

// New creates a LoginServer.
func New(auth Authenticator, accounts *AccountsFile, recorder SessionRecorder) *LoginServer {
	if recorder == nil {
		recorder = &MemoryRecorder{}
	}
	return &LoginServer{
		auth:     auth,
		accounts: accounts,
		recorder: recorder,
		sessions: map[string]*UserSession{},
	}
}

// ReloadAccounts atomically replaces the authorization table and returns any
// sessions whose caller is no longer permitted to use their target account.
func (s *LoginServer) ReloadAccounts(af *AccountsFile) []*UserSession {
	s.mu.Lock()
	s.accounts = af
	var revoked []*UserSession
	for id, us := range s.sessions {
		if !af.Allows(us.Caller, us.Username) {
			revoked = append(revoked, us)
			delete(s.sessions, id)
		}
	}
	s.mu.Unlock()
	for _, us := range revoked {
		_ = s.recorder.RecordLogout(SessionRecord{SessionID: us.ID, Username: us.Username, UID: us.UID})
	}
	return revoked
}

// OpenSession authenticates username/password, checks accounts policy, creates
// an isolated UserSession, and records a utmp login event.
func (s *LoginServer) OpenSession(ctx context.Context, caller, username, password string) (*UserSession, error) {
	if s.auth == nil {
		return nil, errors.New("authenticator not configured")
	}
	ar, err := s.auth.Authenticate(ctx, username, password)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if !s.accounts.Allows(caller, ar.Username) {
		s.mu.Unlock()
		return nil, fmt.Errorf("caller %q is not authorized for account %q", caller, ar.Username)
	}
	s.nextSeq++
	us := &UserSession{
		ID:       fmt.Sprintf("login-%d", s.nextSeq),
		Username: ar.Username,
		UID:      ar.UID,
		Caller:   caller,
		OpenedAt: time.Now().UTC(),
	}
	s.sessions[us.ID] = us
	s.mu.Unlock()

	_ = s.recorder.RecordLogin(SessionRecord{SessionID: us.ID, Username: us.Username, UID: us.UID})
	return us, nil
}

// AccessSession returns the session only if requesterUID matches the session owner.
func (s *LoginServer) AccessSession(sessionID string, requesterUID int) (*UserSession, error) {
	s.mu.RLock()
	us, ok := s.sessions[sessionID]
	s.mu.RUnlock()
	if !ok {
		return nil, errors.New("session not found")
	}
	if us.UID != requesterUID {
		return nil, errors.New("permission denied: session belongs to another user")
	}
	return us, nil
}

// CloseSession removes a session and records a utmp logout event.
func (s *LoginServer) CloseSession(sessionID string) error {
	s.mu.Lock()
	us, ok := s.sessions[sessionID]
	if ok {
		delete(s.sessions, sessionID)
	}
	s.mu.Unlock()
	if !ok {
		return errors.New("session not found")
	}
	return s.recorder.RecordLogout(SessionRecord{SessionID: us.ID, Username: us.Username, UID: us.UID})
}
