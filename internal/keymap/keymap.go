package keymap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ForwardAction is the virtual action name reported for Lua function bindings.
const ForwardAction = "client.key.forward"

// Binding is one key binding in a layer or resolved keymap.
type Binding struct {
	Keys   []string        `json:"keys"`
	Action string          `json:"action"`
	Args   json.RawMessage `json:"args,omitempty"`
	Source string          `json:"source,omitempty"`
	Mode   string          `json:"mode,omitempty"`
}

// Removal removes bindings (or an entire mode when Keys is empty) from lower layers.
type Removal struct {
	Keys   []string `json:"keys"`
	Action string   `json:"action,omitempty"`
	Mode   string   `json:"mode,omitempty"`
}

// ModeDecl declares a mode and its options.
type ModeDecl struct {
	Name      string `json:"name"`
	Exclusive bool   `json:"exclusive"`
	Source    string `json:"source,omitempty"`
}

// Layer is a named stack layer (defaults, init.lua, client scripts, overrides).
type Layer struct {
	Name     string     `json:"name"`
	Bindings []Binding  `json:"bindings,omitempty"`
	Removals []Removal  `json:"removals,omitempty"`
	Modes    []ModeDecl `json:"modes,omitempty"`
	// IsDefaults suppresses unused-removal and defaults-vs-defaults conflict warnings.
	IsDefaults bool `json:"-"`
	// IsUserConfig enables file:line sources stored on each binding.
	IsUserConfig bool `json:"-"`
}

// ActionSpec describes an action for validation and palette listing.
type ActionSpec struct {
	Name        string          `json:"name"`
	Kind        string          `json:"kind,omitempty"` // "client", "lua", "block"
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Category    string          `json:"category,omitempty"`
	Keywords    string          `json:"keywords,omitempty"`
	Args        json.RawMessage `json:"args,omitempty"`
	Repeats     bool            `json:"repeats,omitempty"`
	Source      string          `json:"source,omitempty"`
}

// Diagnostic reports a keymap warning or error.
type Diagnostic struct {
	Severity string `json:"severity"` // "warning" | "error"
	Source   string `json:"source,omitempty"`
	Message  string `json:"message"`
	Action   string `json:"action,omitempty"`
	Key      string `json:"key,omitempty"`
	Mode     string `json:"mode,omitempty"`
}

// ResolvedMode is a mode entry returned by client.keymap.
type ResolvedMode struct {
	Name      string     `json:"name"`
	Exclusive bool       `json:"exclusive"`
	Blocked   [][]string `json:"blocked,omitempty"`
}

// ConfigInfo describes the configuration state associated with a keymap.
type ConfigInfo struct {
	Path       string `json:"path"`
	Exists     bool   `json:"exists"`
	Generation int    `json:"generation"`
	InstanceID string `json:"instance_id"`
	Hash       string `json:"hash"`
}

// Result is the resolved output of Merge (matches client.keymap output_schema).
type Result struct {
	Bindings    []Binding      `json:"bindings"`
	Diagnostics []Diagnostic   `json:"diagnostics"`
	Actions     []ActionSpec   `json:"actions,omitempty"`
	Modes       []ResolvedMode `json:"modes,omitempty"`
	Config      ConfigInfo     `json:"config"`
}

// ValidateLayerNames verifies layer names are non-empty, colon-free, and unique.
func ValidateLayerNames(defaults, overrides []Layer) error {
	seen := map[string]bool{}
	for _, list := range [][]Layer{defaults, overrides} {
		for _, l := range list {
			if l.Name == "" {
				return fmt.Errorf("layer name must not be empty")
			}
			if strings.ContainsRune(l.Name, ':') {
				return fmt.Errorf("layer name %q must not contain ':'", l.Name)
			}
			if seen[l.Name] {
				return fmt.Errorf("duplicate layer name %q", l.Name)
			}
			seen[l.Name] = true
		}
	}
	return nil
}

type modeState struct {
	name      string
	exclusive bool
	declared  bool
	blocked   map[string][]string
}

type stackEntry struct {
	binding    Binding
	layerName  string
	isDefaults bool
	order      int
}

