package viewer

import (
	"encoding/json"
	"strings"

	"github.com/rvabraham/portal/internal/server"
	"github.com/rvabraham/portal/sdk/filetype"
)

// handleActionMethod dispatches the 30 API rev 69 viewer action methods.
// Returns (result, true, err) if name is an action method, or (nil, false, nil) otherwise.
func (b *block) handleActionMethod(name string, args json.RawMessage) (any, bool, error) {
	switch name {
	case "select_next":
		return b.actionSelectDelta(1), true, nil
	case "select_previous":
		return b.actionSelectDelta(-1), true, nil
	case "select_first":
		return b.actionSelectAbs(0), true, nil
	case "select_last":
		return b.actionSelectAbs(-1), true, nil
	case "toggle_navigator":
		return b.actionToggleNavigator(), true, nil
	case "open_entry":
		res, err := b.actionOpenEntry()
		return res, true, err
	case "go_parent":
		res, err := b.actionGoParent()
		return res, true, err
	case "filter":
		res, err := b.actionFilter(args)
		return res, true, err
	case "clear_filter":
		res, err := b.actionClearFilter()
		return res, true, err
	case "next_view":
		return b.actionCycleView(1), true, nil
	case "previous_view":
		return b.actionCycleView(-1), true, nil
	case "show_view":
		res, err := b.actionShowView(args)
		return res, true, err
	case "toggle_hex":
		return b.actionToggleHex(), true, nil
	case "toggle_inspector":
		return b.actionToggleInspector(), true, nil
	case "toggle_wrap":
		return b.actionToggleWrap(), true, nil
	case "toggle_line_numbers":
		return b.actionToggleLineNumbers(), true, nil
	case "toggle_header":
		return b.actionToggleHeader(), true, nil
	case "scroll_down":
		return b.actionScrollY(1), true, nil
	case "scroll_up":
		return b.actionScrollY(-1), true, nil
	case "scroll_left":
		return b.actionScrollX(-4), true, nil
	case "scroll_right":
		return b.actionScrollX(4), true, nil
	case "page_down":
		return b.actionScrollPage(1, false), true, nil
	case "page_up":
		return b.actionScrollPage(-1, false), true, nil
	case "half_page_down":
		return b.actionScrollPage(1, true), true, nil
	case "half_page_up":
		return b.actionScrollPage(-1, true), true, nil
	case "scroll_to_top":
		return b.actionScrollTo(0), true, nil
	case "scroll_to_bottom":
		return b.actionScrollTo(1 << 22), true, nil
	case "reload":
		return b.actionReload(), true, nil
	case "close":
		return b.actionClose(), true, nil
	case "shortcuts":
		return b.actionShortcuts(), true, nil
	default:
		return nil, false, nil
	}
}

func (b *block) finishActionLocked() (string, func(string, any)) {
	return b.renderLocked(), b.emit
}

func emitTitle(emit func(string, any), title string) {
	if title != "" && emit != nil {
		emit("title_changed", map[string]any{"title": title})
	}
}

