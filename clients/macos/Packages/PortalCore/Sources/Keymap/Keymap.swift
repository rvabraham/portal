import Foundation

public struct KeyModifiers: OptionSet, Hashable, Sendable {
    public let rawValue: UInt8

    public init(rawValue: UInt8) {
        self.rawValue = rawValue
    }

    public static let cmd = KeyModifiers(rawValue: 1 << 0)
    public static let shift = KeyModifiers(rawValue: 1 << 1)
    public static let alt = KeyModifiers(rawValue: 1 << 2)
    public static let ctrl = KeyModifiers(rawValue: 1 << 3)
}

public struct KeyChord: Equatable, Hashable, CustomStringConvertible, Sendable {
    public let modifiers: KeyModifiers
    public let key: String

    public init(modifiers: KeyModifiers, key: String) {
        self.modifiers = modifiers
        self.key = key.lowercased()
    }

    /// Canonical ordering: cmd+shift+alt+ctrl+<key>.
    public var description: String {
        var parts: [String] = []
        if modifiers.contains(.cmd) { parts.append("cmd") }
        if modifiers.contains(.shift) { parts.append("shift") }
        if modifiers.contains(.alt) { parts.append("alt") }
        if modifiers.contains(.ctrl) { parts.append("ctrl") }
        parts.append(key)
        return parts.joined(separator: "+")
    }

    public static func parse(_ spec: String) -> KeyChord? {
        let tokens = spec.lowercased().split(separator: "+").map(String.init)
        guard !tokens.isEmpty else { return nil }
        var mods: KeyModifiers = []
        var key: String?
        for token in tokens {
            switch token {
            case "cmd", "command", "super": mods.insert(.cmd)
            case "shift": mods.insert(.shift)
            case "alt", "opt", "option", "meta": mods.insert(.alt)
            case "ctrl", "control": mods.insert(.ctrl)
            default: key = token
            }
        }
        guard let k = key else { return nil }
        return KeyChord(modifiers: mods, key: k)
    }
}

public enum KeybindingScope: String, Equatable, Sendable {
    case global
    case hasPane
    case noPane
    case findOpen
    case findClosed
    case copyMode
}

public struct KeybindingEntry: Equatable, Sendable {
    public let id: Int
    public let key: String
    public let chord: KeyChord
    public let action: String
    public let summary: String
    public let scope: KeybindingScope
    public let args: [String: String]

    public init(
        id: Int,
        key: String,
        action: String,
        summary: String,
        scope: KeybindingScope = .global,
        args: [String: String] = [:]
    ) {
        self.id = id
        self.key = key
        self.chord = KeyChord.parse(key) ?? KeyChord(modifiers: [], key: key)
        self.action = action
        self.summary = summary
        self.scope = scope
        self.args = args
    }
}

public struct KeymapContext: Equatable, Sendable {
    public var hasPane: Bool
    public var findOpen: Bool
    public var copyMode: Bool

    public init(hasPane: Bool = true, findOpen: Bool = false, copyMode: Bool = false) {
        self.hasPane = hasPane
        self.findOpen = findOpen
        self.copyMode = copyMode
    }
}

