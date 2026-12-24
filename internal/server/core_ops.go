package server

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/rvabraham/portal/internal/ids"
)

// HostEntry describes one saved host record (hosts.list / hosts.put / hosts.remove).
type HostEntry struct {
	ID      string            `json:"id"`
	Label   string            `json:"label,omitempty"`
	Address string            `json:"address"`
	User    string            `json:"user,omitempty"`
	Options map[string]string `json:"options,omitempty"`
}

// ListHosts returns saved hosts sorted by ID.
func (s *Server) ListHosts() []HostEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]HostEntry, 0, len(s.hosts))
	for _, h := range s.hosts {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// PutHost inserts or updates a host entry and persists hosts.json if StateDir is set.
func (s *Server) PutHost(h HostEntry) (HostEntry, error) {
	if h.Address == "" {
		return HostEntry{}, errBadRequest("input: validating: address is required")
	}
	if h.ID == "" {
		h.ID = ids.New("host")
	}
	s.mu.Lock()
	if s.hosts == nil {
		s.hosts = map[string]HostEntry{}
	}
	s.hosts[h.ID] = h
	s.saveHostsLocked()
	s.mu.Unlock()
	s.emitControl(map[string]any{"type": "hosts_changed", "hosts": s.ListHosts()}, true)
	return h, nil
}

// RemoveHost removes a host entry by ID. ID is required (C6).
func (s *Server) RemoveHost(id string) (bool, error) {
	if id == "" {
		return false, errBadRequest("input: validating: id is required")
	}
	s.mu.Lock()
	_, existed := s.hosts[id]
	if existed {
		delete(s.hosts, id)
		s.saveHostsLocked()
	}
	s.mu.Unlock()
	if existed {
		s.emitControl(map[string]any{"type": "hosts_changed", "hosts": s.ListHosts()}, true)
	}
	return existed, nil
}

func (s *Server) loadHosts() {
	if s.cfg.StateDir == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(s.cfg.StateDir, "hosts.json"))
	if err != nil {
		return
	}
	var list []HostEntry
	if err := json.Unmarshal(raw, &list); err != nil {
		return
	}
	if s.hosts == nil {
		s.hosts = map[string]HostEntry{}
	}
	for _, h := range list {
		if h.ID != "" {
			s.hosts[h.ID] = h
		}
	}
}

func (s *Server) saveHostsLocked() {
	if s.cfg.StateDir == "" {
		return
	}
	_ = os.MkdirAll(s.cfg.StateDir, 0o700)
	list := make([]HostEntry, 0, len(s.hosts))
	for _, h := range s.hosts {
		list = append(list, h)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	tmp := filepath.Join(s.cfg.StateDir, "hosts.json.tmp")
	dst := filepath.Join(s.cfg.StateDir, "hosts.json")
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, dst)
	}
}

// ---- Layers & Floating ----

func validateBounds(b [4]float64) error {
	if b[2] <= 0 || b[3] <= 0 {
		return errBadRequest("input: validating: bounds width and height must be greater than 0")
	}
	if b[0] < 0 || b[1] < 0 || b[0]+b[2] > 1.0001 || b[1]+b[3] > 1.0001 {
		return errBadRequest("input: validating: bounds must fit inside the window")
	}
	return nil
}

// NewLayer creates a floating layer in front of all other floating layers.
// Caller runs on the ordered executor.
func (s *Server) NewLayer(sess *Session, windowID string, bounds [4]float64, layout []byte, focus *bool, ownerClientID string, attached bool) (layerID string, blockIDs []string, revision uint64, err error) {
	if err := validateBounds(bounds); err != nil {
		return "", nil, 0, err
	}
	ln, err := parseLayout(layout)
	if err != nil {
		return "", nil, 0, err
	}
	s.mu.Lock()
	var w *Window
	if windowID == "" {
		if sess.ActiveWindow == nil {
			s.mu.Unlock()
			return "", nil, 0, errConflict("session has no windows")
		}
		w, _ = sess.windowByID(*sess.ActiveWindow)
	} else {
		var ok bool
		w, ok = sess.windowByID(windowID)
		if !ok {
			s.mu.Unlock()
			return "", nil, 0, errNotFound("window not found: " + windowID)
		}
	}
	s.mu.Unlock()

	var splitIDs []string
	root, err := s.buildTree(sess, ln, ownerClientID, attached, &blockIDs, &splitIDs)
	if err != nil {
		s.cleanupPartialBlocks(sess, blockIDs)
		return "", nil, 0, err
	}
	layer := &Layer{
		ID:     ids.New("layer"),
		Kind:   "floating",
		Bounds: bounds,
		Root:   root,
	}
	recomputeRects(layer)

	s.mu.Lock()
	w.Floating = append(w.Floating, layer)
	for _, bid := range blockIDs {
		if b, ok := sess.Blocks[bid]; ok {
			wid := w.ID
			lid := layer.ID
			b.Window = &wid
			b.Layer = &lid
		}
	}
	if (focus == nil || *focus) && len(blockIDs) > 0 {
		bid := blockIDs[0]
		w.Focused = &bid
	}
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	s.mu.Unlock()
	return layer.ID, blockIDs, rev, nil
}

