package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"

	"github.com/rvabraham/portal/internal/ids"
	"github.com/rvabraham/portal/sdk/filetype"
)

// OpenItem describes one item passed to session.open_items.
type OpenItem struct {
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	MIME   string `json:"mime,omitempty"`
	Size   *int64 `json:"size,omitempty"`
	Path   string `json:"path,omitempty"`
	HostID string `json:"host_id,omitempty"`
}

// OpenItemsRequest is the parsed request for session.open_items.
type OpenItemsRequest struct {
	Items     []OpenItem
	Index     int
	Opener    string
	With      string
	Direction string
	OwnerID   string
	Attached  bool
}

// OpenItemsResult is the response for session.open_items.
type OpenItemsResult struct {
	BlockID  string `json:"block_id"`
	Flavor   string `json:"flavor"`
	MIME     string `json:"mime"`
	Revision uint64 `json:"revision"`
}

type openCandidate struct {
	creator     Creator
	flavor      FlavorInfo
	specificity int
	rankScore   int
	many        bool
}

// OpenItems implements session.open_items: detects the media type of items[index],
// ranks matching flavors by MIME specificity then rank, probes each candidate's
// open method without blocking the server lock, and places the accepted block
// beside the opener.
func (s *Server) OpenItems(ctx context.Context, sess *Session, req OpenItemsRequest) (OpenItemsResult, error) {
	if len(req.Items) == 0 || len(req.Items) > 4096 {
		return OpenItemsResult{}, errBadRequest("input: validating: items must contain 1 to 4096 entries")
	}
	if req.Index < 0 || req.Index >= len(req.Items) {
		return OpenItemsResult{}, errBadRequest("input: validating: index out of range")
	}
	if req.Direction != "" && req.Direction != "horizontal" && req.Direction != "vertical" {
		return OpenItemsResult{}, errBadRequest("input: validating: direction must be horizontal or vertical")
	}

	// Reject cross-host items (not supported yet).
	localHost := s.HostID()
	for _, it := range req.Items {
		if it.HostID != "" && it.HostID != localHost {
			return OpenItemsResult{}, errNotSupported("cross-host items are not supported yet")
		}
	}

	target := req.Items[req.Index]
	if target.Kind != "file" && target.Kind != "directory" {
		return OpenItemsResult{}, errBadRequest("input: validating: item at index must be file or directory")
	}
	if target.Path == "" || !filepath.IsAbs(target.Path) {
		return OpenItemsResult{}, errBadRequest("input: validating: item at index requires an absolute path")
	}

	// Resolve opener before probing candidates so bad opener fails fast.
	openerID, defaultDir, err := s.resolveOpenAnchor(sess, req.Opener)
	if err != nil {
		return OpenItemsResult{}, err
	}

	// Stat target and detect MIME from name and leading bytes (ignoring caller hint).
	fi, statErr := os.Stat(target.Path)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return OpenItemsResult{}, errNotFound("item not found: " + target.Path)
		}
		return OpenItemsResult{}, errConflict("item cannot be read: " + statErr.Error())
	}
	detectedMIME, detErr := filetype.Detect(target.Path)
	if detErr != nil {
		if errors.Is(detErr, os.ErrNotExist) {
			return OpenItemsResult{}, errNotFound("item not found: " + target.Path)
		}
		return OpenItemsResult{}, errConflict("item cannot be read: " + detErr.Error())
	}
	if fi.IsDir() {
		detectedMIME = filetype.DirectoryMIME
	}

	// Normalize item list copy.
	items := make([]OpenItem, len(req.Items))
	copy(items, req.Items)
	for i := range items {
		if items[i].Name == "" && items[i].Path != "" {
			items[i].Name = filepath.Base(items[i].Path)
		}
		if i == req.Index {
			items[i].MIME = detectedMIME
			if !fi.IsDir() {
				sz := fi.Size()
				items[i].Size = &sz
			}
		} else {
			// Server only sets mime for the item at index.
			items[i].MIME = ""
		}
	}

	candidates, err := s.rankOpenCandidates(req.With, detectedMIME)
	if err != nil {
		return OpenItemsResult{}, err
	}
	if len(candidates) == 0 {
		return OpenItemsResult{}, errNotSupported("no block opens media type " + detectedMIME)
	}

	dir := req.Direction
	if dir == "" {
		dir = defaultDir
	}

	var firstRefused *APIError
	var firstFailure error

	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return OpenItemsResult{}, errConflict("caller disconnected")
		}

		blk, err := s.createDetachedCandidate(sess, cand.creator, cand.flavor, req.OwnerID, req.Attached)
		if err != nil {
			if firstFailure == nil {
				firstFailure = err
			}
			continue
		}

		callItems := items
		callIdx := req.Index
		if !cand.many {
			callItems = []OpenItem{items[req.Index]}
			callIdx = 0
		}
		argsBytes, _ := json.Marshal(map[string]any{
			"items": callItems,
			"index": callIdx,
		})

		callCtx := WithCallInfo(ctx, CallInfo{
			SessionID: sess.ID,
			BlockID:   blk.ID,
			ClientID:  req.OwnerID,
			OpenItems: func(octx context.Context, oreq OpenItemsRequest) (OpenItemsResult, error) {
				if oreq.Opener == "" {
					oreq.Opener = blk.ID
				}
				if oreq.OwnerID == "" {
					oreq.OwnerID = req.OwnerID
				}
				return s.OpenItems(octx, sess, oreq)
			},
		})
		res, callErr := blk.Impl.Method(callCtx, "open", argsBytes)

		// If caller disconnected while probing, close candidate and abort.
		if ctx.Err() != nil {
			s.closeDetachedCandidate(sess, blk)
			return OpenItemsResult{}, errConflict("caller disconnected")
		}

		if callErr != nil {
			s.closeDetachedCandidate(sess, blk)
			var apiErr *APIError
			if errors.As(callErr, &apiErr) && apiErr.Code == "refused" {
				if firstRefused == nil {
					firstRefused = apiErr
				}
				// Refusal stops fallback immediately per rev 64 contract.
				return OpenItemsResult{}, firstRefused
			}
			if firstFailure == nil {
				firstFailure = callErr
			}
			continue
		}

		if isOpenDeclined(res) {
			s.closeDetachedCandidate(sess, blk)
			continue
		}

		// Accepted! Place block beside opener (or clean up if caller disconnected).
		rev, placeErr := s.placeOpenedBlock(ctx, sess, openerID, blk, dir)
		if placeErr != nil {
			s.closeDetachedCandidate(sess, blk)
			return OpenItemsResult{}, placeErr
		}
		return OpenItemsResult{
			BlockID:  blk.ID,
			Flavor:   blk.Flavor,
			MIME:     detectedMIME,
			Revision: rev,
		}, nil
	}

	if firstRefused != nil {
		return OpenItemsResult{}, firstRefused
	}
	if firstFailure != nil {
		return OpenItemsResult{}, errConflict(firstFailure.Error())
	}
	return OpenItemsResult{}, errNotSupported("no block accepted media type " + detectedMIME)
}

