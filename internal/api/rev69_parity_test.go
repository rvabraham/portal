package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/keymap"
	"github.com/rvabraham/portal/internal/lua"
	"github.com/rvabraham/portal/internal/pairing"
	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/internal/terminal"
	"github.com/rvabraham/portal/internal/viewer"
)

func TestRev66PairingAdmitAndGuests(t *testing.T) {
	reg := server.NewRegistry()
	srv := server.New(server.Config{StateDir: t.TempDir()}, reg)
	r := NewRouter(server.NewDataHub(srv))
	id, err := pairing.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	pm := pairing.NewManager(id, "", nil)
	r.SetPairingManager(pm)
	defer pm.Shutdown()
	srv.SetRouter(r)

	// Invalid nodekey rejected.
	_, err = r.Handle(context.Background(), srv, &server.Conn{}, "server.pairing.admit", []byte(`{"device_id":"bad"}`))
	var apiErr *server.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "bad_request" {
		t.Fatalf("expected bad_request for invalid nodekey, got %v", err)
	}

	// Only one of session_id / block_id rejected.
	key := "nodekey:" + strings.Repeat("a", 64)
	_, err = r.Handle(context.Background(), srv, &server.Conn{}, "server.pairing.admit", json.RawMessage(`{"device_id":"`+key+`","session_id":"session:1"}`))
	if !errors.As(err, &apiErr) || apiErr.Code != "bad_request" {
		t.Fatalf("expected bad_request for half session/block, got %v", err)
	}

	// Direct admit via forwarded_for context succeeds and exposes guests in server.status.
	ctx := server.WithForwardedFor(context.Background(), "client:remote-1")
	res, err := r.Handle(ctx, srv, &server.Conn{}, "server.pairing.admit", json.RawMessage(`{"device_id":"`+key+`"}`))
	if err != nil {
		t.Fatalf("direct admit failed: %v", err)
	}
	resMap := res.(map[string]any)
	addr, _ := resMap["address"].(string)
	if addr == "" {
		t.Fatalf("expected non-empty pairing address, got %v", res)
	}
	decoded, _, err := pairing.DecodePairingAddress(addr)
	if err != nil || decoded == "" {
		t.Fatalf("DecodePairingAddress(%q) failed: %v", addr, err)
	}

	st := pm.Status()
	if st.State != "on" {
		t.Fatalf("expected state=on while guest admitted, got %q", st.State)
	}
	if len(st.Guests) != 1 || st.Guests[0].ID != key || st.Guests[0].ClientID != "client:remote-1" {
		t.Fatalf("unexpected guests: %+v", st.Guests)
	}

	// CloseWindow keeps state=on while guest is admitted.
	st2 := pm.CloseWindow()
	if st2.State != "on" {
		t.Fatalf("expected state=on after CloseWindow with guest, got %q", st2.State)
	}
}

