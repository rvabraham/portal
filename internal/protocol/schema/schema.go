// Package schema embeds the verbatim JSON schemas for all 170 API methods
// (86 core + 84 block) and the 6 block creator metadata definitions.
package schema

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"sort"
	"strings"
	"sync"

	"github.com/rvabraham/portal/internal/brand"
)

//go:embed *.json
var files embed.FS

// MethodDoc represents one API method entry in help.all / GET /api/help.
type MethodDoc struct {
	Name            string          `json:"name"`
	Creator         string          `json:"creator,omitempty"`
	Description     string          `json:"description"`
	Local           bool            `json:"local,omitempty"`
	Invoke          json.RawMessage `json:"invoke"`
	InputSchema     json.RawMessage `json:"input_schema,omitempty"`
	ArgsSchema      json.RawMessage `json:"args_schema,omitempty"`
	OutputSchema    json.RawMessage `json:"output_schema,omitempty"`
	RequestExample  json.RawMessage `json:"request_example,omitempty"`
	ResponseExample json.RawMessage `json:"response_example,omitempty"`
	ValidationNotes []string        `json:"validation_notes,omitempty"`
}

// BlockTypeDoc describes a block creator's entry in help.all block_types.
type BlockTypeDoc struct {
	Creator string            `json:"creator"`
	Flavors []string          `json:"flavors"`
	Methods []json.RawMessage `json:"methods"`
}

// CreatorDoc describes one block creator entry in block_creator.list.
type CreatorDoc struct {
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Flavors     json.RawMessage `json:"flavors"`
	API         json.RawMessage `json:"api"`
}

type catalog struct {
	coreMethods  []json.RawMessage
	coreByName   map[string]*MethodDoc
	blockByName  map[string]*MethodDoc
	blockTypes   []json.RawMessage
	blockTyped   []BlockTypeDoc
	creators     []json.RawMessage
	creatorTyped []CreatorDoc
	httpMeta     json.RawMessage
	allNames     []string
	coreNames    []string
}

var (
	loadOnce sync.Once
	cat      *catalog
	loadErr  error
)

func load() (*catalog, error) {
	loadOnce.Do(func() {
		c := &catalog{
			coreByName:  map[string]*MethodDoc{},
			blockByName: map[string]*MethodDoc{},
		}
		var err error
		if c.httpMeta, err = files.ReadFile("_http.json"); err != nil {
			loadErr = err
			return
		}
		btRaw, err := files.ReadFile("_block_types.json")
		if err != nil {
			loadErr = err
			return
		}
		var bts []json.RawMessage
		if err := json.Unmarshal(btRaw, &bts); err != nil {
			loadErr = err
			return
		}
		c.blockTypes = bts
		if err := json.Unmarshal(btRaw, &c.blockTyped); err != nil {
			loadErr = err
			return
		}
		crRaw, err := files.ReadFile("_creators.json")
		if err != nil {
			loadErr = err
			return
		}
		var crs []json.RawMessage
		if err := json.Unmarshal(crRaw, &crs); err != nil {
			loadErr = err
			return
		}
		c.creators = crs
		if err := json.Unmarshal(crRaw, &c.creatorTyped); err != nil {
			loadErr = err
			return
		}

		entries, err := files.ReadDir(".")
		if err != nil {
			loadErr = err
			return
		}
		for _, ent := range entries {
			name := ent.Name()
			if ent.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, "_") {
				continue
			}
			raw, err := files.ReadFile(name)
			if err != nil {
				loadErr = err
				return
			}
			var doc MethodDoc
			if err := json.Unmarshal(raw, &doc); err != nil {
				loadErr = fmt.Errorf("parse schema %s: %w", name, err)
				return
			}
			if doc.Creator != "" {
				var inv struct {
					Method string `json:"method"`
				}
				_ = json.Unmarshal(doc.Invoke, &inv)
				if inv.Method != "" {
					c.blockByName[inv.Method] = &doc
					c.allNames = append(c.allNames, inv.Method)
				}
			} else {
				c.coreMethods = append(c.coreMethods, bytes.TrimSpace(raw))
				c.coreByName[doc.Name] = &doc
				c.coreNames = append(c.coreNames, doc.Name)
				c.allNames = append(c.allNames, doc.Name)
			}
		}
		sort.Strings(c.coreNames)
		sort.Strings(c.allNames)
		// Keep coreMethods sorted by method name.
		c.coreMethods = make([]json.RawMessage, 0, len(c.coreNames))
		for _, n := range c.coreNames {
			raw, _ := files.ReadFile(n + ".json")
			c.coreMethods = append(c.coreMethods, bytes.TrimSpace(raw))
		}
		cat = c
	})
	return cat, loadErr
}

