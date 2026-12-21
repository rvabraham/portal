package server

import (
	"time"

	"github.com/rvabraham/portal/internal/protocol"
)

type undoEntry struct {
	principal string
	sessionID string
	windowID  string
	block     *Block
	window    *Window
	blocks    []*Block // for window undo
	expiresAt time.Time
	timer     *time.Timer
}

// UndoResult describes what client.undo_close restored.
type UndoResult struct {
	SessionID string   `json:"session_id"`
	WindowID  string   `json:"window_id"`
	BlockIDs  []string `json:"block_ids"`
}

func clampUndoSecs(secs int) int {
	if secs < 0 {
		return 0
	}
	if secs > protocol.MaxUndoHoldSecs {
		return protocol.MaxUndoHoldSecs
	}
	return secs
}

// ParkBlockForUndo detaches a block from its session's layout without
// closing its underlying implementation until undoSecs expires or the
// ring evicts it. Caller runs on the ordered executor.
func (s *Server) ParkBlockForUndo(principal string, sess *Session, blockID string, undoSecs int) (uint64, error) {
	undoSecs = clampUndoSecs(undoSecs)
	if undoSecs <= 0 {
		bid := blockID
		_, rev, err := s.CloseBlock(sess, &bid, nil, false, "", true, 0)
		return rev, err
	}
	s.mu.Lock()
	b, ok := sess.blockByID(blockID)
	if !ok {
		s.mu.Unlock()
		return 0, errBlockNotFound(blockID)
	}
	winID := deref(b.Window)
	if b.Window != nil {
		if w, ok := sess.windowByID(*b.Window); ok {
			s.removeBlockFromLayer(w.Tiled, b.ID)
			for _, fl := range w.Floating {
				s.removeBlockFromLayer(fl, b.ID)
			}
			s.fixFocusLocked(sess, w)
			if w.Tiled.Root == nil && len(w.Floating) == 0 {
				// Leave an empty window placeholder so undo can restore cleanly.
			}
		}
	}
	delete(sess.Blocks, b.ID)
	b.Window = nil
	b.Layer = nil
	rev := sess.nextRevision()
	entry := &undoEntry{
		principal: principal,
		sessionID: sess.ID,
		windowID:  winID,
		block:     b,
		blocks:    []*Block{b},
		expiresAt: time.Now().Add(time.Duration(undoSecs) * time.Second),
	}
	s.pushUndoLocked(entry)
	s.emitSessionLocked(sess.ID, "block_closed", map[string]any{
		"block_id":     b.ID,
		"creator_name": b.CreatorName,
		"flavor":       b.Flavor,
		"label":        b.Label,
		"window_id":    winID,
		"reason":       "request",
		"undoable":     true,
	}, false)
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	s.mu.Unlock()
	return rev, nil
}

// ParkWindowForUndo detaches a window from its session without closing its
// blocks until undoSecs expires. Caller runs on the ordered executor.
func (s *Server) ParkWindowForUndo(principal string, sess *Session, windowID string, undoSecs int) (uint64, error) {
	undoSecs = clampUndoSecs(undoSecs)
	if undoSecs <= 0 {
		wid := windowID
		return s.CloseWindow(sess, &wid)
	}
	s.mu.Lock()
	w, ok := sess.windowByID(windowID)
	if !ok {
		s.mu.Unlock()
		return 0, errNotFound("window not found: " + windowID)
	}
	var all []*Block
	if w.Tiled != nil {
		layoutBlocks(w.Tiled.Root, &all)
	}
	for _, fl := range w.Floating {
		layoutBlocks(fl.Root, &all)
	}
	for _, b := range all {
		delete(sess.Blocks, b.ID)
	}
	newWins := make([]*Window, 0, len(sess.Windows)-1)
	for _, cur := range sess.Windows {
		if cur.ID != w.ID {
			newWins = append(newWins, cur)
		}
	}
	sess.Windows = newWins
	if sess.ActiveWindow != nil && *sess.ActiveWindow == w.ID {
		if len(sess.Windows) > 0 {
			id := sess.Windows[0].ID
			sess.ActiveWindow = &id
		} else {
			sess.ActiveWindow = nil
		}
	}
	rev := sess.nextRevision()
	entry := &undoEntry{
		principal: principal,
		sessionID: sess.ID,
		windowID:  w.ID,
		window:    w,
		blocks:    all,
		expiresAt: time.Now().Add(time.Duration(undoSecs) * time.Second),
	}
	s.pushUndoLocked(entry)
	s.emitSessionLocked(sess.ID, "window_closed", map[string]any{"window_id": w.ID}, false)
	s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	s.mu.Unlock()
	return rev, nil
}