func TestRev68ServerFocusHistoryReverseAndLegacyAlias(t *testing.T) {
	reg := server.NewRegistry()
	reg.Add(terminal.NewCreator())
	srv := server.New(server.Config{StateDir: t.TempDir()}, reg)
	r := NewRouter(server.NewDataHub(srv))
	srv.SetRouter(r)

	s1, err := srv.CreateSession("s1")
	if err != nil {
		t.Fatal(err)
	}
	s2, err := srv.CreateSession("s2")
	if err != nil {
		t.Fatal(err)
	}
	// Seed focus history on a client across two sessions.
	srv.RecordFocus("c1", s1.ID, "w1", "b1")
	w1, b1, _, err := srv.NewWindow(s1, "w1", []byte(`{"block":{"flavor":"com.superlogical.terminal.shell","command":["/bin/sh","-c","sleep 5"]}}`), nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	w2, b2, _, err := srv.NewWindow(s2, "w2", []byte(`{"block":{"flavor":"com.superlogical.terminal.shell","command":["/bin/sh","-c","sleep 5"]}}`), nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	srv.RecordFocus("c1", s1.ID, w1, b1[0])
	srv.RecordFocus("c1", s2.ID, w2, b2[0])

	// Step back via new rev 68 name with not_session_id filter.
	res, err := srv.FocusHistoryReverseOpts("c1", server.FocusHistoryReverseOptions{
		NotSessionID: s2.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Reversed || res.SessionID != s1.ID || res.WindowID != w1 || res.BlockID != b1[0] || res.Cursor == nil {
		t.Fatalf("unexpected FocusHistoryReverseOpts result: %+v", res)
	}

	// Exhausting history returns reversed=false without error.
	res2, err := srv.FocusHistoryReverseOpts("c1", server.FocusHistoryReverseOptions{
		Cursor: res.Cursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Reversed {
		t.Fatalf("expected reversed=false when exhausted, got %+v", res2)
	}

	// Legacy alias is registered and routes identically.
	if !r.MethodKnown("server.focus_history.reverse") || !r.MethodKnown("focus_history.reverse") {
		t.Fatalf("expected both server.focus_history.reverse and focus_history.reverse to be known")
	}
}

func TestRev69BlockKeysHashAndLegacyFiltering(t *testing.T) {
	dir := t.TempDir()
	initPath := filepath.Join(dir, "init.lua")
	if err := os.WriteFile(initPath, []byte(`
rex.bind("n", "com.superlogical.fs.rename")
rex.bind("G", "com.superlogical.viewer.scroll_to_bottom")
rex.bind("?", "com.superlogical.viewer.shortcuts")
rex.unbind("r", "com.superlogical.fs.rename")
`), 0o600); err != nil {
		t.Fatal(err)
	}

	reg := server.NewRegistry()
	srv := server.New(server.Config{StateDir: dir}, reg)
	r := NewRouter(server.NewDataHub(srv))
	cfgMgr := lua.NewConfigManager(initPath, srv.InstanceID(), NewServerLuaHost(srv, r, nil))
	defer cfgMgr.Close()
	r.SetConfigManager(cfgMgr)

	// Hash must be non-empty even BEFORE any init.lua reload or creators.
	gen0, hash0 := cfgMgr.Status()
	if gen0 != 1 || len(hash0) != 64 {
		t.Fatalf("expected initial gen=1 and 64-char hash, got gen=%d hash=%q", gen0, hash0)
	}

	// Adding block creators changes hash WITHOUT bumping generation.
	reg.Add(viewer.NewCreator())
	r.SyncCreatorActions(srv)
	gen1, hash1 := cfgMgr.Status()
	if gen1 != gen0 {
		t.Fatalf("expected generation to stay %d when block types changed, got %d", gen0, gen1)
	}
	if hash1 == hash0 {
		t.Fatalf("expected config hash to change when viewer creator added")
	}

	// Reload init.lua and check resolved keymap.
	gen2, _, diags, err := cfgMgr.Reload()
	if err != nil {
		t.Fatalf("Reload failed: %v (diags=%+v)", err, diags)
	}
	if gen2 != 1 {
		t.Fatalf("expected generation=1 on first reload, got %d", gen2)
	}
	gen3, _, _, err := cfgMgr.Reload()
	if err != nil {
		t.Fatalf("second Reload failed: %v", err)
	}
	if gen3 <= gen2 {
		t.Fatalf("expected generation bump on second reload, got %d <= %d", gen3, gen2)
	}

	res, err := cfgMgr.Keymap("c1", lua.KeymapRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// Viewer bindings should carry block_type and come first.
	foundG, foundQ := false, false
	for _, b := range res.Bindings {
		if b.Action == "com.superlogical.viewer.scroll_to_bottom" {
			foundG = true
			if b.BlockType != brand.CreatorViewer || len(b.Keys) != 1 || b.Keys[0] != "G" {
				t.Fatalf("unexpected viewer G binding: %+v", b)
			}
		}
		if b.Action == "com.superlogical.viewer.shortcuts" {
			foundQ = true
			if b.BlockType != brand.CreatorViewer || len(b.Keys) != 1 || b.Keys[0] != "?" {
				t.Fatalf("unexpected viewer ? binding: %+v", b)
			}
		}
	}
	if !foundG || !foundQ {
		t.Fatalf("expected both G and ? bindings in %+v", res.Bindings)
	}

	// Legacy rev 68 filter converts G -> shift+g, strips block_type, drops ?, strips actions[].keys.
	legacy := filterKeymapForRev68(res)
	legacyG := false
	for _, b := range legacy.Bindings {
		if b.BlockType != "" {
			t.Fatalf("rev 68 binding leaked block_type: %+v", b)
		}
		if b.Action == "com.superlogical.viewer.scroll_to_bottom" {
			legacyG = true
			if len(b.Keys) != 1 || b.Keys[0] != "shift+g" {
				t.Fatalf("expected legacy G -> shift+g, got %+v", b.Keys)
			}
		}
		if b.Action == "com.superlogical.viewer.shortcuts" {
			t.Fatalf("expected unrepresentable ? binding to be omitted for rev 68")
		}
	}
	if !legacyG {
		t.Fatalf("expected legacy shift+g binding")
	}
	for _, a := range legacy.Actions {
		if len(a.Keys) > 0 {
			t.Fatalf("rev 68 action leaked keys: %+v", a)
		}
	}

	// Confirm legacy key conversion helpers directly.
	if lk, ok := keymap.LegacyKeyFromBlockType("super+k"); !ok || lk != "cmd+k" {
		t.Fatalf("LegacyKeyFromBlockType(super+k) = (%q, %v)", lk, ok)
	}
	if btk, ok := keymap.BlockTypeKeyFromChord("shift+/"); ok {
		t.Fatalf("expected shift+/ not to be representable as block_type key, got %q", btk)
	}

	// Terminal creator advertises rev 69 drop types and action metadata.
	tc := terminal.NewCreator()
	drop := tc.Flavors()[0].Drop
	if len(drop) != 3 || drop[2] != "text/plain" {
		t.Fatalf("expected terminal drop=[file directory text/plain], got %v", drop)
	}
	foundClear, foundReset := false, false
	for _, m := range tc.API().Methods {
		if m.Name == "clear" && m.Action != nil && m.Action.Title == "Clear Terminal" {
			foundClear = true
		}
		if m.Name == "reset" && m.Action != nil && m.Action.Title == "Reset Terminal" {
			foundReset = true
		}
	}
	if !foundClear || !foundReset {
		t.Fatalf("expected terminal clear & reset action metadata (clear=%v reset=%v)", foundClear, foundReset)
	}
}
