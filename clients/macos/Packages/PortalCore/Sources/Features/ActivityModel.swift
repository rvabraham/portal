import Foundation

public enum ProgramStatusState: String, Codable, CaseIterable, Sendable {
    case idle
    case working
    case done
    case blocked
    case error

    public var priorityRank: Int {
        switch self {
        case .blocked: return 5
        case .error: return 4
        case .done: return 3
        case .working: return 2
        case .idle: return 1
        }
    }

    public var needsAttention: Bool {
        self == .blocked || self == .error || self == .done
    }
}

public enum BlockedKind: String, Codable, CaseIterable, Sendable {
    case permission
    case question
    case auth
}

public struct ProgramActivityReport: Identifiable, Codable, Equatable, Sendable {
    public var id: String { blockID }
    public let blockID: String
    public let sessionID: String
    public let windowID: String
    public var programName: String
    public var state: ProgramStatusState
    public var blockedKind: BlockedKind?
    public var progress: Double? // 0.0 ... 1.0
    public var message: String
    public var updatedAt: Date
    public var seen: Bool
    public var tabMuted: Bool

    public init(
        blockID: String,
        sessionID: String,
        windowID: String,
        programName: String,
        state: ProgramStatusState,
        blockedKind: BlockedKind? = nil,
        progress: Double? = nil,
        message: String = "",
        updatedAt: Date = Date(),
        seen: Bool = false,
        tabMuted: Bool = false
    ) {
        self.blockID = blockID
        self.sessionID = sessionID
        self.windowID = windowID
        self.programName = programName
        self.state = state
        self.blockedKind = blockedKind
        self.progress = progress.map { min(1.0, max(0.0, $0)) }
        self.message = message
        self.updatedAt = updatedAt
        self.seen = seen
        self.tabMuted = tabMuted
    }
}

public struct ActivityCapsule: Identifiable, Equatable, Sendable {
    public var id: String { blockID }
    public let blockID: String
    public let sessionID: String
    public let windowID: String
    public let label: String
    public let state: ProgramStatusState
    public let blockedKind: BlockedKind?
    public let progress: Double?
    public let message: String
    public let unseen: Bool
    public let muted: Bool
}

public enum ActivitySortOrder: String, Codable, Sendable {
    case bySession
    case byPriority
}

public struct InAppNotice: Identifiable, Equatable, Sendable {
    public let id: String
    public let title: String
    public let body: String
    public let state: ProgramStatusState
    public let sessionID: String?
    public let windowID: String?
    public let blockID: String?
    public let createdAt: Date

    public init(
        id: String = UUID().uuidString,
        title: String,
        body: String,
        state: ProgramStatusState = .done,
        sessionID: String? = nil,
        windowID: String? = nil,
        blockID: String? = nil,
        createdAt: Date = Date()
    ) {
        self.id = id
        self.title = title
        self.body = body
        self.state = state
        self.sessionID = sessionID
        self.windowID = windowID
        self.blockID = blockID
        self.createdAt = createdAt
    }
}

/// Manages live program activity, capsules, attention badges, unread/muted tabs,
/// Dock badge count, and notification routing policy.
public struct ActivityTracker: Sendable {
    public private(set) var reports: [String: ProgramActivityReport] = [:]
    public private(set) var mutedWindowIDs: Set<String> = []
    public private(set) var unreadWindowIDs: Set<String> = []
    public private(set) var notices: [InAppNotice] = []
    public var sortOrder: ActivitySortOrder = .byPriority
    public var includeIdleInActivity: Bool = false
    public var dockBadgeEnabled: Bool = true
    public var systemNotificationsEnabled: Bool = true

    public init() {}

    public mutating func upsert(_ report: ProgramActivityReport, appIsActive: Bool = true) -> InAppNotice? {
        var r = report
        r.tabMuted = mutedWindowIDs.contains(report.windowID)
        let previous = reports[report.blockID]
        reports[report.blockID] = r

        if r.state.needsAttention && !r.seen && !r.tabMuted {
            unreadWindowIDs.insert(r.windowID)
            let transitioned = previous?.state != r.state || previous?.message != r.message
            if transitioned {
                let kindSuffix = r.blockedKind.map { " (\($0.rawValue))" } ?? ""
                let notice = InAppNotice(
                    title: "\(r.programName) · \(r.state.rawValue)\(kindSuffix)",
                    body: r.message,
                    state: r.state,
                    sessionID: r.sessionID,
                    windowID: r.windowID,
                    blockID: r.blockID
                )
                notices.insert(notice, at: 0)
                if notices.count > 20 {
                    notices = Array(notices.prefix(20))
                }
                if !appIsActive && systemNotificationsEnabled {
                    return notice
                }
                return notice
            }
        }
        return nil
    }

    public mutating func markSeen(windowID: String) {
        unreadWindowIDs.remove(windowID)
        for (id, var r) in reports where r.windowID == windowID {
            r.seen = true
            reports[id] = r
        }
    }

    public mutating func setUnread(windowID: String, unread: Bool) {
        if unread {
            unreadWindowIDs.insert(windowID)
        } else {
            markSeen(windowID: windowID)
        }
    }

    public mutating func toggleMuted(windowID: String, explicit: Bool? = nil) -> Bool {
        let next = explicit ?? !mutedWindowIDs.contains(windowID)
        if next {
            mutedWindowIDs.insert(windowID)
        } else {
            mutedWindowIDs.remove(windowID)
        }
        for (id, var r) in reports where r.windowID == windowID {
            r.tabMuted = next
            reports[id] = r
        }
        return next
    }

    public mutating func dismissTopNotice() -> InAppNotice? {
        guard !notices.isEmpty else { return nil }
        return notices.removeFirst()
    }

    /// Number of unique non-muted tabs requiring user attention (blocked, error, or unseen done).
    public var dockBadgeCount: Int {
        guard dockBadgeEnabled else { return 0 }
        var tabs = Set<String>()
        for r in reports.values where r.state.needsAttention && !r.seen && !r.tabMuted {
            tabs.insert(r.windowID)
        }
        for wid in unreadWindowIDs where !mutedWindowIDs.contains(wid) {
            tabs.insert(wid)
        }
        return tabs.count
    }

    public func capsules() -> [ActivityCapsule] {
        let filtered = reports.values.filter { r in
            if includeIdleInActivity { return true }
            return r.state != .idle || !r.seen
        }
        let sorted = filtered.sorted { lhs, rhs in
            switch sortOrder {
            case .byPriority:
                if lhs.state.priorityRank != rhs.state.priorityRank {
                    return lhs.state.priorityRank > rhs.state.priorityRank
                }
                return lhs.updatedAt > rhs.updatedAt
            case .bySession:
                if lhs.sessionID != rhs.sessionID { return lhs.sessionID < rhs.sessionID }
                return lhs.windowID < rhs.windowID
            }
        }
        return sorted.map { r in
            ActivityCapsule(
                blockID: r.blockID,
                sessionID: r.sessionID,
                windowID: r.windowID,
                label: r.programName,
                state: r.state,
                blockedKind: r.blockedKind,
                progress: r.progress,
                message: r.message,
                unseen: !r.seen && r.state.needsAttention,
                muted: r.tabMuted
            )
        }
    }
}