// CoreMethods returns raw JSON docs for all 84 core methods, sorted by name.
func CoreMethods() ([]json.RawMessage, error) {
	c, err := load()
	if err != nil {
		return nil, err
	}
	return c.coreMethods, nil
}

// CoreMethodNames returns all 84 core method names sorted.
func CoreMethodNames() ([]string, error) {
	c, err := load()
	if err != nil {
		return nil, err
	}
	out := make([]string, len(c.coreNames))
	copy(out, c.coreNames)
	return out, nil
}

// AllMethodNames returns all 138 invocable method names sorted.
func AllMethodNames() ([]string, error) {
	c, err := load()
	if err != nil {
		return nil, err
	}
	out := make([]string, len(c.allNames))
	copy(out, c.allNames)
	return out, nil
}

// LookupMethod returns the MethodDoc for a core or fully-qualified block method.
func LookupMethod(name string) (*MethodDoc, bool) {
	c, err := load()
	if err != nil {
		return nil, false
	}
	if d, ok := c.coreByName[name]; ok {
		return d, true
	}
	d, ok := c.blockByName[name]
	return d, ok
}

// IsCoreMethod reports whether name is one of the 84 core methods.
func IsCoreMethod(name string) bool {
	c, err := load()
	if err != nil {
		return false
	}
	_, ok := c.coreByName[name]
	return ok
}

// IsKnownMethod reports whether name is one of the 138 invocable methods.
func IsKnownMethod(name string) bool {
	_, ok := LookupMethod(name)
	return ok
}

// BlockTypes returns the verbatim block_types array for help.all / /api/help.
func BlockTypes() ([]json.RawMessage, error) {
	c, err := load()
	if err != nil {
		return nil, err
	}
	return c.blockTypes, nil
}

// Creators returns the verbatim creator metadata entries (without host_id).
func Creators() ([]CreatorDoc, error) {
	c, err := load()
	if err != nil {
		return nil, err
	}
	return c.creatorTyped, nil
}

// CreatorByName returns the embedded metadata for a creator.
func CreatorByName(name string) (CreatorDoc, bool) {
	c, err := load()
	if err != nil {
		return CreatorDoc{}, false
	}
	for _, cr := range c.creatorTyped {
		if cr.Name == name {
			return cr, true
		}
	}
	return CreatorDoc{}, false
}

// HelpAllPayload returns the payload for the help.all control RPC.
func HelpAllPayload() (map[string]any, error) {
	c, err := load()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"methods":     c.coreMethods,
		"block_types": c.blockTypes,
	}, nil
}

// HTTPHelpPayload returns the payload for GET /api/help.
func HTTPHelpPayload() (map[string]any, error) {
	c, err := load()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"http":        c.httpMeta,
		"methods":     c.coreMethods,
		"block_types": c.blockTypes,
	}, nil
}

