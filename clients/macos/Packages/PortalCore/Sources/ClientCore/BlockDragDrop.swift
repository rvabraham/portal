import Foundation

// MARK: - Direct Data Route Finding (Rex 1.0.2-2490 protocol parity)

public struct DirectDataRoute: Equatable, Sendable {
    public let hostID: String
    public let scheme: String
    public let address: String
    public let isDirect: Bool

    public init(hostID: String, scheme: String, address: String, isDirect: Bool) {
        self.hostID = hostID
        self.scheme = scheme
        self.address = address
        self.isDirect = isDirect
    }
}

/// Discovers direct transport routes for `rex.data.bytes.v1` bulk transfers.
public protocol DirectDataRouteFinder: Sendable {
    func findDirectRoute(for hostID: String, dataRef: String) async -> DirectDataRoute?
}

public struct DefaultDirectDataRouteFinder: DirectDataRouteFinder {
    private let routesByHost: [String: DirectDataRoute]

    public init(routesByHost: [String: DirectDataRoute] = [:]) {
        self.routesByHost = routesByHost
    }

    public func findDirectRoute(for hostID: String, dataRef: String) async -> DirectDataRoute? {
        guard !dataRef.isEmpty else { return nil }
        return routesByHost[hostID]
    }
}

// MARK: - Network Plugin Dialer (Rex 1.0.2-2490 protocol parity)

public struct NetworkPluginDialRequest: Equatable, Sendable {
    public let scheme: String
    public let target: String
    public let hostID: String?

    public init(scheme: String, target: String, hostID: String? = nil) {
        self.scheme = scheme
        self.target = target
        self.hostID = hostID
    }
}

public struct NetworkPluginConnection: Equatable, Sendable {
    public let pluginName: String
    public let scheme: String
    public let target: String
    public let peerIdentity: String?

    public init(pluginName: String, scheme: String, target: String, peerIdentity: String? = nil) {
        self.pluginName = pluginName
        self.scheme = scheme
        self.target = target
        self.peerIdentity = peerIdentity
    }
}

public enum NetworkPluginDialError: Error, Equatable, CustomStringConvertible, Sendable {
    case unsupportedScheme(String)
    case pluginUnavailable(String)
    case dialFailed(String)

    public var description: String {
        switch self {
        case .unsupportedScheme(let scheme):
            return "Unsupported network plugin scheme: \(scheme)"
        case .pluginUnavailable(let name):
            return "Network plugin unavailable: \(name)"
        case .dialFailed(let msg):
            return "Network plugin dial failed: \(msg)"
        }
    }
}

/// Dials custom `rex-net-<scheme>` transport plugin endpoints (e.g. `tailscale`, `pair`).
public protocol NetworkPluginDialer: Sendable {
    func supportedSchemes() -> Set<String>
    func dial(_ request: NetworkPluginDialRequest) async throws -> NetworkPluginConnection
}

public struct DefaultNetworkPluginDialer: NetworkPluginDialer {
    private let plugins: [String: String]

    public init(plugins: [String: String] = [
        "tailscale": "portal-net-tailscale",
        "pair": "portal-net-pair",
    ]) {
        self.plugins = plugins
    }

    public func supportedSchemes() -> Set<String> {
        Set(plugins.keys)
    }

    public func dial(_ request: NetworkPluginDialRequest) async throws -> NetworkPluginConnection {
        let normalized = request.scheme.lowercased()
        guard let pluginName = plugins[normalized] else {
            throw NetworkPluginDialError.unsupportedScheme(request.scheme)
        }
        guard !request.target.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            throw NetworkPluginDialError.dialFailed("empty target")
        }
        return NetworkPluginConnection(
            pluginName: pluginName,
            scheme: normalized,
            target: request.target,
            peerIdentity: request.hostID
        )
    }
}

// MARK: - Tar File Reader (Rex 1.0.2-2490 protocol parity)

public struct TarEntry: Equatable, Sendable {
    public enum Kind: String, Equatable, Sendable {
        case file
        case directory
        case symlink
        case other
    }

    public let path: String
    public let kind: Kind
    public let size: Int
    public let data: Data

    public init(path: String, kind: Kind, size: Int, data: Data) {
        self.path = path
        self.kind = kind
        self.size = size
        self.data = data
    }
}