func keysKey(keys []string) string {
	return strings.Join(keys, "\x00")
}

func formatKeysSpace(keys []string) string {
	return strings.Join(keys, " ")
}

func normalizeKeys(keys []string) ([]string, bool) {
	out := make([]string, len(keys))
	allKnown := true
	for i, k := range keys {
		nk, ok := TryNormalizeChord(k)
		out[i] = nk
		if !ok {
			allKnown = false
		}
	}
	return out, allKnown
}

// Merge layers bottom-to-top and computes resolved bindings, modes,
// diagnostics, and a canonical SHA-256 hash.
func Merge(layers []Layer, clientActions, serverActions []ActionSpec) (*Result, error) {
	res := &Result{
		Bindings:    []Binding{},
		Diagnostics: []Diagnostic{},
	}

	var entries []stackEntry
	modes := map[string]*modeState{}
	orderSeq := 0

	ensureMode := func(name string) *modeState {
		ms, ok := modes[name]
		if !ok {
			ms = &modeState{name: name, blocked: map[string][]string{}}
			modes[name] = ms
		}
		return ms
	}

	for _, layer := range layers {
		// Validate mode names and apply removals to layers BENEATH this layer.
		for _, rem := range layer.Removals {
			if rem.Mode != "" && !ValidModeName(rem.Mode) {
				return nil, fmt.Errorf("invalid mode name %q", rem.Mode)
			}
			if len(rem.Keys) == 0 {
				if rem.Mode == "" {
					continue
				}
				if rem.Action != "" {
					return nil, fmt.Errorf("whole-mode removal for %q must not specify action", rem.Mode)
				}
				// Drop all lower-layer bindings and declaration for this mode.
				kept := entries[:0]
				for _, e := range entries {
					if e.binding.Mode != rem.Mode {
						kept = append(kept, e)
					}
				}
				entries = kept
				delete(modes, rem.Mode)
				continue
			}

			normKeys, allKnown := normalizeKeys(rem.Keys)
			targetKey := keysKey(normKeys)
			removedAny := false
			kept := entries[:0]
			for _, e := range entries {
				if e.binding.Mode == rem.Mode && keysKey(e.binding.Keys) == targetKey &&
					(rem.Action == "" || e.binding.Action == rem.Action) {
					removedAny = true
					continue
				}
				kept = append(kept, e)
			}
			entries = kept

			isBlocking := rem.Mode != "" && rem.Action == ""
			if isBlocking {
				ms := ensureMode(rem.Mode)
				ms.blocked[targetKey] = normKeys
			}
			if !removedAny && !layer.IsDefaults && allKnown && !isBlocking {
				res.Diagnostics = append(res.Diagnostics, Diagnostic{
					Severity: "warning",
					Source:   layer.Name,
					Message:  fmt.Sprintf("unbind of %s removed nothing", formatKeysSpace(normKeys)),
					Action:   rem.Action,
					Key:      formatKeysSpace(normKeys),
					Mode:     rem.Mode,
				})
			}
		}

		// Register mode declarations from this layer.
		for _, md := range layer.Modes {
			if !ValidModeName(md.Name) {
				return nil, fmt.Errorf("invalid mode name %q", md.Name)
			}
			ms := ensureMode(md.Name)
			ms.exclusive = md.Exclusive
			ms.declared = true
		}

		// Add this layer's bindings (later bindings in the same layer sit higher).
		for _, b := range layer.Bindings {
			if b.Mode != "" && !ValidModeName(b.Mode) {
				return nil, fmt.Errorf("invalid mode name %q", b.Mode)
			}
			if len(b.Keys) == 0 {
				continue
			}
			normKeys, _ := normalizeKeys(b.Keys)
			src := layer.Name
			if layer.IsUserConfig && b.Source != "" {
				src = b.Source
			}
			nb := Binding{
				Keys:   normKeys,
				Action: b.Action,
				Args:   b.Args,
				Source: src,
				Mode:   b.Mode,
			}
			if nb.Mode != "" {
				ensureMode(nb.Mode)
			}
			orderSeq++
			entries = append(entries, stackEntry{
				binding:    nb,
				layerName:  layer.Name,
				isDefaults: layer.IsDefaults,
				order:      orderSeq,
			})
		}
	}

	// Sort resolved bindings highest-priority first (reverse order of insertion).
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].order > entries[j].order
	})

	// Detect binding-vs-sequence prefix conflicts within each mode (including global "").
	type firstKeyInfo struct {
		top    stackEntry
		hasSeq bool
		hasSng bool
		seqTop stackEntry
		sngTop stackEntry
	}
	byFirst := map[string]*firstKeyInfo{}
	warnedConflict := map[string]bool{}
	for _, e := range entries {
		fk := e.binding.Mode + "\x01" + e.binding.Keys[0]
		info, ok := byFirst[fk]
		if !ok {
			info = &firstKeyInfo{top: e}
			byFirst[fk] = info
		}
		if len(e.binding.Keys) > 1 {
			if !info.hasSeq {
				info.hasSeq = true
				info.seqTop = e
			}
		} else {
			if !info.hasSng {
				info.hasSng = true
				info.sngTop = e
			}
		}
	}
	for fk, info := range byFirst {
		if info.hasSeq && info.hasSng {
			if info.seqTop.isDefaults && info.sngTop.isDefaults {
				continue
			}
			// Determine which is shadowed (lower order).
			winner, loser := info.seqTop, info.sngTop
			if info.sngTop.order > info.seqTop.order {
				winner, loser = info.sngTop, info.seqTop
			}
			if !warnedConflict[fk] {
				warnedConflict[fk] = true
				res.Diagnostics = append(res.Diagnostics, Diagnostic{
					Severity: "warning",
					Source:   loser.binding.Source,
					Message: fmt.Sprintf("%s (%s, %s) is shadowed by %s (%s, %s)",
						formatKeysSpace(loser.binding.Keys), loser.binding.Action, loser.binding.Source,
						formatKeysSpace(winner.binding.Keys), winner.binding.Action, winner.binding.Source),
					Action: loser.binding.Action,
					Key:    formatKeysSpace(loser.binding.Keys),
					Mode:   loser.binding.Mode,
				})
			}
		}
	}

	// Build resolved bindings and mode metadata.
	modeHasBinding := map[string]bool{}
	for _, e := range entries {
		res.Bindings = append(res.Bindings, e.binding)
		if e.binding.Mode != "" {
			modeHasBinding[e.binding.Mode] = true
		}
	}

	if len(modes) > 0 {
		var modeNames []string
		for name := range modes {
			modeNames = append(modeNames, name)
		}
		sort.Strings(modeNames)
		for _, name := range modeNames {
			ms := modes[name]
			rm := ResolvedMode{Name: name, Exclusive: ms.exclusive}
			if len(ms.blocked) > 0 {
				var bkeys []string
				for k := range ms.blocked {
					bkeys = append(bkeys, k)
				}
				sort.Strings(bkeys)
				for _, k := range bkeys {
					rm.Blocked = append(rm.Blocked, ms.blocked[k])
				}
			}
			res.Modes = append(res.Modes, rm)
			if ms.declared && !modeHasBinding[name] && len(ms.blocked) == 0 {
				res.Diagnostics = append(res.Diagnostics, Diagnostic{
					Severity: "warning",
					Message:  fmt.Sprintf("mode %q has no bindings", name),
					Mode:     name,
				})
			}
		}
	}

	// Action & mode-enter validation (only when client actions are provided).
	actionMap := map[string]ActionSpec{}
	if len(clientActions) > 0 {
		for _, a := range clientActions {
			actionMap[a.Name] = a
		}
		for _, a := range serverActions {
			actionMap[a.Name] = a
		}
		for _, b := range res.Bindings {
			if b.Action == ForwardAction {
				continue
			}
			spec, ok := actionMap[b.Action]
			if !ok {
				res.Diagnostics = append(res.Diagnostics, Diagnostic{
					Severity: "warning",
					Source:   b.Source,
					Message:  fmt.Sprintf("unknown action %q", b.Action),
					Action:   b.Action,
					Key:      formatKeysSpace(b.Keys),
					Mode:     b.Mode,
				})
				continue
			}
			if b.Action == "client.mode.enter" && len(b.Args) > 0 {
				var args struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(b.Args, &args) == nil && args.Name != "" {
					if _, exists := modes[args.Name]; !exists {
						res.Diagnostics = append(res.Diagnostics, Diagnostic{
							Severity: "warning",
							Source:   b.Source,
							Message:  fmt.Sprintf("mode %q does not exist", args.Name),
							Action:   b.Action,
							Key:      formatKeysSpace(b.Keys),
							Mode:     b.Mode,
						})
					}
				}
			}
			if spec.Kind == "lua" && len(spec.Args) > 0 {
				if msg := validateSimpleArgs(spec.Args, b.Args); msg != "" {
					res.Diagnostics = append(res.Diagnostics, Diagnostic{
						Severity: "warning",
						Source:   b.Source,
						Message:  fmt.Sprintf("%s: %s", b.Action, msg),
						Action:   b.Action,
						Key:      formatKeysSpace(b.Keys),
						Mode:     b.Mode,
					})
				}
			}
		}
	}

	res.Config.Hash = HashResult(res)
	return res, nil
}