/// Complete default macOS keymap (133 entries mirroring the reference table
/// including contextual fallbacks for cmd+w, find-scoped shift+cmd+g, and
/// separate copy-mode scoping for shift+cmd+arrows).
public enum DefaultKeymap {
    public static let entries: [KeybindingEntry] = [
        // Window & app
        KeybindingEntry(id: 1, key: "cmd+shift+n", action: "client.window.new", summary: "opens a new window"),
        KeybindingEntry(id: 2, key: "cmd+shift+w", action: "client.window.close", summary: "closes the window"),
        KeybindingEntry(id: 3, key: "cmd+ctrl+f", action: "client.window.fullscreen.toggle", summary: "toggles full screen"),
        KeybindingEntry(id: 4, key: "cmd+w", action: "pane.close", summary: "closes the pane", scope: .hasPane),
        KeybindingEntry(id: 5, key: "cmd+w", action: "client.close", summary: "closes the tab or window when there is no pane", scope: .noPane),
        KeybindingEntry(id: 6, key: "cmd+shift+p", action: "client.palette.toggle", summary: "opens the command palette"),
        KeybindingEntry(id: 7, key: "cmd+,", action: "client.settings", summary: "opens Settings"),
        KeybindingEntry(id: 8, key: "cmd+shift+,", action: "client.diagnostics", summary: "opens diagnostics"),
        KeybindingEntry(id: 9, key: "cmd+shift+u", action: "client.update.accept", summary: "installs the ready update"),
        KeybindingEntry(id: 10, key: "cmd+alt+shift+u", action: "client.update.accept_when_idle", summary: "installs the ready update when idle"),

        // Sessions
        KeybindingEntry(id: 11, key: "cmd+n", action: "session.new", summary: "creates a new session"),
        KeybindingEntry(id: 12, key: "cmd+alt+n", action: "session.new_on_host", summary: "creates a new session on a chosen host"),
        KeybindingEntry(id: 13, key: "cmd+k", action: "session.switch", summary: "opens the session switcher"),
        KeybindingEntry(id: 14, key: "cmd+p", action: "pane.go_to", summary: "opens Go to Anything"),
        KeybindingEntry(id: 15, key: "cmd+r", action: "session.refresh", summary: "refreshes the session"),
        KeybindingEntry(id: 16, key: "cmd+shift+t", action: "client.tab.reopen", summary: "reopens the closed tab"),

        // Tabs
        KeybindingEntry(id: 17, key: "cmd+t", action: "client.tab.new", summary: "opens a new tab"),
        KeybindingEntry(id: 18, key: "cmd+alt+w", action: "client.tab.close_others", summary: "closes other tabs"),
        KeybindingEntry(id: 19, key: "ctrl+tab", action: "client.tab.next", summary: "goes to the next tab"),
        KeybindingEntry(id: 20, key: "cmd+shift+]", action: "client.tab.next", summary: "goes to the next tab"),
        KeybindingEntry(id: 21, key: "ctrl+shift+tab", action: "client.tab.previous", summary: "goes to the previous tab"),
        KeybindingEntry(id: 22, key: "cmd+shift+[", action: "client.tab.previous", summary: "goes to the previous tab"),
        KeybindingEntry(id: 23, key: "cmd+1", action: "client.tab.goto", summary: "goes to tab 1", args: ["index": "1"]),
        KeybindingEntry(id: 24, key: "cmd+2", action: "client.tab.goto", summary: "goes to tab 2", args: ["index": "2"]),
        KeybindingEntry(id: 25, key: "cmd+3", action: "client.tab.goto", summary: "goes to tab 3", args: ["index": "3"]),
        KeybindingEntry(id: 26, key: "cmd+4", action: "client.tab.goto", summary: "goes to tab 4", args: ["index": "4"]),
        KeybindingEntry(id: 27, key: "cmd+5", action: "client.tab.goto", summary: "goes to tab 5", args: ["index": "5"]),
        KeybindingEntry(id: 28, key: "cmd+6", action: "client.tab.goto", summary: "goes to tab 6", args: ["index": "6"]),
        KeybindingEntry(id: 29, key: "cmd+7", action: "client.tab.goto", summary: "goes to tab 7", args: ["index": "7"]),
        KeybindingEntry(id: 30, key: "cmd+8", action: "client.tab.goto", summary: "goes to tab 8", args: ["index": "8"]),
        KeybindingEntry(id: 31, key: "cmd+9", action: "client.tab.goto", summary: "goes to the last tab", args: ["index": "last"]),
        KeybindingEntry(id: 32, key: "ctrl+shift+up", action: "client.tab.move.backward", summary: "moves the tab backward"),
        KeybindingEntry(id: 33, key: "ctrl+shift+down", action: "client.tab.move.forward", summary: "moves the tab forward"),

        // Splits & panes (shift+cmd+arrows are pane.split.* outside copy mode)
        KeybindingEntry(id: 34, key: "cmd+d", action: "pane.split.right", summary: "splits the pane right"),
        KeybindingEntry(id: 35, key: "cmd+shift+right", action: "pane.split.right", summary: "splits the pane right"),
        KeybindingEntry(id: 36, key: "cmd+shift+d", action: "pane.split.down", summary: "splits the pane down"),
        KeybindingEntry(id: 37, key: "cmd+shift+down", action: "pane.split.down", summary: "splits the pane down"),
        KeybindingEntry(id: 38, key: "cmd+shift+left", action: "pane.split.left", summary: "splits the pane left"),
        KeybindingEntry(id: 39, key: "cmd+shift+up", action: "pane.split.up", summary: "splits the pane up"),
        KeybindingEntry(id: 40, key: "cmd+enter", action: "pane.split.auto", summary: "splits the pane automatically"),
        KeybindingEntry(id: 41, key: "cmd+alt+left", action: "pane.focus.left", summary: "focuses the pane to the left"),
        KeybindingEntry(id: 42, key: "cmd+alt+right", action: "pane.focus.right", summary: "focuses the pane to the right"),
        KeybindingEntry(id: 43, key: "cmd+alt+up", action: "pane.focus.up", summary: "focuses the pane above"),
        KeybindingEntry(id: 44, key: "cmd+alt+down", action: "pane.focus.down", summary: "focuses the pane below"),
        KeybindingEntry(id: 45, key: "cmd+alt+shift+left", action: "pane.move.left", summary: "moves the pane left"),
        KeybindingEntry(id: 46, key: "cmd+alt+shift+right", action: "pane.move.right", summary: "moves the pane right"),
        KeybindingEntry(id: 47, key: "cmd+alt+shift+up", action: "pane.move.up", summary: "moves the pane up"),
        KeybindingEntry(id: 48, key: "cmd+alt+shift+down", action: "pane.move.down", summary: "moves the pane down"),
        KeybindingEntry(id: 49, key: "cmd+]", action: "pane.focus_next", summary: "focuses the next pane"),
        KeybindingEntry(id: 50, key: "cmd+[", action: "pane.focus_previous", summary: "focuses the previous pane"),
        KeybindingEntry(id: 51, key: "cmd+alt+[", action: "client.navigate.back", summary: "navigates back"),
        KeybindingEntry(id: 52, key: "cmd+alt+]", action: "client.navigate.forward", summary: "navigates forward"),
        KeybindingEntry(id: 53, key: "cmd+shift+enter", action: "pane.zoom", summary: "zooms the pane"),
        KeybindingEntry(id: 54, key: "cmd+alt+enter", action: "pane.float", summary: "floats the pane"),
        KeybindingEntry(id: 55, key: "cmd+alt+shift+enter", action: "pane.minimize_all_floating", summary: "minimizes every floating window, or shows them all again"),
        KeybindingEntry(id: 56, key: "cmd+ctrl+i", action: "pane.insert_path", summary: "inserts a path"),

        // Shell line keys & scrolling
        KeybindingEntry(id: 57, key: "cmd+backspace", action: "pane.send_key", summary: "clears the input line in the shell", args: ["key": "ctrl+u"]),
        KeybindingEntry(id: 58, key: "cmd+left", action: "pane.send_key", summary: "moves to the start of the line in the shell", args: ["key": "ctrl+a"]),
        KeybindingEntry(id: 59, key: "cmd+right", action: "pane.send_key", summary: "moves to the end of the line in the shell", args: ["key": "ctrl+e"]),
        KeybindingEntry(id: 60, key: "alt+left", action: "pane.send_key", summary: "moves back one word", args: ["key": "alt+b"]),
        KeybindingEntry(id: 61, key: "alt+right", action: "pane.send_key", summary: "moves forward one word", args: ["key": "alt+f"]),
        KeybindingEntry(id: 62, key: "alt+backspace", action: "pane.send_key", summary: "deletes the previous word", args: ["key": "ctrl+w"]),
        KeybindingEntry(id: 63, key: "cmd+up", action: "client.scroll.top", summary: "scrolls to the top"),
        KeybindingEntry(id: 64, key: "cmd+down", action: "client.scroll.bottom", summary: "scrolls to the bottom"),
        KeybindingEntry(id: 65, key: "cmd+home", action: "client.scroll.top", summary: "scrolls to the top"),
        KeybindingEntry(id: 66, key: "cmd+end", action: "client.scroll.bottom", summary: "scrolls to the bottom"),
        KeybindingEntry(id: 67, key: "cmd+pageup", action: "client.scroll.page_up", summary: "scrolls up one page"),
        KeybindingEntry(id: 68, key: "cmd+pagedown", action: "client.scroll.page_down", summary: "scrolls down one page"),

        // Find (mode-scoped shift+cmd+g)
        KeybindingEntry(id: 69, key: "cmd+y", action: "client.quick_look", summary: "opens Quick Look"),
        KeybindingEntry(id: 70, key: "cmd+f", action: "client.find.open", summary: "opens find"),
        KeybindingEntry(id: 71, key: "cmd+g", action: "client.find.next", summary: "finds the next match", scope: .findOpen),
        KeybindingEntry(id: 72, key: "cmd+shift+g", action: "client.find.previous", summary: "finds the previous match while find is open", scope: .findOpen),
        KeybindingEntry(id: 73, key: "cmd+shift+g", action: "pane.go_to_directory", summary: "opens Go to Directory", scope: .findClosed),

        // Font & chrome
        KeybindingEntry(id: 74, key: "cmd+shift+=", action: "client.font.increase", summary: "increases the font size"),
        KeybindingEntry(id: 75, key: "cmd+=", action: "client.font.increase", summary: "increases the font size"),
        KeybindingEntry(id: 76, key: "cmd+-", action: "client.font.decrease", summary: "decreases the font size"),
        KeybindingEntry(id: 77, key: "cmd+0", action: "client.font.reset", summary: "resets the font size"),
        KeybindingEntry(id: 78, key: "cmd+/", action: "client.sidebar.toggle", summary: "toggles the sidebar"),
        KeybindingEntry(id: 79, key: "cmd+.", action: "client.sidebar.activity.toggle", summary: "toggles sidebar activity"),
        KeybindingEntry(id: 80, key: "cmd+alt+f", action: "client.sidebar.filter.focus", summary: "focuses the sidebar filter"),
        KeybindingEntry(id: 81, key: "cmd+shift+s", action: "client.tab_style.toggle", summary: "toggles tab style"),
        KeybindingEntry(id: 82, key: "cmd+alt+t", action: "client.toolbar.reveal", summary: "reveals the toolbar"),
        KeybindingEntry(id: 83, key: "cmd+alt+shift+t", action: "client.pane_header.reveal", summary: "reveals the pane header"),

        // Editing & clipboard
        KeybindingEntry(id: 84, key: "cmd+c", action: "client.edit.copy", summary: "copies selection"),
        KeybindingEntry(id: 85, key: "cmd+v", action: "client.edit.paste", summary: "pastes clipboard"),
        KeybindingEntry(id: 86, key: "cmd+shift+v", action: "client.edit.paste_plain", summary: "pastes plain text"),
        KeybindingEntry(id: 87, key: "cmd+a", action: "client.edit.select_all", summary: "selects all"),
        KeybindingEntry(id: 88, key: "cmd+shift+k", action: "pane.clear_scrollback", summary: "clears terminal scrollback"),
        KeybindingEntry(id: 89, key: "cmd+ctrl+k", action: "client.find.clear", summary: "clears find query", scope: .findOpen),
        KeybindingEntry(id: 90, key: "cmd+alt+k", action: "client.find.case_toggle", summary: "toggles find case sensitivity", scope: .findOpen),
        KeybindingEntry(id: 91, key: "cmd+e", action: "client.find.use_selection", summary: "uses selection for find"),
        KeybindingEntry(id: 92, key: "cmd+j", action: "client.find.jump_to_selection", summary: "jumps to find selection"),
        KeybindingEntry(id: 93, key: "escape", action: "client.find.close", summary: "closes find", scope: .findOpen),
        KeybindingEntry(id: 94, key: "enter", action: "client.find.next", summary: "jumps to next find match", scope: .findOpen),
        KeybindingEntry(id: 95, key: "shift+enter", action: "client.find.previous", summary: "jumps to previous find match", scope: .findOpen),

        // Quick Terminal & visibility
        KeybindingEntry(id: 96, key: "ctrl+shift+space", action: "client.quick_terminal.toggle", summary: "toggles Quick Terminal"),
        KeybindingEntry(id: 97, key: "cmd+shift+h", action: "client.visibility.toggle", summary: "toggles window visibility"),
        KeybindingEntry(id: 98, key: "cmd+alt+r", action: "session.rename", summary: "renames the session"),
        KeybindingEntry(id: 99, key: "cmd+shift+r", action: "pane.rename", summary: "renames the pane"),
        KeybindingEntry(id: 100, key: "cmd+shift+l", action: "client.theme.next", summary: "cycles to the next theme"),
        KeybindingEntry(id: 101, key: "cmd+alt+l", action: "client.theme.picker", summary: "opens theme picker"),
        KeybindingEntry(id: 102, key: "cmd+ctrl+s", action: "client.sidebar.pin", summary: "pins sidebar open"),
        KeybindingEntry(id: 103, key: "cmd+ctrl+c", action: "pane.copy_mode.enter", summary: "enters copy mode"),

        // Copy-mode scoped keys (isolated from shift+cmd+arrows split bindings)
        KeybindingEntry(id: 104, key: "escape", action: "pane.copy_mode.exit", summary: "exits copy mode", scope: .copyMode),
        KeybindingEntry(id: 105, key: "q", action: "pane.copy_mode.exit", summary: "exits copy mode", scope: .copyMode),
        KeybindingEntry(id: 106, key: "h", action: "pane.copy_mode.left", summary: "moves cursor left", scope: .copyMode),
        KeybindingEntry(id: 107, key: "j", action: "pane.copy_mode.down", summary: "moves cursor down", scope: .copyMode),
        KeybindingEntry(id: 108, key: "k", action: "pane.copy_mode.up", summary: "moves cursor up", scope: .copyMode),
        KeybindingEntry(id: 109, key: "l", action: "pane.copy_mode.right", summary: "moves cursor right", scope: .copyMode),
        KeybindingEntry(id: 110, key: "w", action: "pane.copy_mode.next_word", summary: "moves to next word", scope: .copyMode),
        KeybindingEntry(id: 111, key: "b", action: "pane.copy_mode.prev_word", summary: "moves to previous word", scope: .copyMode),
        KeybindingEntry(id: 112, key: "0", action: "pane.copy_mode.line_start", summary: "moves to line start", scope: .copyMode),
        KeybindingEntry(id: 113, key: "$", action: "pane.copy_mode.line_end", summary: "moves to line end", scope: .copyMode),
        KeybindingEntry(id: 114, key: "g", action: "pane.copy_mode.top", summary: "moves to top of scrollback", scope: .copyMode),
        KeybindingEntry(id: 115, key: "shift+g", action: "pane.copy_mode.bottom", summary: "moves to bottom of scrollback", scope: .copyMode),
        KeybindingEntry(id: 116, key: "v", action: "pane.copy_mode.select", summary: "toggles character selection", scope: .copyMode),
        KeybindingEntry(id: 117, key: "shift+v", action: "pane.copy_mode.select_line", summary: "toggles line selection", scope: .copyMode),
        KeybindingEntry(id: 118, key: "y", action: "pane.copy_mode.yank", summary: "copies selection and exits", scope: .copyMode),
        KeybindingEntry(id: 119, key: "enter", action: "pane.copy_mode.yank", summary: "copies selection and exits", scope: .copyMode),
        KeybindingEntry(id: 120, key: "/", action: "pane.copy_mode.search_forward", summary: "searches forward in copy mode", scope: .copyMode),
        KeybindingEntry(id: 121, key: "?", action: "pane.copy_mode.search_backward", summary: "searches backward in copy mode", scope: .copyMode),
        KeybindingEntry(id: 122, key: "n", action: "pane.copy_mode.search_next", summary: "next search match", scope: .copyMode),
        KeybindingEntry(id: 123, key: "shift+n", action: "pane.copy_mode.search_previous", summary: "previous search match", scope: .copyMode),
        KeybindingEntry(id: 124, key: "ctrl+u", action: "pane.copy_mode.half_page_up", summary: "scrolls half page up", scope: .copyMode),
        KeybindingEntry(id: 125, key: "ctrl+d", action: "pane.copy_mode.half_page_down", summary: "scrolls half page down", scope: .copyMode),
        KeybindingEntry(id: 126, key: "cmd+shift+left", action: "pane.copy_mode.select_left", summary: "extends selection left", scope: .copyMode),
        KeybindingEntry(id: 127, key: "cmd+shift+right", action: "pane.copy_mode.select_right", summary: "extends selection right", scope: .copyMode),
        KeybindingEntry(id: 128, key: "cmd+shift+up", action: "pane.copy_mode.select_up", summary: "extends selection up", scope: .copyMode),
        KeybindingEntry(id: 129, key: "cmd+shift+down", action: "pane.copy_mode.select_down", summary: "extends selection down", scope: .copyMode),

        // Pane resize & misc
        KeybindingEntry(id: 130, key: "cmd+ctrl+left", action: "pane.resize.left", summary: "resizes pane left"),
        KeybindingEntry(id: 131, key: "cmd+ctrl+right", action: "pane.resize.right", summary: "resizes pane right"),
        KeybindingEntry(id: 132, key: "cmd+ctrl+up", action: "pane.resize.up", summary: "resizes pane up"),
        KeybindingEntry(id: 133, key: "cmd+ctrl+down", action: "pane.resize.down", summary: "resizes pane down"),
    ]

