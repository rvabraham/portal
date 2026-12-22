import ClientCore
import Foundation

// MARK: - Block Icons & Badges (Rex 1.0.2-2490 BlockIconResolver parity)

public struct BlockIconConfiguration: Equatable, Sendable {
    public let systemName: String
    public let badgeLabel: String
    public let accentHex: String
    public let isCustomPlugin: Bool
    public let isTerminalShell: Bool

    public init(
        systemName: String,
        badgeLabel: String,
        accentHex: String,
        isCustomPlugin: Bool = false,
        isTerminalShell: Bool = false
    ) {
        self.systemName = systemName
        self.badgeLabel = badgeLabel
        self.accentHex = accentHex
        self.isCustomPlugin = isCustomPlugin
        self.isTerminalShell = isTerminalShell
    }
}

public enum BlockIconResolver {
    public static func resolve(creatorName: String, flavor: String) -> BlockIconConfiguration {
        let lowerCreator = creatorName.lowercased()
        let lowerFlavor = flavor.lowercased()

        if lowerFlavor == PortalProtocol.flavorTerminalShell || lowerCreator == PortalProtocol.creatorTerminal {
            return BlockIconConfiguration(
                systemName: "terminal.fill",
                badgeLabel: "Shell",
                accentHex: "#3b82f6",
                isCustomPlugin: false,
                isTerminalShell: true
            )
        }
        if lowerFlavor == PortalProtocol.flavorFSBrowser {
            return BlockIconConfiguration(
                systemName: "folder.fill",
                badgeLabel: "Files",
                accentHex: "#38bdf8",
                isCustomPlugin: false,
                isTerminalShell: false
            )
        }
        if lowerCreator == PortalProtocol.creatorFS {
            return BlockIconConfiguration(
                systemName: "externaldrive.fill",
                badgeLabel: "FS",
                accentHex: "#0ea5e9",
                isCustomPlugin: false,
                isTerminalShell: false
            )
        }
        if lowerFlavor == PortalProtocol.flavorViewerFile || lowerCreator == PortalProtocol.creatorViewer {
            return BlockIconConfiguration(
                systemName: "doc.text.magnifyingglass",
                badgeLabel: "Viewer",
                accentHex: "#a78bfa",
                isCustomPlugin: false,
                isTerminalShell: false
            )
        }
        if lowerCreator == PortalProtocol.creatorAudio {
            let isMic = lowerFlavor.contains("microphone") || lowerFlavor.contains("mic")
            return BlockIconConfiguration(
                systemName: isMic ? "mic.fill" : "speaker.wave.2.fill",
                badgeLabel: isMic ? "Mic" : "Audio",
                accentHex: "#f472b6",
                isCustomPlugin: false,
                isTerminalShell: false
            )
        }
        if lowerCreator == PortalProtocol.creatorTunnel {
            return BlockIconConfiguration(
                systemName: "arrow.left.arrow.right.circle.fill",
                badgeLabel: "Tunnel",
                accentHex: "#34d399",
                isCustomPlugin: false,
                isTerminalShell: false
            )
        }
        if lowerCreator == PortalProtocol.creatorOnboarding {
            return BlockIconConfiguration(
                systemName: "sparkles",
                badgeLabel: "Guide",
                accentHex: "#fbbf24",
                isCustomPlugin: false,
                isTerminalShell: false
            )
        }

        // Dynamic custom plugin creator
        let source = lowerFlavor.isEmpty ? lowerCreator : lowerFlavor
        let segments = source.split(separator: ".").map(String.init)
        let badge = segments.last?.capitalized ?? "Plugin"
        let icon: String
        if source.contains("deploy") || source.contains("cloud") || source.contains("vercel") {
            icon = "cloud.fill"
        } else if source.contains("db") || source.contains("sql") || source.contains("table") || source.contains("grid") {
            icon = "tablecells.fill"
        } else if source.contains("git") || source.contains("diff") {
            icon = "arrow.triangle.branch"
        } else if source.contains("chart") || source.contains("metric") || source.contains("monitor") {
            icon = "chart.xyaxis.line"
        } else if source.contains("log") || source.contains("trace") {
            icon = "list.bullet.rectangle.fill"
        } else {
            icon = "puzzlepiece.extension.fill"
        }
        return BlockIconConfiguration(
            systemName: icon,
            badgeLabel: badge,
            accentHex: "#fb923c",
            isCustomPlugin: true,
            isTerminalShell: false
        )
    }

