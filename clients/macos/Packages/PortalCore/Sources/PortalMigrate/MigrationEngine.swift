import Foundation
import Keymap

public enum MigrationSource: String, CaseIterable, Codable, Sendable {
    case tmux
    case iterm2
    case ghostty
    case wezterm
    case kitty
    case alacritty
    case herdr
    case zellij
}

public enum CmdKPolicy: String, Codable, Sendable {
    case picker // keep cmd+k -> session.switch
    case clear  // cmd+k -> com.superlogical.terminal.clear, session.switch -> pickerKey
}

public struct MigrationBinding: Equatable, Sendable {
    public let source: MigrationSource
    public let location: String
    public let originalLine: String
    public let key: String
    public let action: String
    public let args: [String: String]

    public func toLuaLine() -> String {
        if args.isEmpty {
            return "rex.bind(\"\(key)\", \"\(action)\")"
        }
        let formattedArgs = args.keys.sorted().map { k -> String in
            let v = args[k] ?? ""
            if v == "true" || v == "false" || Double(v) != nil {
                return "\(k) = \(v)"
            }
            return "\(k) = \"\(v)\""
        }.joined(separator: ", ")
        return "rex.bind(\"\(key)\", \"\(action)\", { \(formattedArgs) })"
    }
}

public struct MigrationSkippedItem: Equatable, Sendable {
    public let source: MigrationSource
    public let location: String
    public let originalLine: String
    public let reason: String
}

public struct MigrationConflict: Equatable, Sendable {
    public let key: String
    public let winner: MigrationBinding
    public let loser: MigrationBinding
}

public struct MigrationDefaultReplacement: Equatable, Sendable {
    public let key: String
    public let previousAction: String
    public let newBinding: MigrationBinding
}

public struct MigrationResult: Equatable, Sendable {
    public let migrated: [MigrationBinding]
    public let replacedDefaults: [MigrationDefaultReplacement]
    public let conflicts: [MigrationConflict]
    public let skipped: [MigrationSkippedItem]
    public let modes: [String]
    public let luaOutput: String
}

public struct MigrationInput: Sendable {
    public let source: MigrationSource
    public let fileName: String
    public let content: String

    public init(source: MigrationSource, fileName: String, content: String) {
        self.source = source
        self.fileName = fileName
        self.content = content
    }
}