    /// Supplementary copy-mode bindings introduced in Rex 1.0.2-2521 without altering the 133-row base table.
    public static let copyModeSupplementaryEntries: [KeybindingEntry] = [
        KeybindingEntry(
            id: 134,
            key: "%",
            action: "pane.copy_mode.move",
            summary: "jumps to the matching bracket",
            scope: .copyMode,
            args: ["to": "matching_bracket"]
        ),
        KeybindingEntry(
            id: 135,
            key: "shift+5",
            action: "pane.copy_mode.move",
            summary: "jumps to the matching bracket",
            scope: .copyMode,
            args: ["to": "matching_bracket"]
        ),
    ]

    public static func resolve(_ chord: KeyChord, context: KeymapContext = KeymapContext()) -> KeybindingEntry? {
        if context.copyMode, let hit = copyModeSupplementaryEntries.first(where: { $0.chord == chord }) {
            return hit
        }
        let candidates = entries.filter { $0.chord == chord }
        guard !candidates.isEmpty else { return nil }

        // Mode-specific scopes always outrank global bindings.
        if context.copyMode, let hit = candidates.first(where: { $0.scope == .copyMode }) {
            return hit
        }
        if context.findOpen, let hit = candidates.first(where: { $0.scope == .findOpen }) {
            return hit
        }
        if !context.findOpen, let hit = candidates.first(where: { $0.scope == .findClosed }) {
            return hit
        }
        if context.hasPane, let hit = candidates.first(where: { $0.scope == .hasPane }) {
            return hit
        }
        if !context.hasPane, let hit = candidates.first(where: { $0.scope == .noPane }) {
            return hit
        }
        return candidates.first(where: { $0.scope == .global })
    }
}
