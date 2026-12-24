// Package api implements the control channel method router for Portal.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rvabraham/portal/internal/blockplugin"
	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/clipboard"
	"github.com/rvabraham/portal/internal/ids"
	"github.com/rvabraham/portal/internal/lua"
	"github.com/rvabraham/portal/internal/pairing"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/tailscale"
)

// Router implements server.Router.
type Router struct {
	hub          *server.DataHub
	cfgMgr       *lua.ConfigManager
	plugMgr      *blockplugin.Manager
	pairingMgr   *pairing.Manager
	tailscaleMgr *tailscale.Manager
	clipboard    *clipboard.Store
}

// NewRouter creates a control API router backed by hub.
func NewRouter(hub *server.DataHub) *Router {
	return &Router{hub: hub}
}

func (r *Router) MethodKnown(method string) bool {
	return schema.IsKnownMethod(method)
}

// Handle dispatches a single control request.
func (r *Router) Handle(ctx context.Context, srv *server.Server, conn *server.Conn, method string, payload []byte) (any, error) {
	if len(payload) == 0 {
		payload = []byte("{}")
	}

	switch method {
	case "server.status":
		st := srv.Status()
		if conn != nil && conn.APIRevision() > 0 && conn.APIRevision() < 66 {
			st.Pairing = stripPairingGuests(st.Pairing)
		}
		return st, nil
	case "server.version":
		return r.serverVersion(), nil
	case "server.whoami":
		return r.serverWhoami(srv, conn), nil
	case "server.stop":
		go srv.Stop()
		return map[string]any{}, nil

	case "session.create":
		return withIdempotency(srv, conn, method, payload, func() (any, error) {
			return r.sessionCreate(srv, payload)
		})
	case "session.list":
		return r.sessionList(srv), nil
	case "session.attach":
		return r.sessionAttach(srv, conn, payload)
	case "session.attach_all":
		return r.sessionAttachAll(srv, conn, payload)
	case "session.bootstrap":
		return r.sessionBootstrap(srv, conn, payload)
	case "session.detach":
		return r.sessionDetach(srv, conn, payload)
	case "session.destroy":
		return r.sessionDestroy(srv, conn, payload)
	case "session.view":
		return r.sessionView(srv, conn, payload)
	case "session.list_blocks":
		return r.sessionListBlocks(srv, conn, payload)
	case "session.list_clients":
		return r.sessionListClients(srv, conn, payload)
	case "session.new_window":
		return withIdempotency(srv, conn, method, payload, func() (any, error) {
			return r.sessionNewWindow(srv, conn, payload)
		})
	case "session.new_split":
		return withIdempotency(srv, conn, method, payload, func() (any, error) {
			return r.sessionNewSplit(srv, conn, payload)
		})
	case "session.new_block":
		return withIdempotency(srv, conn, method, payload, func() (any, error) {
			return r.sessionNewBlock(srv, conn, payload)
		})
	case "session.open_items":
		return withIdempotency(srv, conn, method, payload, func() (any, error) {
			return r.sessionOpenItems(ctx, srv, conn, payload)
		})
	case "session.focus_block":
		return r.sessionFocusBlock(srv, conn, payload)
	case "session.focus_window":
		return r.sessionFocusWindow(srv, conn, payload)
	case "session.zoom_block":
		return r.sessionZoomBlock(srv, conn, payload)
	case "session.resize_pane":
		return r.sessionResizePane(srv, conn, payload)
	case "session.close_window":
		return r.sessionCloseWindow(srv, conn, payload)
	case "session.set_label":
		return r.sessionSetLabel(srv, conn, payload)
	case "session.set_window_label":
		return r.sessionSetWindowLabel(srv, conn, payload)
	case "session.set_block_label":
		return r.sessionSetBlockLabel(srv, conn, payload)
	case "session.own_block":
		return r.sessionOwnBlock(srv, conn, payload)
	case "session.disown_block":
		return r.sessionDisownBlock(srv, conn, payload)
	case "session.describe_block":
		return r.sessionDescribeBlock(srv, conn, payload)
	case "session.help":
		return r.schemaHelpAll(), nil

	case "block.close":
		return r.blockClose(srv, conn, payload)
	case "block.method":
		return r.blockMethod(ctx, srv, conn, payload)
	case "block_creator.list":
		return r.schemaCreatorList(srv, conn), nil

	case "client.list":
		return map[string]any{"clients": srv.ClientRecords()}, nil
	case "client.inspect":
		return r.clientInspect(srv, conn, payload)
	case "client.set_label":
		return r.clientSetLabel(srv, conn, payload)

	case "data.connect":
		return r.dataConnect(srv, conn, payload)
	case "target.resolve":
		return r.targetResolve(srv, payload)
	case "help.all":
		return r.schemaHelpAll(), nil
	}

	if res, handled, err := r.handleM4(ctx, srv, conn, method, payload); handled {
		return res, err
	}
	if res, handled, err := r.handleM3(ctx, srv, conn, method, payload); handled {
		return res, err
	}
	if res, handled, err := r.handleM2(ctx, srv, conn, method, payload); handled {
		return res, err
	}

	// Dynamic creator method invocation: <creator>.<short>
	if idx := strings.LastIndexByte(method, '.'); idx > 0 {
		creatorName := method[:idx]
		short := method[idx+1:]
		if _, ok := srv.Registry().Creator(creatorName); ok {
			return r.creatorMethod(ctx, srv, conn, creatorName, short, payload)
		}
	}

	return nil, server.ErrMethodNotFound(method)
}