func (b *block) actionSelectDelta(delta int) map[string]any {
	b.mu.Lock()
	if len(b.archiveStack) > 0 {
		top := b.archiveStack[len(b.archiveStack)-1]
		if len(top.entries) > 1 {
			next := (top.selected + delta + len(top.entries)) % len(top.entries)
			b.loadArchiveEntryLocked(top, next)
		}
	} else if len(b.items) > 1 {
		b.index = (b.index + delta + len(b.items)) % len(b.items)
		b.loadedKey = ""
		b.loadCurrentLocked()
	}
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionSelectAbs(idx int) map[string]any {
	b.mu.Lock()
	if len(b.archiveStack) > 0 {
		top := b.archiveStack[len(b.archiveStack)-1]
		if len(top.entries) > 0 {
			target := idx
			if target < 0 {
				target = len(top.entries) - 1
			}
			b.loadArchiveEntryLocked(top, target)
		}
	} else if len(b.items) > 0 {
		target := idx
		if target < 0 {
			target = len(b.items) - 1
		}
		b.index = target
		b.loadedKey = ""
		b.loadCurrentLocked()
	}
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionToggleNavigator() map[string]any {
	b.mu.Lock()
	b.showList = !b.showList
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionOpenEntry() (map[string]any, error) {
	b.mu.Lock()
	if len(b.archiveStack) == 0 && b.modeAuto == modeArchive && len(b.content) > 0 {
		nested, err := openArchive(b.info.Name, b.info.MIME, b.content, 0)
		if err != nil {
			b.errBanner = sanitizeSingleLine(err.Error())
			b.renderLocked()
			b.mu.Unlock()
			return nil, server.ErrConflict(err.Error())
		}
		b.archiveStack = append(b.archiveStack, nested)
		if len(nested.entries) > 0 {
			b.showList = len(nested.entries) > 1 || len(b.items) > 1
			b.loadArchiveEntryLocked(nested, 0)
		} else {
			b.lines = []string{"  (empty archive)"}
		}
		title, emit := b.finishActionLocked()
		b.mu.Unlock()
		emitTitle(emit, title)
		return map[string]any{}, nil
	}
	if len(b.archiveStack) > 0 && b.modeAuto == modeArchive && len(b.content) > 0 {
		top := b.archiveStack[len(b.archiveStack)-1]
		if top.selected >= 0 && top.selected < len(top.entries) {
			ent := top.entries[top.selected]
			mt := filetype.DetectFromNameAndBytes(ent.Name, b.content)
			if isArchiveNameOrMIME(ent.Name, mt) {
				b.mu.Unlock()
				return nil, server.ErrRefused("nested archive or folder cannot be opened")
			}
		}
	}
	b.mu.Unlock()
	return nil, server.ErrConflict("nothing to go into")
}

func (b *block) actionGoParent() (map[string]any, error) {
	b.mu.Lock()
	if len(b.archiveStack) == 0 {
		b.mu.Unlock()
		return nil, server.ErrConflict("not inside an archive or folder")
	}
	b.archiveStack = b.archiveStack[:len(b.archiveStack)-1]
	if len(b.archiveStack) > 0 {
		parent := b.archiveStack[len(b.archiveStack)-1]
		b.loadArchiveEntryLocked(parent, parent.selected)
	} else {
		b.loadedKey = ""
		b.loadCurrentLocked()
		if len(b.archiveStack) > 0 {
			b.archiveStack = nil
			b.modeAuto = modeArchive
			b.errBanner = ""
			b.lines = renderArchiveSummary(b.info.Name, b.info.MIME, b.content)
		}
	}
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}, nil
}

func (b *block) actionFilter(args json.RawMessage) (map[string]any, error) {
	var in struct {
		Text *string `json:"text"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, server.ErrBadRequest("input: decoding: " + err.Error())
		}
	}
	if in.Text == nil {
		return nil, server.ErrBadRequest(`validating input: validating root: required: missing properties: ["text"]`)
	}
	b.mu.Lock()
	sibNames, _, _ := b.siblingListLocked()
	if len(sibNames) == 0 && len(b.items) == 0 {
		b.mu.Unlock()
		return nil, server.ErrConflict("no list to filter")
	}
	b.showList = true
	b.filterMode = false
	b.filterQuery = *in.Text
	b.filterInput = *in.Text
	b.scroll = 0
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}, nil
}

func (b *block) actionClearFilter() (map[string]any, error) {
	b.mu.Lock()
	if b.filterQuery == "" && !b.filterMode {
		b.mu.Unlock()
		return nil, server.ErrConflict("no active filter")
	}
	b.filterMode = false
	b.filterInput = ""
	b.filterQuery = ""
	b.scroll = 0
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}, nil
}

func (b *block) availableViewsLocked() []viewMode {
	views := []viewMode{}
	switch b.modeAuto {
	case modeJSON:
		views = append(views, modeJSON, modeText, modeHex)
	case modeCSV:
		views = append(views, modeCSV, modeText, modeHex)
	case modeArchive:
		views = append(views, modeArchive, modeHex)
	case modeFolder:
		views = append(views, modeFolder)
	case modeImage:
		views = append(views, modeImage, modeHex)
	case modeHex:
		views = append(views, modeHex, modeText)
	default:
		views = append(views, modeText, modeHex)
	}
	views = append(views, modeInfo)
	return views
}

func (b *block) currentViewLocked() viewMode {
	if b.showInfo {
		return modeInfo
	}
	if b.forceHex {
		return modeHex
	}
	return b.activeMode
}

func (b *block) applyViewLocked(v viewMode) {
	b.scroll = 0
	b.scrollX = 0
	if v == modeInfo {
		b.showInfo = true
		b.rebuildViewLocked()
		return
	}
	b.showInfo = false
	if v == modeHex {
		b.forceHex = true
		b.tabMode = tabHex
		b.rebuildViewLocked()
		return
	}
	b.forceHex = false
	if v == modeText && (b.modeAuto == modeJSON || b.modeAuto == modeCSV || b.modeAuto == modeHex) {
		b.tabMode = tabText
	} else {
		b.tabMode = tabAuto
	}
	b.rebuildViewLocked()
}

func (b *block) actionCycleView(delta int) map[string]any {
	b.mu.Lock()
	views := b.availableViewsLocked()
	cur := b.currentViewLocked()
	idx := 0
	for i, v := range views {
		if v == cur {
			idx = i
			break
		}
	}
	next := views[(idx+delta+len(views))%len(views)]
	b.applyViewLocked(next)
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionShowView(args json.RawMessage) (map[string]any, error) {
	var in struct {
		View string `json:"view"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, server.ErrBadRequest("input: decoding: " + err.Error())
	}
	if in.View == "" {
		return nil, server.ErrBadRequest("input: validating: view is required")
	}
	var want viewMode
	switch strings.ToLower(in.View) {
	case "image":
		want = modeImage
	case "table", "csv":
		want = modeCSV
	case "json":
		want = modeJSON
	case "archive":
		want = modeArchive
	case "folder":
		want = modeFolder
	case "text":
		want = modeText
	case "hex":
		want = modeHex
	case "info":
		want = modeInfo
	default:
		return nil, server.ErrBadRequest("input: validating: unknown view " + in.View)
	}
	b.mu.Lock()
	if len(b.items) == 0 {
		b.mu.Unlock()
		return nil, server.ErrConflict("no file loaded")
	}
	allowed := false
	for _, v := range b.availableViewsLocked() {
		if v == want {
			allowed = true
			break
		}
	}
	if !allowed {
		b.mu.Unlock()
		return nil, server.ErrConflict("view " + in.View + " cannot show this file")
	}
	b.applyViewLocked(want)
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}, nil
}

func (b *block) actionToggleHex() map[string]any {
	b.mu.Lock()
	b.showInfo = false
	b.forceHex = !b.forceHex
	if b.forceHex {
		b.tabMode = tabHex
	} else {
		b.tabMode = tabAuto
	}
	b.scroll = 0
	b.rebuildViewLocked()
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionToggleInspector() map[string]any {
	b.mu.Lock()
	b.showInfo = !b.showInfo
	b.scroll = 0
	b.rebuildViewLocked()
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionToggleWrap() map[string]any {
	b.mu.Lock()
	b.wrap = !b.wrap
	b.scrollX = 0
	b.rebuildViewLocked()
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionToggleLineNumbers() map[string]any {
	b.mu.Lock()
	b.showLineNumbers = !b.showLineNumbers
	b.rebuildViewLocked()
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionToggleHeader() map[string]any {
	b.mu.Lock()
	b.showTableHeader = !b.showTableHeader
	b.rebuildViewLocked()
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionScrollY(delta int) map[string]any {
	b.mu.Lock()
	b.scroll += delta
	if b.scroll < 0 {
		b.scroll = 0
	}
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionScrollX(delta int) map[string]any {
	b.mu.Lock()
	b.scrollX += delta
	if b.scrollX < 0 {
		b.scrollX = 0
	}
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionScrollPage(dir int, half bool) map[string]any {
	b.mu.Lock()
	pageSize := b.rows - 3
	if pageSize < 1 {
		pageSize = 1
	}
	if half {
		pageSize = pageSize / 2
		if pageSize < 1 {
			pageSize = 1
		}
	}
	b.scroll += dir * pageSize
	if b.scroll < 0 {
		b.scroll = 0
	}
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionScrollTo(pos int) map[string]any {
	b.mu.Lock()
	b.scroll = pos
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionReload() map[string]any {
	b.mu.Lock()
	b.loadedKey = ""
	if len(b.items) > 0 {
		b.loadCurrentLocked()
	}
	title, emit := b.finishActionLocked()
	b.mu.Unlock()
	emitTitle(emit, title)
	return map[string]any{}
}

func (b *block) actionClose() map[string]any {
	b.mu.Lock()
	exited := b.exited
	b.mu.Unlock()
	if exited != nil {
		go exited(0, "")
	}
	return map[string]any{}
}

type shortcutEntry struct {
	Method         string   `json:"method"`
	Title          string   `json:"title"`
	Description    string   `json:"description,omitempty"`
	Category       string   `json:"category,omitempty"`
	Keys           []string `json:"keys,omitempty"`
	Checked        *bool    `json:"checked,omitempty"`
	DisabledReason string   `json:"disabled_reason,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func (b *block) actionShortcuts() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	hasList := len(b.items) > 1 || len(b.archiveStack) > 0
	inArchive := len(b.archiveStack) > 0
	canOpen := len(b.archiveStack) == 0 && b.modeAuto == modeArchive
	hasFilter := b.filterQuery != ""

	actions := []shortcutEntry{
		{Method: "select_next", Title: "Next File", Keys: []string{"]"}},
		{Method: "select_previous", Title: "Previous File", Keys: []string{"["}},
		{Method: "select_first", Title: "First File", Keys: []string{"{"}},
		{Method: "select_last", Title: "Last File", Keys: []string{"}"}},
		{Method: "toggle_navigator", Title: "Toggle File List", Keys: []string{"n"}, Checked: boolPtr(b.showList)},
		{Method: "filter", Title: "Filter List", Keys: []string{"/"}},
		{Method: "next_view", Title: "Next View", Keys: []string{"tab"}},
		{Method: "previous_view", Title: "Previous View", Keys: []string{"shift+tab", "ctrl+shift+tab"}},
		{Method: "toggle_hex", Title: "Toggle Hex", Keys: []string{"x"}, Checked: boolPtr(b.forceHex)},
		{Method: "toggle_inspector", Title: "Toggle Details", Keys: []string{"i"}, Checked: boolPtr(b.showInfo)},
		{Method: "toggle_wrap", Title: "Toggle Line Wrapping", Keys: []string{"w"}, Checked: boolPtr(b.wrap)},
		{Method: "toggle_line_numbers", Title: "Toggle Line Numbers", Keys: []string{"#"}, Checked: boolPtr(b.showLineNumbers)},
		{Method: "toggle_header", Title: "Toggle Table Header", Keys: []string{"t"}, Checked: boolPtr(b.showTableHeader)},
		{Method: "scroll_down", Title: "Scroll Down", Keys: []string{"j", "down"}},
		{Method: "scroll_up", Title: "Scroll Up", Keys: []string{"k", "up"}},
		{Method: "page_down", Title: "Page Down", Keys: []string{"pgdown", "space", "ctrl+f"}},
		{Method: "page_up", Title: "Page Up", Keys: []string{"pgup", "b", "ctrl+b"}},
		{Method: "half_page_down", Title: "Half Page Down", Keys: []string{"ctrl+d"}},
		{Method: "half_page_up", Title: "Half Page Up", Keys: []string{"ctrl+u"}},
		{Method: "scroll_to_top", Title: "Go to Start", Keys: []string{"g", "home"}},
		{Method: "scroll_to_bottom", Title: "Go to End", Keys: []string{"G", "end"}},
		{Method: "scroll_left", Title: "Scroll Left", Keys: []string{"h", "left"}},
		{Method: "scroll_right", Title: "Scroll Right", Keys: []string{"l", "right"}},
		{Method: "reload", Title: "Reload File", Keys: []string{"R"}},
		{Method: "close", Title: "Close Viewer", Keys: []string{"q", "esc"}},
		{Method: "shortcuts", Title: "Keyboard Shortcuts", Keys: []string{"?"}},
	}
	if !hasList {
		actions[0].DisabledReason = "only one file"
		actions[1].DisabledReason = "only one file"
	}
	if hasFilter {
		actions = append(actions, shortcutEntry{Method: "clear_filter", Title: "Clear Filter", Keys: []string{"esc"}})
	}
	if canOpen {
		actions = append(actions, shortcutEntry{Method: "open_entry", Title: "Go Inside", Keys: []string{"enter"}})
	}
	if inArchive {
		actions = append(actions, shortcutEntry{Method: "go_parent", Title: "Go Back Out", Keys: []string{"backspace"}})
	}
	return map[string]any{"actions": actions}
}