func (s *Server) cleanupPartialBlocks(sess *Session, blockIDs []string) {
	for _, bid := range blockIDs {
		s.mu.Lock()
		b, ok := sess.Blocks[bid]
		delete(sess.Blocks, bid)
		s.mu.Unlock()
		if ok && b.Impl != nil {
			_ = b.Impl.Close("request")
		}
	}
}

func findFloatingLayer(sess *Session, layerID string) (*Window, *Layer, int) {
	for _, w := range sess.Windows {
		for i, fl := range w.Floating {
			if fl.ID == layerID {
				return w, fl, i
			}
		}
	}
	return nil, nil, -1
}

// CloseLayer closes a floating layer and all blocks inside it.
func (s *Server) CloseLayer(sess *Session, layerID string) (uint64, error) {
	s.mu.Lock()
	w, fl, idx := findFloatingLayer(sess, layerID)
	if fl == nil {
		s.mu.Unlock()
		return 0, errNotFound("layer not found: " + layerID)
	}
	var blocks []*Block
	layoutBlocks(fl.Root, &blocks)
	w.Floating = append(w.Floating[:idx], w.Floating[idx+1:]...)
	for _, b := range blocks {
		b.Closing = true
		delete(sess.Blocks, b.ID)
	}
	s.fixFocusLocked(sess, w)
	rev := sess.nextRevision()
	for _, b := range blocks {
		s.emitSessionLocked(sess.ID, "block_closed", map[string]any{
			"block_id": b.ID, "creator_name": b.CreatorName, "flavor": b.Flavor,
			"label": b.Label, "window_id": w.ID, "reason": "request",
		}, false)
	}
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	s.mu.Unlock()
	for _, b := range blocks {
		if b.Impl != nil {
			_ = b.Impl.Close("request")
		}
	}
	return rev, nil
}

// RaiseLayer moves a floating layer to the front.
func (s *Server) RaiseLayer(sess *Session, layerID string) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, fl, idx := findFloatingLayer(sess, layerID)
	if fl == nil {
		return 0, errNotFound("layer not found: " + layerID)
	}
	if idx < len(w.Floating)-1 {
		w.Floating = append(w.Floating[:idx], w.Floating[idx+1:]...)
		w.Floating = append(w.Floating, fl)
	}
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return rev, nil
}

// LowerLayer moves a floating layer to the back.
func (s *Server) LowerLayer(sess *Session, layerID string) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, fl, idx := findFloatingLayer(sess, layerID)
	if fl == nil {
		return 0, errNotFound("layer not found: " + layerID)
	}
	if idx > 0 {
		w.Floating = append(w.Floating[:idx], w.Floating[idx+1:]...)
		w.Floating = append([]*Layer{fl}, w.Floating...)
	}
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return rev, nil
}

// ResizeLayer updates a floating layer's bounds.
func (s *Server) ResizeLayer(sess *Session, layerID string, bounds [4]float64) (uint64, error) {
	if err := validateBounds(bounds); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, fl, _ := findFloatingLayer(sess, layerID)
	if fl == nil {
		return 0, errNotFound("layer not found: " + layerID)
	}
	fl.Bounds = bounds
	recomputeRects(fl)
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return rev, nil
}

