package keymap

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseBindingSpecAndModOrder(t *testing.T) {
	cases := []struct {
		in   string
		mode string
		keys []string
	}{
		{"Shift+Cmd+D", "", []string{"shift+cmd+d"}},
		{"Command+Option+Control+Shift+k", "", []string{"ctrl+alt+shift+cmd+k"}},
		{"ctrl+b>shift+5", "", []string{"ctrl+b", "shift+5"}},
		{"ctrl+b>shift+'", "", []string{"ctrl+b", "shift+'"}},
		{"resize/left", "resize", []string{"left"}},
		{"resize/g>g", "resize", []string{"g", "g"}},
		{"ctrl+[KeyA]", "", []string{"ctrl+[KeyA]"}},
		{"[IntlBackslash]", "", []string{"[IntlBackslash]"}},
		{"cmd+=", "", []string{"cmd+="}},
		{"cmd++", "", []string{"cmd++"}},
		{"super+win+x", "", []string{"cmd+x"}},
	}
	for _, tc := range cases {
		m, ks, err := ParseBindingSpec(tc.in)
		if err != nil {
			t.Fatalf("ParseBindingSpec(%q) failed: %v", tc.in, err)
		}
		if m != tc.mode || strings.Join(ks, ",") != strings.Join(tc.keys, ",") {
			t.Errorf("ParseBindingSpec(%q) = (%q, %v), want (%q, %v)", tc.in, m, ks, tc.mode, tc.keys)
		}
	}

	for _, bad := range []string{"foo", "root/a", "key_q", "shift_left", ""} {
		if _, _, err := ParseBindingSpec(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestMergeLayersConflictsModesAndBlocking(t *testing.T) {
	defaults := Layer{
		Name:       "default",
		IsDefaults: true,
		Bindings: []Binding{
			{Keys: []string{"cmd+d"}, Action: "pane.split", Args: json.RawMessage(`{"direction":"right"}`)},
			{Keys: []string{"ctrl+b"}, Action: "pane.send_key"},
			{Keys: []string{"left"}, Action: "pane.focus"},
		},
	}
	config := Layer{
		Name:         "config",
		IsUserConfig: true,
		Modes: []ModeDecl{
			{Name: "resize", Exclusive: true},
			{Name: "empty_mode", Exclusive: false},
		},
		Bindings: []Binding{
			{Keys: []string{"ctrl+b", "c"}, Action: "client.tab.new", Source: "init.lua:10"},
			{Keys: []string{"left"}, Action: "pane.resize", Mode: "resize", Source: "init.lua:20"},
			{Keys: []string{"cmd+shift+m"}, Action: "client.mode.enter", Args: json.RawMessage(`{"name":"missing"}`), Source: "init.lua:25"},
			{Keys: []string{"cmd+k"}, Action: "custom_act", Args: json.RawMessage(`{"bogus":1}`), Source: "init.lua:30"},
		},
		Removals: []Removal{
			{Keys: []string{"left"}, Mode: "resize"}, // blocks global "left" inside resize mode
			{Keys: []string{"cmd+z"}},                // unused removal -> warning
		},
	}
	overrides := Layer{
		Name: "settings",
		Bindings: []Binding{
			{Keys: []string{"cmd+e"}, Action: "pane.split"},
		},
		Removals: []Removal{
			{Keys: []string{"cmd+d"}, Action: "pane.split"},
		},
	}

	clientActions := []ActionSpec{
		{Name: "pane.split", Kind: "client"},
		{Name: "pane.send_key", Kind: "client"},
		{Name: "pane.focus", Kind: "client"},
		{Name: "pane.resize", Kind: "client"},
		{Name: "client.tab.new", Kind: "client"},
		{Name: "client.mode.enter", Kind: "client"},
	}
	serverActions := []ActionSpec{
		{
			Name: "custom_act",
			Kind: "lua",
			Args: json.RawMessage(`{"type":"object","properties":{"file":{"type":"string"}},"additionalProperties":false}`),
		},
	}

	res, err := Merge([]Layer{defaults, config, overrides}, clientActions, serverActions)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}

	// cmd+d was removed by overrides.
	for _, b := range res.Bindings {
		if strings.Join(b.Keys, ">") == "cmd+d" {
			t.Errorf("expected cmd+d to be removed, still present from %s", b.Source)
		}
	}
	// Highest priority binding should be cmd+e from settings.
	if res.Bindings[0].Action != "pane.split" || res.Bindings[0].Source != "settings" {
		t.Errorf("unexpected top binding: %+v", res.Bindings[0])
	}
	// Hash must be deterministic 64-hex SHA-256.
	if len(res.Config.Hash) != 64 {
		t.Errorf("expected 64-char sha256 hash, got %q", res.Config.Hash)
	}
	res2, _ := Merge([]Layer{defaults, config, overrides}, clientActions, serverActions)
	if res.Config.Hash != res2.Config.Hash {
		t.Errorf("hash not deterministic: %s vs %s", res.Config.Hash, res2.Config.Hash)
	}

	// Check expected diagnostic warnings.
	var msgs []string
	for _, d := range res.Diagnostics {
		msgs = append(msgs, d.Message)
	}
	joined := strings.Join(msgs, "\n")
	for _, want := range []string{"shadowed by", "removed nothing", `mode "empty_mode" has no bindings`, `mode "missing" does not exist`, `no argument named "bogus"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected diagnostic containing %q, got:\n%s", want, joined)
		}
	}

	// Mode "resize" must be exclusive with "left" blocked.
	foundResize := false
	for _, m := range res.Modes {
		if m.Name == "resize" {
			foundResize = true
			if !m.Exclusive || len(m.Blocked) != 1 || m.Blocked[0][0] != "left" {
				t.Errorf("unexpected resize mode state: %+v", m)
			}
		}
	}
	if !foundResize {
		t.Errorf("missing resize mode in %+v", res.Modes)
	}
}