func (s *Server) resolveOpenAnchor(sess *Session, openerID string) (string, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(sess.Windows) == 0 {
		return "", "", errConflict("session has no windows")
	}

	var targetWin *Window
	var targetNode *Node

	if openerID == "" {
		if sess.ActiveWindow != nil {
			if w, ok := sess.windowByID(*sess.ActiveWindow); ok {
				targetWin = w
			}
		}
		if targetWin == nil {
			targetWin = sess.Windows[0]
		}
		if targetWin.Focused != nil {
			openerID = *targetWin.Focused
		}
	}

	if openerID == "" {
		return "", "", errNotFound("opener block is not in any window")
	}

	for _, w := range sess.Windows {
		if w.Tiled != nil {
			if n, ok := findBlockNode(w.Tiled.Root, openerID); ok {
				targetWin = w
				targetNode = n
				break
			}
		}
		for _, fl := range w.Floating {
			if n, ok := findBlockNode(fl.Root, openerID); ok {
				targetWin = w
				targetNode = n
				break
			}
		}
		if targetNode != nil {
			break
		}
	}
	if targetNode == nil {
		return "", "", errNotFound("opener block is not in any window: " + openerID)
	}
	_ = targetWin

	// Split the longer side in pixels; assume typical 16:9 / 2:1 cell viewport aspect
	// when only normalized pane rect fractions are stored.
	w := targetNode.Rect[2] * 16.0
	h := targetNode.Rect[3] * 10.0
	dir := "vertical"
	if w > h {
		dir = "horizontal"
	}
	return openerID, dir, nil
}

func (s *Server) rankOpenCandidates(withFlavor, detectedMIME string) ([]openCandidate, error) {
	if withFlavor != "" {
		cr, fl, ok := s.registry.FlavorByName(withFlavor)
		if !ok {
			return nil, errNotFound("no creator offers flavor: " + withFlavor)
		}
		if len(fl.Open) == 0 {
			return nil, errNotSupported("flavor does not support open: " + withFlavor)
		}
		many := false
		for _, cl := range fl.Open {
			if cl.Many {
				many = true
			}
		}
		return []openCandidate{{
			creator:     cr,
			flavor:      fl,
			specificity: 4,
			rankScore:   2,
			many:        many,
		}}, nil
	}

	names := s.registry.Names()
	var cands []openCandidate
	for _, cname := range names {
		cr, ok := s.registry.Creator(cname)
		if !ok {
			continue
		}
		for _, fl := range cr.Flavors() {
			if len(fl.Open) == 0 {
				continue
			}
			bestSpec := 0
			bestRank := -1
			bestMany := false
			for _, cl := range fl.Open {
				rScore := 1 // default (including unknown rank values)
				if cl.Rank == "fallback" {
					rScore = 0
				}
				for _, pat := range cl.Types {
					sp, matched := filetype.Match(pat, detectedMIME)
					if !matched {
						continue
					}
					if sp > bestSpec || (sp == bestSpec && rScore > bestRank) {
						bestSpec = sp
						bestRank = rScore
						bestMany = cl.Many
					}
				}
			}
			if bestSpec > 0 {
				cands = append(cands, openCandidate{
					creator:     cr,
					flavor:      fl,
					specificity: bestSpec,
					rankScore:   bestRank,
					many:        bestMany,
				})
			}
		}
	}

	// Specificity ALWAYS beats rank (e.g., text/csv@fallback beats text/plain@default).
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].specificity != cands[j].specificity {
			return cands[i].specificity > cands[j].specificity
		}
		if cands[i].rankScore != cands[j].rankScore {
			return cands[i].rankScore > cands[j].rankScore
		}
		return cands[i].flavor.Flavor < cands[j].flavor.Flavor
	})
	return cands, nil
}

