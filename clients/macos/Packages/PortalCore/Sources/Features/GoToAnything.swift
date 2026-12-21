import Actions
import Foundation

public enum GoToItemKind: String, Codable, CaseIterable, Sendable {
    case session
    case window
    case pane
    case host
    case activity
    case action
}

public struct GoToItem: Identifiable, Equatable, Sendable {
    public let id: String
    public let kind: GoToItemKind
    public let title: String
    public let subtitle: String
    public let hostID: String?
    public let sessionID: String?
    public let windowID: String?
    public let blockID: String?
    public let actionID: String?

    public init(
        id: String,
        kind: GoToItemKind,
        title: String,
        subtitle: String = "",
        hostID: String? = nil,
        sessionID: String? = nil,
        windowID: String? = nil,
        blockID: String? = nil,
        actionID: String? = nil
    ) {
        self.id = id
        self.kind = kind
        self.title = title
        self.subtitle = subtitle
        self.hostID = hostID
        self.sessionID = sessionID
        self.windowID = windowID
        self.blockID = blockID
        self.actionID = actionID
    }
}

/// Unified fuzzy Go to Anything (`cmd+p`) switcher across sessions, windows, panes, hosts, activity, and recent actions.
public enum GoToAnythingEngine {
    public static func filter(query: String, items: [GoToItem], limit: Int = 40) -> [GoToItem] {
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !q.isEmpty else {
            return Array(items.prefix(limit))
        }
        return items.compactMap { item -> (GoToItem, Int)? in
            let titleScore = CommandPaletteEngine.fuzzyScore(query: q, candidate: item.title.lowercased()) * 3
            let subScore = CommandPaletteEngine.fuzzyScore(query: q, candidate: item.subtitle.lowercased())
            let kindScore = CommandPaletteEngine.fuzzyScore(query: q, candidate: item.kind.rawValue)
            let best = max(titleScore, subScore, kindScore)
            guard best > 0 else { return nil }
            return (item, best)
        }
        .sorted { $0.1 == $1.1 ? $0.0.title < $1.0.title : $0.1 > $1.1 }
        .prefix(limit)
        .map(\.0)
    }
}
