// notes is Portal's reference third-party block plugin demonstrating the
// newline-delimited JSON stdin/stdout protocol with a terminal UI.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
)

type hostMsg struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	BlockID string          `json:"block_id"`
	Flavor  string          `json:"flavor"`
	Options json.RawMessage `json:"options"`
	Method  string          `json:"method"`
	Args    json.RawMessage `json:"args"`
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload"`
}

var (
	outMu sync.Mutex
	enc   = json.NewEncoder(os.Stdout)
)

func send(v any) {
	outMu.Lock()
	defer outMu.Unlock()
	_ = enc.Encode(v)
}

type noteBlock struct {
	id    string
	title string
	lines []string
}

func render(b *noteBlock) {
	var sb strings.Builder
	sb.WriteString("\x1b[2J\x1b[H")
	sb.WriteString(fmt.Sprintf("\x1b[1mNotes: %s\x1b[0m\r\n", b.title))
	sb.WriteString(strings.Repeat("─", 40) + "\r\n")
	for i, l := range b.lines {
		sb.WriteString(fmt.Sprintf("%2d. %s\r\n", i+1, l))
	}
	send(map[string]any{
		"type":     "terminal_output",
		"block_id": b.id,
		"data":     sb.String(),
	})
}

func main() {
	send(map[string]any{
		"type":        "register",
		"creator":     "com.example.notes",
		"title":       "Notes",
		"description": "Reference third-party notes block plugin.",
		"version":     "1.0.0",
		"flavors": []map[string]any{{
			"name":        "page",
			"flavor":      "com.example.notes.page",
			"title":       "Notes Page",
			"description": "A simple terminal-rendered note list.",
			"ui":          []string{"terminal"},
		}},
		"methods": []map[string]any{
			{"name": "append", "description": "Append a note line."},
			{"name": "get", "description": "Return all note lines."},
		},
		"events": map[string]any{
			"updated": map[string]any{"type": "object"},
		},
	})

	blocks := map[string]*noteBlock{}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var msg hostMsg
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Type {
		case "create_block":
			var opts struct {
				Title string `json:"title"`
			}
			_ = json.Unmarshal(msg.Options, &opts)
			if opts.Title == "" {
				opts.Title = "Scratch"
			}
			b := &noteBlock{id: msg.BlockID, title: opts.Title}
			blocks[msg.BlockID] = b
			render(b)
			send(map[string]any{"type": "reply", "id": msg.ID, "ok": true, "result": map[string]any{}})
		case "call":
			b := blocks[msg.BlockID]
			if b == nil {
				send(map[string]any{"type": "reply", "id": msg.ID, "ok": false, "error": "block not found"})
				continue
			}
			switch msg.Method {
			case "append":
				var in struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(msg.Args, &in)
				b.lines = append(b.lines, in.Text)
				render(b)
				send(map[string]any{"type": "emit_event", "block_id": b.id, "event": "updated", "payload": map[string]any{"count": len(b.lines)}})
				send(map[string]any{"type": "reply", "id": msg.ID, "ok": true, "result": map[string]any{"count": len(b.lines)}})
			case "get":
				send(map[string]any{"type": "reply", "id": msg.ID, "ok": true, "result": map[string]any{"title": b.title, "lines": b.lines}})
			default:
				send(map[string]any{"type": "reply", "id": msg.ID, "ok": false, "error": "unknown method: " + msg.Method})
			}
		case "event":
			b := blocks[msg.BlockID]
			if b != nil && msg.Event == "input" {
				var in struct {
					Data string `json:"data"`
				}
				_ = json.Unmarshal(msg.Payload, &in)
				if in.Data != "" {
					b.lines = append(b.lines, strings.TrimSpace(in.Data))
					render(b)
				}
			}
		case "close_block":
			delete(blocks, msg.BlockID)
			send(map[string]any{"type": "reply", "id": msg.ID, "ok": true, "result": map[string]any{}})
		}
	}
}
