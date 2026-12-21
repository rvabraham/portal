// Package lua implements Portal's Lua 5.1 scripting engine, init.lua loader
// and reloader, coroutine/timer scheduler, rex.* API, and sandbox.
package lua

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"

	glua "github.com/yuin/gopher-lua"
)

// ToJSONValue converts a Lua value to a Go value suitable for JSON encoding.
// Tables with consecutive integer keys 1..n become slices; any other table
// (including empty tables) becomes a map[string]any.
func ToJSONValue(lv glua.LValue) (any, error) {
	return toJSONValueSeen(lv, map[*glua.LTable]bool{})
}

func toJSONValueSeen(lv glua.LValue, seen map[*glua.LTable]bool) (any, error) {
	switch v := lv.(type) {
	case *glua.LNilType:
		return nil, nil
	case glua.LBool:
		return bool(v), nil
	case glua.LNumber:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("cannot encode non-finite number (%s)", v.String())
		}
		return f, nil
	case glua.LString:
		return string(v), nil
	case *glua.LUserData:
		if bh, ok := v.Value.(*blockHandleData); ok {
			return bh.id, nil
		}
		if ms, ok := v.Value.(*MatcherSpec); ok {
			return ms, nil
		}
		return nil, fmt.Errorf("cannot encode userdata")
	case *glua.LTable:
		if seen[v] {
			return nil, fmt.Errorf("cannot encode circular table")
		}
		seen[v] = true
		defer delete(seen, v)

		maxIdx := 0
		count := 0
		isArray := true
		v.ForEach(func(k, _ glua.LValue) {
			count++
			if n, ok := k.(glua.LNumber); ok {
				f := float64(n)
				if f >= 1 && f == math.Trunc(f) && f <= 1e9 {
					idx := int(f)
					if idx > maxIdx {
						maxIdx = idx
					}
					return
				}
			}
			isArray = false
		})
		if count == 0 {
			return map[string]any{}, nil
		}
		if isArray && maxIdx == count {
			arr := make([]any, maxIdx)
			for i := 1; i <= maxIdx; i++ {
				ev, err := toJSONValueSeen(v.RawGetInt(i), seen)
				if err != nil {
					return nil, err
				}
				arr[i-1] = ev
			}
			return arr, nil
		}
		obj := make(map[string]any, count)
		var encErr error
		v.ForEach(func(k, val glua.LValue) {
			if encErr != nil {
				return
			}
			var keyStr string
			switch kt := k.(type) {
			case glua.LString:
				keyStr = string(kt)
			case glua.LNumber:
				keyStr = kt.String()
			default:
				encErr = fmt.Errorf("cannot encode table key of type %s", k.Type().String())
				return
			}
			ev, err := toJSONValueSeen(val, seen)
			if err != nil {
				encErr = err
				return
			}
			obj[keyStr] = ev
		})
		if encErr != nil {
			return nil, encErr
		}
		return obj, nil
	case *glua.LFunction:
		return nil, fmt.Errorf("cannot encode function")
	default:
		return nil, fmt.Errorf("cannot encode value of type %s", lv.Type().String())
	}
}

// EncodeJSON marshals a Lua value to compact or indented JSON bytes.
func EncodeJSON(lv glua.LValue, indent bool) ([]byte, error) {
	val, err := ToJSONValue(lv)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(val); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// FromJSONValue converts a decoded JSON Go value into a Lua value.
// JSON null becomes nil; null inside arrays is dropped per Appendix C §2.
func FromJSONValue(L *glua.LState, v any) glua.LValue {
	switch x := v.(type) {
	case nil:
		return glua.LNil
	case bool:
		return glua.LBool(x)
	case float64:
		return glua.LNumber(x)
	case int:
		return glua.LNumber(x)
	case int64:
		return glua.LNumber(x)
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return glua.LNumber(f)
		}
		return glua.LString(x.String())
	case string:
		return glua.LString(x)
	case []any:
		t := L.NewTable()
		idx := 1
		for _, item := range x {
			if item == nil {
				continue
			}
			t.RawSetInt(idx, FromJSONValue(L, item))
			idx++
		}
		return t
	case map[string]any:
		t := L.NewTable()
		for k, item := range x {
			if item == nil {
				continue
			}
			t.RawSetString(k, FromJSONValue(L, item))
		}
		return t
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return glua.LNil
		}
		var generic any
		if json.Unmarshal(b, &generic) != nil {
			return glua.LNil
		}
		return FromJSONValue(L, generic)
	}
}

// DecodeJSON decodes JSON bytes into a Lua value.
func DecodeJSON(L *glua.LState, text string) (glua.LValue, error) {
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		return glua.LNil, err
	}
	return FromJSONValue(L, v), nil
}

// ExtractErrorMessage extracts the human-readable message from a raised Lua error.
// Per Appendix C §3.2, a raised table uses its string `message` field, else
// `(error object is a table value)`.
func ExtractErrorMessage(lv glua.LValue) string {
	switch v := lv.(type) {
	case glua.LString:
		return string(v)
	case *glua.LTable:
		if msg, ok := v.RawGetString("message").(glua.LString); ok {
			return string(msg)
		}
		return "(error object is a table value)"
	default:
		return lv.String()
	}
}

// suggestSimilar returns the closest candidate within Levenshtein distance 2.
func suggestSimilar(target string, candidates []string) string {
	best := ""
	bestDist := 3
	sorted := append([]string(nil), candidates...)
	sort.Strings(sorted)
	for _, c := range sorted {
		d := levenshtein(target, c)
		if d < bestDist {
			bestDist = d
			best = c
		}
	}
	return best
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			m := prev[j] + 1
			if curr[j-1]+1 < m {
				m = curr[j-1] + 1
			}
			if prev[j-1]+cost < m {
				m = prev[j-1] + cost
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}

// MatcherSpec represents a `rex.match.*` value used in resume trust rules.
type MatcherSpec struct {
	Kind   string `json:"kind"` // uuid, id, name, any, under
	Prefix string `json:"prefix,omitempty"`
	Dir    string `json:"dir,omitempty"`
}

func (m *MatcherSpec) String() string {
	switch m.Kind {
	case "under":
		return fmt.Sprintf("under(%s)", m.Dir)
	default:
		if m.Prefix != "" {
			return fmt.Sprintf("%s(prefix=%s)", m.Kind, m.Prefix)
		}
		return "<" + m.Kind + ">"
	}
}