func (s *Server) pushUndoLocked(entry *undoEntry) {
	d := time.Until(entry.expiresAt)
	if d < 0 {
		d = 0
	}
	entry.timer = time.AfterFunc(d, func() {
		s.expireUndo(entry)
	})
	s.undo = append(s.undo, entry)
	for len(s.undo) > protocol.MaxUndoEntries {
		oldest := s.undo[0]
		s.undo = s.undo[1:]
		if oldest.timer != nil {
			oldest.timer.Stop()
		}
		go s.finalizeUndoEntry(oldest)
	}
}

func (s *Server) expireUndo(target *undoEntry) {
	s.mu.Lock()
	found := false
	for i, e := range s.undo {
		if e == target {
			s.undo = append(s.undo[:i], s.undo[i+1:]...)
			found = true
			break
		}
	}
	s.mu.Unlock()
	if found {
		s.finalizeUndoEntry(target)
	}
}

func (s *Server) finalizeUndoEntry(e *undoEntry) {
	for _, b := range e.blocks {
		if b.Impl != nil {
			_ = b.Impl.Close("request")
		}
	}
}

// UndoClose restores the newest undo entry closed by principal.
// Caller runs on the ordered executor.
func (s *Server) UndoClose(principal string) (UndoResult, error) {
	s.mu.Lock()
	idx := -1
	for i := len(s.undo) - 1; i >= 0; i-- {
		if s.undo[i].principal == principal || principal == "" || s.undo[i].principal == "" {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return UndoResult{}, errNotFound("nothing to undo")
	}
	entry := s.undo[idx]
	s.undo = append(s.undo[:idx], s.undo[idx+1:]...)
	if entry.timer != nil {
		entry.timer.Stop()
	}
	sess, ok := s.sessions[entry.sessionID]
	if !ok {
		s.mu.Unlock()
		s.finalizeUndoEntry(entry)
		return UndoResult{}, errSessionNotFound(entry.sessionID)
	}

	res := UndoResult{SessionID: sess.ID, WindowID: entry.windowID, BlockIDs: []string{}}
	if entry.window != nil {
		sess.Windows = append(sess.Windows, entry.window)
		wid := entry.window.ID
		sess.ActiveWindow = &wid
		for _, b := range entry.blocks {
			sess.Blocks[b.ID] = b
			res.BlockIDs = append(res.BlockIDs, b.ID)
		}
		rev := sess.nextRevision()
		s.emitSessionLocked(sess.ID, "window_created", map[string]any{"window_id": wid, "label": entry.window.Label}, false)
		s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
		s.mu.Unlock()
		return res, nil
	}

	b := entry.block
	if b != nil {
		sess.Blocks[b.ID] = b
		var w *Window
		if existing, ok := sess.windowByID(entry.windowID); ok {
			w = existing
		} else if len(sess.Windows) > 0 {
			w = sess.Windows[0]
		}
		if w != nil {
			if w.Tiled == nil {
				w.Tiled = &Layer{ID: "layer:" + newUUID(), Kind: "tiled", Bounds: [4]float64{0, 0, 1, 1}}
			}
			if w.Tiled.Root == nil {
				w.Tiled.Root = &Node{Block: b}
			} else {
				old := *w.Tiled.Root
				w.Tiled.Root = &Node{Split: &Split{
					ID:        "split:" + newUUID(),
					Direction: "horizontal",
					Ratio:     0.5,
					Before:    &old,
					After:     &Node{Block: b},
				}}
			}
			recomputeRects(w.Tiled)
			wid := w.ID
			lid := w.Tiled.ID
			b.Window = &wid
			b.Layer = &lid
			bid := b.ID
			w.Focused = &bid
			res.WindowID = wid
		}
		res.BlockIDs = append(res.BlockIDs, b.ID)
		rev := sess.nextRevision()
		s.emitSessionLocked(sess.ID, "block_created", map[string]any{
			"block_id":     b.ID,
			"creator_name": b.CreatorName,
			"flavor":       b.Flavor,
			"label":        b.Label,
			"window_id":    res.WindowID,
			"ui":           b.UIKinds,
			"drop":         b.DropKinds,
		}, false)
		s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	}
	s.mu.Unlock()
	return res, nil
}
