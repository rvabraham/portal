package server

import (
	"encoding/json"
	"fmt"

	"github.com/rvabraham/portal/internal/ids"
	"github.com/rvabraham/portal/internal/protocol"
)

// Layout request shapes (from a layout tree in new_window/new_split/
// session.create initial_windows).

type layoutBlockNode struct {
	Flavor  string          `json:"flavor"`
	Options json.RawMessage `json:"options"`
	Label   string          `json:"label"`
}

type layoutSplitNode struct {
	Direction string          `json:"direction"`
	Ratio     *float64        `json:"ratio"`
	Before    *layoutNode     `json:"before"`
	After     *layoutNode     `json:"after"`
}

type layoutNode struct {
	Block *layoutBlockNode `json:"block"`
	Split *layoutSplitNode `json:"split"`
}

// parseLayout validates and decodes a layout node.
func parseLayout(raw []byte) (*layoutNode, error) {
	if len(raw) == 0 {
		return nil, errBadRequest("input: validating: layout is required")
	}
	var n layoutNode
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, errBadRequest(fmt.Sprintf("input: validating: malformed layout: %v", err))
	}
	if n.Block == nil && n.Split == nil {
		return nil, errBadRequest("input: validating: layout is required")
	}
	if err := validateLayoutNode(&n); err != nil {
		return nil, err
	}
	return &n, nil
}

func validateLayoutNode(n *layoutNode) error {
	switch {
	case n.Block != nil:
		if n.Block.Flavor == "" {
			return errBadRequest("input: validating: flavor is required")
		}
		if len(n.Block.Label) > 128 {
			return errBadRequest("input: validating: label is too long")
		}
		return nil
	case n.Split != nil:
		s := n.Split
		if s.Direction != "horizontal" && s.Direction != "vertical" {
			return errBadRequest(`input: validating: direction must be "horizontal" or "vertical"`)
		}
		if s.Ratio != nil && (*s.Ratio <= 0 || *s.Ratio >= 1) {
			return errBadRequest("input: validating: ratio must be greater than 0 and less than 1")
		}
		if s.Before == nil || s.After == nil {
			return errBadRequest("input: validating: before and after are required")
		}
		if err := validateLayoutNode(s.Before); err != nil {
			return err
		}
		if err := validateLayoutNode(s.After); err != nil {
			return err
		}
		return nil
	default:
		return errBadRequest("input: validating: layout is required")
	}
}

// buildTree creates blocks for a layout subtree and returns the node.
// blockIDs and splitIDs append in layout order.
func (s *Server) buildTree(sess *Session, n *layoutNode, ownerClientID string, attached bool, blockIDs *[]string, splitIDs *[]string) (*Node, error) {
	if n.Block != nil {
		b, err := s.CreateBlock(sess, n.Block.Flavor, n.Block.Options, n.Block.Label)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		if attached {
			id := ownerClientID
			b.Owner = &id
		}
		s.mu.Unlock()
		*blockIDs = append(*blockIDs, b.ID)
		return &Node{Block: b}, nil
	}
	sp := n.Split
	ratio := 0.5
	if sp.Ratio != nil {
		ratio = *sp.Ratio
	}
	before, err := s.buildTree(sess, sp.Before, ownerClientID, attached, blockIDs, splitIDs)
	if err != nil {
		return nil, err
	}
	after, err := s.buildTree(sess, sp.After, ownerClientID, attached, blockIDs, splitIDs)
	if err != nil {
		return nil, err
	}
	splitID := ids.New("split")
	*splitIDs = append(*splitIDs, splitID)
	return &Node{Split: &Split{ID: splitID, Direction: sp.Direction, Ratio: ratio, Before: before, After: after}}, nil
}

