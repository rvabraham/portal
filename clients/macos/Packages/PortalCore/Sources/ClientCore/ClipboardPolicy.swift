import Foundation

public enum ClipboardReadPolicy: String, CaseIterable, Codable, Sendable {
    case ask
    case allow
    case deny
}

public enum ClipboardReadDecision: Equatable, Sendable {
    case allowed(String)
    case denied
    case requiresApproval(requestID: String, blockID: String)
}

public struct PendingClipboardRequest: Identifiable, Equatable, Sendable {
    public let id: String
    public let blockID: String
    public let requestedAt: Date

    public init(id: String = UUID().uuidString, blockID: String, requestedAt: Date = Date()) {
        self.id = id
        self.blockID = blockID
        self.requestedAt = requestedAt
    }
}

/// Manages OSC 52 clipboard read/write policy and short-lived copy retention.
public struct ClipboardPolicyController: Sendable {
    public var readPolicy: ClipboardReadPolicy
    public var retentionSeconds: TimeInterval
    public private(set) var pendingRequests: [PendingClipboardRequest] = []
    private var lastCopied: (id: String, text: String, timestamp: Date)?

    public init(readPolicy: ClipboardReadPolicy = .ask, retentionSeconds: TimeInterval = 60) {
        self.readPolicy = readPolicy
        self.retentionSeconds = retentionSeconds
    }

    public mutating func recordOSC52Write(_ text: String, id: String = UUID().uuidString, now: Date = Date()) {
        lastCopied = (id: id, text: text, timestamp: now)
    }

    public func retainedText(now: Date = Date()) -> String? {
        guard let item = lastCopied, now.timeIntervalSince(item.timestamp) <= retentionSeconds else {
            return nil
        }
        return item.text
    }

    public mutating func requestRead(blockID: String, systemClipboardText: String, now: Date = Date()) -> ClipboardReadDecision {
        switch readPolicy {
        case .allow:
            return .allowed(systemClipboardText)
        case .deny:
            return .denied
        case .ask:
            let req = PendingClipboardRequest(blockID: blockID, requestedAt: now)
            pendingRequests.append(req)
            return .requiresApproval(requestID: req.id, blockID: blockID)
        }
    }

    public mutating func resolve(requestID: String, allow: Bool, systemClipboardText: String) -> ClipboardReadDecision? {
        guard let idx = pendingRequests.firstIndex(where: { $0.id == requestID }) else { return nil }
        pendingRequests.remove(at: idx)
        return allow ? .allowed(systemClipboardText) : .denied
    }
}