// SetLayerState sets a floating layer's minimized state ("normal" or "minimized").
func (s *Server) SetLayerState(sess *Session, layerID, state string) (uint64, error) {
	if state != "normal" && state != "minimized" && state != "restored" {
		return 0, errBadRequest("input: validating: state must be normal or minimized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, fl, _ := findFloatingLayer(sess, layerID)
	if fl == nil {
		return 0, errNotFound("layer not found: " + layerID)
	}
	fl.Minimized = state == "minimized"
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return rev, nil
}

// DetachBlock removes a block from its layout without closing it.
func (s *Server) DetachBlock(sess *Session, blockID string) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := sess.blockByID(blockID)
	if !ok {
		return 0, errBlockNotFound(blockID)
	}
	if b.Window != nil {
		if w, ok := sess.windowByID(*b.Window); ok {
			s.removeBlockFromLayer(w.Tiled, b.ID)
			for i := len(w.Floating) - 1; i >= 0; i-- {
				s.removeBlockFromLayer(w.Floating[i], b.ID)
				if w.Floating[i].Root == nil {
					w.Floating = append(w.Floating[:i], w.Floating[i+1:]...)
				}
			}
			s.fixFocusLocked(sess, w)
		}
	}
	b.Window = nil
	b.Layer = nil
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return rev, nil
}

// FloatBlock moves an existing block into a new floating layer.
func (s *Server) FloatBlock(sess *Session, blockID string, bounds [4]float64) (string, uint64, error) {
	if err := validateBounds(bounds); err != nil {
		return "", 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := sess.blockByID(blockID)
	if !ok {
		return "", 0, errBlockNotFound(blockID)
	}
	var w *Window
	if b.Window != nil {
		w, _ = sess.windowByID(*b.Window)
	}
	if w == nil && sess.ActiveWindow != nil {
		w, _ = sess.windowByID(*sess.ActiveWindow)
	}
	if w == nil {
		return "", 0, errConflict("no window available")
	}
	if b.Window != nil {
		if oldW, ok := sess.windowByID(*b.Window); ok {
			s.removeBlockFromLayer(oldW.Tiled, b.ID)
			for i := len(oldW.Floating) - 1; i >= 0; i-- {
				s.removeBlockFromLayer(oldW.Floating[i], b.ID)
				if oldW.Floating[i].Root == nil {
					oldW.Floating = append(oldW.Floating[:i], oldW.Floating[i+1:]...)
				}
			}
			s.fixFocusLocked(sess, oldW)
		}
	}
	layer := &Layer{
		ID:     ids.New("layer"),
		Kind:   "floating",
		Bounds: bounds,
		Root:   &Node{Block: b},
	}
	recomputeRects(layer)
	w.Floating = append(w.Floating, layer)
	wid := w.ID
	lid := layer.ID
	b.Window = &wid
	b.Layer = &lid
	bid := b.ID
	w.Focused = &bid
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return layer.ID, rev, nil
}

// ---- Move / Swap / Transfer ----

// SwapBlocks exchanges two blocks' positions in the session.
func (s *Server) SwapBlocks(sess *Session, blockA, blockB string) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := sess.blockByID(blockA)
	if !ok {
		return 0, errBlockNotFound(blockA)
	}
	b, ok := sess.blockByID(blockB)
	if !ok {
		return 0, errBlockNotFound(blockB)
	}
	if a == b {
		return sess.Revision, nil
	}
	na, la, wa := findBlockNodeInSession(sess, blockA)
	nb, lb, wb := findBlockNodeInSession(sess, blockB)
	if na == nil || nb == nil {
		return 0, errConflict("both blocks must be placed in a layout")
	}
	na.Block, nb.Block = nb.Block, na.Block
	a.Window, b.Window = &wb.ID, &wa.ID
	a.Layer, b.Layer = &lb.ID, &la.ID
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return rev, nil
}

func findBlockNodeInSession(sess *Session, blockID string) (*Node, *Layer, *Window) {
	for _, w := range sess.Windows {
		if w.Tiled != nil {
			if n, ok := findBlockNode(w.Tiled.Root, blockID); ok {
				return n, w.Tiled, w
			}
		}
		for _, fl := range w.Floating {
			if n, ok := findBlockNode(fl.Root, blockID); ok {
				return n, fl, w
			}
		}
	}
	return nil, nil, nil
}

// MoveBlock places a block into a target window/anchor split (or its tiled root if anchor is empty).
func (s *Server) MoveBlock(sess *Session, blockID, targetWindowID, anchorBlockID, direction string, before bool, ratio float64) (uint64, error) {
	if ratio <= 0 || ratio >= 1 {
		ratio = 0.5
	}
	if direction == "" {
		direction = "horizontal"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := sess.blockByID(blockID)
	if !ok {
		return 0, errBlockNotFound(blockID)
	}
	// Detach from old location first.
	if b.Window != nil {
		if oldW, ok := sess.windowByID(*b.Window); ok {
			s.removeBlockFromLayer(oldW.Tiled, b.ID)
			for i := len(oldW.Floating) - 1; i >= 0; i-- {
				s.removeBlockFromLayer(oldW.Floating[i], b.ID)
				if oldW.Floating[i].Root == nil {
					oldW.Floating = append(oldW.Floating[:i], oldW.Floating[i+1:]...)
				}
			}
			s.fixFocusLocked(sess, oldW)
		}
	}
	var tw *Window
	if targetWindowID != "" {
		tw, _ = sess.windowByID(targetWindowID)
	} else if anchorBlockID != "" {
		_, _, tw = findBlockNodeInSession(sess, anchorBlockID)
	} else if sess.ActiveWindow != nil {
		tw, _ = sess.windowByID(*sess.ActiveWindow)
	}
	if tw == nil {
		return 0, errNotFound("target window not found")
	}
	if tw.Tiled == nil {
		tw.Tiled = &Layer{ID: ids.New("layer"), Kind: "tiled", Bounds: [4]float64{0, 0, 1, 1}}
	}
	if tw.Tiled.Root == nil {
		tw.Tiled.Root = &Node{Block: b}
	} else {
		var anchor *Node
		if anchorBlockID != "" {
			anchor, _ = findBlockNode(tw.Tiled.Root, anchorBlockID)
		}
		if anchor == nil {
			anchor = tw.Tiled.Root
		}
		old := *anchor
		moved := &Node{Block: b}
		var bef, aft *Node
		if before {
			bef, aft = moved, &old
		} else {
			bef, aft = &old, moved
		}
		anchor.Block = nil
		anchor.Split = &Split{
			ID:        ids.New("split"),
			Direction: direction,
			Ratio:     ratio,
			Before:    bef,
			After:     aft,
		}
	}
	recomputeRects(tw.Tiled)
	wid := tw.ID
	lid := tw.Tiled.ID
	b.Window = &wid
	b.Layer = &lid
	bid := b.ID
	tw.Focused = &bid
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return rev, nil
}

// MoveWindow reorders a window within its session.
func (s *Server) MoveWindow(sess *Session, windowID string, index int) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := -1
	for i, w := range sess.Windows {
		if w.ID == windowID {
			cur = i
			break
		}
	}
	if cur < 0 {
		return 0, errNotFound("window not found: " + windowID)
	}
	if index < 0 {
		index = 0
	}
	if index >= len(sess.Windows) {
		index = len(sess.Windows) - 1
	}
	w := sess.Windows[cur]
	sess.Windows = append(sess.Windows[:cur], sess.Windows[cur+1:]...)
	sess.Windows = append(sess.Windows[:index], append([]*Window{w}, sess.Windows[index:]...)...)
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return rev, nil
}

// TransferWindow moves a window (and all its blocks) from src to dst session.
func (s *Server) TransferWindow(src, dst *Session, windowID string) (uint64, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := -1
	for i, w := range src.Windows {
		if w.ID == windowID {
			cur = i
			break
		}
	}
	if cur < 0 {
		return 0, 0, errNotFound("window not found: " + windowID)
	}
	w := src.Windows[cur]
	src.Windows = append(src.Windows[:cur], src.Windows[cur+1:]...)
	if src.ActiveWindow != nil && *src.ActiveWindow == w.ID {
		if len(src.Windows) > 0 {
			id := src.Windows[0].ID
			src.ActiveWindow = &id
		} else {
			src.ActiveWindow = nil
		}
	}
	var blocks []*Block
	if w.Tiled != nil {
		layoutBlocks(w.Tiled.Root, &blocks)
	}
	for _, fl := range w.Floating {
		layoutBlocks(fl.Root, &blocks)
	}
	for _, b := range blocks {
		delete(src.Blocks, b.ID)
		dst.Blocks[b.ID] = b
	}
	dst.Windows = append(dst.Windows, w)
	wid := w.ID
	dst.ActiveWindow = &wid
	sRev := src.nextRevision()
	dRev := dst.nextRevision()
	s.emitSessionLocked(src.ID, "window_closed", map[string]any{"window_id": wid}, false)
	s.emitSessionLocked(src.ID, "session_view_changed", map[string]any{"revision": sRev}, false)
	s.emitSessionLocked(dst.ID, "window_created", map[string]any{"window_id": wid, "label": w.Label}, false)
	s.emitSessionLocked(dst.ID, "session_view_changed", map[string]any{"revision": dRev}, false)
	return sRev, dRev, nil
}

// MoveSession reorders a session in the server's session order list.
func (s *Server) MoveSession(sessionID string, index int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := -1
	for i, id := range s.order {
		if id == sessionID {
			cur = i
			break
		}
	}
	if cur < 0 {
		return errSessionNotFound(sessionID)
	}
	if index < 0 {
		index = 0
	}
	if index >= len(s.order) {
		index = len(s.order) - 1
	}
	s.order = append(s.order[:cur], s.order[cur+1:]...)
	s.order = append(s.order[:index], append([]string{sessionID}, s.order[index:]...)...)
	s.emitControlLocked(map[string]any{"type": "session_moved", "session_id": sessionID, "index": index}, false)
	return nil
}

// ---- Focus Navigation & History ----

func (s *Server) recordFocusLocked(clientID, sessionID, windowID, blockID string) {
	if clientID == "" || blockID == "" {
		return
	}
	if s.focusHist == nil {
		s.focusHist = map[string][]focusPoint{}
	}
	h := s.focusHist[clientID]
	if len(h) > 0 && h[len(h)-1].sessionID == sessionID && h[len(h)-1].windowID == windowID && h[len(h)-1].blockID == blockID {
		return
	}
	s.focusSeq++
	pt := focusPoint{sessionID: sessionID, windowID: windowID, blockID: blockID, seq: s.focusSeq}
	h = append(h, pt)
	if len(h) > 64 {
		h = h[len(h)-64:]
	}
	s.focusHist[clientID] = h
}

// RecordFocus records a client's focus position on the shared focus history stack.
func (s *Server) RecordFocus(clientID, sessionID, windowID, blockID string) {
	if clientID == "" || blockID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if windowID == "" {
		if sess, ok := s.sessions[sessionID]; ok {
			if b, ok := sess.blockByID(blockID); ok && b.Window != nil {
				windowID = *b.Window
			}
		}
	}
	s.recordFocusLocked(clientID, sessionID, windowID, blockID)
}

// RecordSessionActiveFocus records the currently active window's focused block for clientID.
func (s *Server) RecordSessionActiveFocus(clientID string, sess *Session) {
	if clientID == "" || sess == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.ActiveWindow == nil {
		return
	}
	w, ok := sess.windowByID(*sess.ActiveWindow)
	if !ok || w.Focused == nil {
		return
	}
	s.recordFocusLocked(clientID, sess.ID, w.ID, *w.Focused)
}

type focusPoint struct {
	sessionID string
	windowID  string
	blockID   string
	seq       uint64
}

// FocusHistoryReverseOptions filters which focus history entries may be visited.
type FocusHistoryReverseOptions struct {
	SessionID    string
	NotSessionID string
	WindowID     string
	NotWindowID  string
	Cursor       *uint64
}

// FocusHistoryReverseResult describes the result of server.focus_history.reverse.
type FocusHistoryReverseResult struct {
	Reversed  bool   `json:"reversed"`
	Cursor    *uint64 `json:"cursor,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	WindowID  string `json:"window_id,omitempty"`
	BlockID   string `json:"block_id,omitempty"`
}

// FocusHistoryReverse steps back to the previous focused block for clientID.
func (s *Server) FocusHistoryReverse(clientID string) (sessionID, windowID, blockID string, err error) {
	res, err := s.FocusHistoryReverseOpts(clientID, FocusHistoryReverseOptions{})
	if err != nil {
		return "", "", "", err
	}
	if !res.Reversed {
		return "", "", "", errNotFound("no focus history")
	}
	return res.SessionID, res.WindowID, res.BlockID, nil
}

// FocusHistoryReverseOpts steps backward through clientID's focus history with optional filters.
func (s *Server) FocusHistoryReverseOpts(clientID string, opts FocusHistoryReverseOptions) (FocusHistoryReverseResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.focusHist[clientID]
	if len(h) == 0 {
		return FocusHistoryReverseResult{Reversed: false}, nil
	}

	startIdx := len(h) - 2
	if opts.Cursor != nil {
		// Step backward strictly before the supplied cursor.
		startIdx = -1
		for i := len(h) - 1; i >= 0; i-- {
			if h[i].seq < *opts.Cursor {
				startIdx = i
				break
			}
		}
	}

	for i := startIdx; i >= 0; i-- {
		pt := h[i]
		if opts.SessionID != "" && pt.sessionID != opts.SessionID {
			continue
		}
		if opts.NotSessionID != "" && pt.sessionID == opts.NotSessionID {
			continue
		}
		if opts.WindowID != "" && pt.windowID != opts.WindowID {
			continue
		}
		if opts.NotWindowID != "" && pt.windowID == opts.NotWindowID {
			continue
		}
		sess, ok := s.sessions[pt.sessionID]
		if !ok {
			continue
		}
		w, ok := sess.windowByID(pt.windowID)
		if !ok {
			continue
		}
		if _, ok := sess.blockByID(pt.blockID); !ok {
			continue
		}
		wid, bid := w.ID, pt.blockID
		sess.ActiveWindow = &wid
		w.Focused = &bid
		rev := sess.nextRevision()
		s.emitSessionLocked(sess.ID, "active_window_changed", map[string]any{"window_id": wid}, false)
		s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
		cur := pt.seq
		return FocusHistoryReverseResult{
			Reversed:  true,
			Cursor:    &cur,
			SessionID: sess.ID,
			WindowID:  wid,
			BlockID:   bid,
		}, nil
	}
	return FocusHistoryReverseResult{Reversed: false}, nil
}

// FocusCyclePane moves focus delta (+1 next, -1 previous) among tiled panes in the active window.
func (s *Server) FocusCyclePane(sess *Session, delta int) (string, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.ActiveWindow == nil {
		return "", 0, errConflict("session has no windows")
	}
	w, ok := sess.windowByID(*sess.ActiveWindow)
	if !ok || w.Tiled == nil {
		return "", 0, errConflict("no active window")
	}
	var blocks []*Block
	layoutBlocks(w.Tiled.Root, &blocks)
	for _, fl := range w.Floating {
		layoutBlocks(fl.Root, &blocks)
	}
	if len(blocks) == 0 {
		return "", 0, errConflict("window has no blocks")
	}
	cur := 0
	if w.Focused != nil {
		for i, b := range blocks {
			if b.ID == *w.Focused {
				cur = i
				break
			}
		}
	}
	next := (cur + delta + len(blocks)) % len(blocks)
	bid := blocks[next].ID
	w.Focused = &bid
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return bid, rev, nil
}

// FocusCycleWindow moves active window focus delta (+1 next, -1 previous).
func (s *Server) FocusCycleWindow(sess *Session, delta int) (string, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(sess.Windows) == 0 {
		return "", 0, errConflict("session has no windows")
	}
	cur := 0
	if sess.ActiveWindow != nil {
		for i, w := range sess.Windows {
			if w.ID == *sess.ActiveWindow {
				cur = i
				break
			}
		}
	}
	next := (cur + delta + len(sess.Windows)) % len(sess.Windows)
	wid := sess.Windows[next].ID
	sess.ActiveWindow = &wid
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "active_window_changed", map[string]any{"window_id": wid}, false)
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return wid, rev, nil
}

// FocusDirection moves focus spatially toward direction ("left","right","up","down").
// wrap defaults to false per C7.
func (s *Server) FocusDirection(sess *Session, direction string, wrap bool) (string, uint64, error) {
	if direction != "left" && direction != "right" && direction != "up" && direction != "down" {
		return "", 0, errBadRequest("input: validating: direction must be left, right, up, or down")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.ActiveWindow == nil {
		return "", 0, errConflict("session has no windows")
	}
	w, ok := sess.windowByID(*sess.ActiveWindow)
	if !ok || w.Tiled == nil || w.Tiled.Root == nil {
		return "", 0, errConflict("window has no blocks")
	}
	type rectItem struct {
		id string
		r  [4]float64
	}
	var items []rectItem
	forEachNode(w.Tiled.Root, func(n *Node) {
		if n.Block != nil {
			items = append(items, rectItem{id: n.Block.ID, r: n.Rect})
		}
	})
	if len(items) == 0 {
		return "", 0, errConflict("window has no blocks")
	}
	cur := items[0]
	if w.Focused != nil {
		for _, it := range items {
			if it.id == *w.Focused {
				cur = it
				break
			}
		}
	}
	cx := cur.r[0] + cur.r[2]/2
	cy := cur.r[1] + cur.r[3]/2
	bestID := cur.id
	bestDist := math.MaxFloat64
	for _, it := range items {
		if it.id == cur.id {
			continue
		}
		ix := it.r[0] + it.r[2]/2
		iy := it.r[1] + it.r[3]/2
		dx, dy := ix-cx, iy-cy
		okDir := false
		switch direction {
		case "left":
			okDir = dx < -1e-6
		case "right":
			okDir = dx > 1e-6
		case "up":
			okDir = dy < -1e-6
		case "down":
			okDir = dy > 1e-6
		}
		if okDir {
			d := math.Hypot(dx, dy)
			if d < bestDist {
				bestDist = d
				bestID = it.id
			}
		}
	}
	if bestID == cur.id && wrap && len(items) > 1 {
		// Wrap to the opposite extreme.
		bestScore := -math.MaxFloat64
		for _, it := range items {
			if it.id == cur.id {
				continue
			}
			ix := it.r[0] + it.r[2]/2
			iy := it.r[1] + it.r[3]/2
			var score float64
			switch direction {
			case "left":
				score = ix
			case "right":
				score = -ix
			case "up":
				score = iy
			case "down":
				score = -iy
			}
			if score > bestScore {
				bestScore = score
				bestID = it.id
			}
		}
	}
	bid := bestID
	w.Focused = &bid
	rev := sess.nextRevision()
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	return bid, rev, nil
}

// ---- Generic State Snapshot / Restore ----

// ServerSnapshot is the plugin-neutral persisted server state.
type ServerSnapshot struct {
	Version   int               `json:"version"`
	SavedAt   string            `json:"saved_at"`
	HostID    string            `json:"host_id,omitempty"`
	Sessions  []SessionSnapshot `json:"sessions"`
}

type SessionSnapshot struct {
	ID           string           `json:"id"`
	Label        string           `json:"label"`
	AutoLabel    string           `json:"auto_label,omitempty"`
	ActiveWindow string           `json:"active_window,omitempty"`
	Windows      []WindowSnapshot `json:"windows"`
}

type WindowSnapshot struct {
	ID       string          `json:"id"`
	Label    string          `json:"label"`
	Focused  string          `json:"focused,omitempty"`
	Tiled    *LayerSnapshot  `json:"tiled,omitempty"`
	Floating []LayerSnapshot `json:"floating,omitempty"`
}

type LayerSnapshot struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"`
	Bounds    [4]float64    `json:"bounds"`
	Minimized bool          `json:"minimized,omitempty"`
	Root      *NodeSnapshot `json:"root,omitempty"`
}

type NodeSnapshot struct {
	Block *BlockSnapshot `json:"block,omitempty"`
	Split *SplitSnapshot `json:"split,omitempty"`
}

type SplitSnapshot struct {
	ID        string        `json:"id"`
	Direction string        `json:"direction"`
	Ratio     float64       `json:"ratio"`
	Before    *NodeSnapshot `json:"before,omitempty"`
	After     *NodeSnapshot `json:"after,omitempty"`
}

type BlockSnapshot struct {
	ID          string          `json:"id"`
	CreatorName string          `json:"creator_name"`
	Flavor      string          `json:"flavor"`
	Label       string          `json:"label"`
	Options     json.RawMessage `json:"options,omitempty"`
	State       json.RawMessage `json:"state,omitempty"`
}

// StatefulBlock is optionally implemented by BlockImpls that persist/restore
// opaque JSON state across server restarts.
type StatefulBlock interface {
	ExportState() json.RawMessage
}

// RestorableCreator is optionally implemented by Creators that restore a
// block with a specific ID and saved opaque state.
type RestorableCreator interface {
	Restore(blockID, flavor string, options, state json.RawMessage) (BlockImpl, error)
}

// ExportSnapshot captures the current server topology with opaque block states.
func (s *Server) ExportSnapshot() ServerSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap := ServerSnapshot{
		Version: 1,
		SavedAt: time.Now().UTC().Format(time.RFC3339Nano),
		HostID:  s.hostID,
	}
	for _, sid := range s.order {
		sess, ok := s.sessions[sid]
		if !ok {
			continue
		}
		ss := SessionSnapshot{
			ID:           sess.ID,
			Label:        sess.Label,
			AutoLabel:    sess.AutoLabel,
			ActiveWindow: deref(sess.ActiveWindow),
		}
		for _, w := range sess.Windows {
			ws := WindowSnapshot{
				ID:      w.ID,
				Label:   w.Label,
				Focused: deref(w.Focused),
			}
			if w.Tiled != nil {
				ls := exportLayer(w.Tiled)
				ws.Tiled = &ls
			}
			for _, fl := range w.Floating {
				ws.Floating = append(ws.Floating, exportLayer(fl))
			}
			ss.Windows = append(ss.Windows, ws)
		}
		snap.Sessions = append(snap.Sessions, ss)
	}
	return snap
}

