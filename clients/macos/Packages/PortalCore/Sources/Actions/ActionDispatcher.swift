import Foundation

public struct ActionResult: Equatable, Sendable {
    public let handled: Bool
    public let message: String
    public let data: [String: String]

    public init(handled: Bool, message: String = "", data: [String: String] = [:]) {
        self.handled = handled
        self.message = message
        self.data = data
    }

    public static let ok = ActionResult(handled: true)
    public static func ok(_ message: String, data: [String: String] = [:]) -> ActionResult {
        ActionResult(handled: true, message: message, data: data)
    }
    public static func rejected(_ reason: String) -> ActionResult {
        ActionResult(handled: false, message: reason)
    }
}

public enum ActionSource: String, Codable, Sendable {
    case keyboard
    case menu
    case palette
    case urlScheme
    case appleScript
    case appIntent
    case remoteCLI // `portal do <name>`
}

public struct PaletteMatch: Identifiable, Equatable, Sendable {
    public var id: String { action.id }
    public let action: ActionDefinition
    public let score: Int
    public let isRecent: Bool

    public init(action: ActionDefinition, score: Int, isRecent: Bool) {
        self.action = action
        self.score = score
        self.isRecent = isRecent
    }
}

/// Fuzzy search and recents tracker for the Command Palette (`cmd+shift+p`).
public struct CommandPaletteEngine: Sendable {
    public private(set) var recentActionIDs: [String] = []
    public let maxRecents: Int

    public init(recentActionIDs: [String] = [], maxRecents: Int = 12) {
        self.recentActionIDs = Array(recentActionIDs.prefix(maxRecents))
        self.maxRecents = maxRecents
    }

    public mutating func recordExecution(_ actionID: String) {
        recentActionIDs.removeAll { $0 == actionID }
        recentActionIDs.insert(actionID, at: 0)
        if recentActionIDs.count > maxRecents {
            recentActionIDs = Array(recentActionIDs.prefix(maxRecents))
        }
    }

    public func search(_ query: String, catalog: [ActionDefinition] = ActionCatalog.all, limit: Int = 60) -> [PaletteMatch] {
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let recentRank: [String: Int] = Dictionary(uniqueKeysWithValues: recentActionIDs.enumerated().map { ($0.element, maxRecents - $0.offset) })

        if q.isEmpty {
            return catalog.map { action in
                let rec = recentRank[action.id] ?? 0
                return PaletteMatch(action: action, score: rec * 100 + (action.isSetting ? 0 : 10), isRecent: rec > 0)
            }
            .sorted { lhs, rhs in
                if lhs.score != rhs.score { return lhs.score > rhs.score }
                return lhs.action.title < rhs.action.title
            }
            .prefix(limit)
            .map { $0 }
        }

        let matches = catalog.compactMap { action -> PaletteMatch? in
            let titleScore = Self.fuzzyScore(query: q, candidate: action.title.lowercased()) * 3
            let idScore = Self.fuzzyScore(query: q, candidate: action.id.lowercased()) * 2
            let groupScore = Self.fuzzyScore(query: q, candidate: action.group.lowercased())
            let kwScore = action.keywords.map { Self.fuzzyScore(query: q, candidate: $0.lowercased()) }.max() ?? 0
            let best = max(titleScore, idScore, kwScore, groupScore)
            guard best > 0 else { return nil }
            let rec = recentRank[action.id] ?? 0
            return PaletteMatch(action: action, score: best + rec * 12, isRecent: rec > 0)
        }

        return matches.sorted { lhs, rhs in
            if lhs.score != rhs.score { return lhs.score > rhs.score }
            return lhs.action.title < rhs.action.title
        }
        .prefix(limit)
        .map { $0 }
    }