/// Clean-room migration engine converting tmux, iTerm2, Ghostty, WezTerm, Kitty, Alacritty, Herdr, and Zellij configs
/// into validated `init.lua` (`rex.bind(...)`) while enforcing the macOS reserved-key blacklist.
public enum MigrationEngine {
    public static func migrate(
        inputs: [MigrationInput],
        cmdKPolicy: CmdKPolicy = .picker,
        pickerKey: String = "cmd+alt+k",
        preferenceOrder: [MigrationSource] = [.ghostty, .iterm2, .kitty, .wezterm, .alacritty, .zellij, .herdr, .tmux]
    ) -> MigrationResult {
        var candidates: [MigrationBinding] = []
        var skipped: [MigrationSkippedItem] = []
        var modes: Set<String> = []

        for input in inputs {
            let parsed: (bindings: [MigrationBinding], skipped: [MigrationSkippedItem], modes: Set<String>)
            switch input.source {
            case .tmux:
                parsed = parseTmux(input.content, fileName: input.fileName)
            case .ghostty:
                parsed = parseGhostty(input.content, fileName: input.fileName)
            case .iterm2:
                parsed = parseITerm2(input.content, fileName: input.fileName)
            case .kitty:
                parsed = parseKitty(input.content, fileName: input.fileName)
            case .wezterm:
                parsed = parseWezTerm(input.content, fileName: input.fileName)
            case .alacritty:
                parsed = parseAlacritty(input.content, fileName: input.fileName)
            case .herdr:
                parsed = parseHerdr(input.content, fileName: input.fileName)
            case .zellij:
                parsed = parseZellij(input.content, fileName: input.fileName)
            }
            candidates.append(contentsOf: parsed.bindings)
            skipped.append(contentsOf: parsed.skipped)
            modes.formUnion(parsed.modes)
        }

        // Apply reserved-key blacklist BEFORE conflict resolution or emission.
        var allowed: [MigrationBinding] = []
        for b in candidates {
            if ReservedKeyBlacklist.isReserved(b.key) {
                skipped.append(MigrationSkippedItem(
                    source: b.source,
                    location: b.location,
                    originalLine: b.originalLine,
                    reason: "macOS uses this key itself"
                ))
            } else {
                allowed.append(b)
            }
        }

        // Resolve conflicts by preference order (earlier wins).
        let rank: [MigrationSource: Int] = Dictionary(uniqueKeysWithValues: preferenceOrder.enumerated().map { ($0.element, $0.offset) })
        var winners: [String: MigrationBinding] = [:]
        var conflicts: [MigrationConflict] = []
        for b in allowed {
            if let existing = winners[b.key] {
                let existingRank = rank[existing.source] ?? Int.max
                let newRank = rank[b.source] ?? Int.max
                if newRank < existingRank {
                    conflicts.append(MigrationConflict(key: b.key, winner: b, loser: existing))
                    winners[b.key] = b
                } else {
                    conflicts.append(MigrationConflict(key: b.key, winner: existing, loser: b))
                }
            } else {
                winners[b.key] = b
            }
        }

        // Apply cmd+k policy
        if cmdKPolicy == .clear {
            winners["cmd+k"] = MigrationBinding(
                source: .ghostty,
                location: "policy",
                originalLine: "cmd+k policy: clear",
                key: "cmd+k",
                action: "com.superlogical.terminal.clear",
                args: [:]
            )
            let normalizedPicker = ReservedKeyBlacklist.normalizeChord(pickerKey)
            if !ReservedKeyBlacklist.isReserved(normalizedPicker) {
                winners[normalizedPicker] = MigrationBinding(
                    source: .ghostty,
                    location: "policy",
                    originalLine: "cmd+k picker remap",
                    key: normalizedPicker,
                    action: "session.switch",
                    args: [:]
                )
            }
        }

        // Detect default replacements (and omit no-op lines identical to defaults)
        var defaultByKey: [String: String] = [:]
        for entry in DefaultKeymap.entries where entry.scope == .global || entry.scope == .hasPane {
            if defaultByKey[entry.chord.description] == nil {
                defaultByKey[entry.chord.description] = entry.action
            }
        }

        let ordered = winners.values.sorted { $0.key < $1.key }
        var replaced: [MigrationDefaultReplacement] = []
        for b in ordered {
            if let defAction = defaultByKey[b.key], defAction != b.action {
                replaced.append(MigrationDefaultReplacement(key: b.key, previousAction: defAction, newBinding: b))
            }
        }

        // Generate clean init.lua
        var lua: [String] = [
            "-- Generated by PortalMigrate",
            "-- Reserved macOS shortcuts excluded automatically.",
            "",
        ]
        for mode in modes.sorted() {
            lua.append("rex.mode(\"\(mode)\", { exclusive = true })")
            lua.append("rex.bind(\"\(mode)/escape\", \"client.mode.exit\")")
        }
        if !modes.isEmpty { lua.append("") }

        var bySource: [MigrationSource: [MigrationBinding]] = [:]
        for b in ordered {
            bySource[b.source, default: []].append(b)
        }
        for src in MigrationSource.allCases {
            guard let list = bySource[src], !list.isEmpty else { continue }
            lua.append("-- \(src.rawValue)")
            for b in list {
                lua.append(b.toLuaLine())
            }
            lua.append("")
        }

        return MigrationResult(
            migrated: ordered,
            replacedDefaults: replaced,
            conflicts: conflicts,
            skipped: skipped,
            modes: modes.sorted(),
            luaOutput: lua.joined(separator: "\n")
        )
    }

    // MARK: - tmux

