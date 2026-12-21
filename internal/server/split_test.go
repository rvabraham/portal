package server

import (
	"context"
	"encoding/json"
	"testing"
)

type stubCreator struct{}

func (stubCreator) Name() string        { return "com.test" }
func (stubCreator) Title() string       { return "test" }
func (stubCreator) Description() string { return "test creator" }
func (stubCreator) Flavors() []FlavorInfo {
	return []FlavorInfo{{Name: "stub", Flavor: "com.test.stub", Title: "stub"}}
}
func (stubCreator) Create(flavor string, options json.RawMessage) (BlockImpl, error) {
	return &stubBlock{}, nil
}
func (stubCreator) API() CreatorAPI { return CreatorAPI{} }

type stubBlock struct{}

func (s *stubBlock) Start(ctx context.Context, blockID string) error { return nil }
func (s *stubBlock) Close(reason string) error                       { return nil }
func (s *stubBlock) Method(ctx context.Context, name string, args json.RawMessage) (any, error) {
	return nil, errNotFound(name)
}
func (s *stubBlock) SetEmitter(emit func(name string, payload any)) {}
func (s *stubBlock) SetExited(fn func(exitCode int, err string))    {}
func (s *stubBlock) DataRef(id string) (DataProvider, bool)         { return nil, false }

func TestNewSplitNoCycleAndRecomputesRects(t *testing.T) {
	reg := NewRegistry()
	reg.Add(stubCreator{})
	srv := New(Config{
		MaxSessions:       16,
		MaxWindowsPerSess: 16,
		MaxPanesPerWindow: 16,
		MaxBlocks:         64,
	}, reg)
	sess, err := srv.CreateSession("split-test")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	layout := []byte(`{"block":{"flavor":"com.test.stub"}}`)
	focus := true
	_, blockIDs, _, err := srv.NewWindow(sess, "win", layout, &focus, "client:test", true)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	if len(blockIDs) != 1 {
		t.Fatalf("expected 1 block, got %d", len(blockIDs))
	}
	first := blockIDs[0]

	// Split right (after) and verify no infinite recursion and both leaves remain distinct.
	ratio := 0.5
	s1, err := srv.NewSplit(sess, &first, nil, "horizontal", "after", &ratio, layout, true, "client:test", true)
	if err != nil {
		t.Fatalf("NewSplit right: %v", err)
	}
	if len(s1.BlockIDs) != 1 {
		t.Fatalf("expected 1 new block, got %v", s1.BlockIDs)
	}
	second := s1.BlockIDs[0]

	// Split down (before) on the new leaf to verify both sides work.
	ratio2 := 0.4
	s2, err := srv.NewSplit(sess, &second, nil, "vertical", "before", &ratio2, layout, false, "client:test", true)
	if err != nil {
		t.Fatalf("NewSplit down before: %v", err)
	}
	if len(s2.BlockIDs) != 1 {
		t.Fatalf("expected 1 new block, got %v", s2.BlockIDs)
	}

	if got := leafCount(sess.Windows[0].Tiled.Root); got != 3 {
		t.Fatalf("expected 3 leaves after two splits, got %d", got)
	}
	// Verify every leaf rect fits within unit bounds and has positive size.
	forEachNode(sess.Windows[0].Tiled.Root, func(n *Node) {
		if n.Rect[2] <= 0 || n.Rect[3] <= 0 {
			t.Fatalf("invalid non-positive rect %v", n.Rect)
		}
		if n.Rect[0] < 0 || n.Rect[1] < 0 || n.Rect[0]+n.Rect[2] > 1.0001 || n.Rect[1]+n.Rect[3] > 1.0001 {
			t.Fatalf("rect out of bounds %v", n.Rect)
		}
	})
}