func exportLayer(l *Layer) LayerSnapshot {
	return LayerSnapshot{
		ID:        l.ID,
		Kind:      l.Kind,
		Bounds:    l.Bounds,
		Minimized: l.Minimized,
		Root:      exportNode(l.Root),
	}
}

func exportNode(n *Node) *NodeSnapshot {
	if n == nil {
		return nil
	}
	if n.Block != nil {
		var st json.RawMessage
		if sb, ok := n.Block.Impl.(StatefulBlock); ok {
			st = sb.ExportState()
		}
		return &NodeSnapshot{Block: &BlockSnapshot{
			ID:          n.Block.ID,
			CreatorName: n.Block.CreatorName,
			Flavor:      n.Block.Flavor,
			Label:       n.Block.Label,
			State:       st,
		}}
	}
	if n.Split != nil {
		return &NodeSnapshot{Split: &SplitSnapshot{
			ID:        n.Split.ID,
			Direction: n.Split.Direction,
			Ratio:     n.Split.Ratio,
			Before:    exportNode(n.Split.Before),
			After:     exportNode(n.Split.After),
		}}
	}
	return nil
}

// ImportSnapshot restores sessions, windows, layers, and blocks with their
// exact saved IDs.
func (s *Server) ImportSnapshot(snap ServerSnapshot) error {
	for _, ss := range snap.Sessions {
		sess := &Session{
			ID:        ss.ID,
			Label:     ss.Label,
			AutoLabel: ss.AutoLabel,
			Revision:  1,
			Blocks:    map[string]*Block{},
			Clients:   map[string]bool{},
		}
		if ss.ActiveWindow != "" {
			aw := ss.ActiveWindow
			sess.ActiveWindow = &aw
		}
		s.mu.Lock()
		s.sessions[sess.ID] = sess
		s.order = append(s.order, sess.ID)
		s.mu.Unlock()

		for _, ws := range ss.Windows {
			w := &Window{
				ID:    ws.ID,
				Label: ws.Label,
			}
			if ws.Focused != "" {
				fid := ws.Focused
				w.Focused = &fid
			}
			if ws.Tiled != nil {
				l := s.importLayer(sess, w.ID, *ws.Tiled)
				recomputeRects(l)
				w.Tiled = l
			}
			for _, fl := range ws.Floating {
				l := s.importLayer(sess, w.ID, fl)
				recomputeRects(l)
				w.Floating = append(w.Floating, l)
			}
			s.mu.Lock()
			sess.Windows = append(sess.Windows, w)
			s.mu.Unlock()
		}
	}
	return nil
}

