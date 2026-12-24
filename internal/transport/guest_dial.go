package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/rvabraham/portal/internal/auth"
	"github.com/rvabraham/portal/internal/pairing"
	"github.com/rvabraham/portal/internal/protocol"
)

const (
	// GuestKeyPath returns the ephemeral nodekey device_id for ?name=<1..128 bytes>.
	GuestKeyPath = "/api/pairing/guest"
	// GuestDialPath upgrades a local Unix/named-pipe connection to a guest tunnel.
	GuestDialPath = "/api/pairing/guest/dial"
)

func writeGuestError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}

func (l *Listener) checkLocalGuestCaller(w http.ResponseWriter, r *http.Request) bool {
	if l.isNetwork {
		writeGuestError(w, http.StatusForbidden, "refused", "guest pairing routes are available only over the local Unix socket or named pipe")
		return false
	}
	if uid, ok := r.Context().Value(ctxKeyPeerUID{}).(int); ok && uid != os.Getuid() {
		writeGuestError(w, http.StatusForbidden, "refused", "caller does not run as the server's user")
		return false
	}
	if l.policy != nil {
		principal := principalFromRequest(r, l.srv.Config())
		if dec := l.policy.AllowMethod(principal, "server.pairing.admit", auth.IsNetworkPrincipal(principal)); !dec.Allowed {
			writeGuestError(w, http.StatusForbidden, "blocked_by_device_policy", dec.Reason)
			return false
		}
	}
	return true
}

func (l *Listener) handleGuestKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeGuestError(w, http.StatusMethodNotAllowed, "bad_request", "only GET is allowed")
		return
	}
	if !l.checkLocalGuestCaller(w, r) {
		return
	}
	name := r.URL.Query().Get("name")
	if len(name) < 1 || len(name) > pairing.GuestNameMaxBytes {
		writeGuestError(w, http.StatusBadRequest, "bad_request", "name must be 1 to 128 bytes")
		return
	}
	devID, err := l.guests.GetOrCreate(name)
	if err != nil {
		if errors.Is(err, pairing.ErrGuestShuttingDown) {
			writeGuestError(w, http.StatusConflict, "conflict", err.Error())
			return
		}
		writeGuestError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"device_id": devID,
	})
}

func (l *Listener) handleGuestDial(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeGuestError(w, http.StatusMethodNotAllowed, "bad_request", "only GET is allowed")
		return
	}
	if !l.checkLocalGuestCaller(w, r) {
		return
	}
	name := r.URL.Query().Get("name")
	if len(name) < 1 || len(name) > pairing.GuestNameMaxBytes {
		writeGuestError(w, http.StatusBadRequest, "bad_request", "name must be 1 to 128 bytes")
		return
	}
	addr := strings.TrimSpace(r.Header.Get(pairing.PairingAddressHeader))
	if addr == "" {
		writeGuestError(w, http.StatusBadRequest, "bad_request", "missing "+pairing.PairingAddressHeader+" header")
		return
	}
	upgrade := strings.TrimSpace(r.Header.Get("Upgrade"))
	if !strings.EqualFold(upgrade, pairing.GuestDialUpgradeProto) {
		writeGuestError(w, http.StatusBadRequest, "bad_request", "Upgrade header must be "+pairing.GuestDialUpgradeProto)
		return
	}

	dctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	upstream, release, err := l.guests.Dial(dctx, name, addr)
	if err != nil {
		switch {
		case errors.Is(err, pairing.ErrInvalidPairingAddress):
			writeGuestError(w, http.StatusBadRequest, "bad_request", err.Error())
		case errors.Is(err, pairing.ErrGuestNotFound):
			writeGuestError(w, http.StatusNotFound, "not_found", err.Error())
		case errors.Is(err, pairing.ErrGuestShuttingDown):
			writeGuestError(w, http.StatusConflict, "conflict", err.Error())
		case errors.Is(err, context.DeadlineExceeded):
			writeGuestError(w, http.StatusGatewayTimeout, "timeout", "remote server did not answer")
		default:
			writeGuestError(w, http.StatusBadGateway, "relay_error", err.Error())
		}
		return
	}
	defer func() {
		_ = upstream.Close()
		release()
	}()

	hj, ok := w.(http.Hijacker)
	if !ok {
		writeGuestError(w, http.StatusBadRequest, "not_supported", "connection does not support hijacking")
		return
	}
	clientConn, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()

	_, err = clientConn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + pairing.GuestDialUpgradeProto + "\r\n\r\n"))
	if err != nil {
		return
	}

	done := make(chan struct{}, 2)
	go func() {
		if buf != nil && buf.Reader.Buffered() > 0 {
			_, _ = io.CopyN(upstream, buf, int64(buf.Reader.Buffered()))
		}
		_, _ = io.Copy(upstream, clientConn)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, upstream)
		done <- struct{}{}
	}()
	<-done
}

// GuestPool returns the listener's ephemeral guest key pool.
func (l *Listener) GuestPool() *pairing.GuestPool {
	return l.guests
}

// Ensure protocol import stays used if needed by future extensions.
var _ = protocol.DataPath