// ValidateInput checks a JSON payload against a method's schema, honoring
// documented runtime behaviors (C17/C18):
//   - Top-level additionalProperties:false is NOT enforced at runtime (C18).
//   - session.new_window requires layout at runtime (C5).
//   - session.new_layer requires bounds and layout at runtime (C17).
//   - Nested object additionalProperties:false IS enforced when present.
func ValidateInput(method string, payload []byte) error {
	doc, ok := LookupMethod(method)
	if !ok {
		return fmt.Errorf("unknown method %q", method)
	}
	rawSchema := doc.InputSchema
	if len(rawSchema) == 0 {
		rawSchema = doc.ArgsSchema
	}
	if len(rawSchema) == 0 {
		return nil
	}
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	var val any
	if err := json.Unmarshal(trimmed, &val); err != nil {
		return fmt.Errorf("input: decoding: %w", err)
	}
	var sch map[string]any
	if err := json.Unmarshal(rawSchema, &sch); err != nil {
		return nil
	}
	if method == "session.new_window" {
		m, _ := val.(map[string]any)
		if m == nil {
			return fmt.Errorf("input: validating: layout is required")
		}
		if _, ok := m["layout"]; !ok || m["layout"] == nil {
			return fmt.Errorf("input: validating: layout is required")
		}
	}
	if method == "session.new_layer" {
		m, _ := val.(map[string]any)
		var missing []string
		if m == nil {
			missing = []string{"session_id", "bounds", "layout"}
		} else {
			for _, req := range []string{"bounds", "layout"} {
				if v, ok := m[req]; !ok || v == nil {
					missing = append(missing, req)
				}
			}
		}
		if len(missing) > 0 {
			quoted := make([]string, len(missing))
			for i, k := range missing {
				quoted[i] = `"` + k + `"`
			}
			return fmt.Errorf("validating input: validating root: required: missing properties: [%s]", strings.Join(quoted, ", "))
		}
	}
	return validateValue("root", val, sch, true)
}

// ValidateOutput validates a JSON response payload strictly against a method's output_schema.
func ValidateOutput(method string, payload []byte) error {
	doc, ok := LookupMethod(method)
	if !ok {
		return fmt.Errorf("unknown method %q", method)
	}
	if len(doc.OutputSchema) == 0 {
		return nil
	}
	var val any
	if err := json.Unmarshal(payload, &val); err != nil {
		return fmt.Errorf("output: decoding: %w", err)
	}
	var sch map[string]any
	if err := json.Unmarshal(doc.OutputSchema, &sch); err != nil {
		return nil
	}
	return validateValue("root", val, sch, false)
}

func validateValue(path string, val any, sch map[string]any, isTopLevelInput bool) error {
	if anyOf, ok := sch["anyOf"].([]any); ok {
		for _, sub := range anyOf {
			if sm, ok := sub.(map[string]any); ok {
				if validateValue(path, val, sm, false) == nil {
					return nil
				}
			}
		}
		return fmt.Errorf("validating %s: does not match anyOf", path)
	}
	if oneOf, ok := sch["oneOf"].([]any); ok {
		matched := 0
		for _, sub := range oneOf {
			if sm, ok := sub.(map[string]any); ok {
				if validateValue(path, val, sm, false) == nil {
					matched++
				}
			}
		}
		if matched == 0 {
			return fmt.Errorf("validating %s: does not match oneOf", path)
		}
		return nil
	}
	if t, ok := sch["type"]; ok {
		if !matchesType(val, t) {
			return fmt.Errorf("validating %s: unexpected type %T (want %v)", path, val, t)
		}
	}
	if val == nil {
		return nil
	}
	if enums, ok := sch["enum"].([]any); ok {
		found := false
		for _, e := range enums {
			if fmt.Sprintf("%v", e) == fmt.Sprintf("%v", val) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("validating %s: value %v not in enum", path, val)
		}
	}
	switch v := val.(type) {
	case map[string]any:
		if reqs, ok := sch["required"].([]any); ok {
			var missing []string
			for _, r := range reqs {
				rs, _ := r.(string)
				if _, exists := v[rs]; !exists {
					missing = append(missing, `"`+rs+`"`)
				}
			}
			if len(missing) > 0 {
				return fmt.Errorf("validating %s: required: missing properties: [%s]", path, strings.Join(missing, ", "))
			}
		}
		props, _ := sch["properties"].(map[string]any)
		// C18: top-level input additionalProperties:false is not enforced at runtime.
		if !isTopLevelInput {
			if ap, ok := sch["additionalProperties"].(bool); ok && !ap && props != nil {
				for k := range v {
					if _, allowed := props[k]; !allowed {
						return fmt.Errorf("validating %s: additional property %q is not allowed", path, k)
					}
				}
			}
		}
		for k, propVal := range v {
			if props != nil {
				if ps, ok := props[k].(map[string]any); ok {
					if err := validateValue(path+"."+k, propVal, ps, false); err != nil {
						return err
					}
				}
			}
		}
	case []any:
		if items, ok := sch["items"].(map[string]any); ok {
			for i, elem := range v {
				if err := validateValue(fmt.Sprintf("%s[%d]", path, i), elem, items, false); err != nil {
					return err
				}
			}
		}
	case string:
		if minL, ok := sch["minLength"].(float64); ok && float64(len(v)) < minL {
			return fmt.Errorf("validating %s: length %d < minLength %v", path, len(v), minL)
		}
		if maxL, ok := sch["maxLength"].(float64); ok && float64(len(v)) > maxL {
			return fmt.Errorf("validating %s: length %d > maxLength %v", path, len(v), maxL)
		}
	case float64:
		if minV, ok := sch["minimum"].(float64); ok && v < minV {
			return fmt.Errorf("validating %s: value %v < minimum %v", path, v, minV)
		}
		if maxV, ok := sch["maximum"].(float64); ok && v > maxV {
			return fmt.Errorf("validating %s: value %v > maximum %v", path, v, maxV)
		}
	}
	return nil
}

