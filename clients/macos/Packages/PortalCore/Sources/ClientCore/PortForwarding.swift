import Foundation

public enum PortForwardDirection: String, Codable, CaseIterable, Sendable {
    case local   // -L: listen locally, dial remote target via com.superlogical.tunnel.dial
    case remote  // -R: listen remotely via com.superlogical.tunnel.listen, dial local client_target

    public var flag: String { self == .local ? "-L" : "-R" }
    public var flavor: String {
        self == .local ? "com.superlogical.tunnel.dial" : "com.superlogical.tunnel.listen"
    }
}

public enum PortForwardStatus: Equatable, Sendable {
    case starting
    case active(connections: Int)
    case stopped
    case error(String)

    public var isRunning: Bool {
        if case .active = self { return true }
        return false
    }
}

public struct PortForwardRule: Identifiable, Equatable, Sendable {
    public let id: String
    public let hostID: String
    public var label: String
    public var direction: PortForwardDirection
    public var bindAddress: String
    public var listenPort: Int
    public var targetHost: String
    public var targetPort: Int
    public var blockID: String?
    public var status: PortForwardStatus
    public var activeConnectionRefs: [String]

    public init(
        id: String = UUID().uuidString,
        hostID: String,
        label: String? = nil,
        direction: PortForwardDirection,
        bindAddress: String = "127.0.0.1",
        listenPort: Int,
        targetHost: String = "localhost",
        targetPort: Int,
        blockID: String? = nil,
        status: PortForwardStatus = .starting,
        activeConnectionRefs: [String] = []
    ) {
        self.id = id
        self.hostID = hostID
        self.label = label ?? "fwd \(direction.flag) \(bindAddress):\(listenPort):\(targetHost):\(targetPort)"
        self.direction = direction
        self.bindAddress = bindAddress
        self.listenPort = listenPort
        self.targetHost = targetHost
        self.targetPort = targetPort
        self.blockID = blockID
        self.status = status
        self.activeConnectionRefs = activeConnectionRefs
    }

    public var summary: String {
        "\(direction.flag) \(bindAddress):\(listenPort) → \(targetHost):\(targetPort)"
    }

    public var openBrowserURL: URL? {
        guard direction == .local || bindAddress == "127.0.0.1" || bindAddress == "localhost" else { return nil }
        return URL(string: "http://\(bindAddress):\(listenPort)")
    }

    public func tunnelOptions() -> [String: String] {
        [
            "address": bindAddress,
            "port": String(listenPort),
            "client_target": "\(targetHost):\(targetPort)",
        ]
    }
}

public struct TunnelInfoResponse: Codable, Equatable, Sendable {
    public let flavor: String
    public let address: String?
    public let client_target: String?
    public let last_owner: String?
    public let connections: Int?

    public init(flavor: String, address: String? = nil, client_target: String? = nil, last_owner: String? = nil, connections: Int? = nil) {
        self.flavor = flavor
        self.address = address
        self.client_target = client_target
        self.last_owner = last_owner
        self.connections = connections
    }
}

public struct TunnelConnectionRequestedEvent: Codable, Equatable, Sendable {
    public let ref: String
    public let peer: String
    public let client: String

    public init(ref: String, peer: String, client: String) {
        self.ref = ref
        self.peer = peer
        self.client = client
    }
}

public enum PortForwardError: Error, LocalizedError, Equatable, Sendable {
    case invalidPort(Int)
    case duplicatePort(Int)
    case invalidTarget(String)
    case notFound(String)

    public var errorDescription: String? {
        switch self {
        case .invalidPort(let p): return "Port \(p) must be between 1 and 65535."
        case .duplicatePort(let p): return "A forward is already bound to port \(p)."
        case .invalidTarget(let t): return "Target host '\(t)' cannot be empty."
        case .notFound(let id): return "Port forward '\(id)' not found."
        }
    }
}

/// Manages local (`-L`) and remote (`-R`) port forwarding rules backed by `com.superlogical.tunnel.*`.
public struct PortForwardManager: Sendable {
    public private(set) var rules: [PortForwardRule] = []

    public init(rules: [PortForwardRule] = []) {
        self.rules = rules
    }

    @discardableResult
    public mutating func add(_ rule: PortForwardRule) throws -> PortForwardRule {
        guard (1...65535).contains(rule.listenPort) else {
            throw PortForwardError.invalidPort(rule.listenPort)
        }
        guard (1...65535).contains(rule.targetPort) else {
            throw PortForwardError.invalidPort(rule.targetPort)
        }
        let target = rule.targetHost.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !target.isEmpty else {
            throw PortForwardError.invalidTarget(rule.targetHost)
        }
        if rules.contains(where: { $0.hostID == rule.hostID && $0.direction == rule.direction && $0.listenPort == rule.listenPort && $0.bindAddress == rule.bindAddress }) {
            throw PortForwardError.duplicatePort(rule.listenPort)
        }
        var stored = rule
        stored.targetHost = target
        rules.append(stored)
        return stored
    }

    public mutating func remove(id: String) throws {
        guard let idx = rules.firstIndex(where: { $0.id == id }) else {
            throw PortForwardError.notFound(id)
        }
        rules.remove(at: idx)
    }

    public mutating func applyTunnelInfo(ruleID: String, info: TunnelInfoResponse) {
        guard let idx = rules.firstIndex(where: { $0.id == ruleID }) else { return }
        rules[idx].status = .active(connections: info.connections ?? rules[idx].activeConnectionRefs.count)
    }

    public mutating func recordConnectionRequested(ruleID: String, event: TunnelConnectionRequestedEvent) {
        guard let idx = rules.firstIndex(where: { $0.id == ruleID }) else { return }
        if !rules[idx].activeConnectionRefs.contains(event.ref) {
            rules[idx].activeConnectionRefs.append(event.ref)
        }
        rules[idx].status = .active(connections: rules[idx].activeConnectionRefs.count)
    }

    public mutating func recordConnectionClosed(ruleID: String, ref: String) {
        guard let idx = rules.firstIndex(where: { $0.id == ruleID }) else { return }
        rules[idx].activeConnectionRefs.removeAll { $0 == ref }
        rules[idx].status = .active(connections: rules[idx].activeConnectionRefs.count)
    }

    public func rules(for hostID: String) -> [PortForwardRule] {
        rules.filter { $0.hostID == hostID }
    }
}
