// Package transport serves Portal's HTTP and WebSocket endpoints over a
// Unix domain socket (with peer credential authentication) or TCP listener.
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
)

type ctxKeyPeerUID struct{}

// Listener wraps an HTTP/WS server bound to a Unix socket or TCP address.
type Listener struct {
	srv        *server.Server
	hub        *server.DataHub
	httpServer *http.Server
	ln         net.Listener
	socketPath string
	endpoint   string
}

// ListenUnix binds a Unix domain socket at path (mode 0600, parent dir 0700).
// A stale socket left behind by a dead process is removed safely.
func ListenUnix(path string, srv *server.Server, hub *server.DataHub) (*Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create runtime dir: %w", err)
	}
	if _, err := os.Stat(path); err == nil {
		conn, derr := net.DialTimeout("unix", path, 300*time.Millisecond)
		if derr == nil {
			_ = conn.Close()
			return nil, fmt.Errorf("another server is already listening on %s", path)
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("remove stale socket %s: %w", path, err)
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen unix %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("chmod socket %s: %w", path, err)
	}
	return newListener(ln, path, "unix://"+path, srv, hub), nil
}

// ListenTCP binds a TCP listener (primarily for tests and explicit --listen).
func ListenTCP(addr string, srv *server.Server, hub *server.DataHub) (*Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return newListener(ln, "", "http://"+ln.Addr().String(), srv, hub), nil
}

func newListener(ln net.Listener, sockPath, endpoint string, srv *server.Server, hub *server.DataHub) *Listener {
	l := &Listener{
		srv:        srv,
		hub:        hub,
		ln:         ln,
		socketPath: sockPath,
		endpoint:   endpoint,
	}
	mux := http.NewServeMux()
	mux.HandleFunc(protocol.ControlPath, l.handleControl)
	mux.HandleFunc(protocol.DataPath, l.handleData)
	mux.HandleFunc(protocol.HelpPath, l.handleHelp)
	mux.HandleFunc(protocol.LLMSTxtPath, l.handleLLMSTxt)
	mux.HandleFunc(protocol.LLMSHTMLPath, l.handleLLMSHTML)

	l.httpServer = &http.Server{
		Handler: mux,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if uid, ok := peerUID(c); ok {
				return context.WithValue(ctx, ctxKeyPeerUID{}, uid)
			}
			return ctx
		},
	}
	return l
}

// Addr returns the bound listener address string.
func (l *Listener) Addr() string { return l.ln.Addr().String() }

// Endpoint returns the configured endpoint URI.
func (l *Listener) Endpoint() string { return l.endpoint }

// Serve runs the HTTP server until Shutdown/Close or srv.Stopped().
func (l *Listener) Serve() error {
	go func() {
		<-l.srv.Stopped()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = l.httpServer.Shutdown(ctx)
		if l.socketPath != "" {
			_ = os.Remove(l.socketPath)
		}
	}()
	err := l.httpServer.Serve(l.ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Close shuts down the listener and removes its Unix socket file if any.
func (l *Listener) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := l.httpServer.Shutdown(ctx)
	if l.socketPath != "" {
		_ = os.Remove(l.socketPath)
	}
	return err
}

func (l *Listener) handleControl(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{brand.SubprotocolControl},
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionContextTakeover,
	})
	if err != nil {
		return
	}
	// Missing/wrong subprotocol completes upgrade then closes 1002
	// matching the oracle wire trace.
	if ws.Subprotocol() != brand.SubprotocolControl {
		_ = ws.Close(websocket.StatusProtocolError, protocol.ReasonProtocolError)
		return
	}
	ws.SetReadLimit(protocol.MaxMessageBytes)

	principal := principalFromRequest(r, l.srv.Config())
	conn := server.NewConn(l.srv, ws, principal)
	_ = conn.Serve(r.Context())
}

func (l *Listener) handleData(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{brand.SubprotocolTerminal, brand.SubprotocolBytes},
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	var uidPtr *int
	if uid, ok := r.Context().Value(ctxKeyPeerUID{}).(int); ok {
		uidPtr = &uid
	}
	l.hub.ServeData(r.Context(), ws, ws.Subprotocol(), uidPtr)
}

func (l *Listener) handleHelp(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	var payload any
	if l.srv.Router != nil {
		dummy := server.NewConn(l.srv, nil, principalFromRequest(r, l.srv.Config()))
		res, err := l.srv.Router.Handle(r.Context(), l.srv, dummy, "help.all", nil)
		if err == nil {
			payload = res
		}
	}
	if payload == nil {
		payload = map[string]any{
			"api_revision":     brand.APIRevision,
			"api_min_revision": brand.APIMinRevision,
			"methods":          []any{},
		}
	}
	data, err := protocol.MarshalJSONBytes(payload)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(data)
	_, _ = w.Write([]byte("\n"))
}

func (l *Listener) handleLLMSTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	var b strings.Builder
	fmt.Fprintf(&b, "# Portal API (rex.control.v1 parity, revision %d)\n\n", brand.APIRevision)
	fmt.Fprintf(&b, "Control WebSocket: `%s` (subprotocol `%s`)\n", protocol.ControlPath, brand.SubprotocolControl)
	fmt.Fprintf(&b, "Data WebSocket: `%s` (subprotocols `%s`, `%s`)\n\n", protocol.DataPath, brand.SubprotocolTerminal, brand.SubprotocolBytes)
	if l.srv.Router != nil {
		dummy := server.NewConn(l.srv, nil, principalFromRequest(r, l.srv.Config()))
		if res, err := l.srv.Router.Handle(r.Context(), l.srv, dummy, "help.all", nil); err == nil {
			if raw, err := json.Marshal(res); err == nil {
				var parsed struct {
					Methods []struct {
						Name        string `json:"name"`
						Description string `json:"description"`
					} `json:"methods"`
				}
				if json.Unmarshal(raw, &parsed) == nil {
					b.WriteString("## Methods\n\n")
					for _, m := range parsed.Methods {
						if m.Description != "" {
							fmt.Fprintf(&b, "- `%s`: %s\n", m.Name, m.Description)
						} else {
							fmt.Fprintf(&b, "- `%s`\n", m.Name)
						}
					}
				}
			}
		}
	}
	_, _ = w.Write([]byte(b.String()))
}

func (l *Listener) handleLLMSHTML(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, "<!doctype html><html><head><title>Portal API</title></head><body><h1>Portal API (revision %d)</h1><p>See <a href=%q>/llms.txt</a> and <a href=%q>/api/help</a>.</p></body></html>\n",
		brand.APIRevision, protocol.LLMSTxtPath, protocol.HelpPath)
}

func principalFromRequest(r *http.Request, cfg server.Config) protocol.Principal {
	p := protocol.Principal{
		Transport: cfg.Transport,
	}
	if uid, ok := r.Context().Value(ctxKeyPeerUID{}).(int); ok {
		uidVal := uid
		p.Kind = "local_user"
		p.UID = &uidVal
		if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
			p.Display = u.Username
		} else {
			p.Display = fmt.Sprintf("uid:%d", uid)
		}
	} else {
		p.Kind = "anonymous"
		p.Display = "anonymous"
		if r.RemoteAddr != "" {
			p.RemoteAddr = r.RemoteAddr
		}
	}
	return p
}

func uidSuffix() string {
	return strconv.Itoa(os.Getuid())
}