func (r *Router) serverVersion() map[string]any {
	out := map[string]any{
		"rex_version":      brand.RexVersion,
		"platform":         brand.Platform,
		"dirty":            brand.IsDirty != "",
		"api_revision":     brand.APIRevision,
		"api_min_revision": brand.APIMinRevision,
	}
	if brand.Commit != "" {
		out["commit"] = brand.Commit
	}
	if brand.BuiltAt != "" {
		out["built_at"] = brand.BuiltAt
	}
	return out
}

func (r *Router) serverWhoami(srv *server.Server, conn *server.Conn) map[string]any {
	return map[string]any{
		"client_id": conn.ClientID(),
		"principal": conn.Principal(),
		"host_id":   srv.HostID(),
	}
}

type sessionEntry struct {
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
}

func (r *Router) sessionList(srv *server.Server) map[string]any {
	list := srv.SessionList()
	out := make([]sessionEntry, 0, len(list))
	for _, s := range list {
		out = append(out, sessionEntry{SessionID: s.ID, Label: s.Label})
	}
	return map[string]any{"sessions": out}
}

func (r *Router) sessionCreate(srv *server.Server, payload []byte) (any, error) {
	var req struct {
		Label          string `json:"label"`
		InitialWindows []struct {
			WindowLabel string          `json:"window_label"`
			Layout      json.RawMessage `json:"layout"`
		} `json:"initial_windows"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	if len(req.Label) > 128 {
		return nil, server.ErrBadRequest("input: validating: label is too long")
	}

	sess, err := srv.CreateSession(req.Label)
	if err != nil {
		return nil, err
	}
	type initWin struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
		Revision uint64   `json:"revision"`
	}
	var wins []initWin
	for _, iw := range req.InitialWindows {
		wid, bids, rev, err := srv.NewWindow(sess, iw.WindowLabel, iw.Layout, nil, "", false)
		if err != nil {
			srv.RemoveFailedSession(sess)
			return nil, err
		}
		wins = append(wins, initWin{WindowID: wid, BlockIDs: bids, Revision: rev})
	}
	srv.EmitSessionCreated(sess)
	resp := map[string]any{
		"session_id": sess.ID,
	}
	if len(wins) > 0 {
		resp["initial_windows"] = wins
	}
	return resp, nil
}

func (r *Router) sessionAttach(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil || req.SessionID == "" {
		return nil, server.ErrBadRequest("input: validating: session_id is required")
	}
	sess, ok := srv.SessionByID(req.SessionID)
	if !ok {
		return nil, server.ErrSessionNotFound(req.SessionID)
	}
	srv.Attach(conn, sess)
	return map[string]any{
		"client_id": conn.ClientID(),
		"view":      srv.View(sess),
	}, nil
}

func (r *Router) sessionAttachAll(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		EventScope string `json:"event_scope"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	if req.EventScope != "session" && req.EventScope != "all" {
		return nil, server.ErrBadRequest(`input: validating: event_scope must be "session" or "all"`)
	}
	srv.SetEventScope(conn, req.EventScope)
	return r.sessionList(srv), nil
}

func (r *Router) sessionBootstrap(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		EventScope         string   `json:"event_scope"`
		PreferredSessionID string   `json:"preferred_session_id"`
		AttachSessionIDs   *[]string `json:"attach_session_ids"`
		DataTickets        []struct {
			CreatorName string `json:"creator_name"`
			DataRefID   string `json:"data_ref_id"`
			Subprotocol string `json:"subprotocol"`
		} `json:"data_tickets"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	if req.EventScope != "session" && req.EventScope != "all" {
		return nil, server.ErrBadRequest(`input: validating: event_scope must be "session" or "all"`)
	}
	if len(req.DataTickets) > 8 {
		return nil, server.ErrBadRequest("input: validating: at most 8 data_tickets entries")
	}
	srv.SetEventScope(conn, req.EventScope)

	allSessions := srv.SessionList()
	entries := make([]sessionEntry, 0, len(allSessions))
	for _, s := range allSessions {
		entries = append(entries, sessionEntry{SessionID: s.ID, Label: s.Label})
	}

	type attachedEntry struct {
		Session sessionEntry        `json:"session"`
		View    server.ViewResponse `json:"view"`
	}
	st := srv.Status()
	if conn != nil && conn.APIRevision() > 0 && conn.APIRevision() < 66 {
		st.Pairing = stripPairingGuests(st.Pairing)
	}
	resp := map[string]any{
		"client_id":     conn.ClientID(),
		"server_status": st,
		"attach_all":    map[string]any{"sessions": entries},
	}

	var attached []*server.Session
	if req.AttachSessionIDs != nil {
		seen := map[string]bool{}
		list := make([]attachedEntry, 0)
		for _, sid := range *req.AttachSessionIDs {
			if seen[sid] {
				continue
			}
			seen[sid] = true
			if sess, ok := srv.SessionByID(sid); ok {
				srv.Attach(conn, sess)
				attached = append(attached, sess)
				list = append(list, attachedEntry{
					Session: sessionEntry{SessionID: sess.ID, Label: sess.Label},
					View:    srv.View(sess),
				})
			}
		}
		resp["selected_session"] = nil
		resp["attached_sessions"] = list
	} else {
		var chosen *server.Session
		if req.PreferredSessionID != "" {
			if sess, ok := srv.SessionByID(req.PreferredSessionID); ok {
				chosen = sess
			}
		}
		if chosen == nil && len(allSessions) > 0 {
			chosen = allSessions[0]
		}
		if chosen != nil {
			srv.Attach(conn, chosen)
			attached = append(attached, chosen)
			resp["selected_session"] = attachedEntry{
				Session: sessionEntry{SessionID: chosen.ID, Label: chosen.Label},
				View:    srv.View(chosen),
			}
		} else {
			resp["selected_session"] = nil
		}
	}

	if len(req.DataTickets) > 0 && len(attached) > 0 {
		type ticketOut struct {
			SessionID   string `json:"session_id"`
			BlockID     string `json:"block_id"`
			DataRefID   string `json:"data_ref_id"`
			Subprotocol string `json:"subprotocol,omitempty"`
			Ticket      string `json:"ticket"`
			ExpiresInMS int    `json:"expires_in_ms"`
		}
		var tickets []ticketOut
		uid := peerUIDFromConn(conn)
		for _, sess := range attached {
			blocks := srv.ListBlocks(sess)
			for _, b := range blocks.Blocks {
				if b.Placement != "placed" {
					continue
				}
				for _, want := range req.DataTickets {
					if b.CreatorName != want.CreatorName {
						continue
					}
					if !srv.BlockDataRef(sess, b.BlockID, want.DataRefID) {
						continue
					}
					tok, err := r.hub.IssueTicket(conn.ClientID(), uid, sess.ID, b.BlockID, want.DataRefID, want.Subprotocol)
					if err != nil {
						continue
					}
					tickets = append(tickets, ticketOut{
						SessionID:   sess.ID,
						BlockID:     b.BlockID,
						DataRefID:   want.DataRefID,
						Subprotocol: want.Subprotocol,
						Ticket:      tok.String(),
						ExpiresInMS: protocol.TicketLifetimeMS,
					})
				}
			}
		}
		if len(tickets) > 0 {
			resp["data_tickets"] = tickets
		}
	}

	return resp, nil
}

func (r *Router) sessionDetach(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil || req.SessionID == "" {
		return nil, server.ErrBadRequest("input: validating: session_id is required")
	}
	if sess, ok := srv.SessionByID(req.SessionID); ok {
		srv.Detach(conn, sess)
	}
	return map[string]any{}, nil
}

func (r *Router) sessionDestroy(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil || req.SessionID == "" {
		return nil, server.ErrBadRequest("input: validating: session_id is required")
	}
	sess, ok := srv.SessionByID(req.SessionID)
	if !ok {
		return nil, server.ErrSessionNotFound(req.SessionID)
	}
	if !srv.HasSessionAccess(conn, sess.ID) {
		return nil, server.ErrConflict("connection is not attached to session")
	}
	if err := srv.DestroySession(sess); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (r *Router) requireSessionAccess(srv *server.Server, conn *server.Conn, sessionID string) (*server.Session, error) {
	if sessionID == "" {
		return nil, server.ErrBadRequest("input: validating: session_id is required")
	}
	sess, ok := srv.SessionByID(sessionID)
	if !ok {
		return nil, server.ErrSessionNotFound(sessionID)
	}
	if !srv.HasSessionAccess(conn, sess.ID) {
		return nil, server.ErrConflict("connection is not attached to session")
	}
	return sess, nil
}

func (r *Router) sessionView(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	return srv.View(sess), nil
}

func (r *Router) sessionListBlocks(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	return srv.ListBlocks(sess), nil
}

func (r *Router) sessionListClients(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"clients": srv.SessionClientRecords(sess)}, nil
}

func (r *Router) sessionNewWindow(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID   string          `json:"session_id"`
		WindowLabel string          `json:"window_label"`
		Layout      json.RawMessage `json:"layout"`
		Focus       *bool           `json:"focus"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	wid, bids, rev, err := srv.NewWindow(sess, req.WindowLabel, req.Layout, req.Focus, conn.ClientID(), srv.IsAttached(conn, sess.ID))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"window_id": wid,
		"block_ids": bids,
		"revision":  rev,
	}, nil
}

