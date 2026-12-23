package fsbrowser

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrNoReadInProgress is returned by CancelRead when no folder load is active.
var ErrNoReadInProgress = errors.New("no folder is loading")

// ErrNoFilterActive is returned by ClearFilter when no filter is currently applied.
var ErrNoFilterActive = errors.New("the list has no filter")

// ShortcutAction describes one entry in com.superlogical.fs.shortcuts.
type ShortcutAction struct {
	Method         string         `json:"method"`
	Args           map[string]any `json:"args,omitempty"`
	Title          string         `json:"title"`
	Description    string         `json:"description,omitempty"`
	Category       string         `json:"category,omitempty"`
	Keys           []string       `json:"keys"`
	Checked        *bool          `json:"checked,omitempty"`
	DisabledReason string         `json:"disabled_reason,omitempty"`
}

func (b *Browser) notifyTitle(title string, emit func(name string, payload any)) {
	if title != "" && emit != nil {
		emit("title_changed", map[string]any{"title": title})
	}
}

func (b *Browser) resolvePathLocked(raw string) string {
	if raw == "" {
		if b.cursor >= 0 && b.cursor < len(b.entries) {
			return b.entries[b.cursor].Path
		}
		return ""
	}
	if raw == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
		return b.dir
	}
	if strings.HasPrefix(raw, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, raw[2:])
		}
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	return filepath.Join(b.dir, raw)
}

func (b *Browser) emitClipboardLocked(path string) {
	if b.emitFn != nil {
		b.emitFn("terminal.clipboard_written", map[string]any{
			"text":  path,
			"bytes": len(path),
		})
	}
}

// CancelRead cancels an in-flight folder load, or returns ErrNoReadInProgress.
func (b *Browser) CancelRead() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return errors.New("browser closed")
	}
	return ErrNoReadInProgress
}

// ClearFilter clears the active name filter, or returns ErrNoFilterActive.
func (b *Browser) ClearFilter() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("browser closed")
	}
	if b.filterQuery == "" && !b.filterMode {
		b.mu.Unlock()
		return ErrNoFilterActive
	}
	b.filterMode = false
	b.filterQuery = ""
	b.applyFilterLocked()
	b.statusMsg = ""
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
	return nil
}

// RequestClose closes the browser block via its close callback.
func (b *Browser) RequestClose() {
	b.mu.Lock()
	closeFn := b.closeFn
	b.mu.Unlock()
	if closeFn != nil {
		go closeFn()
	}
}

// CopyFolderPath copies the displayed directory path to the clipboard.
func (b *Browser) CopyFolderPath() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	p := b.dir
	b.statusMsg = "copied " + p
	b.emitClipboardLocked(p)
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
}

// CopyPath copies path (or the selected item's path) to the clipboard.
func (b *Browser) CopyPath(raw string) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	p := b.resolvePathLocked(raw)
	if p != "" {
		b.statusMsg = "copied " + p
		b.emitClipboardLocked(p)
	}
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
}

// EnterFolder navigates into the given folder (or selected item if it is a directory).
func (b *Browser) EnterFolder(raw string) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	p := b.resolvePathLocked(raw)
	if p == "" {
		b.mu.Unlock()
		return
	}
	fi, err := os.Stat(p)
	if err != nil || !fi.IsDir() {
		if err != nil {
			b.statusMsg = "not a folder: " + err.Error()
		} else {
			b.statusMsg = "not a folder: " + filepath.Base(p)
		}
		b.renderLocked()
		b.mu.Unlock()
		return
	}
	b.dir = p
	b.cursor = 0
	b.scroll = 0
	b.filterQuery = ""
	b.filterMode = false
	b.statusMsg = ""
	b.reloadLocked()
	b.hasSelection = len(b.entries) > 0
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
}

// Filter shows only items whose names contain text (case-insensitive).
func (b *Browser) Filter(text string) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("browser closed")
	}
	b.filterMode = false
	b.filterQuery = text
	b.applyFilterLocked()
	b.statusMsg = ""
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
	return nil
}

// GoHome navigates to the user's home directory.
func (b *Browser) GoHome() {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		h = "/"
	}
	b.EnterFolder(h)
}

