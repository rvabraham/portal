package api

import (
	"context"
	"encoding/json"
	"os"

	"github.com/rvabraham/portal/internal/clipboard"
	"github.com/rvabraham/portal/internal/pairing"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/tailscale"
)

// SetPairingManager attaches the server's pairing Manager to the router.
func (r *Router) SetPairingManager(mgr *pairing.Manager) {
	r.pairingMgr = mgr
}

// SetTailscaleManager attaches the server's Tailscale Manager to the router.
func (r *Router) SetTailscaleManager(mgr *tailscale.Manager) {
	r.tailscaleMgr = mgr
}

// SetClipboardStore attaches the server's clipboard Store to the router.
func (r *Router) SetClipboardStore(store *clipboard.Store) {
	r.clipboard = store
}

func (r *Router) getPairing() *pairing.Manager {
	if r.pairingMgr == nil {
		r.pairingMgr = pairing.NewManager(nil, os.Getenv("PORTAL_RELAY_URL"), nil)
	}
	return r.pairingMgr
}

func (r *Router) getTailscale() *tailscale.Manager {
	if r.tailscaleMgr == nil {
		r.tailscaleMgr = tailscale.NewManager(nil, nil)
	}
	return r.tailscaleMgr
}

func (r *Router) getClipboard() *clipboard.Store {
	if r.clipboard == nil {
		r.clipboard = clipboard.NewStore(0, 0)
	}
	return r.clipboard
}

func (r *Router) handleM4(ctx context.Context, srv *server.Server, conn *server.Conn, method string, payload []byte) (any, bool, error) {
	switch method {
	// ---- server.pairing.* ----
	case "server.pairing.open":
		var req struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if req.Name == "" {
			req.Name, _ = os.Hostname()
		}
		res, err := r.getPairing().Open(ctx, req.Name)
		if err != nil {
			return nil, true, server.ErrConflict(err.Error())
		}
		return res, true, nil

	case "server.pairing.confirm":
		var req struct {
			DeviceID string `json:"device_id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if req.DeviceID == "" {
			return nil, true, server.ErrBadRequest("input: validating: device_id is required")
		}
		st, err := r.getPairing().Confirm(req.DeviceID)
		if err != nil {
			return nil, true, server.ErrNotFound(err.Error())
		}
		return pairing.StatusResponse{Pairing: st}, true, nil

	case "server.pairing.reject":
		var req struct {
			DeviceID string `json:"device_id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if req.DeviceID == "" {
			return nil, true, server.ErrBadRequest("input: validating: device_id is required")
		}
		st, err := r.getPairing().Reject(req.DeviceID)
		if err != nil {
			return nil, true, server.ErrNotFound(err.Error())
		}
		return pairing.StatusResponse{Pairing: st}, true, nil

	case "server.pairing.close":
		st := r.getPairing().CloseWindow()
		return pairing.StatusResponse{Pairing: st}, true, nil

	case "server.pairing.remove":
		var req struct {
			DeviceID string `json:"device_id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if req.DeviceID == "" {
			return nil, true, server.ErrBadRequest("input: validating: device_id is required")
		}
		st := r.getPairing().Remove(req.DeviceID)
		return pairing.StatusResponse{Pairing: st}, true, nil

	// ---- server.tailscale.* ----
	case "server.tailscale.enable":
		var req tailscale.EnableRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		st, err := r.getTailscale().Enable(ctx, req)
		if err != nil {
			return nil, true, server.ErrBadRequest(err.Error())
		}
		return tailscale.StatusResponse{Tailscale: st}, true, nil

	case "server.tailscale.disable":
		st, err := r.getTailscale().Disable(ctx)
		if err != nil {
			return nil, true, server.ErrInternal(err)
		}
		return tailscale.StatusResponse{Tailscale: st}, true, nil

	case "server.tailscale.login":
		st, err := r.getTailscale().Login(ctx)
		if err != nil {
			return nil, true, server.ErrInternal(err)
		}
		return tailscale.StatusResponse{Tailscale: st}, true, nil

	case "server.tailscale.logout":
		st, err := r.getTailscale().Logout(ctx)
		if err != nil {
			return nil, true, server.ErrInternal(err)
		}
		return tailscale.StatusResponse{Tailscale: st}, true, nil

	case "server.tailscale.rename":
		var req tailscale.RenameRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if req.Hostname == "" {
			return nil, true, server.ErrBadRequest("input: validating: hostname is required")
		}
		st, err := r.getTailscale().Rename(ctx, req.Hostname)
		if err != nil {
			return nil, true, server.ErrBadRequest(err.Error())
		}
		return tailscale.StatusResponse{Tailscale: st}, true, nil

	// ---- clipboard.* ----
	case "clipboard.write":
		var req struct {
			Data string `json:"data"`
			MIME string `json:"mime"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		rev, ok := r.getClipboard().Write([]byte(req.Data), req.MIME, conn.ClientID())
		if !ok {
			return nil, true, server.ErrBadRequest("clipboard payload exceeds maximum size")
		}
		return map[string]any{"revision": rev}, true, nil

	case "clipboard.read":
		var req struct {
			Offset   int `json:"offset"`
			MaxBytes int `json:"max_bytes"`
		}
		_ = json.Unmarshal(payload, &req)
		return r.getClipboard().ReadChunk(req.Offset, req.MaxBytes), true, nil

	case "clipboard.clear":
		rev := r.getClipboard().Clear()
		return map[string]any{"revision": rev}, true, nil
	}
	return nil, false, nil
}
