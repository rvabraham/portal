package server

import (
	"sort"
)

// Session views, in the exact wire shapes (field order follows the
// reference schemas; the bytes on the wire are compared against the
// captured traces in test/conformance).

type ViewResponse struct {
	Revision      uint64       `json:"revision"`
	SessionID     string       `json:"session_id"`
	Label         string       `json:"label"`
	ActiveWindowID *string     `json:"active_window_id,omitempty"`
	Windows       []ViewWindow `json:"windows"`
}

type ViewWindow struct {
	WindowID          string      `json:"window_id"`
	Label             string      `json:"label"`
	FocusedBlockID    *string     `json:"focused_block_id,omitempty"`
	ZoomedBlockID     *string     `json:"zoomed_block_id,omitempty"`
	TiledZoomedBlockID *string    `json:"tiled_zoomed_block_id,omitempty"`
	Layers            []ViewLayer `json:"layers"`
}

type ViewLayer struct {
	LayerID string      `json:"layer_id"`
	Kind    string      `json:"kind"`
	Bounds  []float64   `json:"bounds"`
	Layout  *ViewNode   `json:"layout"`
	Blocks  []ViewBlock `json:"blocks"`
}

type ViewNode struct {
	Rect    []float64  `json:"rect"`
	BlockID *string    `json:"block_id,omitempty"`
	Split   *ViewSplit `json:"split,omitempty"`
}

type ViewSplit struct {
	SplitID   *string   `json:"split_id"`
	Direction string    `json:"direction"`
	Ratio     float64   `json:"ratio"`
	Before    *ViewNode `json:"before"`
	After     *ViewNode `json:"after"`
}

type ViewBlock struct {
	BlockID     string   `json:"block_id"`
	Label       string   `json:"label"`
	CreatorName string   `json:"creator_name"`
	Flavor      string   `json:"flavor"`
	HostID      string   `json:"host_id,omitempty"`
	Owner       *string  `json:"owner,omitempty"`
	UI          []string `json:"ui,omitempty"`
	Drop        []string `json:"drop,omitempty"`
}

// BuildView renders a session's current view. Callers must hold at
// least a read lock on the server (the session tree is not mutated
// during ordered method execution).
func BuildView(sess *Session) ViewResponse {
	v := ViewResponse{
		Revision:      sess.Revision,
		SessionID:     sess.ID,
		Label:         sess.Label,
		ActiveWindowID: sess.ActiveWindow,
	}
	for _, w := range sess.Windows {
		vw := ViewWindow{
			WindowID:           w.ID,
			Label:              w.Label,
			FocusedBlockID:     w.Focused,
			TiledZoomedBlockID: w.TiledZoomed,
			ZoomedBlockID:      w.FloatingZoomed,
		}
		layers := append([]*Layer{w.Tiled}, w.Floating...)
		for _, layer := range layers {
			if layer == nil {
				continue
			}
			vl := ViewLayer{
				LayerID: layer.ID,
				Kind:    layer.Kind,
				Bounds:  layer.Bounds[:],
				Layout:  buildViewNode(layer.Root),
			}
			var blocks []*Block
			layoutBlocks(layer.Root, &blocks)
			for _, b := range blocks {
				vl.Blocks = append(vl.Blocks, buildViewBlock(b))
			}
			if vl.Blocks == nil {
				vl.Blocks = []ViewBlock{}
			}
			if layer.Minimized {
				// state is expressed by the "state" member in the
				// reference; M1 has no minimized layers.
			}
			vw.Layers = append(vw.Layers, vl)
		}
		v.Windows = append(v.Windows, vw)
	}
	if v.Windows == nil {
		v.Windows = []ViewWindow{}
	}
	return v
}

func buildViewNode(n *Node) *ViewNode {
	if n == nil {
		return nil
	}
	vn := &ViewNode{Rect: n.Rect[:]}
	if n.Block != nil {
		id := n.Block.ID
		vn.BlockID = &id
		return vn
	}
	sid := n.Split.ID
	vn.Split = &ViewSplit{
		SplitID:   &sid,
		Direction: n.Split.Direction,
		Ratio:     n.Split.Ratio,
		Before:    buildViewNode(n.Split.Before),
		After:     buildViewNode(n.Split.After),
	}
	return vn
}

func buildViewBlock(b *Block) ViewBlock {
	return ViewBlock{
		BlockID:     b.ID,
		Label:       b.Label,
		CreatorName: b.CreatorName,
		Flavor:      b.Flavor,
		HostID:      b.HostID,
		Owner:       b.Owner,
		UI:          b.UIKinds,
		Drop:        b.DropKinds,
	}
}

// ListBlocks renders session.list_blocks (sorted by block_id).
type ListBlocksResponse struct {
	Blocks []ListBlock `json:"blocks"`
}

type ListBlock struct {
	BlockID     string   `json:"block_id"`
	Label       string   `json:"label"`
	CreatorName string   `json:"creator_name"`
	Flavor      string   `json:"flavor"`
	HostID      string   `json:"host_id,omitempty"`
	Placement   string   `json:"placement"`
	WindowID    *string  `json:"window_id,omitempty"`
	LayerID     *string  `json:"layer_id,omitempty"`
	Owner       *string  `json:"owner,omitempty"`
	UI          []string `json:"ui,omitempty"`
	Drop        []string `json:"drop,omitempty"`
}

func BuildListBlocks(sess *Session) ListBlocksResponse {
	ids := make([]string, 0, len(sess.Blocks))
	for id := range sess.Blocks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := ListBlocksResponse{Blocks: []ListBlock{}}
	for _, id := range ids {
		b := sess.Blocks[id]
		placement := "detached"
		if b.Window != nil {
			placement = "placed"
		}
		out.Blocks = append(out.Blocks, ListBlock{
			BlockID:     b.ID,
			Label:       b.Label,
			CreatorName: b.CreatorName,
			Flavor:      b.Flavor,
			HostID:      b.HostID,
			Placement:   placement,
			WindowID:    b.Window,
			LayerID:     b.Layer,
			Owner:       b.Owner,
			UI:          b.UIKinds,
			Drop:        b.DropKinds,
		})
	}
	return out
}