func (r *Router) sessionNewSplit(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string          `json:"session_id"`
		AnchorID  *string         `json:"anchor_id"`
		WindowID  *string         `json:"window_id"`
		Direction string          `json:"direction"`
		Side      string          `json:"side"`
		Ratio     *float64        `json:"ratio"`
		Layout    json.RawMessage `json:"layout"`
		Focus     *bool           `json:"focus"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	focus := true
	if req.Focus != nil {
		focus = *req.Focus
	}
	if req.Side == "" {
		req.Side = "after"
	}
	return srv.NewSplit(sess, req.AnchorID, req.WindowID, req.Direction, req.Side, req.Ratio, req.Layout, focus, conn.ClientID(), srv.IsAttached(conn, sess.ID))
}

func (r *Router) sessionNewBlock(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string          `json:"session_id"`
		Flavor    string          `json:"flavor"`
		Options   json.RawMessage `json:"options"`
		Label     string          `json:"label"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	flavor := req.Flavor
	if _, ok := srv.Registry().CreatorForFlavor(flavor); !ok {
		if cr, cok := srv.Registry().Creator(flavor); cok {
			if fls := cr.Flavors(); len(fls) > 0 {
				flavor = fls[0].Flavor
			}
		}
	}
	b, err := srv.CreateBlock(sess, flavor, req.Options, req.Label)
	if err != nil {
		return nil, err
	}
	return map[string]any{"block_id": b.ID}, nil
}