public enum TarFileReaderError: Error, Equatable, CustomStringConvertible, Sendable {
    case truncatedHeader
    case truncatedPayload(entry: String, expected: Int, actual: Int)
    case invalidSizeField(entry: String)
    case unsafePath(String)

    public var description: String {
        switch self {
        case .truncatedHeader:
            return "Tar archive ended with a truncated header block"
        case .truncatedPayload(let entry, let expected, let actual):
            return "Tar entry '\(entry)' truncated (expected \(expected) bytes, got \(actual))"
        case .invalidSizeField(let entry):
            return "Tar entry '\(entry)' has invalid octal size field"
        case .unsafePath(let path):
            return "Tar entry path rejected as unsafe: \(path)"
        }
    }
}

/// Reads POSIX ustar tar streams produced by `com.superlogical.fs.download_begin`.
public protocol TarFileReader: Sendable {
    func readEntries(from archive: Data) throws -> [TarEntry]
}

public struct USTARTarFileReader: TarFileReader {
    private static let blockSize = 512

    public init() {}

    public func readEntries(from archive: Data) throws -> [TarEntry] {
        var entries: [TarEntry] = []
        var offset = archive.startIndex

        while offset < archive.endIndex {
            let remaining = archive.distance(from: offset, to: archive.endIndex)
            if remaining < Self.blockSize {
                throw TarFileReaderError.truncatedHeader
            }

            let headerEnd = archive.index(offset, offsetBy: Self.blockSize)
            let header = archive[offset..<headerEnd]

            // Two consecutive zero blocks mark end-of-archive (single zero block also stops cleanly).
            if header.allSatisfy({ $0 == 0 }) {
                break
            }

            let name = Self.readCString(header, start: 0, length: 100)
            let prefix = Self.readCString(header, start: 345, length: 155)
            let fullPath = prefix.isEmpty ? name : "\(prefix)/\(name)"

            if Self.isUnsafePath(fullPath) {
                throw TarFileReaderError.unsafePath(fullPath)
            }

            let sizeText = Self.readCString(header, start: 124, length: 12)
                .trimmingCharacters(in: .whitespacesAndNewlines)
            guard let size = sizeText.isEmpty ? 0 : Int(sizeText, radix: 8), size >= 0 else {
                throw TarFileReaderError.invalidSizeField(entry: fullPath)
            }

            let typeByte = header[header.index(header.startIndex, offsetBy: 156)]
            let kind: TarEntry.Kind
            switch typeByte {
            case 0, UInt8(ascii: "0"): kind = .file
            case UInt8(ascii: "5"): kind = .directory
            case UInt8(ascii: "2"): kind = .symlink
            default: kind = .other
            }

            let dataStart = headerEnd
            let available = archive.distance(from: dataStart, to: archive.endIndex)
            if available < size {
                throw TarFileReaderError.truncatedPayload(entry: fullPath, expected: size, actual: available)
            }

            let dataEnd = archive.index(dataStart, offsetBy: size)
            let payload = Data(archive[dataStart..<dataEnd])

            entries.append(TarEntry(path: fullPath, kind: kind, size: size, data: payload))

            let paddedSize = ((size + Self.blockSize - 1) / Self.blockSize) * Self.blockSize
            let nextOffset = archive.distance(from: dataStart, to: archive.endIndex) >= paddedSize
                ? archive.index(dataStart, offsetBy: paddedSize)
                : archive.endIndex
            offset = nextOffset
        }

        return entries
    }

    private static func readCString(_ slice: Data.SubSequence, start: Int, length: Int) -> String {
        let lo = slice.index(slice.startIndex, offsetBy: start)
        let hi = slice.index(lo, offsetBy: length)
        let bytes = slice[lo..<hi].prefix { $0 != 0 }
        return String(decoding: bytes, as: UTF8.self)
    }

    private static func isUnsafePath(_ path: String) -> Bool {
        if path.hasPrefix("/") { return true }
        let parts = path.split(separator: "/")
        return parts.contains("..")
    }
}

// MARK: - BlockDrag & BlockDrop (Rex 1.0.2-2490 cross-block drag-and-drop)

public enum BlockDrag {
    public struct Cell: Equatable, Sendable {
        public let x: Int
        public let y: Int

        public init(x: Int, y: Int) {
            self.x = x
            self.y = y
        }

        public var wireCell: DropCell { DropCell(x: x, y: y) }
    }

