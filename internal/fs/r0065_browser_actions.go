package fs

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/rvabraham/portal/internal/fsbrowser"
	"github.com/rvabraham/portal/internal/protocol/schema"
	"github.com/rvabraham/portal/internal/server"
)

func (b *block) handleRev65BrowserMethod(ctx context.Context, info server.CallInfo, name string, args json.RawMessage) (any, bool, error) {
	switch name {
	case "cancel_read", "clear_filter", "close", "copy_folder_path", "copy_path",
		"enter_folder", "filter", "go_home", "go_parent", "go_to",
		"open_entry", "page_down", "page_up", "reload", "rename",
		"select_first", "select_last", "select_next", "select_previous",
		"shortcuts", "toggle_hidden":
	default:
		return nil, false, nil
	}

	fullMethod := "com.superlogical.fs." + name
	if err := schema.ValidateInput(fullMethod, args); err != nil {
		return nil, true, server.ErrBadRequest(err.Error())
	}

	b.mu.Lock()
	br := b.browser
	isBrowser := b.isBrowser
	b.mu.Unlock()
	if !isBrowser || br == nil {
		return nil, true, server.ErrNotSupported(name + " is only supported on browser flavor")
	}

	empty := map[string]any{}
	switch name {
	case "cancel_read":
		if err := br.CancelRead(); err != nil {
			if errors.Is(err, fsbrowser.ErrNoReadInProgress) {
				return nil, true, server.ErrConflict(err.Error())
			}
			return nil, true, server.ErrInternal(err)
		}
		return empty, true, nil
	case "clear_filter":
		if err := br.ClearFilter(); err != nil {
			if errors.Is(err, fsbrowser.ErrNoFilterActive) {
				return nil, true, server.ErrConflict(err.Error())
			}
			return nil, true, server.ErrInternal(err)
		}
		return empty, true, nil
	case "close":
		br.RequestClose()
		return empty, true, nil
	case "copy_folder_path":
		br.CopyFolderPath()
		return empty, true, nil
	case "copy_path":
		var in struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(args, &in)
		br.CopyPath(in.Path)
		return empty, true, nil
	case "enter_folder":
		var in struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(args, &in)
		br.EnterFolder(in.Path)
		return empty, true, nil
	case "filter":
		var in struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if err := br.Filter(in.Text); err != nil {
			return nil, true, server.ErrInternal(err)
		}
		return empty, true, nil
	case "go_home":
		br.GoHome()
		return empty, true, nil
	case "go_parent":
		br.GoParent()
		return empty, true, nil
	case "go_to":
		var in struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		br.GoTo(in.Path)
		return empty, true, nil
	case "open_entry":
		var in struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(args, &in)
		br.OpenEntry(in.Path, b.openItemsFunc(ctx, info))
		return empty, true, nil
	case "page_down":
		br.PageDown()
		return empty, true, nil
	case "page_up":
		br.PageUp()
		return empty, true, nil
	case "reload":
		br.Reload()
		return empty, true, nil
	case "rename":
		var in struct {
			Path string `json:"path"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, true, server.ErrBadRequest("input: decoding: " + err.Error())
		}
		if err := br.Rename(in.Path, in.Name); err != nil {
			return nil, true, server.ErrBadRequest(err.Error())
		}
		return empty, true, nil
	case "select_first":
		br.SelectFirst()
		return empty, true, nil
	case "select_last":
		br.SelectLast()
		return empty, true, nil
	case "select_next":
		br.SelectNext()
		return empty, true, nil
	case "select_previous":
		br.SelectPrevious()
		return empty, true, nil
	case "shortcuts":
		return map[string]any{"actions": br.Shortcuts()}, true, nil
	case "toggle_hidden":
		br.ToggleHidden()
		return empty, true, nil
	}
	return nil, false, nil
}
