package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rvabraham/portal/internal/ids"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
)

func principalKey(conn *server.Conn) string {
	p := conn.Principal()
	if p.UID != nil {
		return fmt.Sprintf("%s:%d", p.Kind, *p.UID)
	}
	return p.Kind + ":" + p.Display
}

func withIdempotency(srv *server.Server, conn *server.Conn, method string, payload []byte, fn func() (any, error)) (any, error) {
	var env struct {
		IdempotencyKey string `json:"idempotency_key"`
	}
	_ = json.Unmarshal(payload, &env)
	pk := principalKey(conn)
	if env.IdempotencyKey != "" {
		if cached, ok, err := srv.CheckIdempotency(pk, method, env.IdempotencyKey); err != nil {
			return nil, err
		} else if ok {
			return cached, nil
		}
	}
	res, err := fn()
	if err != nil {
		return nil, err
	}
	if env.IdempotencyKey != "" {
		srv.StoreIdempotency(pk, method, env.IdempotencyKey, res)
	}
	return res, nil
}

func (r *Router) callInfoFor(srv *server.Server, conn *server.Conn, sess *server.Session, blockID string) server.CallInfo {
	uid := peerUIDFromConn(conn)
	cid := conn.ClientID()
	return server.CallInfo{
		SessionID: sess.ID,
		BlockID:   blockID,
		ClientID:  cid,
		PeerUID:   uid,
		Ticket: func(dataRefID, subprotocol string) (string, uint32, error) {
			t, err := r.hub.IssueTicket(cid, uid, sess.ID, blockID, dataRefID, subprotocol)
			if err != nil {
				return "", 0, err
			}
			return t.String(), protocol.RetentionMS, nil
		},
	}
}