// validateSimpleArgs performs basic JSON Schema object validation (unknown keys,
// required keys, primitive types) for Lua action arguments.
func validateSimpleArgs(schemaRaw, argsRaw json.RawMessage) string {
	var sch struct {
		Type                 string                     `json:"type"`
		Properties           map[string]json.RawMessage `json:"properties"`
		Required             []string                   `json:"required"`
		AdditionalProperties *bool                      `json:"additionalProperties"`
	}
	if err := json.Unmarshal(schemaRaw, &sch); err != nil || sch.Type != "object" {
		return ""
	}
	args := map[string]any{}
	if len(argsRaw) > 0 && string(argsRaw) != "null" {
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			return "arguments must be an object"
		}
	}
	for _, req := range sch.Required {
		if _, ok := args[req]; !ok {
			return fmt.Sprintf("missing required argument %q", req)
		}
	}
	if sch.AdditionalProperties != nil && !*sch.AdditionalProperties {
		for k := range args {
			if _, ok := sch.Properties[k]; !ok {
				return fmt.Sprintf("no argument named %q", k)
			}
		}
	}
	for k, v := range args {
		propRaw, ok := sch.Properties[k]
		if !ok {
			continue
		}
		var prop struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(propRaw, &prop) != nil || prop.Type == "" || prop.Type == "any" {
			continue
		}
		if !matchesJSONType(v, prop.Type) {
			return fmt.Sprintf("argument %q expected %s", k, prop.Type)
		}
	}
	return ""
}