func (s *Server) createDetachedCandidate(sess *Session, cr Creator, fl FlavorInfo, ownerID string, attached bool) (*Block, error) {
	impl, err := cr.Create(fl.Flavor, nil)
	if err != nil {
		return nil, err
	}
	bid := ids.New("block")
	var ownerPtr *string
	if attached && ownerID != "" {
		o := ownerID
		ownerPtr = &o
	}
	blk := &Block{
		ID:          bid,
		CreatorName: cr.Name(),
		Flavor:      fl.Flavor,
		Label:       DefaultBlockLabel(fl.Flavor),
		AutoLabel:   DefaultBlockLabel(fl.Flavor),
		HostID:      s.HostID(),
		UIKinds:     fl.UI,
		DropKinds:   fl.Drop,
		Impl:        impl,
		Owner:       ownerPtr,
	}
	impl.SetEmitter(func(name string, payload any) {
		s.BlockEvent(sess.ID, bid, cr.Name(), name, payload)
	})
	impl.SetExited(func(exitCode int, errMsg string) {
		s.handleBlockExit(sess.ID, bid, exitCode, errMsg)
	})
	if err := impl.Start(s.ctx(), bid); err != nil {
		_ = impl.Close("request")
		return nil, err
	}

	s.mu.Lock()
	sess.Blocks[bid] = blk
	sess.blockOrder = append(sess.blockOrder, bid)
	s.emitSessionLocked(sess.ID, "block_created", map[string]any{
		"block_id":     blk.ID,
		"label":        blk.Label,
		"creator_name": blk.CreatorName,
		"flavor":       blk.Flavor,
		"host_id":      blk.HostID,
		"owner":        blk.Owner,
	}, false)
	s.mu.Unlock()
	return blk, nil
}

func (s *Server) closeDetachedCandidate(sess *Session, blk *Block) {
	s.mu.Lock()
	if cur, ok := sess.Blocks[blk.ID]; ok {
		cur.Closing = true
		delete(sess.Blocks, blk.ID)
		s.emitSessionLocked(sess.ID, "block_closed", map[string]any{
			"block_id": blk.ID,
			"reason":   "request",
		}, false)
	}
	s.mu.Unlock()
	if blk.Impl != nil {
		_ = blk.Impl.Close("request")
	}
}

func (s *Server) placeOpenedBlock(ctx context.Context, sess *Session, openerID string, blk *Block, dir string) (uint64, error) {
	var rev uint64
	var placeErr error
	s.RunOrdered(func() {
		if ctx.Err() != nil {
			placeErr = errConflict("caller disconnected")
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()

		var win *Window
		var layer *Layer
		var node *Node
		for _, w := range sess.Windows {
			if w.Tiled != nil {
				if n, ok := findBlockNode(w.Tiled.Root, openerID); ok {
					win, layer, node = w, w.Tiled, n
					break
				}
			}
			for _, fl := range w.Floating {
				if n, ok := findBlockNode(fl.Root, openerID); ok {
					win, layer, node = w, fl, n
					break
				}
			}
			if node != nil {
				break
			}
		}
		if node == nil {
			placeErr = errNotFound("opener block is not in any window: " + openerID)
			return
		}

		orig := *node
		newLeaf := &Node{Block: blk}
		node.Block = nil
		node.Split = &Split{
			ID:        ids.New("split"),
			Direction: dir,
			Ratio:     0.5,
			Before:    &orig,
			After:     newLeaf,
		}
		recomputeRects(layer)

		wid := win.ID
		lid := layer.ID
		bid := blk.ID
		blk.Window = &wid
		blk.Layer = &lid
		win.Focused = &bid
		sess.ActiveWindow = &wid
		rev = sess.nextRevision()
		s.emitSessionLocked(sess.ID, "session_view_changed", map[string]any{"revision": rev}, false)
	})
	return rev, placeErr
}

func isOpenDeclined(res any) bool {
	if res == nil {
		return false
	}
	b, err := json.Marshal(res)
	if err != nil {
		return false
	}
	var out struct {
		Declined bool `json:"declined"`
	}
	if json.Unmarshal(b, &out) != nil {
		return false
	}
	return out.Declined
}