    public struct Query: Equatable, Sendable {
        public let sessionID: String
        public let sourceBlockID: String
        public let sourceHostID: String?
        public let at: Cell

        public init(sessionID: String, sourceBlockID: String, sourceHostID: String?, at: Cell) {
            self.sessionID = sessionID
            self.sourceBlockID = sourceBlockID
            self.sourceHostID = sourceHostID
            self.at = at
        }
    }

    public struct Item: Equatable, Sendable {
        public let kind: String
        public let name: String?
        public let mime: String?
        public let size: Int64?
        public let path: String?
        public let inlineData: Data?
        public let sourceRef: String?

        public init(
            kind: String,
            name: String? = nil,
            mime: String? = nil,
            size: Int64? = nil,
            path: String? = nil,
            inlineData: Data? = nil,
            sourceRef: String? = nil
        ) {
            self.kind = kind
            self.name = name
            self.mime = mime
            self.size = size
            self.path = path
            self.inlineData = inlineData
            self.sourceRef = sourceRef
        }

        public init(from wire: DragDropItem) {
            self.kind = wire.kind
            self.name = wire.name
            self.mime = wire.mime
            self.size = wire.size
            self.path = wire.path
            self.inlineData = wire.data.flatMap { Data(base64Encoded: $0) }
            self.sourceRef = wire.ref
        }
    }

    public struct Content: Equatable, Sendable {
        public let items: [Item]
        public let sourceHostID: String?

        public init(items: [Item], sourceHostID: String?) {
            self.items = items
            self.sourceHostID = sourceHostID
        }
    }

    public struct Refusal: Error, Equatable, CustomStringConvertible, Sendable {
        public let message: String

        public init(message: String) {
            self.message = message
        }

        public var description: String { message }
    }

    public struct Source: Equatable, Sendable {
        public let sessionID: String
        public let blockID: String
        public let hostID: String?

        public init(sessionID: String, blockID: String, hostID: String?) {
            self.sessionID = sessionID
            self.blockID = blockID
            self.hostID = hostID
        }
    }
}

public enum BlockDropError: Error, Equatable, CustomStringConvertible, Sendable {
    case inlineDataLimitExceeded(totalBytes: Int, limitBytes: Int)
    case invalidSendItemIndex(index: Int, count: Int)
    case missingSourceRef(itemIndex: Int)
    case refused(String)

    public var description: String {
        switch self {
        case .inlineDataLimitExceeded(let total, let limit):
            return "Inline drag-and-drop data (\(total) bytes) exceeds the \(limit)-byte limit"
        case .invalidSendItemIndex(let index, let count):
            return "Target drop requested invalid item index \(index) for \(count) item(s)"
        case .missingSourceRef(let index):
            return "Target requested content stream for item \(index), but source provided no data ref"
        case .refused(let reason):
            return "Drop refused: \(reason)"
        }
    }
}

public struct BlockDrop: Sendable {
    /// Maximum combined inline base64-decoded payload size across all items in one drop (64 KiB).
    public static let maxInlineBytes = 64 * 1024

    public struct Target: Equatable, Sendable {
        public let sessionID: String
        public let blockID: String
        public let hostID: String?
        public let at: DropCell?

        public init(sessionID: String, blockID: String, hostID: String?, at: DropCell? = nil) {
            self.sessionID = sessionID
            self.blockID = blockID
            self.hostID = hostID
            self.at = at
        }
    }

    public let target: Target
    public let items: [DragDropItem]

    public init(target: Target, items: [DragDropItem]) {
        self.target = target
        self.items = items
    }

    /// Prepares wire items for a target block's `drop` method, enforcing rev 64 security invariants:
    /// - Include `path` ONLY when source and target share a non-empty `host_id`.
    /// - NEVER forward source `ref` to the target block.
    /// - Enforce the 64 KiB total inline payload limit across all items.
    public static func prepareItems(
        from sourceItems: [BlockDrag.Item],
        sourceHostID: String?,
        targetHostID: String?
    ) throws -> [DragDropItem] {
        let sameHost = {
            guard let src = sourceHostID, let dst = targetHostID, !src.isEmpty, !dst.isEmpty else {
                return false
            }
            return src == dst
        }()

        var totalInlineBytes = 0
        var prepared: [DragDropItem] = []
        prepared.reserveCapacity(sourceItems.count)

        for item in sourceItems {
            let encodedData: String?
            if let raw = item.inlineData {
                totalInlineBytes += raw.count
                if totalInlineBytes > maxInlineBytes {
                    throw BlockDropError.inlineDataLimitExceeded(
                        totalBytes: totalInlineBytes,
                        limitBytes: maxInlineBytes
                    )
                }
                encodedData = raw.base64EncodedString()
            } else {
                encodedData = nil
            }

            prepared.append(DragDropItem(
                kind: item.kind,
                name: item.name,
                mime: item.mime,
                size: item.size,
                path: sameHost ? item.path : nil,
                data: encodedData,
                ref: nil
            ))
        }

        return prepared
    }
}