    private static func parseTmux(_ content: String, fileName: String) -> ([MigrationBinding], [MigrationSkippedItem], Set<String>) {
        var prefix = "ctrl+b"
        var bindings: [MigrationBinding] = []
        var skipped: [MigrationSkippedItem] = []
        let modes: Set<String> = []

        for (idx, rawLine) in content.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline).enumerated() {
            let line = rawLine.trimmingCharacters(in: .whitespaces)
            let loc = "\(fileName):\(idx + 1)"
            if line.isEmpty || line.hasPrefix("#") { continue }

            if line.hasPrefix("set -g prefix ") || line.hasPrefix("set-option -g prefix ") {
                let pfx = line.split(separator: " ").last.map(String.init) ?? "C-b"
                prefix = normalizeTmuxKey(pfx)
                continue
            }

            if line.hasPrefix("bind-key ") || line.hasPrefix("bind ") {
                let tokens = line.split(separator: " ").map(String.init)
                guard tokens.count >= 3 else { continue }
                var pos = 1
                var noPrefix = false
                while pos < tokens.count && tokens[pos].hasPrefix("-") {
                    if tokens[pos] == "-n" { noPrefix = true }
                    if tokens[pos] == "-T" { pos += 1 }
                    pos += 1
                }
                guard pos + 1 < tokens.count else { continue }
                let rawKey = tokens[pos]
                let cmd = tokens[(pos + 1)...].joined(separator: " ")
                let normKey = normalizeTmuxKey(rawKey)
                let finalKey = noPrefix ? normKey : "\(prefix)>\(normKey)"

                if let mapped = mapTmuxCommand(cmd) {
                    bindings.append(MigrationBinding(
                        source: .tmux, location: loc, originalLine: line,
                        key: finalKey, action: mapped.action, args: mapped.args
                    ))
                } else {
                    skipped.append(MigrationSkippedItem(
                        source: .tmux, location: loc, originalLine: line,
                        reason: "No direct Portal action counterpart for tmux command '\(cmd)'."
                    ))
                }
                continue
            }

            if line.hasPrefix("set ") || line.hasPrefix("set-option ") || line.hasPrefix("setw ") {
                skipped.append(MigrationSkippedItem(
                    source: .tmux, location: loc, originalLine: line,
                    reason: "tmux status/UI option has no Portal init.lua binding counterpart."
                ))
            }
        }
        return (bindings, skipped, modes)
    }

    private static func normalizeTmuxKey(_ raw: String) -> String {
        var s = raw
        var mods: [String] = []
        if s.hasPrefix("C-") { mods.append("ctrl"); s = String(s.dropFirst(2)) }
        if s.hasPrefix("M-") { mods.append("alt"); s = String(s.dropFirst(2)) }
        if s.count == 1, let ch = s.first {
            switch ch {
            case "%": return (mods + ["shift", "5"]).joined(separator: "+")
            case "\"": return (mods + ["shift", "'"]).joined(separator: "+")
            case "|": return (mods + ["shift", "\\"]).joined(separator: "+")
            case "A"..."Z": return (mods + ["shift", ch.lowercased()]).joined(separator: "+")
            default: return (mods + [String(ch)]).joined(separator: "+")
            }
        }
        return (mods + [s.lowercased()]).joined(separator: "+")
    }

    private static func mapTmuxCommand(_ cmd: String) -> (action: String, args: [String: String])? {
        let lower = cmd.lowercased()
        if lower.hasPrefix("split-window -h") { return ("pane.split", ["direction": "right"]) }
        if lower.hasPrefix("split-window -v") || lower == "split-window" { return ("pane.split", ["direction": "down"]) }
        if lower.hasPrefix("new-window") { return ("client.tab.new", [:]) }
        if lower.hasPrefix("next-window") { return ("client.tab.next", [:]) }
        if lower.hasPrefix("previous-window") { return ("client.tab.previous", [:]) }
        if lower.hasPrefix("kill-pane") { return ("pane.close", [:]) }
        if lower.hasPrefix("resize-pane -z") { return ("pane.zoom", [:]) }
        if lower.hasPrefix("select-pane -l") { return ("pane.focus", ["direction": "left"]) }
        if lower.hasPrefix("select-pane -r") { return ("pane.focus", ["direction": "right"]) }
        if lower.hasPrefix("select-pane -u") { return ("pane.focus", ["direction": "up"]) }
        if lower.hasPrefix("select-pane -d") { return ("pane.focus", ["direction": "down"]) }
        if lower.hasPrefix("source-file") { return ("client.config.reload", [:]) }
        return nil
    }

    // MARK: - Ghostty

    private static func parseGhostty(_ content: String, fileName: String) -> ([MigrationBinding], [MigrationSkippedItem], Set<String>) {
        var bindings: [MigrationBinding] = []
        var skipped: [MigrationSkippedItem] = []
        for (idx, rawLine) in content.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline).enumerated() {
            let line = rawLine.trimmingCharacters(in: .whitespaces)
            let loc = "\(fileName):\(idx + 1)"
            if line.isEmpty || line.hasPrefix("#") { continue }
            guard let eq = line.firstIndex(of: "=") else { continue }
            let k = line[..<eq].trimmingCharacters(in: .whitespaces).lowercased()
            let v = line[line.index(after: eq)...].trimmingCharacters(in: .whitespaces)

            if k == "keybind" {
                if v.lowercased() == "clear" { continue }
                let parts = v.split(separator: "=", maxSplits: 1)
                guard parts.count == 2 else { continue }
                let key = ReservedKeyBlacklist.normalizeChord(String(parts[0]))
                let act = String(parts[1]).trimmingCharacters(in: .whitespaces)
                if let mapped = mapGhosttyAction(act) {
                    bindings.append(MigrationBinding(
                        source: .ghostty, location: loc, originalLine: line,
                        key: key, action: mapped.action, args: mapped.args
                    ))
                } else {
                    skipped.append(MigrationSkippedItem(
                        source: .ghostty, location: loc, originalLine: line,
                        reason: "Ghostty action '\(act)' has no direct Portal counterpart."
                    ))
                }
            } else {
                skipped.append(MigrationSkippedItem(
                    source: .ghostty, location: loc, originalLine: line,
                    reason: "Theme, font, color, or window settings are configured in Portal Settings rather than init.lua."
                ))
            }
        }
        return (bindings, skipped, [])
    }

    private static func mapGhosttyAction(_ raw: String) -> (action: String, args: [String: String])? {
        let lower = raw.lowercased()
        switch lower {
        case "new_tab": return ("client.tab.new", [:])
        case "close_surface": return ("pane.close", [:])
        case "new_window": return ("client.window.new", [:])
        case "next_tab": return ("client.tab.next", [:])
        case "previous_tab": return ("client.tab.previous", [:])
        case "new_split:right": return ("pane.split", ["direction": "right"])
        case "new_split:left": return ("pane.split", ["direction": "left"])
        case "new_split:down": return ("pane.split", ["direction": "down"])
        case "new_split:up": return ("pane.split", ["direction": "up"])
        case "goto_split:left": return ("pane.focus", ["direction": "left"])
        case "goto_split:right": return ("pane.focus", ["direction": "right"])
        case "goto_split:top", "goto_split:up": return ("pane.focus", ["direction": "up"])
        case "goto_split:bottom", "goto_split:down": return ("pane.focus", ["direction": "down"])
        case "toggle_split_zoom": return ("pane.zoom", [:])
        case "toggle_fullscreen": return ("client.window.fullscreen.toggle", [:])
        case "increase_font_size": return ("client.font.increase", [:])
        case "decrease_font_size": return ("client.font.decrease", [:])
        case "reset_font_size": return ("client.font.reset", [:])
        case "reload_config": return ("client.config.reload", [:])
        case "clear_screen": return ("com.superlogical.terminal.clear", [:])
        default:
            if lower.hasPrefix("goto_tab:"), let n = Int(lower.dropFirst("goto_tab:".count)) {
                return ("client.tab.goto", ["index": String(n)])
            }
            return nil
        }
    }

    // MARK: - iTerm2 (JSON plist representation)

    private static func parseITerm2(_ content: String, fileName: String) -> ([MigrationBinding], [MigrationSkippedItem], Set<String>) {
        guard let data = content.data(using: .utf8),
              let json = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return ([], [MigrationSkippedItem(source: .iterm2, location: fileName, originalLine: "<plist>", reason: "Expected iTerm2 JSON plist export with GlobalKeyMap.")], [])
        }
        var bindings: [MigrationBinding] = []
        var skipped: [MigrationSkippedItem] = []

        let keyMap = (json["GlobalKeyMap"] as? [String: [String: Any]]) ?? [:]
        for (spec, entry) in keyMap.sorted(by: { $0.key < $1.key }) {
            guard let actionCode = entry["Action"] as? Int else { continue }
            guard let key = decodeITermKey(spec) else { continue }
            let orig = "\(spec) -> Action \(actionCode)"
            if let mapped = mapITermAction(actionCode) {
                bindings.append(MigrationBinding(
                    source: .iterm2, location: "\(fileName):GlobalKeyMap", originalLine: orig,
                    key: key, action: mapped.action, args: mapped.args
                ))
            } else {
                skipped.append(MigrationSkippedItem(
                    source: .iterm2, location: "\(fileName):GlobalKeyMap", originalLine: orig,
                    reason: "iTerm2 action code \(actionCode) has no direct Portal counterpart."
                ))
            }
        }
        return (bindings, skipped, [])
    }

    private static func decodeITermKey(_ spec: String) -> String? {
        let parts = spec.split(separator: "-")
        guard parts.count == 2,
              let code = UInt32(parts[0].replacingOccurrences(of: "0x", with: ""), radix: 16),
              let flags = UInt32(parts[1].replacingOccurrences(of: "0x", with: ""), radix: 16) else {
            return nil
        }
        var mods: [String] = []
        if flags & 0x100000 != 0 { mods.append("cmd") }
        if flags & 0x20000 != 0 { mods.append("shift") }
        if flags & 0x80000 != 0 { mods.append("alt") }
        if flags & 0x40000 != 0 { mods.append("ctrl") }
        let keyName: String
        switch code {
        case 0xf700: keyName = "up"
        case 0xf701: keyName = "down"
        case 0xf702: keyName = "left"
        case 0xf703: keyName = "right"
        case 0x7d: keyName = "]"
        case 0x7b: keyName = "["
        default:
            if let scalar = UnicodeScalar(code) { keyName = String(scalar).lowercased() }
            else { return nil }
        }
        return (mods + [keyName]).joined(separator: "+")
    }

    private static func mapITermAction(_ code: Int) -> (action: String, args: [String: String])? {
        switch code {
        case 0, 30: return ("pane.focus_next", [:])
        case 1: return ("client.tab.next", [:])
        case 2, 31: return ("pane.focus_previous", [:])
        case 3: return ("client.tab.previous", [:])
        case 18: return ("pane.focus", ["direction": "left"])
        case 19: return ("pane.focus", ["direction": "right"])
        case 20: return ("pane.focus", ["direction": "up"])
        case 21: return ("pane.focus", ["direction": "down"])
        case 23: return ("client.window.fullscreen.toggle", [:])
        case 26: return ("client.window.new", [:])
        case 27: return ("client.tab.new", [:])
        case 28: return ("pane.split", ["direction": "down"])
        case 29: return ("pane.split", ["direction": "right"])
        case 33: return ("client.tab.move", ["direction": "backward"])
        case 34: return ("client.tab.move", ["direction": "forward"])
        case 36: return ("client.find.open", [:])
        default: return nil
        }
    }

    // MARK: - Kitty

    private static func parseKitty(_ content: String, fileName: String) -> ([MigrationBinding], [MigrationSkippedItem], Set<String>) {
        var kittyMod = "ctrl+shift"
        var bindings: [MigrationBinding] = []
        var skipped: [MigrationSkippedItem] = []

        for (idx, rawLine) in content.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline).enumerated() {
            let line = rawLine.trimmingCharacters(in: .whitespaces)
            let loc = "\(fileName):\(idx + 1)"
            if line.isEmpty || line.hasPrefix("#") { continue }
            if line.hasPrefix("kitty_mod ") {
                kittyMod = line.dropFirst("kitty_mod ".count).trimmingCharacters(in: .whitespaces).lowercased()
                continue
            }
            if line.hasPrefix("map ") {
                let tokens = line.split(separator: " ", maxSplits: 2).map(String.init)
                guard tokens.count >= 3 else { continue }
                let rawKey = tokens[1].replacingOccurrences(of: "kitty_mod", with: kittyMod)
                let key = ReservedKeyBlacklist.normalizeChord(rawKey)
                let action = tokens[2]
                if let mapped = mapKittyAction(action) {
                    bindings.append(MigrationBinding(
                        source: .kitty, location: loc, originalLine: line,
                        key: key, action: mapped.action, args: mapped.args
                    ))
                } else {
                    skipped.append(MigrationSkippedItem(
                        source: .kitty, location: loc, originalLine: line,
                        reason: "Kitty action '\(action)' has no direct Portal counterpart."
                    ))
                }
            }
        }
        return (bindings, skipped, [])
    }

    private static func mapKittyAction(_ raw: String) -> (action: String, args: [String: String])? {
        let lower = raw.lowercased()
        switch lower {
        case "new_tab": return ("client.tab.new", [:])
        case "close_tab": return ("client.tab.close", [:])
        case "next_tab": return ("client.tab.next", [:])
        case "previous_tab": return ("client.tab.previous", [:])
        case "new_window": return ("pane.split.auto", [:])
        case "close_window": return ("pane.close", [:])
        case "next_window": return ("pane.focus_next", [:])
        case "previous_window": return ("pane.focus_previous", [:])
        case "toggle_layout stack": return ("pane.zoom", [:])
        case "new_os_window": return ("client.window.new", [:])
        case "close_os_window": return ("client.window.close", [:])
        case "toggle_fullscreen": return ("client.window.fullscreen.toggle", [:])
        case "load_config_file": return ("client.config.reload", [:])
        case "scroll_page_up": return ("client.scroll.page_up", [:])
        case "scroll_page_down": return ("client.scroll.page_down", [:])
        case "scroll_home": return ("client.scroll.top", [:])
        case "scroll_end": return ("client.scroll.bottom", [:])
        default:
            if lower.hasPrefix("goto_tab "), let n = Int(lower.dropFirst("goto_tab ".count)) {
                return ("client.tab.goto", ["index": String(n)])
            }
            if lower.hasPrefix("neighboring_window ") {
                let d = String(lower.dropFirst("neighboring_window ".count)).trimmingCharacters(in: .whitespaces)
                return ("pane.focus", ["direction": d])
            }
            return nil
        }
    }

    // MARK: - WezTerm

    private static func parseWezTerm(_ content: String, fileName: String) -> ([MigrationBinding], [MigrationSkippedItem], Set<String>) {
        var bindings: [MigrationBinding] = []
        var skipped: [MigrationSkippedItem] = []

        // Parse simple `{ key = '...', mods = '...', action = act.Foo... }` entries.
        let pattern = #"\{\s*key\s*=\s*['"]([^'"]+)['"]\s*,\s*mods\s*=\s*['"]([^'"]+)['"]\s*,\s*action\s*=\s*([^}]+)\}"#
        guard let regex = try? NSRegularExpression(pattern: pattern) else { return ([], [], []) }
        let ns = content as NSString
        for match in regex.matches(in: content, range: NSRange(location: 0, length: ns.length)) {
            let k = ns.substring(with: match.range(at: 1))
            let mods = ns.substring(with: match.range(at: 2))
                .lowercased()
                .replacingOccurrences(of: "|", with: "+")
                .replacingOccurrences(of: "super", with: "cmd")
                .replacingOccurrences(of: "opt", with: "alt")
            let act = ns.substring(with: match.range(at: 3)).trimmingCharacters(in: .whitespaces)
            let fullKey = ReservedKeyBlacklist.normalizeChord("\(mods)+\(k)")
            let orig = ns.substring(with: match.range)
            if let mapped = mapWezTermAction(act) {
                bindings.append(MigrationBinding(
                    source: .wezterm, location: fileName, originalLine: orig,
                    key: fullKey, action: mapped.action, args: mapped.args
                ))
            } else {
                skipped.append(MigrationSkippedItem(
                    source: .wezterm, location: fileName, originalLine: orig,
                    reason: "WezTerm action '\(act)' has no direct Portal counterpart."
                ))
            }
        }
        return (bindings, skipped, [])
    }

    private static func mapWezTermAction(_ raw: String) -> (action: String, args: [String: String])? {
        let lower = raw.lowercased()
        if lower.contains("spawntab") { return ("client.tab.new", [:]) }
        if lower.contains("closecurrenttab") { return ("client.tab.close", [:]) }
        if lower.contains("activatetabrelative(1)") { return ("client.tab.next", [:]) }
        if lower.contains("activatetabrelative(-1)") { return ("client.tab.previous", [:]) }
        if lower.contains("splithorizontal") { return ("pane.split", ["direction": "right"]) }
        if lower.contains("splitvertical") { return ("pane.split", ["direction": "down"]) }
        if lower.contains("togglepanezoomstate") { return ("pane.zoom", [:]) }
        if lower.contains("closecurrentpane") { return ("pane.close", [:]) }
        if lower.contains("spawnwindow") { return ("client.window.new", [:]) }
        if lower.contains("togglefullscreen") { return ("client.window.fullscreen.toggle", [:]) }
        if lower.contains("increasefontsize") { return ("client.font.increase", [:]) }
        if lower.contains("decreasefontsize") { return ("client.font.decrease", [:]) }
        if lower.contains("resetfontsize") { return ("client.font.reset", [:]) }
        if lower.contains("reloadconfiguration") { return ("client.config.reload", [:]) }
        if lower.contains("activatecommandpalette") { return ("client.palette.toggle", [:]) }
        if lower.contains("search(") { return ("client.find.open", [:]) }
        return nil
    }

    // MARK: - Alacritty (TOML)

    private static func parseAlacritty(_ content: String, fileName: String) -> ([MigrationBinding], [MigrationSkippedItem], Set<String>) {
        var bindings: [MigrationBinding] = []
        var skipped: [MigrationSkippedItem] = []
        // Match TOML inline table entries: { key = "N", mods = "Command", action = "SpawnNewInstance" }
        let inlinePattern = #"\{[^}]*\bkey\s*=\s*"([^"]+)"[^}]*\}"#
        if let regex = try? NSRegularExpression(pattern: inlinePattern) {
            let ns = content as NSString
            let matches = regex.matches(in: content, range: NSRange(location: 0, length: ns.length))
            for match in matches {
                let snippet = ns.substring(with: match.range)
                let keyVal = firstCapture(#"key\s*=\s*"([^"]+)""#, in: snippet) ?? ""
                let modsVal = firstCapture(#"mods\s*=\s*"([^"]+)""#, in: snippet) ?? ""
                let actionVal = firstCapture(#"action\s*=\s*"([^"]+)""#, in: snippet) ?? ""
                guard !keyVal.isEmpty, !actionVal.isEmpty else { continue }
                let chord = normalizeAlacrittyChord(key: keyVal, mods: modsVal)
                if let mapped = mapAlacrittyAction(actionVal) {
                    bindings.append(MigrationBinding(
                        source: .alacritty, location: fileName, originalLine: snippet,
                        key: chord, action: mapped.action, args: mapped.args
                    ))
                } else {
                    skipped.append(MigrationSkippedItem(
                        source: .alacritty, location: fileName, originalLine: snippet,
                        reason: "Alacritty action '\(actionVal)' has no direct Portal counterpart."
                    ))
                }
            }
        }
        // Also match [[keyboard.bindings]] stanza blocks.
        let blocks = content.components(separatedBy: "[[keyboard.bindings]]").dropFirst()
        for (idx, rawBlock) in blocks.enumerated() {
            let stanza = rawBlock.components(separatedBy: "\n[").first ?? rawBlock
            let keyVal = firstCapture(#"key\s*=\s*"([^"]+)""#, in: stanza) ?? ""
            let modsVal = firstCapture(#"mods\s*=\s*"([^"]+)""#, in: stanza) ?? ""
            let actionVal = firstCapture(#"action\s*=\s*"([^"]+)""#, in: stanza) ?? ""
            guard !keyVal.isEmpty, !actionVal.isEmpty else { continue }
            let chord = normalizeAlacrittyChord(key: keyVal, mods: modsVal)
            let loc = "\(fileName):binding[\(idx + 1)]"
            if let mapped = mapAlacrittyAction(actionVal) {
                bindings.append(MigrationBinding(
                    source: .alacritty, location: loc, originalLine: "key=\(keyVal) mods=\(modsVal) action=\(actionVal)",
                    key: chord, action: mapped.action, args: mapped.args
                ))
            } else {
                skipped.append(MigrationSkippedItem(
                    source: .alacritty, location: loc, originalLine: "key=\(keyVal) mods=\(modsVal) action=\(actionVal)",
                    reason: "Alacritty action '\(actionVal)' has no direct Portal counterpart."
                ))
            }
        }
        return (bindings, skipped, [])
    }

    private static func normalizeAlacrittyChord(key: String, mods: String) -> String {
        let modTokens = mods
            .split(separator: "|")
            .map { $0.trimmingCharacters(in: .whitespaces).lowercased() }
            .map { token -> String in
                switch token {
                case "command", "super": return "cmd"
                case "control": return "ctrl"
                case "option", "alt": return "alt"
                case "shift": return "shift"
                default: return token
                }
            }
        let k = key.lowercased()
        return ReservedKeyBlacklist.normalizeChord((modTokens + [k]).joined(separator: "+"))
    }

    private static func mapAlacrittyAction(_ raw: String) -> (action: String, args: [String: String])? {
        switch raw.lowercased() {
        case "spawnnewwindow", "spawnnewinstance", "createnewtab", "newtab": return ("client.tab.new", [:])
        case "quit", "close": return ("client.tab.close", [:])
        case "copy": return ("pane.copy", [:])
        case "paste": return ("pane.paste", [:])
        case "increasefontsize": return ("client.font.increase", [:])
        case "decreasefontsize": return ("client.font.decrease", [:])
        case "resetfontsize": return ("client.font.reset", [:])
        case "togglefullscreen": return ("client.window.fullscreen.toggle", [:])
        case "searchforward", "searchbackward": return ("client.find.open", [:])
        case "clearhistory": return ("com.superlogical.terminal.clear", [:])
        case "togglevimode": return ("pane.copy_mode.enter", [:])
        case "selectnexttab": return ("client.tab.next", [:])
        case "selectprevioustab": return ("client.tab.previous", [:])
        default: return nil
        }
    }

    // MARK: - Herdr (TOML / INI keybindings)

    private static func parseHerdr(_ content: String, fileName: String) -> ([MigrationBinding], [MigrationSkippedItem], Set<String>) {
        var bindings: [MigrationBinding] = []
        var skipped: [MigrationSkippedItem] = []
        for (lineIdx, rawLine) in content.components(separatedBy: .newlines).enumerated() {
            let trimmed = rawLine.trimmingCharacters(in: .whitespaces)
            if trimmed.isEmpty || trimmed.hasPrefix("#") || trimmed.hasPrefix("[") { continue }
            let parts = trimmed.split(separator: "=", maxSplits: 1)
            guard parts.count == 2 else { continue }
            let rawKey = parts[0].trimmingCharacters(in: .whitespaces).trimmingCharacters(in: CharacterSet(charactersIn: "\"'"))
            let rawAct = parts[1].trimmingCharacters(in: .whitespaces).trimmingCharacters(in: CharacterSet(charactersIn: "\"'"))
            let chord = ReservedKeyBlacklist.normalizeChord(rawKey)
            let loc = "\(fileName):\(lineIdx + 1)"
            if let mapped = mapHerdrAction(rawAct) {
                bindings.append(MigrationBinding(
                    source: .herdr, location: loc, originalLine: trimmed,
                    key: chord, action: mapped.action, args: mapped.args
                ))
            } else if rawKey.contains("+") || rawKey.lowercased().hasPrefix("ctrl") || rawKey.lowercased().hasPrefix("cmd") {
                skipped.append(MigrationSkippedItem(
                    source: .herdr, location: loc, originalLine: trimmed,
                    reason: "Herdr action '\(rawAct)' has no direct Portal counterpart."
                ))
            }
        }
        return (bindings, skipped, [])
    }

    private static func mapHerdrAction(_ raw: String) -> (action: String, args: [String: String])? {
        switch raw.lowercased() {
        case "new_tab", "tab.new", "client.tab.new": return ("client.tab.new", [:])
        case "close_tab", "tab.close", "client.tab.close": return ("client.tab.close", [:])
        case "next_tab", "tab.next", "client.tab.next": return ("client.tab.next", [:])
        case "prev_tab", "previous_tab", "tab.previous", "client.tab.previous": return ("client.tab.previous", [:])
        case "split_right", "split_horizontal", "pane.split.right": return ("pane.split", ["direction": "right"])
        case "split_down", "split_vertical", "pane.split.down": return ("pane.split", ["direction": "down"])
        case "close_pane", "pane.close": return ("pane.close", [:])
        case "zoom_pane", "pane.zoom": return ("pane.zoom", [:])
        case "new_session", "session.new": return ("session.new", [:])
        case "switch_session", "session.switch": return ("session.switch", [:])
        case "command_palette", "palette": return ("client.palette.toggle", [:])
        case "toggle_sidebar", "sidebar": return ("client.sidebar.toggle", [:])
        default: return nil
        }
    }

    // MARK: - Zellij (KDL)

    private static func parseZellij(_ content: String, fileName: String) -> ([MigrationBinding], [MigrationSkippedItem], Set<String>) {
        var bindings: [MigrationBinding] = []
        var skipped: [MigrationSkippedItem] = []
        var modes: Set<String> = []
        let bindPattern = #"bind\s+"([^"]+)"\s*\{([^}]*)\}"#
        guard let regex = try? NSRegularExpression(pattern: bindPattern) else {
            return ([], [], [])
        }
        let ns = content as NSString
        for match in regex.matches(in: content, range: NSRange(location: 0, length: ns.length)) {
            let orig = ns.substring(with: match.range)
            let rawKey = ns.substring(with: match.range(at: 1))
                .lowercased()
                .replacingOccurrences(of: " ", with: "+")
            let body = ns.substring(with: match.range(at: 2)).trimmingCharacters(in: .whitespacesAndNewlines)
            let chord = ReservedKeyBlacklist.normalizeChord(rawKey)
            if let mapped = mapZellijAction(body, modes: &modes) {
                bindings.append(MigrationBinding(
                    source: .zellij, location: fileName, originalLine: orig,
                    key: chord, action: mapped.action, args: mapped.args
                ))
            } else {
                skipped.append(MigrationSkippedItem(
                    source: .zellij, location: fileName, originalLine: orig,
                    reason: "Zellij action '\(body)' has no direct Portal counterpart."
                ))
            }
        }
        return (bindings, skipped, modes)
    }

    private static func mapZellijAction(_ raw: String, modes: inout Set<String>) -> (action: String, args: [String: String])? {
        let lower = raw.lowercased()
        if lower.contains("newtab") { return ("client.tab.new", [:]) }
        if lower.contains("closetab") { return ("client.tab.close", [:]) }
        if lower.contains("gotonexttab") { return ("client.tab.next", [:]) }
        if lower.contains("gotoprevioustab") { return ("client.tab.previous", [:]) }
        if lower.contains("newpane \"right\"") { return ("pane.split", ["direction": "right"]) }
        if lower.contains("newpane \"down\"") || lower.contains("newpane;") || lower.hasPrefix("newpane") {
            return ("pane.split", ["direction": "down"])
        }
        if lower.contains("closefocus") { return ("pane.close", [:]) }
        if lower.contains("togglefocusfullscreen") { return ("pane.zoom", [:]) }
        if lower.contains("togglefloatingpanes") { return ("pane.float", [:]) }
        if lower.contains("movefocus \"left\"") { return ("pane.focus.left", [:]) }
        if lower.contains("movefocus \"right\"") { return ("pane.focus.right", [:]) }
        if lower.contains("movefocus \"up\"") { return ("pane.focus.up", [:]) }
        if lower.contains("movefocus \"down\"") { return ("pane.focus.down", [:]) }
        if lower.contains("editscrollback") { return ("pane.copy_mode.enter", [:]) }
        if lower.contains("switchtomode") {
            if let modeName = firstCapture(#"switchtomode\s+"([^"]+)""#, in: lower) {
                modes.insert(modeName)
                return ("client.mode.enter", ["name": modeName])
            }
        }
        return nil
    }

    private static func firstCapture(_ pattern: String, in text: String) -> String? {
        guard let regex = try? NSRegularExpression(pattern: pattern, options: [.caseInsensitive]) else { return nil }
        let ns = text as NSString
        guard let match = regex.firstMatch(in: text, range: NSRange(location: 0, length: ns.length)),
              match.numberOfRanges > 1 else { return nil }
        return ns.substring(with: match.range(at: 1))
    }
}