func (r *Router) sessionOpenItems(ctx context.Context, srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string            `json:"session_id"`
		Items     []server.OpenItem `json:"items"`
		Index     int               `json:"index"`
		Opener    string            `json:"opener"`
		With      string            `json:"with"`
		Direction string            `json:"direction"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest("input: decoding: " + err.Error())
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	return srv.OpenItems(ctx, sess, server.OpenItemsRequest{
		Items:     req.Items,
		Index:     req.Index,
		Opener:    req.Opener,
		With:      req.With,
		Direction: req.Direction,
		OwnerID:   conn.ClientID(),
		Attached:  srv.IsAttached(conn, sess.ID),
	})
}

func (r *Router) sessionFocusBlock(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
		BlockID   string `json:"block_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	rev, err := srv.FocusBlock(sess, req.BlockID)
	if err != nil {
		return nil, err
	}
	srv.RecordFocus(conn.ClientID(), sess.ID, "", req.BlockID)
	return map[string]any{"revision": rev}, nil
}

func (r *Router) sessionFocusWindow(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
		WindowID  string `json:"window_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	rev, err := srv.FocusWindow(sess, req.WindowID)
	if err != nil {
		return nil, err
	}
	srv.RecordSessionActiveFocus(conn.ClientID(), sess)
	return map[string]any{"revision": rev}, nil
}

func (r *Router) sessionZoomBlock(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string  `json:"session_id"`
		BlockID   *string `json:"block_id"`
		WindowID  *string `json:"window_id"`
		Zoom      *bool   `json:"zoom"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	bid, zoomed, rev, err := srv.ZoomBlock(sess, req.BlockID, req.WindowID, req.Zoom)
	if err != nil {
		return nil, err
	}
	return map[string]any{"block_id": bid, "zoomed": zoomed, "revision": rev}, nil
}

func (r *Router) sessionResizePane(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string  `json:"session_id"`
		Direction string  `json:"direction"`
		BeforeID  string  `json:"before_id"`
		AfterID   string  `json:"after_id"`
		Ratio     float64 `json:"ratio"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	rev, err := srv.ResizePane(sess, req.Direction, req.BeforeID, req.AfterID, req.Ratio)
	if err != nil {
		return nil, err
	}
	return map[string]any{"revision": rev}, nil
}

func (r *Router) sessionCloseWindow(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID       string  `json:"session_id"`
		WindowID        *string `json:"window_id"`
		UndoableForSecs int     `json:"undoable_for_secs"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	if req.UndoableForSecs > 0 && req.WindowID != nil {
		rev, err := srv.ParkWindowForUndo(principalKey(conn), sess, *req.WindowID, req.UndoableForSecs)
		if err != nil {
			return nil, err
		}
		return map[string]any{"revision": rev}, nil
	}
	rev, err := srv.CloseWindow(sess, req.WindowID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"revision": rev}, nil
}

func (r *Router) sessionSetLabel(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
		Label     string `json:"label"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	rev, err := srv.SetSessionLabel(sess, req.Label)
	if err != nil {
		return nil, err
	}
	return map[string]any{"revision": rev}, nil
}

func (r *Router) sessionSetWindowLabel(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string  `json:"session_id"`
		WindowID  *string `json:"window_id"`
		Label     string  `json:"label"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	rev, err := srv.SetWindowLabel(sess, req.WindowID, req.Label)
	if err != nil {
		return nil, err
	}
	return map[string]any{"revision": rev}, nil
}

