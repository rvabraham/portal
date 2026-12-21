package loginserver

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
)

// ServerRequest is one JSON-line request on the login server Unix socket.
type ServerRequest struct {
	Action    string `json:"action"` // "open" | "access" | "close" | "status"
	Caller    string `json:"caller,omitempty"`
	Username  string `json:"username,omitempty"`
	Password  string `json:"password,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	UID       int    `json:"uid,omitempty"`
}

// ServerResponse is one JSON-line reply from the login server Unix socket.
type ServerResponse struct {
	OK      bool         `json:"ok"`
	Error   string       `json:"error,omitempty"`
	Session *UserSession `json:"session,omitempty"`
	Rules   int          `json:"rules,omitempty"`
	PAM     bool         `json:"pam,omitempty"`
}

// ServeUnix binds socketPath (mode 0600) and serves JSON-line login server
// requests until ctx is cancelled.
func (s *LoginServer) ServeUnix(ctx context.Context, socketPath string) error {
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o700); err != nil {
		return fmt.Errorf("create login server socket dir: %w", err)
	}
	_ = os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("listen %s: %w", socketPath, err)
	}
	_ = os.Chmod(socketPath, 0o600)
	defer func() {
		_ = ln.Close()
		_ = os.Remove(socketPath)
	}()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	var wg sync.WaitGroup
	for {
		conn, aerr := ln.Accept()
		if aerr != nil {
			if ctx.Err() != nil {
				wg.Wait()
				return nil
			}
			return aerr
		}
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			defer c.Close()
			s.serveConn(ctx, c)
		}(conn)
	}
}

func (s *LoginServer) serveConn(ctx context.Context, c net.Conn) {
	scanner := bufio.NewScanner(c)
	scanner.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	enc := json.NewEncoder(c)
	for scanner.Scan() {
		var req ServerRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			_ = enc.Encode(ServerResponse{OK: false, Error: "invalid request: " + err.Error()})
			continue
		}
		switch req.Action {
		case "status":
			s.mu.RLock()
			rules := 0
			if s.accounts != nil {
				rules = len(s.accounts.Rules)
			}
			s.mu.RUnlock()
			_ = enc.Encode(ServerResponse{OK: true, Rules: rules, PAM: PAMSupported()})
		case "open":
			us, err := s.OpenSession(ctx, req.Caller, req.Username, req.Password)
			if err != nil {
				_ = enc.Encode(ServerResponse{OK: false, Error: err.Error()})
				continue
			}
			_ = enc.Encode(ServerResponse{OK: true, Session: us})
		case "access":
			us, err := s.AccessSession(req.SessionID, req.UID)
			if err != nil {
				_ = enc.Encode(ServerResponse{OK: false, Error: err.Error()})
				continue
			}
			_ = enc.Encode(ServerResponse{OK: true, Session: us})
		case "close":
			if err := s.CloseSession(req.SessionID); err != nil {
				_ = enc.Encode(ServerResponse{OK: false, Error: err.Error()})
				continue
			}
			_ = enc.Encode(ServerResponse{OK: true})
		default:
			_ = enc.Encode(ServerResponse{OK: false, Error: fmt.Sprintf("unknown action %q", req.Action)})
		}
	}
}