// MARK: - DropContentSender (drag -> drop -> rex.data.bytes.v1 streaming)

public protocol DropContentTransport: Sendable {
    func drag(sessionID: String, blockID: String, at: DropCell) async throws -> BlockDragResponse
    func drop(sessionID: String, blockID: String, at: DropCell?, items: [DragDropItem]) async throws -> BlockDropResponse
    func streamContent(
        sessionID: String,
        sourceBlockID: String,
        sourceRef: String,
        targetBlockID: String,
        targetRef: String
    ) async throws -> Int
}

public actor DropContentSender {
    public enum Event: Equatable, Sendable {
        case queriedSource(itemCount: Int)
        case droppedOnTarget(sendCount: Int)
        case streamedItem(itemIndex: Int, targetRef: String, bytesTransferred: Int)
    }

    public struct Outcome: Equatable, Sendable {
        public let droppedItemCount: Int
        public let streamedItems: Int
        public let totalBytesTransferred: Int
        public let events: [Event]

        public init(droppedItemCount: Int, streamedItems: Int, totalBytesTransferred: Int, events: [Event]) {
            self.droppedItemCount = droppedItemCount
            self.streamedItems = streamedItems
            self.totalBytesTransferred = totalBytesTransferred
            self.events = events
        }
    }

    private let transport: DropContentTransport

    public init(transport: DropContentTransport) {
        self.transport = transport
    }

    /// Executes the full cross-block drag-and-drop pipeline:
    /// 1. Queries source block `drag` at cell `at`.
    /// 2. Sanitizes items (same-host `path` only, never forwards `ref`, enforces 64 KiB inline cap).
    /// 3. Calls target block `drop`.
    /// 4. Streams every requested `send: [{ item, ref }]` entry over `rex.data.bytes.v1`.
    public func perform(
        query: BlockDrag.Query,
        target: BlockDrop.Target
    ) async throws -> Outcome {
        var events: [Event] = []
        let dragResp = try await transport.drag(
            sessionID: query.sessionID,
            blockID: query.sourceBlockID,
            at: query.at.wireCell
        )
        let sourceItems = (dragResp.items ?? []).map(BlockDrag.Item.init(from:))
        events.append(.queriedSource(itemCount: sourceItems.count))

        guard !sourceItems.isEmpty else {
            return Outcome(droppedItemCount: 0, streamedItems: 0, totalBytesTransferred: 0, events: events)
        }

        let sanitizedItems = try BlockDrop.prepareItems(
            from: sourceItems,
            sourceHostID: query.sourceHostID,
            targetHostID: target.hostID
        )

        let dropResp = try await transport.drop(
            sessionID: target.sessionID,
            blockID: target.blockID,
            at: target.at,
            items: sanitizedItems
        )
        let sendEntries = dropResp.send ?? []
        events.append(.droppedOnTarget(sendCount: sendEntries.count))

        var totalBytes = 0
        for entry in sendEntries {
            guard entry.item >= 0 && entry.item < sourceItems.count else {
                throw BlockDropError.invalidSendItemIndex(index: entry.item, count: sourceItems.count)
            }
            guard let sourceRef = sourceItems[entry.item].sourceRef, !sourceRef.isEmpty else {
                throw BlockDropError.missingSourceRef(itemIndex: entry.item)
            }
            let transferred = try await transport.streamContent(
                sessionID: query.sessionID,
                sourceBlockID: query.sourceBlockID,
                sourceRef: sourceRef,
                targetBlockID: target.blockID,
                targetRef: entry.ref
            )
            totalBytes += transferred
            events.append(.streamedItem(itemIndex: entry.item, targetRef: entry.ref, bytesTransferred: transferred))
        }

        return Outcome(
            droppedItemCount: sanitizedItems.count,
            streamedItems: sendEntries.count,
            totalBytesTransferred: totalBytes,
            events: events
        )
    }
}