func matchesJSONType(v any, typ string) bool {
	switch typ {
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		_, ok := v.(float64)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == float64(int64(f))
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	default:
		return true
	}
}

// HashResult returns the deterministic SHA-256 hex digest of resolved bindings and modes.
func HashResult(res *Result) string {
	canon := struct {
		Bindings []Binding      `json:"bindings"`
		Modes    []ResolvedMode `json:"modes"`
	}{
		Bindings: res.Bindings,
		Modes:    res.Modes,
	}
	b, _ := json.Marshal(canon)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// FormatTable renders a human-readable `portal keymap` table.
func FormatTable(res *Result) string {
	var b strings.Builder
	b.WriteString("KEY\tACTION\tARGS\tSOURCE\n")
	for _, bind := range res.Bindings {
		k := strings.Join(bind.Keys, ">")
		if bind.Mode != "" {
			k = bind.Mode + "/" + k
		}
		args := ""
		if len(bind.Args) > 0 && string(bind.Args) != "null" {
			args = string(bind.Args)
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", k, bind.Action, args, bind.Source)
	}
	if len(res.Modes) > 0 {
		b.WriteString("\nMODE\tEXCLUSIVE\tBLOCKED\n")
		for _, m := range res.Modes {
			var blocked []string
			for _, bk := range m.Blocked {
				blocked = append(blocked, strings.Join(bk, ">"))
			}
			fmt.Fprintf(&b, "%s\t%v\t%s\n", m.Name, m.Exclusive, strings.Join(blocked, ", "))
		}
	}
	return b.String()
}