func (r *Router) sessionSetBlockLabel(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string  `json:"session_id"`
		BlockID   *string `json:"block_id"`
		Label     string  `json:"label"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	rev, err := srv.SetBlockLabel(sess, req.BlockID, req.Label)
	if err != nil {
		return nil, err
	}
	return map[string]any{"revision": rev}, nil
}

func (r *Router) sessionOwnBlock(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
		BlockID   string `json:"block_id"`
		Mode      string `json:"mode"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	if !srv.IsAttached(conn, sess.ID) {
		return nil, server.ErrConflict("session.own_block requires session.attach")
	}
	if err := srv.OwnBlock(sess, req.BlockID, conn.ClientID(), req.Mode); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (r *Router) sessionDisownBlock(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
		BlockID   string `json:"block_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	if !srv.IsAttached(conn, sess.ID) {
		return nil, server.ErrConflict("session.disown_block requires session.attach")
	}
	if err := srv.DisownBlock(sess, req.BlockID, conn.ClientID()); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (r *Router) sessionDescribeBlock(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string `json:"session_id"`
		BlockID   string `json:"block_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
	}
	hideRev69 := conn != nil && conn.APIRevision() > 0 && conn.APIRevision() < 69
	for _, b := range srv.ListBlocks(sess).Blocks {
		if b.BlockID == req.BlockID {
			out := map[string]any{"block": b}
			if cr, ok := schema.CreatorByName(b.CreatorName); ok && len(cr.API) > 0 {
				apiRaw := cr.API
				if hideRev69 {
					apiRaw = stripCreatorAPIKeys(apiRaw)
				}
				out["api"] = apiRaw
			} else if cr, ok := srv.Registry().Creator(b.CreatorName); ok {
				capi := cr.API()
				methods := map[string]any{}
				for _, md := range capi.Methods {
					mm := map[string]any{"description": md.Description}
					if len(md.ArgsSchema) > 0 {
						mm["input_schema"] = md.ArgsSchema
					}
					if len(md.OutSchema) > 0 {
						mm["output_schema"] = md.OutSchema
					}
					if !hideRev69 && md.Action != nil {
						mm["action"] = md.Action
					}
					methods[md.Name] = mm
				}
				events := capi.Events
				if events == nil {
					events = map[string]json.RawMessage{}
				}
				apiObj := map[string]any{"methods": methods, "events": events}
				if !hideRev69 && len(capi.Keys) > 0 {
					apiObj["keys"] = capi.Keys
				}
				out["api"] = apiObj
			}
			return out, nil
		}
	}
	return nil, server.ErrBlockNotFound(req.BlockID)
}

func (r *Router) blockClose(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID       string  `json:"session_id"`
		BlockID         *string `json:"block_id"`
		WindowID        *string `json:"window_id"`
		KeepLast        bool    `json:"keep_last"`
		UndoableForSecs int     `json:"undoable_for_secs"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	var sess *server.Session
	var err error
	if req.SessionID != "" {
		sess, err = r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, err
		}
	} else if req.BlockID != nil {
		var ok bool
		sess, _, ok = srv.FindBlock(*req.BlockID)
		if !ok {
			return nil, server.ErrBlockNotFound(*req.BlockID)
		}
	} else {
		return nil, server.ErrBadRequest("input: validating: session_id or block_id is required")
	}
	if req.UndoableForSecs > 0 && req.BlockID != nil {
		rev, err := srv.ParkBlockForUndo(principalKey(conn), sess, *req.BlockID, req.UndoableForSecs)
		if err != nil {
			return nil, err
		}
		return map[string]any{"block_id": *req.BlockID, "revision": rev}, nil
	}
	bid, rev, err := srv.CloseBlock(sess, req.BlockID, req.WindowID, req.KeepLast, conn.ClientID(), srv.IsAttached(conn, sess.ID), req.UndoableForSecs)
	if err != nil {
		return nil, err
	}
	return map[string]any{"block_id": bid, "revision": rev}, nil
}

func (r *Router) blockMethod(ctx context.Context, srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string          `json:"session_id"`
		BlockID   string          `json:"block_id"`
		Method    string          `json:"method"`
		Args      json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	if req.BlockID == "" || req.Method == "" {
		return nil, server.ErrBadRequest("input: validating: block_id and method are required")
	}
	var sess *server.Session
	var err error
	if req.SessionID != "" {
		sess, err = r.requireSessionAccess(srv, conn, req.SessionID)
		if err != nil {
			return nil, err
		}
	} else {
		var ok bool
		sess, _, ok = srv.FindBlock(req.BlockID)
		if !ok {
			return nil, server.ErrBlockNotFound(req.BlockID)
		}
	}
	short := req.Method
	if idx := strings.LastIndexByte(short, '.'); idx >= 0 {
		short = short[idx+1:]
	}
	ctx = server.WithCallInfo(ctx, r.callInfoFor(srv, conn, sess, req.BlockID))
	return srv.CallBlockMethod(ctx, sess, req.BlockID, short, req.Args)
}

func (r *Router) creatorMethod(ctx context.Context, srv *server.Server, conn *server.Conn, creatorName, short string, payload []byte) (any, error) {
	var env struct {
		SessionID string          `json:"session_id"`
		BlockID   string          `json:"block_id"`
		Args      json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	if env.BlockID == "" {
		return nil, server.ErrBadRequest("input: validating: block_id is required")
	}
	var sess *server.Session
	var err error
	if env.SessionID != "" {
		sess, err = r.requireSessionAccess(srv, conn, env.SessionID)
		if err != nil {
			return nil, err
		}
	} else {
		var ok bool
		sess, _, ok = srv.FindBlock(env.BlockID)
		if !ok {
			return nil, server.ErrBlockNotFound(env.BlockID)
		}
	}
	b, ok := srv.BlockByID(sess, env.BlockID)
	if !ok {
		return nil, server.ErrBlockNotFound(env.BlockID)
	}
	if b.CreatorName != creatorName {
		return nil, server.ErrConflict(fmt.Sprintf("%s.%s is for %s blocks, but block %s is a %s block", creatorName, short, creatorName, env.BlockID, b.CreatorName))
	}
	args := env.Args
	if len(args) == 0 {
		args = payload
	}
	ctx = server.WithCallInfo(ctx, r.callInfoFor(srv, conn, sess, env.BlockID))
	return srv.CallBlockMethod(ctx, sess, env.BlockID, short, args)
}

func (r *Router) blockCreatorList(srv *server.Server) map[string]any {
	reg := srv.Registry()
	names := reg.Names()
	creators := make([]map[string]any, 0, len(names))
	for _, name := range names {
		c, ok := reg.Creator(name)
		if !ok {
			continue
		}
		flavors := make([]map[string]any, 0, len(c.Flavors()))
		for _, f := range c.Flavors() {
			flavors = append(flavors, map[string]any{
				"name":           f.Name,
				"flavor":         f.Flavor,
				"title":          f.Title,
				"description":    f.Description,
				"options_schema": f.OptionsSchema,
				"ui":             f.UI,
				"drop":           f.Drop,
			})
		}
		creators = append(creators, map[string]any{
			"name":        c.Name(),
			"title":       c.Title(),
			"description": c.Description(),
			"flavors":     flavors,
		})
	}
	return map[string]any{"creators": creators}
}

func (r *Router) clientInspect(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(payload, &req)
	id := req.ClientID
	if id == "" {
		id = conn.ClientID()
	}
	rec, ok := srv.ClientRecordByID(id)
	if !ok {
		return nil, server.ErrNotFound(fmt.Sprintf("client %s not found", id))
	}
	out := map[string]any{"client": rec}
	if r.cfgMgr != nil {
		if acts := r.cfgMgr.ClientActions(id); len(acts) > 0 {
			if conn != nil && conn.APIRevision() > 0 && conn.APIRevision() < 69 {
				for i := range acts {
					acts[i].Keys = nil
				}
			}
			out["actions"] = acts
		}
	}
	return out, nil
}

func stripPairingGuests(v any) any {
	if v == nil {
		return nil
	}
	switch p := v.(type) {
	case pairing.Status:
		p.Guests = nil
		return p
	case *pairing.Status:
		if p == nil {
			return nil
		}
		cp := *p
		cp.Guests = nil
		return &cp
	default:
		return v
	}
}

func (r *Router) clientSetLabel(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		ClientID string `json:"client_id"`
		Label    string `json:"label"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	id := req.ClientID
	if id == "" {
		id = conn.ClientID()
	}
	rec, err := srv.SetClientLabel(id, req.Label)
	if err != nil {
		return nil, err
	}
	return map[string]any{"client": rec}, nil
}

