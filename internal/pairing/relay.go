package pairing

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const maxRelayStreamsPerHost = 256

// RelayEnvelope is the opaque forwarding envelope between the host server and
// the open self-hosted relay. Payload bytes in Data are end-to-end encrypted.
type RelayEnvelope struct {
	Type     string `json:"type"` // "stream_open" | "stream_data" | "stream_close"
	StreamID string `json:"stream_id"`
	Kind     string `json:"kind,omitempty"`      // "pair" | "connect"
	DeviceID string `json:"device_id,omitempty"` // claimed device id for connect routing
	Token    string `json:"token,omitempty"`
	Data     string `json:"data,omitempty"` // base64 opaque bytes
	Reason   string `json:"reason,omitempty"`
}

// RelayServer is an open, self-hosted blind WebSocket relay that forwards
// opaque E2E-encrypted pairing and paired-device streams between a Portal host
// and its paired clients without possessing any decryption keys.
type RelayServer struct {
	httpSrv *http.Server
	ln      net.Listener

	mu      sync.RWMutex
	hosts   map[string]*relayHost
	nextID  atomic.Uint64
}

type relayHost struct {
	serverKey string
	hostToken string
	ready     chan struct{}
	ws        *websocket.Conn
	writeMu   sync.Mutex
	mu        sync.Mutex
	streams   map[string]*websocket.Conn
}

func (h *relayHost) send(env RelayEnvelope) error {
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return h.ws.Write(ctx, websocket.MessageText, b)
}