    /// Deterministic subsequence + prefix + boundary fuzzy scoring.
    public static func fuzzyScore(query: String, candidate: String) -> Int {
        guard !query.isEmpty, !candidate.isEmpty else { return 0 }
        if candidate == query { return 1000 }
        if candidate.hasPrefix(query) { return 700 + max(0, 60 - candidate.count) }
        if let range = candidate.range(of: query) {
            let offset = candidate.distance(from: candidate.startIndex, to: range.lowerBound)
            return 450 + max(0, 50 - offset)
        }
        // Subsequence match
        var score = 0
        var qi = query.startIndex
        var prevMatchIdx: String.Index?
        var ci = candidate.startIndex
        while qi < query.endIndex && ci < candidate.endIndex {
            if candidate[ci] == query[qi] {
                score += 18
                if let prev = prevMatchIdx, candidate.index(after: prev) == ci {
                    score += 22 // consecutive bonus
                }
                if ci == candidate.startIndex {
                    score += 30
                } else {
                    let prevChar = candidate[candidate.index(before: ci)]
                    if prevChar == " " || prevChar == "." || prevChar == "_" || prevChar == "-" {
                        score += 25 // word boundary bonus
                    }
                }
                prevMatchIdx = ci
                qi = query.index(after: qi)
            }
            ci = candidate.index(after: ci)
        }
        return qi == query.endIndex ? score : 0
    }
}

/// Central dispatcher routing keyboard, menu, palette, URL scheme, AppleScript,
/// App Intents, and `portal do` invocations through one validated action surface.
@MainActor
public final class ActionDispatcher {
    public typealias Handler = @MainActor (String, [String: String], ActionSource) -> ActionResult

    public var remoteControlEnabled: Bool = true
    public var palette = CommandPaletteEngine()
    public private(set) var executionLog: [(id: String, source: ActionSource, args: [String: String])] = []
    private var handlers: [String: Handler] = [:]
    private var fallbackHandler: Handler?

    public init() {}

    public func register(_ actionID: String, handler: @escaping Handler) {
        handlers[actionID] = handler
    }

    public func registerPrefix(_ prefix: String, handler: @escaping Handler) {
        let existing = fallbackHandler
        fallbackHandler = { id, args, source in
            if id.hasPrefix(prefix) {
                return handler(id, args, source)
            }
            if let existing {
                return existing(id, args, source)
            }
            return .rejected("No handler for action: \(id)")
        }
    }

    public func setFallback(_ handler: @escaping Handler) {
        let existing = fallbackHandler
        fallbackHandler = { id, args, source in
            let r = handler(id, args, source)
            if r.handled { return r }
            return existing?(id, args, source) ?? r
        }
    }

    @discardableResult
    public func dispatch(
        _ actionID: String,
        args: [String: String] = [:],
        source: ActionSource = .palette
    ) -> ActionResult {
        if source == .remoteCLI && !remoteControlEnabled {
            return .rejected("Remote control is disabled in Settings › General › Client Info.")
        }

        // Resolve keymap shorthand aliases to canonical catalog actions before validation.
        let resolved = Self.resolveAlias(actionID, args: args)
        let targetID = resolved.id
        let targetArgs = resolved.args

        // Validate against either the 238 client actions or the 33 block actions.
        let isKnownClientAction = ActionCatalog.byID[targetID] != nil
        let isKnownBlockAction = BlockActionCatalog.byID[targetID] != nil
        guard isKnownClientAction || isKnownBlockAction else {
            return .rejected("Unknown action: \(actionID)")
        }

        executionLog.append((id: targetID, source: source, args: targetArgs))
        if executionLog.count > 200 {
            executionLog.removeFirst(executionLog.count - 200)
        }
        palette.recordExecution(targetID)

        if let handler = handlers[targetID] {
            return handler(targetID, targetArgs, source)
        }
        if let fallbackHandler {
            return fallbackHandler(targetID, targetArgs, source)
        }
        return .rejected("Unhandled action: \(targetID)")
    }

