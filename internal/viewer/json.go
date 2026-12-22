package viewer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
)

var (
	jsonKeyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#7aa2f7"))
	jsonStringStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#9ece6a"))
	jsonNumberStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#ff9e64"))
	jsonBoolStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#bb9af7"))
	jsonPunctStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#9aa5ce"))
	jsonLineNoStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#565f89"))
)

func renderJSON(data []byte, collapsed bool) []string {
	if collapsed {
		var obj map[string]json.RawMessage
		if json.Unmarshal(data, &obj) == nil {
			keys := make([]string, 0, len(obj))
			for k := range obj {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			out := []string{" " + jsonPunctStyle.Render("{") + " " + jsonLineNoStyle.Render("(collapsed, press 'c' to expand)")}
			for _, k := range keys {
				safeKey := jsonKeyStyle.Render(sanitizeSingleLine(fmt.Sprintf("%q", k)))
				v := strings.TrimSpace(string(obj[k]))
				if len([]rune(v)) > 50 {
					v = truncateEnd(v, 47) + "..."
				}
				safeVal := colorizeJSONLine(sanitizeSingleLine(v))
				out = append(out, fmt.Sprintf("   %s%s %s", safeKey, jsonPunctStyle.Render(":"), safeVal))
			}
			out = append(out, " "+jsonPunctStyle.Render("}"))
			return out
		}
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, data, "", "  "); err != nil {
		return renderText(data)
	}
	sanitized := sanitizeMultiline(buf.Bytes())
	raw := strings.Split(sanitized, "\n")
	width := len(fmt.Sprintf("%d", len(raw)))
	out := make([]string, 0, len(raw))
	for i, ln := range raw {
		num := jsonLineNoStyle.Render(fmt.Sprintf(" %*d", width, i+1))
		out = append(out, num+" "+colorizeJSONLine(ln))
	}
	return out
}

// colorizeJSONLine applies token-level ANSI syntax colors to one already
// sanitized pretty-printed JSON line.
func colorizeJSONLine(line string) string {
	var out strings.Builder
	i := 0
	n := len(line)
	for i < n {
		c := line[i]
		switch {
		case c == ' ' || c == '\t':
			out.WriteByte(c)
			i++
		case c == '"':
			j := i + 1
			for j < n {
				if line[j] == '\\' && j+1 < n {
					j += 2
					continue
				}
				if line[j] == '"' {
					j++
					break
				}
				j++
			}
			tok := line[i:j]
			// Distinguish object keys from string values by checking for ':'.
			k := j
			for k < n && line[k] == ' ' {
				k++
			}
			if k < n && line[k] == ':' {
				out.WriteString(jsonKeyStyle.Render(tok))
			} else {
				out.WriteString(jsonStringStyle.Render(tok))
			}
			i = j
		case c == '-' || (c >= '0' && c <= '9'):
			j := i
			for j < n && (line[j] == '-' || line[j] == '+' || line[j] == '.' || line[j] == 'e' || line[j] == 'E' || (line[j] >= '0' && line[j] <= '9')) {
				j++
			}
			out.WriteString(jsonNumberStyle.Render(line[i:j]))
			i = j
		case strings.HasPrefix(line[i:], "true"):
			out.WriteString(jsonBoolStyle.Render("true"))
			i += 4
		case strings.HasPrefix(line[i:], "false"):
			out.WriteString(jsonBoolStyle.Render("false"))
			i += 5
		case strings.HasPrefix(line[i:], "null"):
			out.WriteString(jsonBoolStyle.Render("null"))
			i += 4
		case c == '{' || c == '}' || c == '[' || c == ']' || c == ',' || c == ':':
			out.WriteString(jsonPunctStyle.Render(string(c)))
			i++
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}