// NewRelayServer creates an unstarted blind relay server.
func NewRelayServer() *RelayServer {
	r := &RelayServer{
		hosts: map[string]*relayHost{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"impl":"portal-net-pair-relay"}`))
	})
	mux.HandleFunc("/relay/host", r.handleHost)
	mux.HandleFunc("/relay/pair", r.handleClient("pair"))
	mux.HandleFunc("/relay/connect", r.handleClient("connect"))
	r.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return r
}

// Start binds addr and starts serving the relay in the background.
func (r *RelayServer) Start(addr string) (string, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	r.ln = ln
	go func() {
		_ = r.httpSrv.Serve(ln)
	}()
	return "ws://" + ln.Addr().String(), nil
}

// Addr returns the bound listener address.
func (r *RelayServer) Addr() string {
	if r.ln == nil {
		return ""
	}
	return r.ln.Addr().String()
}

// Close shuts down the relay server.
func (r *RelayServer) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return r.httpSrv.Shutdown(ctx)
}

func (r *RelayServer) handleHost(w http.ResponseWriter, req *http.Request) {
	serverKey := req.URL.Query().Get("server")
	if serverKey == "" {
		http.Error(w, "missing server query param", http.StatusBadRequest)
		return
	}
	hostToken := req.Header.Get("X-Relay-Host-Token")
	if hostToken == "" {
		hostToken = req.URL.Query().Get("host_token")
	}
	h := &relayHost{
		serverKey: serverKey,
		hostToken: hostToken,
		ready:     make(chan struct{}),
		streams:   map[string]*websocket.Conn{},
	}
	var reserved bool
	r.mu.Lock()
	existing := r.hosts[serverKey]
	if existing != nil && existing.hostToken != "" {
		if subtle.ConstantTimeCompare([]byte(existing.hostToken), []byte(hostToken)) != 1 {
			r.mu.Unlock()
			http.Error(w, "host slot already owned", http.StatusConflict)
			return
		}
	}
	if existing == nil {
		// Reserve the slot before Accept sends HTTP 101 so an immediate
		// client dial waits for the host conn instead of seeing 404.
		r.hosts[serverKey] = h
		reserved = true
	}
	r.mu.Unlock()
	ws, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		if reserved {
			r.mu.Lock()
			if r.hosts[serverKey] == h {
				delete(r.hosts, serverKey)
			}
			r.mu.Unlock()
			close(h.ready)
		}
		return
	}
	ws.SetReadLimit(4 << 20)
	h.mu.Lock()
	h.ws = ws
	h.mu.Unlock()
	r.mu.Lock()
	if old := r.hosts[serverKey]; old != nil && old != h {
		if old.hostToken != "" && subtle.ConstantTimeCompare([]byte(old.hostToken), []byte(hostToken)) != 1 {
			r.mu.Unlock()
			close(h.ready)
			_ = ws.Close(websocket.StatusPolicyViolation, "host slot already owned")
			return
		}
		old.mu.Lock()
		oldWS := old.ws
		old.mu.Unlock()
		if oldWS != nil {
			_ = oldWS.Close(websocket.StatusGoingAway, "replaced")
		}
	}
	r.hosts[serverKey] = h
	r.mu.Unlock()
	close(h.ready)
	defer func() {
		r.mu.Lock()
		if r.hosts[serverKey] == h {
			delete(r.hosts, serverKey)
		}
		r.mu.Unlock()
		h.mu.Lock()
		for _, cws := range h.streams {
			_ = cws.Close(websocket.StatusGoingAway, "host disconnected")
		}
		h.streams = nil
		h.mu.Unlock()
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}()

	for {
		_, data, err := ws.Read(req.Context())
		if err != nil {
			return
		}
		var env RelayEnvelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		h.mu.Lock()
		cws := h.streams[env.StreamID]
		if env.Type == "stream_close" {
			delete(h.streams, env.StreamID)
		}
		h.mu.Unlock()
		if cws == nil {
			continue
		}
		switch env.Type {
		case "stream_data":
			raw, err := base64.StdEncoding.DecodeString(env.Data)
			if err != nil {
				continue
			}
			wctx, cancel := context.WithTimeout(req.Context(), 15*time.Second)
			_ = cws.Write(wctx, websocket.MessageBinary, raw)
			cancel()
		case "stream_close":
			_ = cws.Close(websocket.StatusNormalClosure, env.Reason)
		}
	}
}

func (r *RelayServer) handleClient(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		serverKey := req.URL.Query().Get("server")
		if serverKey == "" {
			http.Error(w, "missing server query param", http.StatusBadRequest)
			return
		}
		r.mu.RLock()
		h := r.hosts[serverKey]
		r.mu.RUnlock()
		if h == nil {
			http.Error(w, "server offline", http.StatusNotFound)
			return
		}
		if h.ready != nil {
			t := time.NewTimer(2 * time.Second)
			select {
			case <-h.ready:
			case <-req.Context().Done():
				t.Stop()
				return
			case <-t.C:
				http.Error(w, "server offline", http.StatusNotFound)
				return
			}
			t.Stop()
		}
		h.mu.Lock()
		readyWS := h.ws
		h.mu.Unlock()
		if readyWS == nil {
			http.Error(w, "server offline", http.StatusNotFound)
			return
		}
		ws, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		ws.SetReadLimit(4 << 20)
		sid := fmt.Sprintf("s%d", r.nextID.Add(1))
		h.mu.Lock()
		if h.streams == nil {
			h.mu.Unlock()
			_ = ws.Close(websocket.StatusGoingAway, "host gone")
			return
		}
		if len(h.streams) >= maxRelayStreamsPerHost {
			h.mu.Unlock()
			_ = ws.Close(websocket.StatusTryAgainLater, "too many concurrent streams")
			return
		}
		h.streams[sid] = ws
		h.mu.Unlock()
		defer func() {
			h.mu.Lock()
			if h.streams != nil {
				delete(h.streams, sid)
			}
			h.mu.Unlock()
			_ = h.send(RelayEnvelope{Type: "stream_close", StreamID: sid})
			_ = ws.Close(websocket.StatusNormalClosure, "")
		}()

		if err := h.send(RelayEnvelope{
			Type:     "stream_open",
			StreamID: sid,
			Kind:     kind,
			DeviceID: req.URL.Query().Get("device"),
			Token:    req.URL.Query().Get("token"),
		}); err != nil {
			return
		}
		for {
			_, data, err := ws.Read(req.Context())
			if err != nil {
				return
			}
			if err := h.send(RelayEnvelope{
				Type:     "stream_data",
				StreamID: sid,
				Data:     base64.StdEncoding.EncodeToString(data),
			}); err != nil {
				return
			}
		}
	}
}