// MARK: - Pasteboard Payloads & Shell Quoting (AppKit Cross-Window Drag & Drop)

public enum PortalDragPasteboardIdentifiers {
    public static let dragItems = "dev.portal.drag-items"
    public static let paneDrag = "dev.portal.pane-drag"
}

public struct PortalDragPayload: Codable, Equatable, Sendable {
    public let sourceHostID: String?
    public let sourceSessionID: String
    public let sourceBlockID: String
    public let cell: DropCell
    public let items: [DragDropItem]

    public init(
        sourceHostID: String?,
        sourceSessionID: String,
        sourceBlockID: String,
        cell: DropCell = DropCell(x: 0, y: 0),
        items: [DragDropItem]
    ) {
        self.sourceHostID = sourceHostID
        self.sourceSessionID = sourceSessionID
        self.sourceBlockID = sourceBlockID
        self.cell = cell
        self.items = items
    }
}

public struct PortalPaneDragPayload: Codable, Equatable, Sendable {
    public let sessionID: String
    public let windowID: String
    public let paneID: String
    public let title: String

    public init(sessionID: String, windowID: String, paneID: String, title: String) {
        self.sessionID = sessionID
        self.windowID = windowID
        self.paneID = paneID
        self.title = title
    }
}

public enum DropZonePosition: String, Codable, Equatable, Sendable {
    case center
    case left
    case right
    case top
    case bottom
}

public struct PaneDropZone: Equatable, Sendable {
    public let targetPaneID: String
    public let position: DropZonePosition

    public init(targetPaneID: String, position: DropZonePosition) {
        self.targetPaneID = targetPaneID
        self.position = position
    }
}

public struct DroppedText: Equatable, Sendable {
    public let text: String
    public let mime: String
    public let name: String?

    public init(text: String, mime: String = "text/plain", name: String? = nil) {
        self.text = text
        self.mime = mime
        self.name = name
    }

    public var utf8ByteCount: Int { text.utf8.count }

    public func toDragDropItem() -> DragDropItem {
        DragDropItem(
            kind: mime,
            name: name,
            mime: mime,
            size: Int64(text.utf8.count),
            data: Data(text.utf8).base64EncodedString()
        )
    }

    public func toPreparedItem() throws -> DragDropItem {
        let raw = Data(text.utf8)
        if raw.count > BlockDrop.maxInlineBytes {
            throw BlockDropError.inlineDataLimitExceeded(
                totalBytes: raw.count,
                limitBytes: BlockDrop.maxInlineBytes
            )
        }
        return toDragDropItem()
    }
}

public extension BlockDrop {
    /// Accepted drop claims for `com.superlogical.terminal.shell` at API rev 69.
    static let shellDropTypes: [String] = PortalProtocol.terminalShellDropTypes

    /// Returns a POSIX shell-safe argument for dropping a file path into a terminal pane.
    /// Simple safe paths like `./dunes.jpg` are left unquoted to match Rex's demo output.
    static func shellQuotePath(_ path: String) -> String {
        guard !path.isEmpty else { return "''" }
        let safeScalars = path.unicodeScalars.allSatisfy { s in
            let v = s.value
            return (v >= 0x30 && v <= 0x39) // 0-9
                || (v >= 0x41 && v <= 0x5A) // A-Z
                || (v >= 0x61 && v <= 0x7A) // a-z
                || v == 0x2F || v == 0x2E || v == 0x5F || v == 0x2D || v == 0x2B || v == 0x3A || v == 0x3D || v == 0x40 || v == 0x2C
        }
        if safeScalars {
            return path
        }
        return "'" + path.replacingOccurrences(of: "'", with: "'\\''") + "'"
    }

    static func computeDropZone(normalizedX x: Double, normalizedY y: Double) -> DropZonePosition {
        let clampedX = max(0, min(1, x))
        let clampedY = max(0, min(1, y))
        let edge = 0.25
        if clampedX < edge { return .left }
        if clampedX > 1.0 - edge { return .right }
        if clampedY < edge { return .top }
        if clampedY > 1.0 - edge { return .bottom }
        return .center
    }
}