    /// Maps keyboard-table shorthand IDs onto canonical catalog action IDs and arguments.
    public static func resolveAlias(_ id: String, args: [String: String]) -> (id: String, args: [String: String]) {
        var out = args
        switch id {
        case "session.new_on_host": return ("session.new.on_host", out)
        case "session.tab.new": return ("client.tab.new", out)
        case "session.tab.close": return ("client.tab.close", out)
        case "session.tab.duplicate": return ("client.tab.duplicate", out)
        case "session.tab.previous": return ("client.tab.previous", out)
        case "session.tab.next": return ("client.tab.next", out)
        case "client.navigation.back": return ("client.navigate.back", out)
        case "client.navigation.forward": return ("client.navigate.forward", out)
        case "client.tab.reopen": return ("session.undo_close", out)
        case "client.edit.copy": return ("pane.copy", out)
        case "client.edit.paste", "client.edit.paste_plain": return ("pane.paste", out)
        case "client.edit.select_all": return ("pane.select_all", out)
        case "client.sidebar.pin": return ("client.sidebar.toggle", out)
        case "client.theme.next", "client.theme.picker": return ("client.theme.change", out)
        case "pane.clear_scrollback": return ("com.superlogical.terminal.clear", out)
        case "client.find.close":
            out["close"] = "true"
            return ("client.find.open", out)
        case "client.find.clear":
            out["clear"] = "true"
            return ("client.find.open", out)
        case "client.find.case_toggle":
            out["toggle_case"] = "true"
            return ("client.find.open", out)
        case "client.find.use_selection":
            out["use_selection"] = "true"
            return ("client.find.open", out)
        case "client.find.jump_to_selection":
            return ("client.find.next", out)
        case "pane.resize.left":
            out["direction"] = "left"
            return ("pane.resize", out)
        case "pane.resize.right":
            out["direction"] = "right"
            return ("pane.resize", out)
        case "pane.resize.up":
            out["direction"] = "up"
            return ("pane.resize", out)
        case "pane.resize.down":
            out["direction"] = "down"
            return ("pane.resize", out)
        case "pane.copy_mode.left":
            out["to"] = "left"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.right":
            out["to"] = "right"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.up":
            out["to"] = "up"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.down":
            out["to"] = "down"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.next_word":
            out["to"] = "word_forward"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.prev_word":
            out["to"] = "word_backward"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.line_start":
            out["to"] = "line_start"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.line_end":
            out["to"] = "line_end"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.top":
            out["to"] = "history_top"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.bottom":
            out["to"] = "history_bottom"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.half_page_up":
            out["to"] = "half_page_up"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.half_page_down":
            out["to"] = "half_page_down"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.select_left":
            out["to"] = "left"; out["select"] = "true"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.select_right":
            out["to"] = "right"; out["select"] = "true"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.select_up":
            out["to"] = "up"; out["select"] = "true"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.select_down":
            out["to"] = "down"; out["select"] = "true"; return ("pane.copy_mode.move", out)
        case "pane.copy_mode.select_line":
            out["mode"] = "line"; return ("pane.copy_mode.select", out)
        case "pane.copy_mode.search_forward":
            out["direction"] = "forward"; return ("pane.copy_mode.search", out)
        case "pane.copy_mode.search_backward":
            out["direction"] = "backward"; return ("pane.copy_mode.search", out)
        case "pane.copy_mode.search_next":
            out["direction"] = "same"; return ("pane.copy_mode.search_again", out)
        case "pane.copy_mode.search_previous":
            out["direction"] = "opposite"; return ("pane.copy_mode.search_again", out)
        default:
            return (id, out)
        }
    }

    public func hasHandler(for actionID: String) -> Bool {
        handlers[actionID] != nil || fallbackHandler != nil
    }

    /// Parses `portal do <action> [key=value ...]` into an action invocation.
    @discardableResult
    public func dispatchCLI(arguments: [String]) -> ActionResult {
        guard let actionID = arguments.first, !actionID.isEmpty else {
            return .rejected("Missing action ID.")
        }
        var args: [String: String] = [:]
        for item in arguments.dropFirst() {
            let parts = item.split(separator: "=", maxSplits: 1)
            guard parts.count == 2 else { continue }
            args[String(parts[0])] = String(parts[1])
        }
        return dispatch(actionID, args: args, source: .remoteCLI)
    }
}