func (r *Router) handleM2(ctx context.Context, srv *server.Server, conn *server.Conn, method string, payload []byte) (any, bool, error) {
	switch method {
	// ---- Session layout / layers / focus / move ----
	case "session.new_layer":
		res, err := withIdempotency(srv, conn, method, payload, func() (any, error) {
			var req struct {
				SessionID string     `json:"session_id"`
				WindowID  string     `json:"window_id"`
				Bounds    *[4]float64 `json:"bounds"`
				Layout    json.RawMessage `json:"layout"`
				Focus     *bool      `json:"focus"`
			}
			if err := json.Unmarshal(payload, &req); err != nil {
				return nil, server.ErrBadRequest("input: decoding: " + err.Error())
			}
			// C17: bounds and layout are required at runtime.
			var missing []string
			if req.Bounds == nil {
				missing = append(missing, `"bounds"`)
			}
			if len(req.Layout) == 0 || string(req.Layout) == "null" {
				missing = append(missing, `"layout"`)
			}
			if len(missing) > 0 {
				return nil, server.ErrBadRequest(fmt.Sprintf("validating input: validating root: required: missing properties: [%s]", strings.Join(missing, ", ")))
			}
			sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
			if err != nil {
				return nil, err
			}
			lid, bids, rev, err := srv.NewLayer(sess, req.WindowID, *req.Bounds, req.Layout, req.Focus, conn.ClientID(), srv.IsAttached(conn, sess.ID))
			if err != nil {
				return nil, err
			}
			return map[string]any{"layer_id": lid, "block_ids": bids, "revision": rev}, nil
		})
		return res, true, err

	case "session.close_layer":
		var req struct {
			SessionID string `json:"session_id"`
			LayerID   string `json:"layer_id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		rev, err := srv.CloseLayer(sess, req.LayerID)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"revision": rev}, true, nil

	case "session.raise_layer":
		var req struct {
			SessionID string `json:"session_id"`
			LayerID   string `json:"layer_id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		rev, err := srv.RaiseLayer(sess, req.LayerID)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"revision": rev}, true, nil

	case "session.lower_layer":
		var req struct {
			SessionID string `json:"session_id"`
			LayerID   string `json:"layer_id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		rev, err := srv.LowerLayer(sess, req.LayerID)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"revision": rev}, true, nil

	case "session.resize_layer":
		var req struct {
			SessionID string     `json:"session_id"`
			LayerID   string     `json:"layer_id"`
			Bounds    [4]float64 `json:"bounds"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		rev, err := srv.ResizeLayer(sess, req.LayerID, req.Bounds)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"revision": rev}, true, nil

	case "session.set_layer_state":
		var req struct {
			SessionID string `json:"session_id"`
			LayerID   string `json:"layer_id"`
			State     string `json:"state"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		rev, err := srv.SetLayerState(sess, req.LayerID, req.State)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"revision": rev}, true, nil

	case "session.float_block":
		var req struct {
			SessionID string     `json:"session_id"`
			BlockID   string     `json:"block_id"`
			Bounds    [4]float64 `json:"bounds"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if req.Bounds[2] == 0 && req.Bounds[3] == 0 {
			req.Bounds = [4]float64{0.1, 0.1, 0.6, 0.6}
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		lid, rev, err := srv.FloatBlock(sess, req.BlockID, req.Bounds)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"layer_id": lid, "revision": rev}, true, nil

	case "session.detach_block":
		var req struct {
			SessionID string `json:"session_id"`
			BlockID   string `json:"block_id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		rev, err := srv.DetachBlock(sess, req.BlockID)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"revision": rev}, true, nil

	case "session.swap_blocks":
		var req struct {
			SessionID string `json:"session_id"`
			BlockA    string `json:"block_a"`
			BlockB    string `json:"block_b"`
			BlockID   string `json:"block_id"`
			OtherID   string `json:"other_block_id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		a, b := req.BlockA, req.BlockB
		if a == "" {
			a = req.BlockID
		}
		if b == "" {
			b = req.OtherID
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		rev, err := srv.SwapBlocks(sess, a, b)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"revision": rev}, true, nil

	case "session.move_block":
		var req struct {
			SessionID string  `json:"session_id"`
			BlockID   string  `json:"block_id"`
			WindowID  string  `json:"window_id"`
			AnchorID  string  `json:"anchor_id"`
			Direction string  `json:"direction"`
			Side      string  `json:"side"`
			Ratio     float64 `json:"ratio"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		rev, err := srv.MoveBlock(sess, req.BlockID, req.WindowID, req.AnchorID, req.Direction, req.Side == "before", req.Ratio)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"revision": rev}, true, nil

	case "session.move_window":
		var req struct {
			SessionID string `json:"session_id"`
			WindowID  string `json:"window_id"`
			Index     int    `json:"index"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		rev, err := srv.MoveWindow(sess, req.WindowID, req.Index)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"revision": rev}, true, nil

	case "session.transfer_window":
		var req struct {
			SessionID       string `json:"session_id"`
			TargetSessionID string `json:"target_session_id"`
			WindowID        string `json:"window_id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		src, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		dst, ok := srv.SessionByID(req.TargetSessionID)
		if !ok {
			return nil, true, server.ErrSessionNotFound(req.TargetSessionID)
		}
		sRev, dRev, err := srv.TransferWindow(src, dst, req.WindowID)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"source_revision": sRev, "target_revision": dRev}, true, nil

	case "session.move":
		var req struct {
			SessionID string `json:"session_id"`
			Index     int    `json:"index"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if err := srv.MoveSession(req.SessionID, req.Index); err != nil {
			return nil, true, err
		}
		return map[string]any{}, true, nil

	case "session.focus_direction":
		var req struct {
			SessionID string `json:"session_id"`
			Direction string `json:"direction"`
			Wrap      bool   `json:"wrap"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		bid, rev, err := srv.FocusDirection(sess, req.Direction, req.Wrap)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"block_id": bid, "revision": rev}, true, nil

	case "session.focus_next_pane":
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(payload, &req)
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		bid, rev, err := srv.FocusCyclePane(sess, 1)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"block_id": bid, "revision": rev}, true, nil

	case "session.focus_previous_pane":
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(payload, &req)
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		bid, rev, err := srv.FocusCyclePane(sess, -1)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"block_id": bid, "revision": rev}, true, nil

	case "session.focus_next_window":
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(payload, &req)
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		wid, rev, err := srv.FocusCycleWindow(sess, 1)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"window_id": wid, "revision": rev}, true, nil

	case "session.focus_previous_window":
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(payload, &req)
		sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, true, err
		}
		wid, rev, err := srv.FocusCycleWindow(sess, -1)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"window_id": wid, "revision": rev}, true, nil

	case "focus_history.reverse":
		sid, wid, bid, err := srv.FocusHistoryReverse(conn.ClientID())
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"session_id": sid, "window_id": wid, "block_id": bid}, true, nil

	// ---- block.event ----
	case "block.event":
		var req struct {
			SessionID string         `json:"session_id"`
			BlockID   string         `json:"block_id"`
			Event     map[string]any `json:"event"`
			Type      string         `json:"type"`
			Payload   map[string]any `json:"payload"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if req.BlockID == "" {
			return nil, true, server.ErrBadRequest("input: validating: block_id is required")
		}
		var sess *server.Session
		var b *server.Block
		var ok bool
		if req.SessionID != "" {
			var err error
			sess, err = r.requireSessionAccess(srv, conn, req.SessionID)
			if err != nil {
				return nil, true, err
			}
			b, ok = srv.BlockByID(sess, req.BlockID)
		} else {
			sess, b, ok = srv.FindBlock(req.BlockID)
		}
		if !ok {
			return nil, true, server.ErrBlockNotFound(req.BlockID)
		}
		evType := req.Type
		evPayload := req.Payload
		if req.Event != nil {
			if t, ok := req.Event["type"].(string); ok {
				evType = t
			}
			if p, ok := req.Event["payload"].(map[string]any); ok {
				evPayload = p
			} else {
				evPayload = map[string]any{}
				for k, v := range req.Event {
					if k != "type" {
						evPayload[k] = v
					}
				}
			}
		}
		if evType == "" {
			return nil, true, server.ErrBadRequest("input: validating: event type is required")
		}
		// Forward paste/text events into the block's input method when applicable.
		if evType == "paste" {
			if text, ok := evPayload["text"].(string); ok {
				args, _ := json.Marshal(map[string]any{"parts": []map[string]any{{"paste": text}}})
				_, _ = srv.CallBlockMethod(server.WithCallInfo(ctx, r.callInfoFor(srv, conn, sess, b.ID)), sess, b.ID, "input", args)
			}
		}
		srv.BlockEvent(sess.ID, b.ID, b.CreatorName, evType, evPayload)
		return map[string]any{}, true, nil

	// ---- client.* ----
	case "client.undo_close":
		res, err := srv.UndoClose(principalKey(conn))
		if err != nil {
			return nil, true, err
		}
		return res, true, nil

	case "client.keymap":
		return map[string]any{
			"generation":  0,
			"bindings":    []any{},
			"diagnostics": []any{},
			"actions":     []any{},
		}, true, nil

	case "client.action":
		var req struct {
			Action string         `json:"action"`
			Args   map[string]any `json:"args"`
		}
		_ = json.Unmarshal(payload, &req)
		return map[string]any{"handled": false, "action": req.Action}, true, nil

	case "client.key":
		var req struct {
			SessionID string `json:"session_id"`
			BlockID   string `json:"block_id"`
			Key       struct {
				Key    string `json:"key"`
				Mods   string `json:"mods"`
				Text   string `json:"text"`
				Action string `json:"action"`
			} `json:"key"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if req.Key.Action == "release" {
			return map[string]any{"handled": false}, true, nil
		}
		if req.SessionID != "" && req.BlockID != "" {
			if sess, ok := srv.SessionByID(req.SessionID); ok {
				var part map[string]any
				if req.Key.Text != "" {
					part = map[string]any{"text": req.Key.Text}
				} else if req.Key.Key != "" {
					k := req.Key.Key
					if req.Key.Mods != "" {
						k = req.Key.Mods + "+" + k
					}
					part = map[string]any{"key": k}
				}
				if part != nil {
					args, _ := json.Marshal(map[string]any{"parts": []map[string]any{part}})
					if _, err := srv.CallBlockMethod(server.WithCallInfo(ctx, r.callInfoFor(srv, conn, sess, req.BlockID)), sess, req.BlockID, "input", args); err == nil {
						return map[string]any{"handled": true}, true, nil
					}
				}
			}
		}
		return map[string]any{"handled": false}, true, nil

	case "client.perform", "client.reply", "client.set_script":
		return map[string]any{}, true, nil

	// ---- hosts.* ----
	case "hosts.list":
		return map[string]any{"hosts": srv.ListHosts()}, true, nil

	case "hosts.put":
		var req struct {
			Host    *server.HostEntry `json:"host"`
			ID      string            `json:"id"`
			Label   string            `json:"label"`
			Address string            `json:"address"`
			User    string            `json:"user"`
			Options map[string]string `json:"options"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		entry := server.HostEntry{ID: req.ID, Label: req.Label, Address: req.Address, User: req.User, Options: req.Options}
		if req.Host != nil {
			entry = *req.Host
		}
		saved, err := srv.PutHost(entry)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"host": saved}, true, nil

	case "hosts.remove":
		var req struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		removed, err := srv.RemoveHost(req.ID)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"removed": removed}, true, nil

	// ---- target.complete ----
	case "target.complete":
		var req struct {
			Kinds  []string `json:"kinds"`
			Prefix string   `json:"prefix"`
		}
		_ = json.Unmarshal(payload, &req)
		if len(req.Kinds) == 0 {
			req.Kinds = []string{"session"}
		}
		prefLower := strings.ToLower(req.Prefix)
		completions := make([]map[string]any, 0)
		for _, kind := range req.Kinds {
			switch kind {
			case "session":
				for _, s := range srv.SessionList() {
					if s.Label != "" && (req.Prefix == "" || strings.HasPrefix(strings.ToLower(s.Label), prefLower)) {
						completions = append(completions, map[string]any{
							"value":  s.Label,
							"form":   "label",
							"target": map[string]any{"kind": "session", "session_id": s.ID, "label": s.Label},
						})
					}
					short := ids.Short(s.ID)
					if req.Prefix == "" || strings.HasPrefix(short, prefLower) {
						completions = append(completions, map[string]any{
							"value":  short,
							"form":   "id",
							"target": map[string]any{"kind": "session", "session_id": s.ID, "label": s.Label},
						})
					}
				}
			}
		}
		return map[string]any{"completions": completions}, true, nil

	// ---- server.* (M2 / config / pairing / tailscale / apple) ----
	case "server.config_reload":
		return map[string]any{"reloaded": true, "diagnostics": []any{}}, true, nil

	case "server.plugin_restart":
		return map[string]any{"restarted": true}, true, nil

	case "server.apple.privacy_status":
		return map[string]any{"supported": false}, true, nil

	case "server.apple.grant_file_access":
		return nil, true, server.ErrBadRequest("not supported on this platform")

	case "server.pairing.open", "server.pairing.confirm", "server.pairing.reject", "server.pairing.close", "server.pairing.remove":
		return map[string]any{"state": "disabled"}, true, nil

	case "server.tailscale.enable", "server.tailscale.disable", "server.tailscale.login", "server.tailscale.logout", "server.tailscale.rename":
		return map[string]any{"enabled": false, "state": "stopped"}, true, nil
	}
	return nil, false, nil
}

func (r *Router) schemaHelpAll() map[string]any {
	doc, err := schema.HelpAllPayload()
	if err != nil {
		return map[string]any{"methods": []any{}, "block_types": []any{}}
	}
	return doc
}

func (r *Router) schemaCreatorList(srv *server.Server) map[string]any {
	crs, err := schema.Creators()
	if err != nil {
		return map[string]any{"creators": []any{}}
	}
	hostID := srv.HostID()
	out := make([]map[string]any, 0, len(crs))
	for _, c := range crs {
		out = append(out, map[string]any{
			"name":        c.Name,
			"title":       c.Title,
			"description": c.Description,
			"host_id":     hostID,
			"flavors":     c.Flavors,
			"api":         c.API,
		})
	}
	return map[string]any{"creators": out}
}