func (r *Router) dataConnect(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID   string `json:"session_id"`
		BlockID     string `json:"block_id"`
		DataRefID   string `json:"data_ref_id"`
		Subprotocol string `json:"subprotocol"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	if req.SessionID == "" || req.BlockID == "" || req.DataRefID == "" {
		return nil, server.ErrBadRequest("input: validating: session_id, block_id, and data_ref_id are required")
	}
	sess, ok := srv.SessionByID(req.SessionID)
	if !ok {
		return nil, server.ErrSessionNotFound(req.SessionID)
	}
	if !srv.IsAttached(conn, sess.ID) {
		return nil, server.ErrConflict("data.connect requires session.attach")
	}
	if _, ok := srv.BlockByID(sess, req.BlockID); !ok {
		return nil, server.ErrBlockNotFound(req.BlockID)
	}
	tok, err := r.hub.IssueTicket(conn.ClientID(), peerUIDFromConn(conn), sess.ID, req.BlockID, req.DataRefID, req.Subprotocol)
	if err != nil {
		return nil, server.ErrInternal(err)
	}
	out := map[string]any{
		"ticket":        tok.String(),
		"expires_in_ms": protocol.TicketLifetimeMS,
	}
	if req.Subprotocol != "" {
		out["subprotocol"] = req.Subprotocol
	}
	return out, nil
}

type resolvedTarget struct {
	Kind      string `json:"kind"`
	SessionID string `json:"session_id,omitempty"`
	WindowID  string `json:"window_id,omitempty"`
	LayerID   string `json:"layer_id,omitempty"`
	BlockID   string `json:"block_id,omitempty"`
	ClientID  string `json:"client_id,omitempty"`
	Label     string `json:"label"`
	Ordinal   int    `json:"ordinal,omitempty"`
	Where     string `json:"where,omitempty"`
}

func (r *Router) targetResolve(srv *server.Server, payload []byte) (any, error) {
	var req struct {
		Kinds   []string `json:"kinds"`
		Queries []string `json:"queries"`
		Context *struct {
			SessionID string `json:"session_id"`
			BlockID   string `json:"block_id"`
			ClientID  string `json:"client_id"`
		} `json:"context"`
		Scope *struct {
			Session string `json:"session"`
			Window  string `json:"window"`
		} `json:"scope"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	if len(req.Kinds) == 0 {
		return nil, server.ErrBadRequest("input: validating: kinds is required")
	}
	seenKind := map[string]bool{}
	hasSession := false
	for _, k := range req.Kinds {
		if k != "session" && k != "window" && k != "block" && k != "client" {
			return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: unknown target kind %q", k))
		}
		if seenKind[k] {
			return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: duplicate target kind %q", k))
		}
		seenKind[k] = true
		if k == "session" {
			hasSession = true
		}
	}
	if seenKind["client"] && len(req.Kinds) > 1 {
		return nil, server.ErrBadRequest("input: validating: client kind must be requested alone")
	}
	if req.Scope != nil && hasSession && req.Scope.Session != "" {
		return nil, server.ErrBadRequest("input: validating: scope.session is not allowed when kinds includes session")
	}
	if req.Scope != nil && req.Scope.Window != "" && !(len(req.Kinds) == 1 && req.Kinds[0] == "block") {
		return nil, server.ErrBadRequest("input: validating: scope.window is only allowed when kinds is [block]")
	}

	// Determine caller context session/window/block.
	var ctxSess *server.Session
	var ctxBlockID, ctxWindowID, ctxClientID string
	if req.Context != nil {
		ctxClientID = req.Context.ClientID
		if req.Context.BlockID != "" {
			if s, b, ok := srv.FindBlock(req.Context.BlockID); ok {
				ctxSess = s
				ctxBlockID = b.ID
				v := srv.View(s)
				for _, w := range v.Windows {
					for _, l := range w.Layers {
						for _, blk := range l.Blocks {
							if blk.BlockID == b.ID {
								ctxWindowID = w.WindowID
							}
						}
					}
				}
			}
		}
		if ctxSess == nil && req.Context.SessionID != "" {
			if s, ok := srv.SessionByID(req.Context.SessionID); ok {
				ctxSess = s
			}
		}
	}

	// Helper to collect candidates of each kind within optional scope.
	matchID := func(id, q string) bool {
		return id == q || ids.Short(id) == strings.ToLower(q) || strings.HasSuffix(strings.ToLower(id), strings.ToLower(q))
	}
	collectSessions := func() []resolvedTarget {
		var out []resolvedTarget
		for _, s := range srv.SessionList() {
			out = append(out, resolvedTarget{Kind: "session", SessionID: s.ID, Label: s.Label})
		}
		return out
	}
	resolveScopedSession := func() (*server.Session, bool) {
		if req.Scope != nil && req.Scope.Session != "" {
			sq := req.Scope.Session
			// Full block ID names its owning session.
			if s, _, ok := srv.FindBlock(sq); ok {
				return s, true
			}
			if s, err := srv.ResolveSession(sq); err == nil {
				return s, true
			}
			for _, s := range srv.SessionList() {
				if matchID(s.ID, sq) || strings.EqualFold(s.Label, sq) {
					return s, true
				}
			}
			return nil, false
		}
		if ctxSess != nil {
			return ctxSess, true
		}
		return nil, false
	}

	type queryResult struct {
		Query      string           `json:"query"`
		Status     string           `json:"status"`
		Target     *resolvedTarget  `json:"target,omitempty"`
		Reason     string           `json:"reason,omitempty"`
		Candidates []resolvedTarget `json:"candidates,omitempty"`
	}

	resolveOne := func(q string) queryResult {
		// Client search.
		if seenKind["client"] {
			recs := srv.ClientRecords()
			var scopeSessID string
			if req.Scope != nil && req.Scope.Session != "" {
				if s, ok := resolveScopedSession(); ok {
					scopeSessID = s.ID
				} else {
					return queryResult{Query: q, Status: "not_found", Reason: "session scope not found"}
				}
			}
			inScope := func(rec protocol.ClientRecord) bool {
				if scopeSessID == "" {
					return true
				}
				for _, sid := range rec.SessionIDs {
					if sid == scopeSessID {
						return true
					}
				}
				return false
			}
			var cands []resolvedTarget
			for _, rec := range recs {
				if !inScope(rec) {
					continue
				}
				label := ""
				where := ""
				if rec.Info != nil {
					label = rec.Info.Label
					if rec.Info.Name != "" {
						where = strings.TrimSpace(rec.Info.Name + " " + rec.Info.Version)
					}
				}
				if q == "" {
					if ctxClientID != "" && rec.ClientID == ctxClientID {
						t := resolvedTarget{Kind: "client", ClientID: rec.ClientID, Label: label, Where: where}
						return queryResult{Query: q, Status: "resolved", Target: &t}
					}
					continue
				}
				if rec.ClientID == q || matchID(rec.ClientID, q) || (label != "" && strings.EqualFold(label, q)) {
					cands = append(cands, resolvedTarget{Kind: "client", ClientID: rec.ClientID, Label: label, Where: where})
				}
			}
			if len(cands) == 1 {
				return queryResult{Query: q, Status: "resolved", Target: &cands[0]}
			}
			if len(cands) > 1 {
				return queryResult{Query: q, Status: "ambiguous", Candidates: cands, Reason: "multiple clients match"}
			}
			return queryResult{Query: q, Status: "not_found", Reason: fmt.Sprintf("client %q not found", q)}
		}

		// Try each requested kind in order.
		var matches []resolvedTarget
		allSessions := srv.SessionList()
		scopedSess, hasScopedSess := resolveScopedSession()

		for _, kind := range req.Kinds {
			switch kind {
			case "session":
				if q == "" {
					if ctxSess != nil {
						matches = append(matches, resolvedTarget{Kind: "session", SessionID: ctxSess.ID, Label: ctxSess.Label})
					} else if len(allSessions) == 1 {
						matches = append(matches, resolvedTarget{Kind: "session", SessionID: allSessions[0].ID, Label: allSessions[0].Label})
					}
					continue
				}
				if !seenKind["block"] {
					if s, _, ok := srv.FindBlock(q); ok {
						matches = append(matches, resolvedTarget{Kind: "session", SessionID: s.ID, Label: s.Label})
						continue
					}
				}
				for _, c := range collectSessions() {
					if c.SessionID == q || strings.EqualFold(c.Label, q) || matchID(c.SessionID, q) {
						matches = append(matches, c)
					}
				}
			case "window":
				sessionsToSearch := allSessions
				if hasScopedSess {
					sessionsToSearch = []*server.Session{scopedSess}
				} else if req.Scope != nil && req.Scope.Session != "" {
					continue
				}
				for _, s := range sessionsToSearch {
					v := srv.View(s)
					for idx, w := range v.Windows {
						ord := idx + 1
						if q == "" {
							if ctxWindowID != "" && w.WindowID == ctxWindowID {
								matches = append(matches, resolvedTarget{Kind: "window", SessionID: s.ID, WindowID: w.WindowID, Label: w.Label, Ordinal: ord})
							} else if ctxWindowID == "" && v.ActiveWindowID != nil && *v.ActiveWindowID == w.WindowID {
								matches = append(matches, resolvedTarget{Kind: "window", SessionID: s.ID, WindowID: w.WindowID, Label: w.Label, Ordinal: ord})
							}
							continue
						}
						if w.WindowID == q || strings.EqualFold(w.Label, q) || matchID(w.WindowID, q) || fmt.Sprintf("%d", ord) == q {
							matches = append(matches, resolvedTarget{Kind: "window", SessionID: s.ID, WindowID: w.WindowID, Label: w.Label, Ordinal: ord})
						}
					}
				}
			case "block":
				sessionsToSearch := allSessions
				if hasScopedSess {
					sessionsToSearch = []*server.Session{scopedSess}
				} else if req.Scope != nil && req.Scope.Session != "" {
					continue
				}
				winFilter := ""
				if req.Scope != nil {
					winFilter = req.Scope.Window
				}
				for _, s := range sessionsToSearch {
					v := srv.View(s)
					placed := map[string]bool{}
					for idx, w := range v.Windows {
						ord := idx + 1
						if winFilter != "" && !(w.WindowID == winFilter || strings.EqualFold(w.Label, winFilter) || matchID(w.WindowID, winFilter) || fmt.Sprintf("%d", ord) == winFilter) {
							continue
						}
						for _, l := range w.Layers {
							for _, blk := range l.Blocks {
								placed[blk.BlockID] = true
								if q == "" {
									if ctxBlockID != "" && blk.BlockID == ctxBlockID {
										matches = append(matches, resolvedTarget{Kind: "block", SessionID: s.ID, WindowID: w.WindowID, LayerID: l.LayerID, BlockID: blk.BlockID, Label: blk.Label, Where: fmt.Sprintf("window %d", ord)})
									} else if ctxBlockID == "" && w.FocusedBlockID != nil && *w.FocusedBlockID == blk.BlockID && (v.ActiveWindowID == nil || *v.ActiveWindowID == w.WindowID || winFilter != "") {
										matches = append(matches, resolvedTarget{Kind: "block", SessionID: s.ID, WindowID: w.WindowID, LayerID: l.LayerID, BlockID: blk.BlockID, Label: blk.Label, Where: fmt.Sprintf("window %d", ord)})
									}
									continue
								}
								if blk.BlockID == q || strings.EqualFold(blk.Label, q) || matchID(blk.BlockID, q) {
									matches = append(matches, resolvedTarget{Kind: "block", SessionID: s.ID, WindowID: w.WindowID, LayerID: l.LayerID, BlockID: blk.BlockID, Label: blk.Label, Where: fmt.Sprintf("window %d", ord)})
								}
							}
						}
					}
					if winFilter == "" && q != "" {
						for _, b := range srv.ListBlocks(s).Blocks {
							if placed[b.BlockID] {
								continue
							}
							if b.BlockID == q || strings.EqualFold(b.Label, q) || matchID(b.BlockID, q) {
								matches = append(matches, resolvedTarget{Kind: "block", SessionID: s.ID, BlockID: b.BlockID, Label: b.Label, Where: "detached"})
							}
						}
					}
				}
			}
		}

		// Deduplicate exact ID hits first.
		var exact []resolvedTarget
		for _, m := range matches {
			if (m.Kind == "session" && m.SessionID == q) || (m.Kind == "window" && m.WindowID == q) || (m.Kind == "block" && m.BlockID == q) {
				exact = append(exact, m)
			}
		}
		if len(exact) == 1 {
			return queryResult{Query: q, Status: "resolved", Target: &exact[0]}
		}
		if len(matches) == 1 {
			return queryResult{Query: q, Status: "resolved", Target: &matches[0]}
		}
		if len(matches) > 1 {
			return queryResult{Query: q, Status: "ambiguous", Candidates: matches, Reason: fmt.Sprintf("multiple matches for %q", q)}
		}
		return queryResult{Query: q, Status: "not_found", Reason: fmt.Sprintf("%q not found", q)}
	}

	results := make([]queryResult, 0, len(req.Queries))
	for _, q := range req.Queries {
		results = append(results, resolveOne(q))
	}
	return map[string]any{"results": results}, nil
}

func (r *Router) helpAll(srv *server.Server) map[string]any {
	return r.schemaHelpAll()
}

func peerUIDFromConn(conn *server.Conn) *int {
	p := conn.Principal()
	if p.UID == nil {
		return nil
	}
	v := *p.UID
	return &v
}