// GoParent navigates to the parent of the current folder.
func (b *Browser) GoParent() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.goParentLocked()
	b.hasSelection = len(b.entries) > 0
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
}

// GoTo shows the given folder path (showing a message if it is not a directory).
func (b *Browser) GoTo(raw string) {
	b.EnterFolder(raw)
}

// OpenEntry opens the given file or folder (or the selected item if raw is empty).
func (b *Browser) OpenEntry(raw string, openItemsFn func(items []Entry, index int) error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	var req *openRequest
	if raw == "" {
		req = b.activateSelectedLocked()
	} else {
		p := b.resolvePathLocked(raw)
		fi, err := os.Stat(p)
		if err != nil {
			b.statusMsg = "open failed: " + err.Error()
			b.renderLocked()
			b.mu.Unlock()
			return
		}
		if fi.IsDir() {
			b.dir = p
			b.cursor = 0
			b.scroll = 0
			b.filterQuery = ""
			b.filterMode = false
			b.statusMsg = ""
			b.reloadLocked()
			b.hasSelection = len(b.entries) > 0
		} else if !fi.Mode().IsRegular() {
			b.statusMsg = "copied " + p
			b.emitClipboardLocked(p)
		} else {
			ent := Entry{
				Name:    fi.Name(),
				Path:    p,
				IsDir:   false,
				Size:    fi.Size(),
				ModTime: fi.ModTime(),
				Mode:    fi.Mode(),
			}
			req = &openRequest{entry: ent, items: []Entry{ent}, index: 0}
		}
	}
	title := b.renderLocked()
	emit := b.emitFn
	fallbackItems := b.openItemsFn
	fallbackOne := b.openFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
	if req != nil {
		b.dispatchOpen(req, openItemsFn, fallbackItems, fallbackOne)
	}
}

func (b *Browser) moveSelection(fn func()) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	fn()
	b.hasSelection = len(b.entries) > 0
	b.statusMsg = ""
	b.ensureVisibleLocked()
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
}

// SelectFirst selects the first item in the list.
func (b *Browser) SelectFirst() {
	b.moveSelection(func() {
		b.cursor = 0
		b.scroll = 0
	})
}

// SelectLast selects the last item in the list.
func (b *Browser) SelectLast() {
	b.moveSelection(func() {
		if len(b.entries) > 0 {
			b.cursor = len(b.entries) - 1
		}
	})
}

// SelectNext selects the next item in the list.
func (b *Browser) SelectNext() {
	b.moveSelection(func() {
		if b.cursor < len(b.entries)-1 {
			b.cursor++
		}
	})
}

// SelectPrevious selects the previous item in the list.
func (b *Browser) SelectPrevious() {
	b.moveSelection(func() {
		if b.cursor > 0 {
			b.cursor--
		}
	})
}

// PageDown moves the selection down one page.
func (b *Browser) PageDown() {
	b.moveSelection(func() {
		if len(b.entries) == 0 {
			return
		}
		step := b.visibleRowsLocked()
		b.cursor += step
		if b.cursor >= len(b.entries) {
			b.cursor = len(b.entries) - 1
		}
	})
}

// PageUp moves the selection up one page.
func (b *Browser) PageUp() {
	b.moveSelection(func() {
		step := b.visibleRowsLocked()
		b.cursor -= step
		if b.cursor < 0 {
			b.cursor = 0
		}
	})
}

// Reload reads the current folder again.
func (b *Browser) Reload() {
	b.mu.Lock()
	b.reloadLocked()
	b.statusMsg = "refreshed"
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
}