// NewWindow creates a window with the given layout. focus defaults to
// true. Caller runs on the ordered executor.
func (s *Server) NewWindow(sess *Session, label string, layout []byte, focus *bool, ownerClientID string, attached bool) (windowID string, blockIDs []string, revision uint64, err error) {
	s.mu.Lock()
	if len(sess.Windows) >= s.cfg.MaxWindowsPerSess {
		s.mu.Unlock()
		return "", nil, 0, errConflict("window limit reached")
	}
	// Count panes that would exist.
	s.mu.Unlock()

	root, err := s.parseLayoutSafe(layout)
	if err != nil {
		return "", nil, 0, err
	}

	tree, err := s.buildTree(sess, root, ownerClientID, attached, &blockIDs, &[]string{})
	if err != nil {
		// Whole layout is created or none of it is.
		for _, id := range blockIDs {
			if b, ok := sess.Blocks[id]; ok {
				b.Closing = true
				_ = b.Impl.Close("request")
				delete(sess.Blocks, id)
			}
		}
		return "", nil, 0, err
	}

	s.mu.Lock()
	w := &Window{
		ID:        ids.New("window"),
		Tiled:     &Layer{ID: ids.New("layer"), Kind: "tiled", Bounds: [4]float64{0, 0, 1, 1}, Root: tree},
	}
	w.Label = ids.AutoWindowLabel(w.ID)
	w.AutoLabel = w.Label
	if label != "" {
		w.Label = label
	}
	// Limit check: panes per window.
	if leafCount(tree) > s.cfg.MaxPanesPerWindow {
		s.mu.Unlock()
		return "", nil, 0, errConflict("pane limit reached")
	}
	sess.Windows = append(sess.Windows, w)
	makeActive := focus == nil || *focus
	if makeActive || sess.ActiveWindow == nil {
		sid := w.ID
		sess.ActiveWindow = &sid
	}
	if len(blockIDs) > 0 {
		fid := blockIDs[0]
		w.Focused = &fid
	}
	recomputeRects(w.Tiled)
	rev := sess.nextRevision()
	sess.setBlocksWindow(w)
	s.emitSessionLocked(sess.ID, "window_created", protocol.WindowCreated{
		Type:     "window_created",
		WindowID: w.ID,
		Label:    w.Label,
	}, false)
	s.emitViewChanged(sess)
	s.mu.Unlock()
	return w.ID, blockIDs, rev, nil
}

func (s *Server) parseLayoutSafe(layout []byte) (*layoutNode, error) {
	return parseLayout(layout)
}

// setBlocksWindow records placement on the tree's block records (called
// with mu held).
func (sess *Session) setBlocksWindow(w *Window) {
	var walk func(n *Node)
	walk = func(n *Node) {
		if n == nil {
			return
		}
		if n.Block != nil {
			wid := w.ID
			lid := w.Tiled.ID
			n.Block.Window = &wid
			n.Block.Layer = &lid
			return
		}
		walk(n.Split.Before)
		walk(n.Split.After)
	}
	walk(w.Tiled.Root)
}

func (s *Server) emitViewChanged(sess *Session) {
	s.emitSessionLocked(sess.ID, "session_view_changed", protocol.SessionViewChanged{
		Type:     "session_view_changed",
		Revision: sess.Revision,
	}, false)
}

// NewSplitResult is what session.new_split returns.
type NewSplitResult struct {
	AnchorID string   `json:"anchor_id"`
	BlockIDs []string `json:"block_ids"`
	SplitIDs []string `json:"split_ids"`
	Revision uint64   `json:"revision"`
}

