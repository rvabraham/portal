package server

import (
	"fmt"
)

// The window-server model: sessions hold windows; windows hold layers;
// the tiled layer holds a binary split tree of blocks; floating layers
// hold placed blocks. The core knows blocks only through the BlockImpl
// interface; it never imports concrete block packages.

// Session is one multiplexed workspace.
type Session struct {
	ID        string
	Label     string
	AutoLabel string // server-chosen fallback label
	Revision  uint64

	Windows       []*Window
	ActiveWindow  *string // active window id
	Blocks        map[string]*Block
	blockOrder    []string // creation order; list_blocks sorts by ID
	Clients       map[string]bool
}

// Window is one tab of a session.
type Window struct {
	ID        string
	Label     string
	AutoLabel string

	Tiled           *Layer
	Floating        []*Layer
	Focused         *string // focused block id
	TiledZoomed     *string // zoomed block of the tiled layer
	FloatingZoomed  *string // zoomed block of a floating layer
}

// Layer is a placement surface inside a window.
type Layer struct {
	ID       string
	Kind     string // "tiled" or "floating"
	Bounds   [4]float64
	Minimized bool
	Root     *Node // nil when empty
}

// Node is a layout tree node: a leaf block or a split.
type Node struct {
	Rect   [4]float64
	Block  *Block
	Split  *Split
}

// Split divides a node's space in two.
type Split struct {
	ID        string
	Direction string // "horizontal" | "vertical"
	Ratio     float64 // fraction the before side gets, (0,1)
	Before    *Node
	After     *Node
}

// Block is the server's record of one block instance.
type Block struct {
	ID          string
	CreatorName string
	Flavor      string
	Label       string
	AutoLabel   string
	HostID      string

	// UIKinds/DropKinds mirror the creator flavor's ui/drop capability
	// arrays.
	UIKinds  []string
	DropKinds []string

	Impl   BlockImpl
	Owner  *string // owning client id
	Window *string
	Layer  *string
	Closing bool
}

// SessionByID looks up a session.
func (s *Server) SessionByID(id string) (*Session, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.sessions[id]
	return sess, ok
}

func (s *Session) windowByID(id string) (*Window, bool) {
	for _, w := range s.Windows {
		if w.ID == id {
			return w, true
		}
	}
	return nil, false
}

func (s *Session) blockByID(id string) (*Block, bool) {
	b, ok := s.Blocks[id]
	return b, ok && !b.Closing
}

// nextRevision bumps and returns the session revision, and flags the
// view as changed (session_view_changed).
func (s *Session) nextRevision() uint64 {
	s.Revision++
	return s.Revision
}

// ---- Layout tree operations ----

// layoutBlocks returns the blocks of a tree in layout order (before
// ahead of after at each split).
func layoutBlocks(n *Node, out *[]*Block) {
	if n == nil {
		return
	}
	if n.Block != nil {
		*out = append(*out, n.Block)
		return
	}
	layoutBlocks(n.Split.Before, out)
	layoutBlocks(n.Split.After, out)
}

// forEachNode walks the tree.
func forEachNode(n *Node, fn func(*Node)) {
	if n == nil {
		return
	}
	fn(n)
	if n.Split != nil {
		forEachNode(n.Split.Before, fn)
		forEachNode(n.Split.After, fn)
	}
}

// findNodeContaining locates the parent split and side of the node that
// holds block id.
type splitSide struct {
	parent *Node
	before bool
	node   *Node
}

func findBlockNode(root *Node, blockID string) (*Node, bool) {
	var found *Node
	forEachNode(root, func(n *Node) {
		if n.Block != nil && n.Block.ID == blockID && found == nil {
			found = n
		}
	})
	return found, found != nil
}