    public static func iconForItem(kind: String, name: String, mime: String? = nil) -> String {
        if kind == "directory" || mime == "inode/directory" {
            return "folder.fill"
        }
        if kind == "link" {
            return "link"
        }
        let lowerMime = mime?.lowercased() ?? ""
        let lowerName = name.lowercased()
        if lowerMime.hasPrefix("image/") || lowerName.hasSuffix(".png") || lowerName.hasSuffix(".jpg") || lowerName.hasSuffix(".jpeg") {
            return "photo"
        }
        if lowerMime == "application/json" || lowerName.hasSuffix(".json") {
            return "curlybraces"
        }
        if lowerMime == "text/csv" || lowerName.hasSuffix(".csv") {
            return "tablecells"
        }
        if lowerMime.contains("zip") || lowerMime.contains("tar") || lowerName.hasSuffix(".tar.gz") || lowerName.hasSuffix(".zip") {
            return "doc.zipper"
        }
        if lowerName.hasSuffix(".swift") || lowerName.hasSuffix(".go") || lowerName.hasSuffix(".lua") || lowerName.hasSuffix(".ts") {
            return "chevron.left.forwardslash.chevron.right"
        }
        return "doc.text"
    }
}

// MARK: - Plugin Lifecycle & Block Tracking (Rex 1.0.2-2490 BlockTracker parity)

public enum PluginLifecycleState: Equatable, Sendable {
    case healthy
    case restarting
    case crashed(exitCode: Int?, attempt: Int, backoffSeconds: Int, message: String)
    case failed(attempts: Int, message: String)

    public var isDegraded: Bool {
        switch self {
        case .healthy: return false
        case .restarting, .crashed, .failed: return true
        }
    }

    public var statusLabel: String {
        switch self {
        case .healthy: return "Healthy"
        case .restarting: return "Restarting…"
        case .crashed(_, let attempt, let backoff, _):
            return "Crashed (attempt \(attempt), retry in \(backoff)s)"
        case .failed(let attempts, _):
            return "Failed after \(attempts) attempts"
        }
    }
}

public enum BlockRuntimeStatus: Equatable, Sendable {
    case healthy
    case unavailable(plugin: String?, reason: String?, message: String)
    case pluginCrashed(plugin: String, attempt: Int, backoffSeconds: Int, message: String)
    case pluginFailed(plugin: String, attempts: Int, message: String)

    public var isDegraded: Bool {
        switch self {
        case .healthy: return false
        case .unavailable, .pluginCrashed, .pluginFailed: return true
        }
    }

    public var pluginName: String? {
        switch self {
        case .healthy: return nil
        case .unavailable(let plugin, _, _): return plugin
        case .pluginCrashed(let plugin, _, _, _): return plugin
        case .pluginFailed(let plugin, _, _): return plugin
        }
    }

    public var message: String {
        switch self {
        case .healthy: return ""
        case .unavailable(_, _, let message): return message
        case .pluginCrashed(_, _, _, let message): return message
        case .pluginFailed(_, _, let message): return message
        }
    }
}

/// Tracks block creators, `open` claims, custom block capabilities, and plugin lifecycle states.
public struct BlockTracker: Equatable, Sendable {
    public private(set) var creatorsByName: [String: BlockCreatorInfo] = [:]
    public private(set) var pluginStates: [String: PluginLifecycleState] = [:]
    public private(set) var blockStatuses: [String: BlockRuntimeStatus] = [:]
    public private(set) var blockCreatorsByID: [String: String] = [:]
    public private(set) var blockPluginsByID: [String: String] = [:]
    public private(set) var lastCatalogUpdateRevision: UInt64 = 0

    public init() {}

    public var creators: [BlockCreatorInfo] {
        creatorsByName.values.sorted { $0.name < $1.name }
    }

    public var degradedPlugins: [(name: String, state: PluginLifecycleState)] {
        pluginStates
            .filter { $0.value.isDegraded }
            .sorted { $0.key < $1.key }
            .map { (name: $0.key, state: $0.value) }
    }

    public mutating func registerBlock(blockID: String, creatorName: String, pluginName: String? = nil) {
        blockCreatorsByID[blockID] = creatorName
        if let pluginName, !pluginName.isEmpty {
            blockPluginsByID[blockID] = pluginName
        } else if blockPluginsByID[blockID] == nil {
            blockPluginsByID[blockID] = Self.defaultPluginName(forCreator: creatorName)
        }
    }

