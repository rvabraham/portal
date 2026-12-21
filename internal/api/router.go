// Package api implements the control channel method router for Portal.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/ids"
	"github.com/rvabraham/portal/internal/protocol"
	"github.com/rvabraham/portal/internal/server"
)

// Router implements server.Router.
type Router struct {
	hub *server.DataHub
}

// NewRouter creates a control API router backed by hub.
func NewRouter(hub *server.DataHub) *Router {
	return &Router{hub: hub}
}

var knownMethods = map[string]bool{
	"server.status":          true,
	"server.version":         true,
	"server.whoami":          true,
	"server.stop":            true,
	"session.create":         true,
	"session.list":           true,
	"session.attach":         true,
	"session.attach_all":     true,
	"session.bootstrap":      true,
	"session.detach":         true,
	"session.destroy":        true,
	"session.view":           true,
	"session.list_blocks":    true,
	"session.list_clients":   true,
	"session.new_window":     true,
	"session.new_split":      true,
	"session.new_block":      true,
	"session.focus_block":    true,
	"session.focus_window":   true,
	"session.zoom_block":     true,
	"session.resize_pane":    true,
	"session.close_window":   true,
	"session.set_label":      true,
	"session.set_window_label": true,
	"session.set_block_label":  true,
	"session.own_block":      true,
	"session.disown_block":   true,
	"session.describe_block": true,
	"session.help":           true,
	"block.close":            true,
	"block.method":           true,
	"block_creator.list":     true,
	"client.list":            true,
	"client.inspect":         true,
	"client.set_label":       true,
	"data.connect":           true,
	"target.resolve":         true,
	"help.all":               true,
}

func (r *Router) MethodKnown(method string) bool {
	return knownMethods[method]
}

// Handle dispatches a single control request.
func (r *Router) Handle(ctx context.Context, srv *server.Server, conn *server.Conn, method string, payload []byte) (any, error) {
	if len(payload) == 0 {
		payload = []byte("{}")
	}

	switch method {
	case "server.status":
		return srv.Status(), nil
	case "server.version":
		return r.serverVersion(), nil
	case "server.whoami":
		return r.serverWhoami(srv, conn), nil
	case "server.stop":
		go srv.Stop()
		return map[string]any{}, nil

	case "session.create":
		return r.sessionCreate(srv, payload)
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
		return r.sessionNewWindow(srv, conn, payload)
	case "session.new_split":
		return r.sessionNewSplit(srv, conn, payload)
	case "session.new_block":
		return r.sessionNewBlock(srv, conn, payload)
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
		return r.helpAll(srv), nil

	case "block.close":
		return r.blockClose(srv, conn, payload)
	case "block.method":
		return r.blockMethod(ctx, srv, conn, payload)
	case "block_creator.list":
		return r.blockCreatorList(srv), nil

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
		return r.helpAll(srv), nil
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
		"version":          brand.RexVersion,
		"portal_version":   brand.PortalVersion,
		"platform":         brand.Platform,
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
	resp := map[string]any{
		"client_id":     conn.ClientID(),
		"server_status": srv.Status(),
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
	return map[string]any{"view": srv.View(sess)}, nil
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
	b, err := srv.CreateBlock(sess, req.Flavor, req.Options, req.Label)
	if err != nil {
		return nil, err
	}
	return map[string]any{"block_id": b.ID}, nil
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
		SessionID string  `json:"session_id"`
		WindowID  *string `json:"window_id"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	sess, err := r.requireSessionAccess(srv, conn, req.SessionID)
	if err != nil {
		return nil, err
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
	return srv.DescribeBlock(sess, req.BlockID)
}

func (r *Router) blockClose(srv *server.Server, conn *server.Conn, payload []byte) (any, error) {
	var req struct {
		SessionID string  `json:"session_id"`
		BlockID   *string `json:"block_id"`
		WindowID  *string `json:"window_id"`
		KeepLast  bool    `json:"keep_last"`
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
	bid, rev, err := srv.CloseBlock(sess, req.BlockID, req.WindowID, req.KeepLast, conn.ClientID(), srv.IsAttached(conn, sess.ID), 0)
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
	return srv.CallBlockMethod(ctx, sess, req.BlockID, short, req.Args)
}

func (r *Router) creatorMethod(ctx context.Context, srv *server.Server, conn *server.Conn, creatorName, short string, payload []byte) (any, error) {
	var env struct {
		SessionID string `json:"session_id"`
		BlockID   string `json:"block_id"`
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
		return nil, server.ErrBadRequest(fmt.Sprintf("block %s is %s, not %s", env.BlockID, b.CreatorName, creatorName))
	}
	return srv.CallBlockMethod(ctx, sess, env.BlockID, short, payload)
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
	return map[string]any{"client": rec}, nil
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
	if !srv.BlockDataRef(sess, req.BlockID, req.DataRefID) {
		return nil, server.ErrNotFound(fmt.Sprintf("data ref %q not found on block %s", req.DataRefID, req.BlockID))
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

func (r *Router) targetResolve(srv *server.Server, payload []byte) (any, error) {
	var req struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, server.ErrBadRequest(fmt.Sprintf("input: validating: %v", err))
	}
	if req.Target == "" {
		return nil, server.ErrBadRequest("input: validating: target is required")
	}
	switch req.Kind {
	case "session", "":
		if sess, err := srv.ResolveSession(req.Target); err == nil {
			return map[string]any{"kind": "session", "session_id": sess.ID, "label": sess.Label}, nil
		}
		if req.Kind == "session" {
			return nil, server.ErrSessionNotFound(req.Target)
		}
		fallthrough
	case "block":
		if sess, b, ok := srv.FindBlock(req.Target); ok {
			return map[string]any{"kind": "block", "session_id": sess.ID, "block_id": b.ID, "label": b.Label}, nil
		}
		// Match short block ID or label across sessions.
		for _, sess := range srv.SessionList() {
			for _, b := range srv.ListBlocks(sess).Blocks {
				if ids.Short(b.BlockID) == req.Target || b.Label == req.Target {
					return map[string]any{"kind": "block", "session_id": sess.ID, "block_id": b.BlockID, "label": b.Label}, nil
				}
			}
		}
		return nil, server.ErrNotFound(fmt.Sprintf("target %q not found", req.Target))
	default:
		return nil, server.ErrBadRequest(fmt.Sprintf("unknown target kind %q", req.Kind))
	}
}

func (r *Router) helpAll(srv *server.Server) map[string]any {
	names := make([]string, 0, len(knownMethods))
	for m := range knownMethods {
		names = append(names, m)
	}
	sort.Strings(names)
	methods := make([]map[string]any, 0, len(names))
	for _, m := range names {
		methods = append(methods, map[string]any{
			"name":   m,
			"invoke": map[string]any{"method": m},
		})
	}
	reg := srv.Registry()
	for _, cname := range reg.Names() {
		c, ok := reg.Creator(cname)
		if !ok {
			continue
		}
		for _, m := range c.API().Methods {
			methods = append(methods, map[string]any{
				"name":        m.Invoke,
				"description": m.Description,
				"invoke":      map[string]any{"method": m.Invoke},
				"input_schema":  m.ArgsSchema,
				"output_schema": m.OutSchema,
			})
		}
	}
	return map[string]any{
		"api_revision":     brand.APIRevision,
		"api_min_revision": brand.APIMinRevision,
		"methods":          methods,
	}
}

func peerUIDFromConn(conn *server.Conn) *int {
	p := conn.Principal()
	if p.UID == nil {
		return nil
	}
	v := *p.UID
	return &v
}