func findParent(root *Node, target *Node) *splitSide {
	var res *splitSide
	var walk func(n *Node)
	walk = func(n *Node) {
		if n == nil || n.Split == nil || res != nil {
			return
		}
		if n.Split.Before == target {
			res = &splitSide{parent: n, before: true, node: target}
			return
		}
		if n.Split.After == target {
			res = &splitSide{parent: n, before: false, node: target}
			return
		}
		walk(n.Split.Before)
		walk(n.Split.After)
	}
	walk(root)
	return res
}

// replaceNode swaps a node's content in place (keeps tree wiring).
func replaceNode(dst, src *Node) {
	dst.Rect = src.Rect
	dst.Block = src.Block
	dst.Split = src.Split
}

// recomputeRects recomputes every node's rect from the layer bounds and
// split ratios.
func recomputeRects(layer *Layer) {
	var walk func(n *Node, r [4]float64)
	walk = func(n *Node, r [4]float64) {
		if n == nil {
			return
		}
		n.Rect = r
		if n.Split == nil {
			return
		}
		x, y, w, h := r[0], r[1], r[2], r[3]
		ratio := n.Split.Ratio
		switch n.Split.Direction {
		case "horizontal":
			walk(n.Split.Before, [4]float64{x, y, w * ratio, h})
			walk(n.Split.After, [4]float64{x + w*ratio, y, w * (1 - ratio), h})
		default: // vertical
			walk(n.Split.Before, [4]float64{x, y, w, h * ratio})
			walk(n.Split.After, [4]float64{x, y + h*ratio, w, h * (1 - ratio)})
		}
	}
	walk(layer.Root, layer.Bounds)
}

// leafCount counts blocks under a node.
func leafCount(n *Node) int {
	if n == nil {
		return 0
	}
	if n.Block != nil {
		return 1
	}
	return leafCount(n.Split.Before) + leafCount(n.Split.After)
}

// layoutOrderIDs returns block ids of the window's tiled layer in
// layout order.
func layoutOrderIDs(layer *Layer) []string {
	var blocks []*Block
	layoutBlocks(layer.Root, &blocks)
	ids := make([]string, len(blocks))
	for i, b := range blocks {
		ids[i] = b.ID
	}
	return ids
}

// findSplitBetween finds the innermost split in direction that has
// beforeID on its before side and afterID on its after side.
func findSplitBetween(root *Node, direction, beforeID, afterID string) *Node {
	contains := func(n *Node, id string) bool {
		found := false
		forEachNode(n, func(x *Node) {
			if x.Block != nil && x.Block.ID == id {
				found = true
			}
		})
		return found
	}
	var best *Node
	forEachNode(root, func(n *Node) {
		if n.Split == nil || n.Split.Direction != direction {
			return
		}
		if contains(n.Split.Before, beforeID) && contains(n.Split.After, afterID) {
			best = n // forEach walks outer-first? No: depth-first pre-order.
		}
	})
	// Pick the innermost: re-walk choosing the deepest match.
	depth := map[*Node]int{}
	var measure func(n *Node, d int)
	measure = func(n *Node, d int) {
		if n == nil {
			return
		}
		depth[n] = d
		if n.Split != nil {
			measure(n.Split.Before, d+1)
			measure(n.Split.After, d+1)
		}
	}
	measure(root, 0)
	forEachNode(root, func(n *Node) {
		if n.Split == nil || n.Split.Direction != direction {
			return
		}
		if contains(n.Split.Before, beforeID) && contains(n.Split.After, afterID) {
			if best == nil || depth[n] > depth[best] {
				best = n
			}
		}
	})
	return best
}

// DefaultBlockLabel derives the fallback label for a block from its
// flavor name (the final dotted segment).
func DefaultBlockLabel(flavor string) string {
	for i := len(flavor) - 1; i >= 0; i-- {
		if flavor[i] == '.' {
			return flavor[i+1:]
		}
	}
	return flavor
}

func autoBlockLabel(blockID string) string {
	return fmt.Sprintf("Block %s", shortID(blockID))
}