func matchesType(val any, t any) bool {
	checkOne := func(name string) bool {
		switch name {
		case "null":
			return val == nil
		case "boolean":
			_, ok := val.(bool)
			return ok
		case "string":
			_, ok := val.(string)
			return ok
		case "number":
			_, ok := val.(float64)
			return ok
		case "integer":
			f, ok := val.(float64)
			return ok && f == float64(int64(f))
		case "object":
			_, ok := val.(map[string]any)
			return ok
		case "array":
			_, ok := val.([]any)
			return ok
		default:
			return true
		}
	}
	switch tv := t.(type) {
	case string:
		return checkOne(tv)
	case []any:
		for _, item := range tv {
			if s, ok := item.(string); ok && checkOne(s) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

// RenderLLMSTxt generates the complete API & protocol documentation served at /llms.txt.
func RenderLLMSTxt() string {
	c, err := load()
	if err != nil {
		return "# Portal API Reference\n\nError loading schema catalog.\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Portal Server API Reference (API revision %d)\n\n", brand.APIRevision)
	fmt.Fprintf(&b, "Portal is wire-compatible with %s (API revisions %d..%d).\n\n", brand.RexVersion, brand.APIMinRevision, brand.APIRevision)
	b.WriteString("## HTTP & WebSocket Endpoints\n\n")
	b.WriteString("- `GET /api/help` — full JSON API schema document (all 170 methods)\n")
	b.WriteString("- `GET /llms.txt` — this plain-text reference\n")
	b.WriteString("- `GET /llms.html` — HTML version of this reference\n")
	b.WriteString("- `GET /api/pairing/guest?name=...` — local-only guest nodekey lookup/creation\n")
	b.WriteString("- `GET /api/pairing/guest/dial?name=...` — local-only guest tunnel upgrade (`Rex-Pairing-Address`, `rex.bytes.v1`)\n")
	fmt.Fprintf(&b, "- `WS /api/control` — subprotocol `%s` (JSON control channel)\n", brand.SubprotocolControl)
	fmt.Fprintf(&b, "- `WS /api/data` — subprotocols `%s`, `%s` (binary data streams)\n\n", brand.SubprotocolTerminal, brand.SubprotocolBytes)

	b.WriteString("## Protocol Summary\n\n")
	b.WriteString("### Control Channel (`rex.control.v1`)\n")
	b.WriteString("- First message: JSON `hello` within 5s, string request IDs (`control-1`, ...).\n")
	b.WriteString("- Ordered methods: `block.close`, `block.event`, `client.action`, `client.key`, `client.undo_close`, `focus_history.reverse`, `server.focus_history.reverse`, and all `session.*` layout/focus/move/zoom/ownership methods.\n")
	b.WriteString("- Idempotency: `idempotency_key` (<=128B, 5 min TTL) on `session.create`, `session.new_window`, `session.new_split`, `session.new_layer`, `session.new_block`.\n")
	b.WriteString("- Undo: `undoable_for_secs` (0..600) on close methods; `client.undo_close` restores the newest closed item.\n")
	b.WriteString("- Keepalive: server ping every 120s, 60s wait, 3 misses -> close 1001 `keepalive timeout`.\n\n")

	b.WriteString("### Data Channel\n")
	b.WriteString("- `HELLO` (17B): `0x01` + 16-byte raw ticket.\n")
	b.WriteString("- `RESUME` (25B): `0x02` + 16-byte reconnect token + u64 LE applied byte count.\n")
	b.WriteString("- `WELCOME` (32B): `0x81` + 16-byte token + 3 zero bytes + u32 LE retention (60000ms) + u64 LE nonce.\n")
	b.WriteString("- `REJECT` (2B): `0x82` + reason (`0x01` unknown/used, `0x02` duplicate, `0x03` offset outside ring, `0x05` malformed, `0x07` wrong subprotocol).\n")
	b.WriteString("- `rex.data.bytes.v1`: raw binary WS frames in both directions; an empty (0-byte) binary message marks end-of-input for that direction, followed by close 1000.\n\n")

	fmt.Fprintf(&b, "## Core Methods (%d)\n\n", len(c.coreNames))
	for _, n := range c.coreNames {
		d := c.coreByName[n]
		fmt.Fprintf(&b, "### `%s`\n\n%s\n\n", d.Name, d.Description)
		if d.Local {
			b.WriteString("- Local socket only: `true`\n")
		}
		if len(d.ValidationNotes) > 0 {
			for _, note := range d.ValidationNotes {
				fmt.Fprintf(&b, "- %s\n", note)
			}
			b.WriteString("\n")
		}
		if len(d.InputSchema) > 0 {
			fmt.Fprintf(&b, "Input schema:\n```json\n%s\n```\n\n", strings.TrimSpace(string(d.InputSchema)))
		}
		if len(d.OutputSchema) > 0 {
			fmt.Fprintf(&b, "Output schema:\n```json\n%s\n```\n\n", strings.TrimSpace(string(d.OutputSchema)))
		}
	}

	b.WriteString("## Block Creators & Methods\n\n")
	var blockNames []string
	for n := range c.blockByName {
		blockNames = append(blockNames, n)
	}
	sort.Strings(blockNames)
	for _, cr := range c.creatorTyped {
		fmt.Fprintf(&b, "### Creator `%s` (%s)\n\n%s\n\n", cr.Name, cr.Title, cr.Description)
		for _, n := range blockNames {
			d := c.blockByName[n]
			if d.Creator != cr.Name {
				continue
			}
			fmt.Fprintf(&b, "#### `%s`\n\n%s\n\n", n, d.Description)
			if len(d.ArgsSchema) > 0 {
				fmt.Fprintf(&b, "Args schema:\n```json\n%s\n```\n\n", strings.TrimSpace(string(d.ArgsSchema)))
			}
			if len(d.OutputSchema) > 0 {
				fmt.Fprintf(&b, "Output schema:\n```json\n%s\n```\n\n", strings.TrimSpace(string(d.OutputSchema)))
			}
		}
	}
	return b.String()
}

// RenderLLMSHTML renders the HTML documentation served at /llms.html.
func RenderLLMSHTML() string {
	txt := RenderLLMSTxt()
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\">")
	fmt.Fprintf(&b, "<title>Portal API Reference (rev %d)</title>", brand.APIRevision)
	b.WriteString("<style>body{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;max-width:960px;margin:2rem auto;padding:0 1rem;line-height:1.45;background:#0d1117;color:#c9d1d9}pre{white-space:pre-wrap;word-break:break-word}</style></head><body><pre>")
	b.WriteString(html.EscapeString(txt))
	b.WriteString("</pre></body></html>\n")
	return b.String()
}