func (s *Server) importLayer(sess *Session, windowID string, ls LayerSnapshot) *Layer {
	l := &Layer{
		ID:        ls.ID,
		Kind:      ls.Kind,
		Bounds:    ls.Bounds,
		Minimized: ls.Minimized,
	}
	l.Root = s.importNode(sess, windowID, l.ID, ls.Root)
	return l
}

func (s *Server) importNode(sess *Session, windowID, layerID string, ns *NodeSnapshot) *Node {
	if ns == nil {
		return nil
	}
	if ns.Block != nil {
		bs := ns.Block
		creator, ok := s.registry.CreatorForFlavor(bs.Flavor)
		if !ok {
			return nil
		}
		var impl BlockImpl
		var err error
		if rc, ok := creator.(RestorableCreator); ok {
			impl, err = rc.Restore(bs.ID, bs.Flavor, bs.Options, bs.State)
		} else {
			impl, err = creator.Create(bs.Flavor, bs.Options)
		}
		if err != nil {
			return nil
		}
		b := &Block{
			ID:          bs.ID,
			CreatorName: creator.Name(),
			Flavor:      bs.Flavor,
			Label:       bs.Label,
			AutoLabel:   autoBlockLabel(bs.ID),
			HostID:      s.hostID,
			UIKinds:     creatorBlockUI(creator, bs.Flavor),
			DropKinds:   creatorBlockDrop(creator, bs.Flavor),
			Impl:        impl,
			Window:      &windowID,
			Layer:       &layerID,
		}
		impl.SetEmitter(func(name string, payload any) {
			s.BlockEvent(sess.ID, b.ID, b.CreatorName, name, payload)
		})
		impl.SetExited(func(exitCode int, errMsg string) {
			s.handleBlockExit(sess.ID, b.ID, exitCode, errMsg)
		})
		_ = impl.Start(s.ctx(), b.ID)
		s.mu.Lock()
		sess.Blocks[b.ID] = b
		sess.blockOrder = append(sess.blockOrder, b.ID)
		s.mu.Unlock()
		return &Node{Block: b}
	}
	if ns.Split != nil {
		return &Node{Split: &Split{
			ID:        ns.Split.ID,
			Direction: ns.Split.Direction,
			Ratio:     ns.Split.Ratio,
			Before:    s.importNode(sess, windowID, layerID, ns.Split.Before),
			After:     s.importNode(sess, windowID, layerID, ns.Split.After),
		}}
	}
	return nil
}

// SessionCount returns the number of active sessions.
func (s *Server) SessionCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions)
}
