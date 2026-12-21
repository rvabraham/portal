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

        // Validate against either the 238 client actions or the 30 block actions.
        let isKnownClientAction = ActionCatalog.byID[actionID] != nil
        let isKnownBlockAction = BlockActionCatalog.byID[actionID] != nil
        guard isKnownClientAction || isKnownBlockAction else {
            return .rejected("Unknown action: \(actionID)")
        }

        executionLog.append((id: actionID, source: source, args: args))
        if executionLog.count > 200 {
            executionLog.removeFirst(executionLog.count - 200)
        }
        palette.recordExecution(actionID)

        if let handler = handlers[actionID] {
            return handler(actionID, args, source)
        }
        if let fallbackHandler {
            return fallbackHandler(actionID, args, source)
        }
        return .ok("Action \(actionID) recorded.")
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