// NewSplit creates blocks beside an anchor. Caller runs on the ordered
// executor.
func (s *Server) NewSplit(sess *Session, anchorID *string, windowID *string, direction, side string, ratio *float64, layout []byte, focus bool, ownerClientID string, attached bool) (*NewSplitResult, error) {
	root, err := parseLayout(layout)
	if err != nil {
		return nil, err
	}
	if direction != "horizontal" && direction != "vertical" {
		return nil, errBadRequest(`input: validating: direction must be "horizontal" or "vertical"`)
	}
	if side != "before" && side != "after" {
		return nil, errBadRequest(`input: validating: side must be "before" or "after"`)
	}
	r := 0.5
	if ratio != nil {
		r = *ratio
		if r <= 0 || r >= 1 {
			return nil, errBadRequest("input: validating: ratio must be greater than 0 and less than 1")
		}
	}

	s.mu.Lock()
	// Resolve the anchor: block or split in a window of this session.
	var anchorNode *Node
	var anchorSplitID string
	anchor := ""
	if anchorID != nil {
		anchor = *anchorID
	}
	if anchor == "" {
		// Focused block of window_id or the active window.
		var w *Window
		if windowID != nil {
			w, _ = sess.windowByID(*windowID)
		} else if sess.ActiveWindow != nil {
			w, _ = sess.windowByID(*sess.ActiveWindow)
		}
		if w == nil {
			s.mu.Unlock()
			return nil, errConflict("session has no windows")
		}
		if w.Focused != nil {
			anchor = *w.Focused
		} else {
			s.mu.Unlock()
			return nil, errConflict("session has no windows")
		}
	}
	// Find the anchor block node in any window's tiled layer.
	var aw *Window
	var layer *Layer
	for _, w := range sess.Windows {
		if n, ok := findBlockNode(w.Tiled.Root, anchor); ok {
			anchorNode, aw, layer = n, w, w.Tiled
			break
		}
		for _, fl := range w.Floating {
			if n, ok := findBlockNode(fl.Root, anchor); ok {
				anchorNode, aw, layer = n, w, fl
				break
			}
		}
		if anchorNode != nil {
			break
		}
	}
	if anchorNode == nil {
		// Maybe the anchor is a split id.
		for _, w := range sess.Windows {
			var found *Node
			forEachNode(w.Tiled.Root, func(n *Node) {
				if found == nil && n.Split != nil && n.Split.ID == anchor {
					found = n
				}
			})
			if found != nil {
				anchorNode, aw, layer = found, w, w.Tiled
				anchorSplitID = anchor
				break
			}
		}
	}
	if anchorNode == nil {
		s.mu.Unlock()
		return nil, errNotFound(fmt.Sprintf("anchor not found: %s", anchor))
	}
	s.mu.Unlock()

	// Build the new layout outside the lock.
	var blockIDs, splitIDs []string
	newTree, err := s.buildTree(sess, root, ownerClientID, attached, &blockIDs, &splitIDs)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	// Wrap: the anchor's old content on one side, the new layout on the
	// other, per side. Check the pane limit before mutating.
	if leafCount(layer.Root)+leafCount(newTree) > s.cfg.MaxPanesPerWindow {
		s.mu.Unlock()
		return nil, errConflict("pane limit reached")
	}
	oldAnchor := &Node{
		Rect:  anchorNode.Rect,
		Block: anchorNode.Block,
		Split: anchorNode.Split,
	}
	var before, after *Node
	if side == "after" {
		before, after = oldAnchor, newTree
	} else {
		before, after = newTree, oldAnchor
	}
	newSplitID := ids.New("split")
	allSplitIDs := append([]string{newSplitID}, splitIDs...)
	anchorNode.Split = &Split{ID: newSplitID, Direction: direction, Ratio: r, Before: before, After: after}
	anchorNode.Block = nil
	recomputeRects(layer)
	if focus {
		sid := aw.ID
		sess.ActiveWindow = &sid
		if len(blockIDs) > 0 {
			fid := blockIDs[0]
			aw.Focused = &fid
			aw.TiledZoomed = nil
			aw.FloatingZoomed = nil
		}
	}
	sess.setBlocksWindow(aw)
	rev := sess.nextRevision()
	res := &NewSplitResult{
		AnchorID: anchor,
		BlockIDs: blockIDs,
		SplitIDs: allSplitIDs,
		Revision: rev,
	}
	if anchorSplitID != "" {
		res.AnchorID = anchorSplitID
	}
	s.emitViewChanged(sess)
	s.mu.Unlock()
	return res, nil
}

// FocusBlock focuses a block and makes its window active.
func (s *Server) FocusBlock(sess *Session, blockID string) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := sess.Blocks[blockID]
	if !ok || b.Window == nil {
		return 0, errNotFound(fmt.Sprintf("block not found: %s", blockID))
	}
	w, _ := sess.windowByID(*b.Window)
	if w == nil {
		return 0, errNotFound(fmt.Sprintf("block not found: %s", blockID))
	}
	changed := false
	if sess.ActiveWindow == nil || *sess.ActiveWindow != w.ID {
		sid := w.ID
		sess.ActiveWindow = &sid
		s.emitSessionLocked(sess.ID, "active_window_changed", protocol.ActiveWindowChanged{
			Type:     "active_window_changed",
			WindowID: &sid,
		}, false)
		changed = true
	}
	if w.Focused == nil || *w.Focused != blockID {
		id := blockID
		w.Focused = &id
		// A zoomed tiled block loses its zoom when focus moves to a
		// different block of that layout.
		if w.TiledZoomed != nil && *w.TiledZoomed != blockID {
			w.TiledZoomed = nil
		}
		if w.FloatingZoomed != nil && *w.FloatingZoomed != blockID {
			w.FloatingZoomed = nil
		}
		changed = true
	}
	if changed {
		s.emitViewChanged(sess)
	}
	return sess.Revision, nil
}