    public mutating func applyCreatorsChanged(_ creators: [BlockCreatorInfo]) {
        var next: [String: BlockCreatorInfo] = [:]
        for creator in creators {
            next[creator.name] = creator
        }
        creatorsByName = next
        lastCatalogUpdateRevision &+= 1

        // Mark previously degraded plugins healthy if their creators are back online.
        for (blockID, creatorName) in blockCreatorsByID where next[creatorName] != nil {
            if let plugin = blockPluginsByID[blockID], pluginStates[plugin] == .restarting {
                pluginStates[plugin] = .healthy
            }
            if case .unavailable = blockStatuses[blockID] {
                blockStatuses[blockID] = .healthy
            }
        }
    }

    public mutating func applyBlockUnavailable(_ event: BlockUnavailableEvent) {
        let plugin = event.plugin ?? blockPluginsByID[event.block_id] ?? event.creator_name.flatMap(Self.defaultPluginName(forCreator:))
        if let creator = event.creator_name {
            blockCreatorsByID[event.block_id] = creator
        }
        if let plugin {
            blockPluginsByID[event.block_id] = plugin
        }
        let msg = event.message ?? event.reason ?? "Block creator is currently unavailable."
        blockStatuses[event.block_id] = .unavailable(plugin: plugin, reason: event.reason, message: msg)
    }

    public mutating func applyPluginCrashed(_ event: PluginCrashedEvent) {
        let attempt = event.attempt ?? 1
        let backoff = event.backoff_seconds ?? Self.defaultBackoffSeconds(forAttempt: attempt)
        let msg = event.message ?? event.error ?? "Plugin '\(event.plugin)' exited unexpectedly."
        pluginStates[event.plugin] = .crashed(
            exitCode: event.exit_code,
            attempt: attempt,
            backoffSeconds: backoff,
            message: msg
        )
        for (blockID, plugin) in blockPluginsByID where plugin == event.plugin {
            blockStatuses[blockID] = .pluginCrashed(
                plugin: event.plugin,
                attempt: attempt,
                backoffSeconds: backoff,
                message: msg
            )
        }
    }

    public mutating func applyPluginFailed(_ event: PluginFailedEvent) {
        let attempts = event.attempts ?? 5
        let msg = event.message ?? event.error ?? "Plugin '\(event.plugin)' failed repeatedly and stopped."
        pluginStates[event.plugin] = .failed(attempts: attempts, message: msg)
        for (blockID, plugin) in blockPluginsByID where plugin == event.plugin {
            blockStatuses[blockID] = .pluginFailed(
                plugin: event.plugin,
                attempts: attempts,
                message: msg
            )
        }
    }

    public mutating func markPluginRestarting(name: String) {
        pluginStates[name] = .restarting
    }

    public mutating func markPluginHealthy(name: String) {
        pluginStates[name] = .healthy
        for (blockID, plugin) in blockPluginsByID where plugin == name {
            blockStatuses[blockID] = .healthy
        }
    }

    public func status(for blockID: String) -> BlockRuntimeStatus {
        blockStatuses[blockID] ?? .healthy
    }

    public func flavorInfo(for flavor: String) -> BlockCreatorFlavorInfo? {
        for creator in creatorsByName.values {
            if let match = creator.flavors.first(where: { $0.flavor == flavor }) {
                return match
            }
        }
        return nil
    }

    /// Standard Rex plugin crash backoff schedule: 2, 2, 4, 8, 16 seconds.
    public static func defaultBackoffSeconds(forAttempt attempt: Int) -> Int {
        switch attempt {
        case ...1: return 2
        case 2: return 2
        case 3: return 4
        case 4: return 8
        default: return 16
        }
    }

    public static func defaultPluginName(forCreator creator: String) -> String? {
        if creator.hasPrefix("com.superlogical.") {
            return nil
        }
        return creator
    }
}

// MARK: - BlockOpenScheduler (`session.open_items` + `com.superlogical.fs.selected`)

public enum BlockOpenError: Error, Equatable, CustomStringConvertible, Sendable {
    case emptyItems
    case tooManyItems(Int)
    case invalidIndex(Int, count: Int)
    case noMatchingFlavor(mime: String)
    case refused(flavor: String, message: String)
    case cancelled(reason: String)

    public var description: String {
        switch self {
        case .emptyItems:
            return "session.open_items requires at least 1 item"
        case .tooManyItems(let count):
            return "session.open_items supports at most 4096 items (got \(count))"
        case .invalidIndex(let index, let count):
            return "session.open_items index \(index) out of range for \(count) item(s)"
        case .noMatchingFlavor(let mime):
            return "No block flavor claims media type '\(mime)'"
        case .refused(let flavor, let message):
            return "\(flavor) refused items: \(message)"
        case .cancelled(let reason):
            return "Open cancelled: \(reason)"
        }
    }
}

