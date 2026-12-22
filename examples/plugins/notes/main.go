// notes is Portal's reference third-party block plugin built on the public
// sdk/blockplugin SDK over REX_PLUGIN_PIPES.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/rvabraham/portal/sdk/block/open"
	"github.com/rvabraham/portal/sdk/block/tui"
	"github.com/rvabraham/portal/sdk/blockplugin"
	"github.com/rvabraham/portal/sdk/blockplugin/protocol"
)

type noteBlock struct {
	mu    sync.Mutex
	host  *blockplugin.Host
	title string
	lines []string
}

func (b *noteBlock) render() {
	b.mu.Lock()
	title := b.title
	lines := make([]string, len(b.lines))
	copy(lines, b.lines)
	b.mu.Unlock()

	body := make([]string, 0, len(lines))
	for i, l := range lines {
		body = append(body, fmt.Sprintf("%2d. %s", i+1, l))
	}
	frame := tui.Frame("Notes: "+title, body, "sdk/blockplugin (REX_PLUGIN_PIPES)")
	_, _ = b.host.Terminal().Write([]byte(frame))
}

func (b *noteBlock) Call(ctx context.Context, method string, args json.RawMessage) (any, error) {
	switch method {
	case "append":
		var in struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadRequest, Message: err.Error()}
		}
		b.mu.Lock()
		b.lines = append(b.lines, in.Text)
		count := len(b.lines)
		b.mu.Unlock()
		b.render()
		_ = b.host.Emit("updated", map[string]any{"count": count})
		return map[string]any{"count": count}, nil

	case "get":
		b.mu.Lock()
		title := b.title
		lines := append([]string(nil), b.lines...)
		b.mu.Unlock()
		return map[string]any{"title": title, "lines": lines}, nil

	case "open":
		var in open.Args
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadRequest, Message: err.Error()}
		}
		if len(in.Items) == 0 || in.Index < 0 || in.Index >= len(in.Items) {
			return open.Result{Declined: true}, nil
		}
		it := in.Items[in.Index]
		if it.Kind != "file" || it.Path == "" {
			return open.Result{Declined: true}, nil
		}
		raw, err := os.ReadFile(it.Path)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeRefused, Message: err.Error()}
		}
		b.mu.Lock()
		b.title = it.Name
		b.lines = strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		b.mu.Unlock()
		b.render()
		return open.Result{}, nil

	default:
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "unknown method: " + method}
	}
}

func (b *noteBlock) OnEvent(ctx context.Context, event string, payload json.RawMessage) error {
	if event != "input" {
		return nil
	}
	var in struct {
		Data string `json:"data"`
	}
	_ = json.Unmarshal(payload, &in)
	if strings.TrimSpace(in.Data) != "" {
		b.mu.Lock()
		b.lines = append(b.lines, strings.TrimSpace(in.Data))
		b.mu.Unlock()
		b.render()
	}
	return nil
}

func (b *noteBlock) Close(ctx context.Context, reason string) error {
	return nil
}

func main() {
	cat := blockplugin.NewCatalog("notes", "2.0.0").Register(
		protocol.Creator{
			Name:        "com.example.notes",
			Title:       "Notes",
			Description: "Reference third-party notes block plugin built with sdk/blockplugin.",
			Flavors: []protocol.Flavor{{
				Name:        "page",
				Flavor:      "com.example.notes.page",
				Title:       "Notes Page",
				Description: "A simple terminal-rendered note list.",
				UI:          []string{"terminal"},
				Open: []protocol.OpenClaim{{
					Types: []string{"text/csv"},
					Rank:  "fallback",
					Many:  false,
				}},
			}},
			Methods: []protocol.MethodDesc{
				{Name: "append", Description: "Append a note line."},
				{Name: "get", Description: "Return all note lines."},
				{Name: "open", Description: "Open a file as note lines."},
			},
			Events: map[string]json.RawMessage{
				"updated": json.RawMessage(`{"type":"object"}`),
			},
		},
		func(ctx context.Context, host *blockplugin.Host, blockID, flavor string, options json.RawMessage) (blockplugin.Block, error) {
			var opts struct {
				Title string `json:"title"`
			}
			_ = json.Unmarshal(options, &opts)
			if opts.Title == "" {
				opts.Title = "Scratch"
			}
			b := &noteBlock{host: host, title: opts.Title}
			b.render()
			return b, nil
		},
	)
	if err := blockplugin.Serve(context.Background(), cat); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