// FocusWindow makes a window active.
func (s *Server) FocusWindow(sess *Session, windowID string) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := sess.windowByID(windowID)
	if !ok {
		return 0, errNotFound(fmt.Sprintf("window not found: %s", windowID))
	}
	if sess.ActiveWindow == nil || *sess.ActiveWindow != windowID {
		sid := w.ID
		sess.ActiveWindow = &sid
		s.emitSessionLocked(sess.ID, "active_window_changed", protocol.ActiveWindowChanged{
			Type:     "active_window_changed",
			WindowID: &sid,
		}, false)
		s.emitViewChanged(sess)
	}
	return sess.Revision, nil
}

// ZoomBlock zooms or restores a block.
func (s *Server) ZoomBlock(sess *Session, blockID, windowID *string, zoom *bool) (block string, zoomed bool, revision uint64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var w *Window
	var target string
	if blockID != nil {
		b, ok := sess.Blocks[*blockID]
		if !ok || b.Window == nil {
			return "", false, 0, errNotFound(fmt.Sprintf("block not found: %s", *blockID))
		}
		w, _ = sess.windowByID(*b.Window)
		target = *blockID
		// Zooming takes focus and makes the window active.
		if w != nil {
			sid := w.ID
			if sess.ActiveWindow == nil || *sess.ActiveWindow != sid {
				sess.ActiveWindow = &sid
				s.emitSessionLocked(sess.ID, "active_window_changed", protocol.ActiveWindowChanged{
					Type:     "active_window_changed",
					WindowID: &sid,
				}, false)
			}
			w.Focused = &target
		}
	} else if windowID != nil {
		w, _ = sess.windowByID(*windowID)
		if w == nil {
			return "", false, 0, errNotFound(fmt.Sprintf("window not found: %s", *windowID))
		}
		if w.Focused == nil {
			return "", false, 0, errNotFound("window has no focused block")
		}
		target = *w.Focused
	} else {
		if sess.ActiveWindow != nil {
			w, _ = sess.windowByID(*sess.ActiveWindow)
		}
		if w == nil || w.Focused == nil {
			return "", false, 0, errConflict("session has no windows")
		}
		target = *w.Focused
	}
	isZoomed := w.TiledZoomed != nil && *w.TiledZoomed == target
	want := !isZoomed
	if zoom != nil {
		want = *zoom
	}
	if want {
		id := target
		w.TiledZoomed = &id
	} else {
		w.TiledZoomed = nil
	}
	rev := sess.nextRevision()
	s.emitViewChanged(sess)
	return target, want, rev, nil
}