// Rename renames a file, folder, or symlink without replacing an existing item.
func (b *Browser) Rename(rawPath, newName string) error {
	if newName == "" || strings.ContainsRune(newName, '/') || strings.ContainsRune(newName, filepath.Separator) {
		return errors.New("name must be a single path element")
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("browser closed")
	}
	oldPath := b.resolvePathLocked(rawPath)
	if oldPath == "" {
		b.statusMsg = "rename error: no item selected"
		b.renderLocked()
		b.mu.Unlock()
		return nil
	}
	newPath := filepath.Join(filepath.Dir(oldPath), newName)
	if oldPath != newPath {
		if _, err := os.Lstat(newPath); err == nil {
			b.statusMsg = "rename error: target already exists"
			b.renderLocked()
			b.mu.Unlock()
			return nil
		}
		if err := os.Rename(oldPath, newPath); err != nil {
			b.statusMsg = "rename error: " + err.Error()
			b.renderLocked()
			b.mu.Unlock()
			return nil
		}
	}
	b.reloadLocked()
	for i, e := range b.entries {
		if e.Name == newName {
			b.cursor = i
			b.ensureVisibleLocked()
			break
		}
	}
	b.statusMsg = fmt.Sprintf("renamed %s → %s", filepath.Base(oldPath), newName)
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
	return nil
}

// ToggleHidden toggles display of dotfiles.
func (b *Browser) ToggleHidden() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.showHidden = !b.showHidden
	b.reloadLocked()
	b.statusMsg = ""
	title := b.renderLocked()
	emit := b.emitFn
	b.mu.Unlock()
	b.notifyTitle(title, emit)
}

// Shortcuts returns the actions currently available in the file browser.
func (b *Browser) Shortcuts() []ShortcutAction {
	b.mu.Lock()
	defer b.mu.Unlock()
	showHidden := b.showHidden
	hasFilter := b.filterQuery != ""
	clearDisabled := ""
	if !hasFilter {
		clearDisabled = "the list has no filter"
	}
	return []ShortcutAction{
		{Method: "com.superlogical.fs.open_entry", Title: "Open", Description: "Open the selected file or enter the selected folder.", Category: "Navigation", Keys: []string{"enter", "right", "l"}},
		{Method: "com.superlogical.fs.enter_folder", Title: "Enter folder", Category: "Navigation", Keys: []string{"right", "l"}},
		{Method: "com.superlogical.fs.go_parent", Title: "Go to parent", Category: "Navigation", Keys: []string{"left", "h", "backspace"}},
		{Method: "com.superlogical.fs.go_home", Title: "Go home", Category: "Navigation", Keys: []string{"~"}},
		{Method: "com.superlogical.fs.go_to", Title: "Go to folder", Category: "Navigation", Keys: []string{}},
		{Method: "com.superlogical.fs.reload", Title: "Reload", Category: "Navigation", Keys: []string{"R"}},
		{Method: "com.superlogical.fs.cancel_read", Title: "Cancel read", Category: "Navigation", Keys: []string{}, DisabledReason: "no folder is loading"},
		{Method: "com.superlogical.fs.select_next", Title: "Select next", Category: "Selection", Keys: []string{"down", "j"}},
		{Method: "com.superlogical.fs.select_previous", Title: "Select previous", Category: "Selection", Keys: []string{"up", "k"}},
		{Method: "com.superlogical.fs.select_first", Title: "Select first", Category: "Selection", Keys: []string{"home", "g"}},
		{Method: "com.superlogical.fs.select_last", Title: "Select last", Category: "Selection", Keys: []string{"end", "G"}},
		{Method: "com.superlogical.fs.page_down", Title: "Page down", Category: "Selection", Keys: []string{"pgdown"}},
		{Method: "com.superlogical.fs.page_up", Title: "Page up", Category: "Selection", Keys: []string{"pgup"}},
		{Method: "com.superlogical.fs.filter", Title: "Filter", Category: "View", Keys: []string{"/"}},
		{Method: "com.superlogical.fs.clear_filter", Title: "Clear filter", Category: "View", Keys: []string{"escape"}, DisabledReason: clearDisabled},
		{Method: "com.superlogical.fs.toggle_hidden", Title: "Show hidden files", Category: "View", Keys: []string{"."}, Checked: &showHidden},
		{Method: "com.superlogical.fs.rename", Title: "Rename", Category: "Actions", Keys: []string{"r", "f2"}},
		{Method: "com.superlogical.fs.copy_path", Title: "Copy path", Category: "Actions", Keys: []string{"y"}},
		{Method: "com.superlogical.fs.copy_folder_path", Title: "Copy folder path", Category: "Actions", Keys: []string{"Y"}},
		{Method: "com.superlogical.fs.close", Title: "Close", Category: "Actions", Keys: []string{"q"}},
	}
}