public protocol BlockOpenTransport: Sendable {
    func listCreators() async throws -> [BlockCreatorInfo]
    func openItems(_ request: SessionOpenItemsRequest) async throws -> SessionOpenItemsResponse
    func fsSelected(sessionID: String, blockID: String) async throws -> FSSelectedResponse
    func probeOpen(sessionID: String, flavor: String, items: [OpenItemInput], index: Int) async throws -> ViewerOpenResponse
}

public extension BlockOpenTransport {
    func probeOpen(sessionID: String, flavor: String, items: [OpenItemInput], index: Int) async throws -> ViewerOpenResponse {
        ViewerOpenResponse(declined: false)
    }
}

/// Schedules `session.open_items` calls with rev 64 `open`-claim ranking, declined fallback,
/// `refused` error surfacing, idempotency deduplication, and disconnect cancellation.
public actor BlockOpenScheduler {
    public struct RankedCandidate: Equatable, Sendable {
        public let flavor: String
        public let specificity: Int // 3 = exact, 2 = type/*, 1 = */*
        public let rankScore: Int   // 2 = default, 1 = fallback
        public let acceptsMany: Bool

        public init(flavor: String, specificity: Int, rankScore: Int, acceptsMany: Bool) {
            self.flavor = flavor
            self.specificity = specificity
            self.rankScore = rankScore
            self.acceptsMany = acceptsMany
        }
    }

    public enum Priority: Sendable {
        public enum Tier: Int, Comparable, Sendable {
            case background = 0
            case normal = 1
            case userInitiated = 2

            public static func < (lhs: Tier, rhs: Tier) -> Bool {
                lhs.rawValue < rhs.rawValue
            }
        }
    }

    public struct Request: Equatable, Sendable {
        public let requestID: String
        public let sessionOpen: SessionOpenItemsRequest

        public init(requestID: String = UUID().uuidString, sessionOpen: SessionOpenItemsRequest) {
            self.requestID = requestID
            self.sessionOpen = sessionOpen
        }
    }

    public static let maxItems = 4096

    private let transport: BlockOpenTransport
    private var idempotencyCache: [String: SessionOpenItemsResponse] = [:]
    private var cancelReason: String?

    public init(transport: BlockOpenTransport) {
        self.transport = transport
    }

    /// Ranks flavors matching `mime` per API rev 58/59 rules:
    /// Specificity always beats rank (`exact` > `type/*` > `*/*`), then `default` > `fallback`.
    public static func rankCandidates(
        forMIME mime: String,
        creators: [BlockCreatorInfo],
        explicitFlavor: String? = nil
    ) -> [RankedCandidate] {
        let normalizedMIME = mime.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()

        if let explicitFlavor, !explicitFlavor.isEmpty {
            for creator in creators {
                if let flavor = creator.flavors.first(where: { $0.flavor == explicitFlavor }),
                   let claims = flavor.open, !claims.isEmpty {
                    let acceptsMany = claims.contains(where: \.acceptsMany)
                    return [RankedCandidate(flavor: flavor.flavor, specificity: 4, rankScore: 3, acceptsMany: acceptsMany)]
                }
            }
            return []
        }

        var ranked: [RankedCandidate] = []
        for creator in creators {
            for flavor in creator.flavors {
                guard let claims = flavor.open else { continue }
                var bestSpec = 0
                var bestRank = 0
                var bestMany = false

                for claim in claims {
                    let rankScore = (claim.effectiveRank == "fallback") ? 1 : 2
                    for pattern in claim.types ?? [] {
                        let spec = matchSpecificity(mime: normalizedMIME, pattern: pattern.lowercased())
                        if spec > bestSpec || (spec == bestSpec && spec > 0 && rankScore > bestRank) {
                            bestSpec = spec
                            bestRank = rankScore
                            bestMany = claim.acceptsMany
                        }
                    }
                }

                if bestSpec > 0 {
                    ranked.append(RankedCandidate(
                        flavor: flavor.flavor,
                        specificity: bestSpec,
                        rankScore: bestRank,
                        acceptsMany: bestMany
                    ))
                }
            }
        }

        return ranked.sorted { lhs, rhs in
            if lhs.specificity != rhs.specificity { return lhs.specificity > rhs.specificity }
            if lhs.rankScore != rhs.rankScore { return lhs.rankScore > rhs.rankScore }
            return lhs.flavor < rhs.flavor
        }
    }

    private static func matchSpecificity(mime: String, pattern: String) -> Int {
        if pattern == "*/*" { return 1 }
        if pattern.hasSuffix("/*") {
            let prefix = pattern.dropLast(1) // keeps trailing '/'
            return mime.hasPrefix(prefix) ? 2 : 0
        }
        return mime == pattern ? 3 : 0
    }

    public func cancelAll(reason: String = "disconnected") {
        cancelReason = reason
    }

    public func resetCancellation() {
        cancelReason = nil
    }

    /// Calls `session.open_items`, honoring idempotency keys and validation rules.
    public func open(_ request: SessionOpenItemsRequest) async throws -> SessionOpenItemsResponse {
        if let reason = cancelReason {
            throw BlockOpenError.cancelled(reason: reason)
        }
        guard !request.items.isEmpty else {
            throw BlockOpenError.emptyItems
        }
        guard request.items.count <= Self.maxItems else {
            throw BlockOpenError.tooManyItems(request.items.count)
        }
        let idx = request.index ?? 0
        guard idx >= 0 && idx < request.items.count else {
            throw BlockOpenError.invalidIndex(idx, count: request.items.count)
        }
        if let key = request.idempotency_key, !key.isEmpty, let cached = idempotencyCache[key] {
            return cached
        }
        let response = try await transport.openItems(request)
        if let key = request.idempotency_key, !key.isEmpty {
            idempotencyCache[key] = response
        }
        return response
    }

    /// Client-side candidate probing helper matching `session.open_items` semantics:
    /// tries matching flavors in specificity-then-rank order; `declined: true` falls back
    /// to the next flavor, whereas a `refused` error stops immediately and surfaces its reason.
    public func probeAndOpen(
        sessionID: String,
        items: [OpenItemInput],
        index: Int = 0,
        mime: String,
        explicitFlavor: String? = nil,
        opener: String? = nil,
        direction: String? = nil
    ) async throws -> SessionOpenItemsResponse {
        if let reason = cancelReason {
            throw BlockOpenError.cancelled(reason: reason)
        }
        guard !items.isEmpty else { throw BlockOpenError.emptyItems }
        guard index >= 0 && index < items.count else {
            throw BlockOpenError.invalidIndex(index, count: items.count)
        }

        let creators = try await transport.listCreators()
        let candidates = Self.rankCandidates(forMIME: mime, creators: creators, explicitFlavor: explicitFlavor)
        guard !candidates.isEmpty else {
            throw BlockOpenError.noMatchingFlavor(mime: mime)
        }

        for candidate in candidates {
            if let reason = cancelReason {
                throw BlockOpenError.cancelled(reason: reason)
            }
            let probeItems = candidate.acceptsMany ? items : [items[index]]
            let probeIndex = candidate.acceptsMany ? index : 0

            do {
                let verdict = try await transport.probeOpen(
                    sessionID: sessionID,
                    flavor: candidate.flavor,
                    items: probeItems,
                    index: probeIndex
                )
                if verdict.declined == true {
                    continue
                }
                return try await open(SessionOpenItemsRequest(
                    session_id: sessionID,
                    items: probeItems,
                    index: probeIndex,
                    opener: opener,
                    with: candidate.flavor,
                    direction: direction
                ))
            } catch let rpcErr as ControlResponseError where rpcErr.code == "refused" {
                throw BlockOpenError.refused(flavor: candidate.flavor, message: rpcErr.message)
            }
        }

        throw BlockOpenError.noMatchingFlavor(mime: mime)
    }

    /// Queries `com.superlogical.fs.selected` on an `fs.browser` block and opens the selected
    /// entry via `session.open_items` (opening in `com.superlogical.viewer.file` or matching custom block).
    public func openSelectedFromFSBrowser(
        sessionID: String,
        browserBlockID: String,
        openerBlockID: String? = nil,
        hostID: String? = nil,
        direction: String? = nil
    ) async throws -> SessionOpenItemsResponse? {
        if let reason = cancelReason {
            throw BlockOpenError.cancelled(reason: reason)
        }
        let selected = try await transport.fsSelected(sessionID: sessionID, blockID: browserBlockID)
        guard let items = selected.items, !items.isEmpty else {
            return nil
        }
        let openInputs = items.map { $0.toOpenItemInput(hostID: hostID) }
        return try await open(SessionOpenItemsRequest(
            session_id: sessionID,
            items: openInputs,
            index: 0,
            opener: openerBlockID ?? browserBlockID,
            direction: direction
        ))
    }
}