// ResizePane moves the border between two blocks.
func (s *Server) ResizePane(sess *Session, direction, beforeID, afterID string, ratio float64) (uint64, error) {
	if beforeID == afterID {
		return 0, errBadRequest("the two block IDs are the same")
	}
	if ratio <= 0 || ratio >= 1 {
		return 0, errBadRequest("input: validating: ratio must be greater than 0 and less than 1")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b1, ok1 := sess.Blocks[beforeID]
	b2, ok2 := sess.Blocks[afterID]
	if !ok1 || b1.Window == nil {
		return 0, errNotFound(fmt.Sprintf("block not found: %s", beforeID))
	}
	if !ok2 || b2.Window == nil {
		return 0, errNotFound(fmt.Sprintf("block not found: %s", afterID))
	}
	if *b1.Window != *b2.Window {
		return 0, errBadRequest("the blocks are in different windows")
	}
	w, _ := sess.windowByID(*b1.Window)
	split := findSplitBetween(w.Tiled.Root, direction, beforeID, afterID)
	if split == nil {
		return 0, errBadRequest("no split between the blocks in that direction")
	}
	split.Split.Ratio = ratio
	recomputeRects(w.Tiled)
	rev := sess.nextRevision()
	s.emitViewChanged(sess)
	return rev, nil
}

// CloseWindow closes a window and every block in it.
func (s *Server) CloseWindow(sess *Session, windowID *string) (uint64, error) {
	s.mu.Lock()
	var w *Window
	if windowID == nil {
		if sess.ActiveWindow == nil {
			s.mu.Unlock()
			return 0, errConflict("session has no windows")
		}
		w, _ = sess.windowByID(*sess.ActiveWindow)
	} else {
		w, _ = sess.windowByID(*windowID)
	}
	if w == nil {
		if windowID != nil {
			s.mu.Unlock()
			return 0, errNotFound(fmt.Sprintf("window not found: %s", *windowID))
		}
		s.mu.Unlock()
		return 0, errConflict("session has no windows")
	}
	var blocks []*Block
	layoutBlocks(w.Tiled.Root, &blocks)
	for _, fl := range w.Floating {
		layoutBlocks(fl.Root, &blocks)
	}
	for _, b := range blocks {
		b.Closing = true
	}
	// Remove the window first so close events see a consistent view.
	for i, x := range sess.Windows {
		if x == w {
			sess.Windows = append(sess.Windows[:i], sess.Windows[i+1:]...)
			break
		}
	}
	s.emitSessionLocked(sess.ID, "window_closed", protocol.WindowClosed{
		Type:     "window_closed",
		WindowID: w.ID,
	}, false)
	if sess.ActiveWindow != nil && *sess.ActiveWindow == w.ID {
		sess.ActiveWindow = nil
		for _, x := range sess.Windows {
			sid := x.ID
			sess.ActiveWindow = &sid
			break
		}
		var activeID *string
		if sess.ActiveWindow != nil {
			activeID = sess.ActiveWindow
		}
		s.emitSessionLocked(sess.ID, "active_window_changed", protocol.ActiveWindowChanged{
			Type:     "active_window_changed",
			WindowID: activeID,
		}, false)
	}
	s.mu.Unlock()

	for _, b := range blocks {
		_ = b.Impl.Close("request")
		s.mu.Lock()
		delete(sess.Blocks, b.ID)
		s.emitSessionLocked(sess.ID, "block_closed", protocol.BlockClosed{
			Type:        "block_closed",
			BlockID:     b.ID,
			CreatorName: b.CreatorName,
			Flavor:      b.Flavor,
			Label:       b.Label,
			WindowID:    w.ID,
			Reason:      "request",
		}, false)
		s.mu.Unlock()
	}
	s.mu.Lock()
	rev := sess.nextRevision()
	s.emitViewChanged(sess)
	s.mu.Unlock()
	return rev, nil
}

// CloseBlock closes one block (by id or by window's focused block).
func (s *Server) CloseBlock(sess *Session, blockID, windowID *string, keepLast bool, callerClient string, attached bool, undoableForSecs int) (string, uint64, error) {
	s.mu.Lock()
	var b *Block
	if blockID != nil && windowID != nil {
		s.mu.Unlock()
		return "", 0, errBadRequest("send either block_id or window_id, not both")
	}
	if blockID != nil {
		var ok bool
		b, ok = sess.Blocks[*blockID]
		if !ok {
			s.mu.Unlock()
			return "", 0, errBlockNotFound(*blockID)
		}
	} else if windowID != nil {
		w, ok := sess.windowByID(*windowID)
		if !ok {
			s.mu.Unlock()
			return "", 0, errNotFound(fmt.Sprintf("window not found: %s", *windowID))
		}
		if w.Focused == nil {
			s.mu.Unlock()
			return "", 0, errNotFound("window has no focused block")
		}
		b, ok = sess.Blocks[*w.Focused]
		if !ok {
			s.mu.Unlock()
			return "", 0, errBlockNotFound(*w.Focused)
		}
	} else {
		s.mu.Unlock()
		return "", 0, errBadRequest("send one of block_id and window_id")
	}
	if keepLast && b.Window != nil {
		w, _ := sess.windowByID(*b.Window)
		count := 0
		if w != nil {
			count = leafCount(w.Tiled.Root)
			for _, fl := range w.Floating {
				count += leafCount(fl.Root)
			}
		}
		if count <= 1 {
			s.mu.Unlock()
			return "", 0, errBadRequest("this is the only block left in the window")
		}
	}
	b.Closing = true
	wasWindow := b.Window != nil
	rev := sess.Revision
	s.removeBlockLocked(sess, b, "request")
	delete(sess.Blocks, b.ID)
	if wasWindow {
		rev = sess.nextRevision()
		s.emitViewChanged(sess)
	}
	s.mu.Unlock()
	_ = b.Impl.Close("request")
	return b.ID, rev, nil
}

// SetSessionLabel relabels a session.
func (s *Server) SetSessionLabel(sess *Session, label string) (uint64, error) {
	if len(label) > 128 {
		return 0, errBadRequest("input: validating: label is too long")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if label == "" {
		label = sess.AutoLabel
	}
	if sess.Label == label {
		return sess.Revision, nil
	}
	sess.Label = label
	s.emitSessionLocked(sess.ID, "session_label_changed", protocol.SessionLabelChanged{
		Type:      "session_label_changed",
		SessionID: sess.ID,
		Label:     label,
	}, false)
	rev := sess.nextRevision()
	s.emitViewChanged(sess)
	return rev, nil
}

// SetWindowLabel relabels a window.
func (s *Server) SetWindowLabel(sess *Session, windowID *string, label string) (uint64, error) {
	if len(label) > 128 {
		return 0, errBadRequest("input: validating: label is too long")
	}
	s.mu.Lock()
	var w *Window
	if windowID == nil {
		if sess.ActiveWindow == nil {
			s.mu.Unlock()
			return 0, errConflict("session has no windows")
		}
		w, _ = sess.windowByID(*sess.ActiveWindow)
	} else {
		w, _ = sess.windowByID(*windowID)
	}
	if w == nil {
		s.mu.Unlock()
		return 0, errNotFound("window not found")
	}
	if label == "" {
		label = w.AutoLabel
	}
	if w.Label == label {
		rev := sess.Revision
		s.mu.Unlock()
		return rev, nil
	}
	w.Label = label
	s.emitSessionLocked(sess.ID, "window_label_changed", protocol.WindowLabelChanged{
		Type:      "window_label_changed",
		WindowID:  w.ID,
		Label:     label,
	}, false)
	rev := sess.nextRevision()
	s.emitViewChanged(sess)
	s.mu.Unlock()
	return rev, nil
}

// SetBlockLabel relabels a block.
func (s *Server) SetBlockLabel(sess *Session, blockID *string, label string) (uint64, error) {
	if blockID == nil {
		return 0, errBadRequest("block_id is required")
	}
	if len(label) > 128 {
		return 0, errBadRequest("input: validating: label is too long")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := sess.Blocks[*blockID]
	if !ok {
		return 0, errBlockNotFound(*blockID)
	}
	if label == "" {
		label = autoBlockLabel(b.ID)
	}
	if b.Label == label {
		return sess.Revision, nil
	}
	b.Label = label
	rev := uint64(0)
	if b.Window != nil {
		rev = sess.nextRevision()
		s.emitViewChanged(sess)
	} else {
		rev = sess.Revision
	}
	return rev, nil
}

// OwnBlock takes ownership of a block for a client.
func (s *Server) OwnBlock(sess *Session, blockID, clientID, mode string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := sess.Blocks[blockID]
	if !ok {
		return errBlockNotFound(blockID)
	}
	switch mode {
	case "take":
		if b.Owner != nil && *b.Owner == clientID {
			return nil
		}
		id := clientID
		b.Owner = &id
	case "request":
		if b.Owner != nil && *b.Owner == clientID {
			return nil
		}
		id := clientID
		b.Owner = &id
	default:
		return errBadRequest(`input: validating: mode must be "take" or "request"`)
	}
	s.emitSessionLocked(sess.ID, "block_owner_changed", protocol.BlockOwnerChanged{
		Type:    "block_owner_changed",
		BlockID: blockID,
		Owner:   b.Owner,
		Reason:  "request",
	}, false)
	return nil
}

// DisownBlock releases ownership.
func (s *Server) DisownBlock(sess *Session, blockID, clientID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := sess.Blocks[blockID]
	if !ok {
		return errBlockNotFound(blockID)
	}
	if b.Owner != nil && *b.Owner == clientID {
		b.Owner = nil
		s.emitSessionLocked(sess.ID, "block_owner_changed", protocol.BlockOwnerChanged{
			Type:    "block_owner_changed",
			BlockID: blockID,
			Owner:   nil,
			Reason:  "release",
		}, false)
	}
	return nil
}

// DestroySession closes every block and removes the session.
func (s *Server) DestroySession(sess *Session) error {
	s.mu.Lock()
	var blocks []*Block
	for _, b := range sess.Blocks {
		b.Closing = true
		blocks = append(blocks, b)
	}
	s.mu.Unlock()
	for _, b := range blocks {
		_ = b.Impl.Close("request")
	}
	s.mu.Lock()
	delete(s.sessions, sess.ID)
	for i, id := range s.order {
		if id == sess.ID {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	s.mu.Unlock()
	s.emitControl(protocol.SessionDestroyed{
		Type:      "session_destroyed",
		SessionID: sess.ID,
	}, false)
	return nil
}
