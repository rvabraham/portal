import Foundation
import NIOCore
import NIOPosix

// MARK: - Connection State & Events

public enum ConnectionState: Equatable, Sendable {
    case disconnected
    case connecting
    case connected(clientID: String, serverRevision: Int, features: [String])
    case reconnecting(attempt: Int)
    case failed(String)
}

public struct ControlEvent: Sendable {
    public let seq: UInt64
    public let type: String
    public let rawJSON: Data

    public init(seq: UInt64, type: String, rawJSON: Data) {
        self.seq = seq
        self.type = type
        self.rawJSON = rawJSON
    }
}

public enum DataStreamPacket: Sendable {
    case snapshot(Data)
    case control(Rex1Frame)
    case rawBytes(Data)
    case welcome(DataWelcomeFrame)
    case disconnected
}

public enum PortalClientError: Error, CustomStringConvertible, Sendable {
    case notConnected
    case incompatibleRevision(String)
    case unexpectedHandshake(String)
    case serverError(ControlResponseError)
    case connectionClosed
    case invalidResponse(String)
    case dataRejected(DataRejectReason)
    case invalidTicket(String)

    public var description: String {
        switch self {
        case .notConnected: return "client is not connected"
        case .incompatibleRevision(let msg): return msg
        case .unexpectedHandshake(let msg): return "unexpected handshake: \(msg)"
        case .serverError(let err): return "\(err.code) (\(err.status)): \(err.message)"
        case .connectionClosed: return "connection closed"
        case .invalidResponse(let msg): return "invalid response: \(msg)"
        case .dataRejected(let reason): return "data stream rejected: \(reason)"
        case .invalidTicket(let msg): return "invalid ticket: \(msg)"
        }
    }
}

public struct InputPart: Encodable, Sendable {
    public let text: String?
    public let paste: String?
    public let key: String?

    public static func text(_ value: String) -> InputPart { InputPart(text: value, paste: nil, key: nil) }
    public static func paste(_ value: String) -> InputPart { InputPart(text: nil, paste: value, key: nil) }
    public static func key(_ value: String) -> InputPart { InputPart(text: nil, paste: nil, key: value) }
}

public final class LayoutSpec: Encodable, Sendable {
    public struct BlockSpec: Encodable, Sendable {
        public let flavor: String
        public let label: String?

        public init(flavor: String = PortalProtocol.flavorTerminalShell, label: String? = nil) {
            self.flavor = flavor
            self.label = label
        }
    }

    public struct SplitSpec: Encodable, Sendable {
        public let direction: String
        public let ratio: Double?
        public let before: LayoutSpec
        public let after: LayoutSpec

        public init(direction: String, ratio: Double? = 0.5, before: LayoutSpec, after: LayoutSpec) {
            self.direction = direction
            self.ratio = ratio
            self.before = before
            self.after = after
        }
    }

    public let block: BlockSpec?
    public let split: SplitSpec?

    public init(block: BlockSpec? = nil, split: SplitSpec? = nil) {
        self.block = block
        self.split = split
    }

    public static func terminal(label: String? = nil) -> LayoutSpec {
        LayoutSpec(block: BlockSpec(flavor: PortalProtocol.flavorTerminalShell, label: label), split: nil)
    }

    public static func split(
        direction: String,
        ratio: Double? = 0.5,
        before: LayoutSpec,
        after: LayoutSpec
    ) -> LayoutSpec {
        LayoutSpec(block: nil, split: SplitSpec(direction: direction, ratio: ratio, before: before, after: after))
    }
}

private final class WebSocketIteratorBox: @unchecked Sendable {
    var iterator: AsyncStream<WebSocketMessage>.Iterator
    init(_ iterator: AsyncStream<WebSocketMessage>.Iterator) {
        self.iterator = iterator
    }
}

private struct ControlResponseWrapper<T: Decodable>: Decodable {
    let payload: T?
}

public struct InitialWindowSpec: Encodable, Sendable {
    public let window_label: String?
    public let layout: LayoutSpec

    public init(windowLabel: String? = nil, layout: LayoutSpec = .terminal()) {
        self.window_label = windowLabel
        self.layout = layout
    }
}

// MARK: - Control Channel Client Actor

public actor PortalClient {
    public let endpoint: WebSocketEndpoint
    public let eventLoopGroup: MultiThreadedEventLoopGroup
    private let ownsEventLoopGroup: Bool

    private var connection: NIOWebSocketConnection?
    private var readerTask: Task<Void, Never>?
    private var pending: [String: CheckedContinuation<Data, Error>] = [:]
    private var nextRequestID: UInt64 = 1
    private var reconnectToken: String?
    private var clientID: String?
    private var serverRevision: Int = PortalProtocol.apiRevision
    public var currentServerRevision: Int { serverRevision }
    private var serverFeatures: [String] = []
    private var shouldAutoReconnect = false
    private var reconnectAttempt = 0
    private var lastEventSeq: UInt64 = 0

    public private(set) var state: ConnectionState = .disconnected

    private var stateContinuations: [UUID: AsyncStream<ConnectionState>.Continuation] = [:]
    private var eventContinuations: [UUID: AsyncStream<ControlEvent>.Continuation] = [:]

    public init(
        endpoint: WebSocketEndpoint,
        eventLoopGroup: MultiThreadedEventLoopGroup? = nil
    ) {
        self.endpoint = endpoint
        if let group = eventLoopGroup {
            self.eventLoopGroup = group
            self.ownsEventLoopGroup = false
        } else {
            self.eventLoopGroup = MultiThreadedEventLoopGroup(numberOfThreads: 2)
            self.ownsEventLoopGroup = true
        }
    }

    deinit {
        if ownsEventLoopGroup {
            try? eventLoopGroup.syncShutdownGracefully()
        }
    }

    public func stateStream() -> AsyncStream<ConnectionState> {
        let id = UUID()
        return AsyncStream { continuation in
            continuation.yield(state)
            stateContinuations[id] = continuation
            continuation.onTermination = { [weak self] _ in
                Task { await self?.removeStateContinuation(id) }
            }
        }
    }

    public func eventStream() -> AsyncStream<ControlEvent> {
        let id = UUID()
        return AsyncStream { continuation in
            eventContinuations[id] = continuation
            continuation.onTermination = { [weak self] _ in
                Task { await self?.removeEventContinuation(id) }
            }
        }
    }

    private func removeStateContinuation(_ id: UUID) {
        stateContinuations.removeValue(forKey: id)
    }

    private func removeEventContinuation(_ id: UUID) {
        eventContinuations.removeValue(forKey: id)
    }

    private func setState(_ newState: ConnectionState) {
        state = newState
        for cont in stateContinuations.values {
            cont.yield(newState)
        }
    }

    public var currentClientID: String? { clientID }
    public var currentServerRevision: Int { serverRevision }
    public var currentFeatures: [String] { serverFeatures }

    // MARK: - Connect / Disconnect / Reconnect

    public func connect(
        clientInfo: ClientHelloInfo = ClientHelloInfo(),
        features: [String] = ["ghostsnp:1", "kitty_graphics"],
        autoReconnect: Bool = true
    ) async throws -> WelcomeMessage {
        shouldAutoReconnect = autoReconnect
        setState(.connecting)

        let controlEndpoint = endpoint.withPath(PortalProtocol.controlPath)
        let conn = try await NIOWebSocketConnection.connect(
            endpoint: controlEndpoint,
            subprotocol: PortalProtocol.subprotocolControl,
            eventLoopGroup: eventLoopGroup
        )

        let hello = HelloMessage(
            client: clientInfo,
            apiRevision: PortalProtocol.apiRevision,
            apiMinRevision: PortalProtocol.apiMinRevision,
            reconnectToken: reconnectToken,
            features: features
        )
        let helloJSON = try OrderedJSON.encode(hello)
        try await conn.sendText(helloJSON)

        var iterator = conn.messages.makeAsyncIterator()
        guard let first = await iterator.next() else {
            await conn.forceDisconnect()
            setState(.failed("connection closed before welcome"))
            throw PortalClientError.connectionClosed
        }
        guard case .text(let welcomeText) = first else {
            await conn.forceDisconnect()
            setState(.failed("expected text welcome frame"))
            throw PortalClientError.unexpectedHandshake("expected text welcome frame")
        }
        let welcomeData = Data(welcomeText.utf8)
        let welcome: WelcomeMessage
        do {
            welcome = try JSONDecoder().decode(WelcomeMessage.self, from: welcomeData)
        } catch {
            await conn.forceDisconnect()
            setState(.failed("invalid welcome JSON: \(error)"))
            throw PortalClientError.unexpectedHandshake("invalid welcome JSON: \(error)")
        }
        guard welcome.type == "welcome" else {
            await conn.forceDisconnect()
            throw PortalClientError.unexpectedHandshake("expected welcome, got \(welcome.type)")
        }
        if let compatErr = APIRevisionLog.compatibilityError(
            serverMin: 0,
            serverMax: welcome.api_server_revision
        ) {
            await conn.forceDisconnect()
            setState(.failed(compatErr))
            throw PortalClientError.incompatibleRevision(compatErr)
        }

        self.connection = conn
        self.clientID = welcome.client.id
        self.reconnectToken = welcome.client.reconnect_token
        self.serverRevision = welcome.api_revision ?? welcome.api_server_revision
        self.serverFeatures = welcome.features
        self.reconnectAttempt = 0
        setState(.connected(
            clientID: welcome.client.id,
            serverRevision: self.serverRevision,
            features: welcome.features
        ))

        startReader(iterator: iterator)
        return welcome
    }

    public func disconnect() async {
        shouldAutoReconnect = false
        readerTask?.cancel()
        readerTask = nil
        failAllPending(PortalClientError.connectionClosed)
        if let conn = connection {
            connection = nil
            await conn.close()
        }
        setState(.disconnected)
    }

    public func forceDisconnectForTesting() async {
        if let conn = connection {
            await conn.forceDisconnect()
        }
    }

    private func startReader(iterator: AsyncStream<WebSocketMessage>.Iterator) {
        readerTask?.cancel()
        let box = WebSocketIteratorBox(iterator)
        readerTask = Task { [weak self] in
            while let message = await box.iterator.next() {
                guard let self else { return }
                switch message {
                case .text(let text):
                    await self.handleInboundText(text)
                case .binary:
                    // Control channel carries text JSON only.
                    break
                case .closed:
                    await self.handleConnectionLost()
                    return
                }
            }
            await self?.handleConnectionLost()
        }
    }

    private func handleInboundText(_ text: String) async {
        let data = Data(text.utf8)
        guard let env = try? JSONDecoder().decode(RawControlEnvelope.self, from: data) else {
            return
        }
        switch env.type {
        case "response":
            guard let id = env.id, let continuation = pending.removeValue(forKey: id) else {
                return
            }
            if let error = env.error {
                continuation.resume(throwing: PortalClientError.serverError(error))
            } else {
                continuation.resume(returning: data)
            }
        case "event":
            if let seq = env.seq {
                lastEventSeq = max(lastEventSeq, seq)
                if let conn = connection, let ack = try? OrderedJSON.encode(AckMessage(seq: seq)) {
                    try? await conn.sendText(ack)
                }
            }
            var eventType = "unknown"
            if let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
               let payload = obj["payload"] as? [String: Any],
               let t = payload["type"] as? String {
                eventType = t
            }
            let event = ControlEvent(seq: env.seq ?? 0, type: eventType, rawJSON: data)
            for cont in eventContinuations.values {
                cont.yield(event)
            }
        default:
            break
        }
    }

    private func handleConnectionLost() async {
        connection = nil
        failAllPending(PortalClientError.connectionClosed)
        guard shouldAutoReconnect else {
            setState(.disconnected)
            return
        }
        reconnectAttempt += 1
        setState(.reconnecting(attempt: reconnectAttempt))
        let delayNS = UInt64(min(8.0, 0.25 * pow(2.0, Double(min(reconnectAttempt - 1, 5)))) * 1_000_000_000)
        try? await Task.sleep(nanoseconds: delayNS)
        guard shouldAutoReconnect else { return }
        _ = try? await connect(autoReconnect: true)
    }

    private func failAllPending(_ error: Error) {
        let waiters = pending
        pending.removeAll()
        for continuation in waiters.values {
            continuation.resume(throwing: error)
        }
    }

    // MARK: - Generic RPC

    public func call<Payload: Encodable, Result: Decodable>(
        method: String,
        payload: Payload,
        as type: Result.Type = Result.self
    ) async throws -> Result {
        guard let conn = connection else {
            throw PortalClientError.notConnected
        }
        let id = String(nextRequestID)
        nextRequestID += 1
        let envelope = ControlRequestEnvelope(id: id, method: method, payload: payload)
        let text = try OrderedJSON.encode(envelope)

        let rawResponse: Data = try await withCheckedThrowingContinuation { continuation in
            pending[id] = continuation
            Task {
                do {
                    try await conn.sendText(text)
                } catch {
                    self.failPending(id: id, error: error)
                }
            }
        }

        let decoded = try JSONDecoder().decode(ControlResponseWrapper<Result>.self, from: rawResponse)
        guard let result = decoded.payload else {
            throw PortalClientError.invalidResponse("missing payload for \(method)")
        }
        return result
    }

    public func callVoid<Payload: Encodable>(method: String, payload: Payload) async throws {
        guard let conn = connection else {
            throw PortalClientError.notConnected
        }
        let id = String(nextRequestID)
        nextRequestID += 1
        let envelope = ControlRequestEnvelope(id: id, method: method, payload: payload)
        let text = try OrderedJSON.encode(envelope)

        _ = try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Data, Error>) in
            pending[id] = continuation
            Task {
                do {
                    try await conn.sendText(text)
                } catch {
                    self.failPending(id: id, error: error)
                }
            }
        }
    }

    private func failPending(id: String, error: Error) {
        if let continuation = pending.removeValue(forKey: id) {
            continuation.resume(throwing: error)
        }
    }

    // MARK: - Control API Methods

    public func serverStatus() async throws -> ServerStatusResponse {
        try await call(method: "server.status", payload: EmptyObject())
    }

    public func listSessions() async throws -> [SessionEntry] {
        let resp: SessionListResponse = try await call(method: "session.list", payload: EmptyObject())
        return resp.sessions
    }

    public func createSession(
        label: String,
        initialWindows: [InitialWindowSpec] = [InitialWindowSpec()]
    ) async throws -> SessionCreateResponse {
        struct Req: Encodable {
            let label: String
            let initial_windows: [InitialWindowSpec]
        }
        return try await call(
            method: "session.create",
            payload: Req(label: label, initial_windows: initialWindows)
        )
    }

    public func attachSession(id: String) async throws -> SessionAttachResponse {
        struct Req: Encodable { let session_id: String }
        return try await call(method: "session.attach", payload: Req(session_id: id))
    }

    public func attachAll(eventScope: String = "all") async throws -> [SessionEntry] {
        struct Req: Encodable { let event_scope: String }
        let resp: SessionListResponse = try await call(
            method: "session.attach_all",
            payload: Req(event_scope: eventScope)
        )
        return resp.sessions
    }

    public func sessionView(id: String) async throws -> ViewResponse {
        struct Req: Encodable { let session_id: String }
        return try await call(method: "session.view", payload: Req(session_id: id))
    }

    public func newWindow(sessionID: String, label: String = "", layout: LayoutSpec = .terminal()) async throws {
        struct Req: Encodable {
            let session_id: String
            let label: String
            let layout: LayoutSpec
        }
        try await callVoid(
            method: "session.new_window",
            payload: Req(session_id: sessionID, label: label, layout: layout)
        )
    }

    public func newSplit(
        sessionID: String,
        anchorID: String? = nil,
        windowID: String? = nil,
        direction: String,
        side: String = "after",
        ratio: Double? = 0.5,
        layout: LayoutSpec = .terminal(),
        focus: Bool = true
    ) async throws -> NewSplitResponse {
        struct Req: Encodable {
            let session_id: String
            let anchor_id: String?
            let window_id: String?
            let direction: String
            let side: String
            let ratio: Double?
            let layout: LayoutSpec
            let focus: Bool
        }
        return try await call(
            method: "session.new_split",
            payload: Req(
                session_id: sessionID,
                anchor_id: anchorID,
                window_id: windowID,
                direction: direction,
                side: side,
                ratio: ratio,
                layout: layout,
                focus: focus
            )
        )
    }

    public func focusBlock(sessionID: String, blockID: String) async throws {
        struct Req: Encodable { let session_id: String; let block_id: String }
        try await callVoid(method: "session.focus_block", payload: Req(session_id: sessionID, block_id: blockID))
    }

    public func focusWindow(sessionID: String, windowID: String) async throws {
        struct Req: Encodable { let session_id: String; let window_id: String }
        try await callVoid(method: "session.focus_window", payload: Req(session_id: sessionID, window_id: windowID))
    }

    public func zoomBlock(sessionID: String, blockID: String? = nil, windowID: String? = nil, zoom: Bool? = nil) async throws {
        struct Req: Encodable {
            let session_id: String
            let block_id: String?
            let window_id: String?
            let zoom: Bool?
        }
        try await callVoid(
            method: "session.zoom_block",
            payload: Req(session_id: sessionID, block_id: blockID, window_id: windowID, zoom: zoom)
        )
    }

    public func resizePane(
        sessionID: String,
        direction: String,
        beforeID: String,
        afterID: String,
        ratio: Double
    ) async throws {
        struct Req: Encodable {
            let session_id: String
            let direction: String
            let before_id: String
            let after_id: String
            let ratio: Double
        }
        try await callVoid(
            method: "session.resize_pane",
            payload: Req(
                session_id: sessionID,
                direction: direction,
                before_id: beforeID,
                after_id: afterID,
                ratio: ratio
            )
        )
    }

    public func closeWindow(sessionID: String, windowID: String? = nil) async throws {
        struct Req: Encodable { let session_id: String; let window_id: String? }
        try await callVoid(method: "session.close_window", payload: Req(session_id: sessionID, window_id: windowID))
    }

    public func closeBlock(sessionID: String, blockID: String) async throws {
        struct Req: Encodable { let session_id: String; let block_id: String }
        try await callVoid(method: "block.close", payload: Req(session_id: sessionID, block_id: blockID))
    }

    public func terminalWrite(sessionID: String, blockID: String, data: String) async throws {
        struct Args: Encodable { let data: String }
        struct Req: Encodable {
            let session_id: String
            let block_id: String
            let method: String
            let args: Args
        }
        try await callVoid(
            method: "block.method",
            payload: Req(session_id: sessionID, block_id: blockID, method: "write", args: Args(data: data))
        )
    }

    public func terminalInput(sessionID: String, blockID: String, parts: [InputPart]) async throws {
        struct Args: Encodable { let parts: [InputPart] }
        struct Req: Encodable {
            let session_id: String
            let block_id: String
            let method: String
            let args: Args
        }
        try await callVoid(
            method: "block.method",
            payload: Req(session_id: sessionID, block_id: blockID, method: "input", args: Args(parts: parts))
        )
    }

    public func terminalResize(
        sessionID: String,
        blockID: String,
        columns: Int,
        rows: Int,
        cellWidthPx: Int? = nil,
        cellHeightPx: Int? = nil
    ) async throws {
        struct Args: Encodable {
            let columns: Int
            let rows: Int
            let cell_width_px: Int?
            let cell_height_px: Int?
        }
        struct Req: Encodable {
            let session_id: String
            let block_id: String
            let method: String
            let args: Args
        }
        try await callVoid(
            method: "block.method",
            payload: Req(
                session_id: sessionID,
                block_id: blockID,
                method: "resize",
                args: Args(
                    columns: columns,
                    rows: rows,
                    cell_width_px: cellWidthPx,
                    cell_height_px: cellHeightPx
                )
            )
        )
    }

    public func dataConnect(
        sessionID: String,
        blockID: String,
        dataRefID: String = "terminal",
        subprotocol: String = PortalProtocol.subprotocolTerminal
    ) async throws -> DataConnectResponse {
        struct Req: Encodable {
            let session_id: String
            let block_id: String
            let data_ref_id: String
            let subprotocol: String
        }
        return try await call(
            method: "data.connect",
            payload: Req(
                session_id: sessionID,
                block_id: blockID,
                data_ref_id: dataRefID,
                subprotocol: subprotocol
            )
        )
    }

    public func openTerminalDataStream(
        sessionID: String,
        blockID: String,
        dataRefID: String = "terminal"
    ) async throws -> TerminalDataStream {
        let resp = try await dataConnect(
            sessionID: sessionID,
            blockID: blockID,
            dataRefID: dataRefID,
            subprotocol: PortalProtocol.subprotocolTerminal
        )
        let ticket = try DataToken(base64URL: resp.ticket)
        let stream = TerminalDataStream(
            endpoint: endpoint.withPath(PortalProtocol.dataPath),
            subprotocol: resp.subprotocol ?? PortalProtocol.subprotocolTerminal,
            eventLoopGroup: eventLoopGroup
        )
        try await stream.connect(ticket: ticket)
        return stream
    }

    // MARK: - API Rev 64: Block Creators, Open Items, Viewer, FS Selected, Drag-Drop & Plugins

    public func listBlockCreators() async throws -> [BlockCreatorInfo] {
        let resp: BlockCreatorListResponse = try await call(method: "block_creator.list", payload: EmptyObject())
        return resp.creators
    }

    public func openItems(_ request: SessionOpenItemsRequest) async throws -> SessionOpenItemsResponse {
        try await call(method: "session.open_items", payload: request)
    }

    public func callBlockMethod<Args: Encodable, Result: Decodable>(
        sessionID: String,
        blockID: String,
        method: String,
        args: Args
    ) async throws -> Result {
        try await call(
            method: "block.method",
            payload: BlockMethodRequest(session_id: sessionID, block_id: blockID, method: method, args: args)
        )
    }

    public func fsSelected(sessionID: String, blockID: String) async throws -> FSSelectedResponse {
        try await callBlockMethod(
            sessionID: sessionID,
            blockID: blockID,
            method: "selected",
            args: EmptyObject()
        )
    }

    public func viewerOpen(
        sessionID: String,
        blockID: String,
        items: [OpenItemInput],
        index: Int = 0
    ) async throws -> ViewerOpenResponse {
        try await callBlockMethod(
            sessionID: sessionID,
            blockID: blockID,
            method: "open",
            args: ViewerOpenArgs(items: items, index: index)
        )
    }

    public func viewerDrop(
        sessionID: String,
        blockID: String,
        at: DropCell? = nil,
        items: [DragDropItem]
    ) async throws -> BlockDropResponse {
        try await callBlockMethod(
            sessionID: sessionID,
            blockID: blockID,
            method: "drop",
            args: BlockDropArgs(at: at, items: items)
        )
    }

    public func blockDrag(
        sessionID: String,
        blockID: String,
        at: DropCell? = nil
    ) async throws -> BlockDragResponse {
        try await callBlockMethod(
            sessionID: sessionID,
            blockID: blockID,
            method: "drag",
            args: BlockDragArgs(at: at)
        )
    }

    public func blockDrop(
        sessionID: String,
        blockID: String,
        at: DropCell? = nil,
        items: [DragDropItem]
    ) async throws -> BlockDropResponse {
        try await callBlockMethod(
            sessionID: sessionID,
            blockID: blockID,
            method: "drop",
            args: BlockDropArgs(at: at, items: items)
        )
    }

    public struct NewBlockResponse: Codable, Equatable, Sendable {
        public let block_id: String
    }

    public func newBlock<Options: Encodable>(
        sessionID: String,
        flavor: String,
        label: String? = nil,
        options: Options
    ) async throws -> NewBlockResponse {
        return try await call(
            method: "session.new_block",
            payload: NewBlockRequestPayload(session_id: sessionID, flavor: flavor, label: label, options: options)
        )
    }

    public func newBlock(
        sessionID: String,
        flavor: String,
        label: String? = nil
    ) async throws -> NewBlockResponse {
        try await newBlock(sessionID: sessionID, flavor: flavor, label: label, options: EmptyObject())
    }

    public func tunnelInfo(sessionID: String, blockID: String) async throws -> TunnelInfoResponse {
        try await callBlockMethod(
            sessionID: sessionID,
            blockID: blockID,
            method: "info",
            args: EmptyObject()
        )
    }

    public func invokeBlockMethodVoid(
        sessionID: String,
        blockID: String,
        method: String,
        args: [String: String] = [:]
    ) async throws {
        try await callVoid(
            method: "block.method",
            payload: BlockMethodRequest(session_id: sessionID, block_id: blockID, method: method, args: args)
        )
    }

    public func pluginRestart(name: String) async throws {
        struct Req: Encodable { let name: String }
        try await callVoid(method: "server.plugin_restart", payload: Req(name: name))
    }

    // MARK: - API Rev 66-69: Pairing Guest Admit, Focus History, Describe Block & Keymap

    public func pairingAdmit(
        deviceID: String,
        sessionID: String? = nil,
        blockID: String? = nil
    ) async throws -> ServerPairingAdmitResponse {
        try await call(
            method: "server.pairing.admit",
            payload: ServerPairingAdmitRequest(
                device_id: deviceID,
                session_id: sessionID,
                block_id: blockID
            )
        )
    }

    public func focusHistoryReverse(
        _ request: FocusHistoryReverseRequest = FocusHistoryReverseRequest()
    ) async throws -> FocusHistoryReverseResponse {
        let method = serverRevision >= 68 ? "server.focus_history.reverse" : "focus_history.reverse"
        return try await call(method: method, payload: request)
    }

    public static func focusHistoryReverseMethodName(forServerRevision revision: Int) -> String {
        revision >= 68 ? "server.focus_history.reverse" : "focus_history.reverse"
    }

    public func describeBlock(sessionID: String, blockID: String) async throws -> DescribeBlockResponse {
        struct Req: Encodable {
            let session_id: String
            let block_id: String
        }
        return try await call(method: "session.describe_block", payload: Req(session_id: sessionID, block_id: blockID))
    }

    public func clientKeymap() async throws -> ClientKeymapResponse {
        try await call(method: "client.keymap", payload: EmptyObject())
    }

    public func clientInspect() async throws -> ClientInspectResponse {
        try await call(method: "client.inspect", payload: EmptyObject())
    }

    // MARK: - Bulk Byte Transfer (`rex.data.bytes.v1`)

    public func openBytesDataStream(
        sessionID: String,
        blockID: String,
        dataRefID: String
    ) async throws -> BytesDataStream {
        let resp = try await dataConnect(
            sessionID: sessionID,
            blockID: blockID,
            dataRefID: dataRefID,
            subprotocol: BytesStreamProtocol.subprotocol
        )
        let ticket = try DataToken(base64URL: resp.ticket)
        let stream = BytesDataStream(
            endpoint: endpoint.withPath(PortalProtocol.dataPath),
            subprotocol: resp.subprotocol ?? BytesStreamProtocol.subprotocol,
            eventLoopGroup: eventLoopGroup
        )
        try await stream.connect(ticket: ticket)
        return stream
    }

    public func terminalUploadBegin(
        sessionID: String,
        blockID: String,
        args: TerminalUploadBeginArgs
    ) async throws {
        struct EmptyResult: Decodable {}
        let _: EmptyResult = try await callBlockMethod(
            sessionID: sessionID,
            blockID: blockID,
            method: "upload_begin",
            args: args
        )
    }

    public func terminalDownloadBegin(
        sessionID: String,
        blockID: String,
        args: TerminalDownloadBeginArgs
    ) async throws {
        struct EmptyResult: Decodable {}
        let _: EmptyResult = try await callBlockMethod(
            sessionID: sessionID,
            blockID: blockID,
            method: "download_begin",
            args: args
        )
    }

    public func fsUploadBegin(
        sessionID: String,
        blockID: String,
        ref: String,
        entries: [String],
        roots: [String],
        size: Int,
        path: String? = nil
    ) async throws {
        struct Args: Encodable {
            let ref: String
            let entries: [String]
            let roots: [String]
            let size: Int
            let path: String?
        }
        struct EmptyResult: Decodable {}
        let _: EmptyResult = try await callBlockMethod(
            sessionID: sessionID,
            blockID: blockID,
            method: "upload_begin",
            args: Args(ref: ref, entries: entries, roots: roots, size: size, path: path)
        )
    }

    public func fsDownloadBegin(
        sessionID: String,
        blockID: String,
        ref: String,
        paths: [String],
        recursive: Bool = false
    ) async throws {
        struct Args: Encodable {
            let ref: String
            let paths: [String]
            let recursive: Bool
        }
        struct EmptyResult: Decodable {}
        let _: EmptyResult = try await callBlockMethod(
            sessionID: sessionID,
            blockID: blockID,
            method: "download_begin",
            args: Args(ref: ref, paths: paths, recursive: recursive)
        )
    }
}

private struct NewBlockRequestPayload<Options: Encodable>: Encodable {
    let session_id: String
    let flavor: String
    let label: String?
    let options: Options
}

private struct BlockMethodRequest<Args: Encodable>: Encodable {
    let session_id: String
    let block_id: String
    let method: String
    let args: Args
}

// MARK: - Terminal Data Stream Actor (HELLO / WELCOME / RESUME)

public actor TerminalDataStream {
    public let endpoint: WebSocketEndpoint
    public let subprotocol: String
    private let eventLoopGroup: MultiThreadedEventLoopGroup

    private var connection: NIOWebSocketConnection?
    private var readerTask: Task<Void, Never>?

    public private(set) var resumeToken: DataToken?
    public private(set) var channelNonce: UInt64 = 0
    public private(set) var retentionMS: UInt32 = PortalProtocol.retentionMS
    public private(set) var appliedCount: UInt64 = 0
    public private(set) var snapshotCount: Int = 0
    public private(set) var controlFrameCount: Int = 0
    public private(set) var resumeCount: Int = 0

    private let packetStream: AsyncStream<DataStreamPacket>
    private let packetContinuation: AsyncStream<DataStreamPacket>.Continuation

    public nonisolated var packets: AsyncStream<DataStreamPacket> { packetStream }

    public init(
        endpoint: WebSocketEndpoint,
        subprotocol: String = PortalProtocol.subprotocolTerminal,
        eventLoopGroup: MultiThreadedEventLoopGroup
    ) {
        self.endpoint = endpoint
        self.subprotocol = subprotocol
        self.eventLoopGroup = eventLoopGroup
        var cont: AsyncStream<DataStreamPacket>.Continuation!
        self.packetStream = AsyncStream { cont = $0 }
        self.packetContinuation = cont
    }

    public func connect(ticket: DataToken) async throws {
        let conn = try await NIOWebSocketConnection.connect(
            endpoint: endpoint,
            subprotocol: subprotocol,
            eventLoopGroup: eventLoopGroup
        )
        try await conn.sendBinary(DataFrameCodec.encodeHello(ticket: ticket))
        try await completeHandshake(on: conn)
    }

    public func resume() async throws {
        guard let token = resumeToken else {
            throw PortalClientError.invalidTicket("no resume token available")
        }
        let conn = try await NIOWebSocketConnection.connect(
            endpoint: endpoint,
            subprotocol: subprotocol,
            eventLoopGroup: eventLoopGroup
        )
        try await conn.sendBinary(DataFrameCodec.encodeResume(token: token, appliedCount: appliedCount))
        try await completeHandshake(on: conn)
        resumeCount += 1
    }

    private func completeHandshake(on conn: NIOWebSocketConnection) async throws {
        var iterator = conn.messages.makeAsyncIterator()
        guard let first = await iterator.next() else {
            await conn.forceDisconnect()
            throw PortalClientError.connectionClosed
        }
        guard case .binary(let frame) = first else {
            await conn.forceDisconnect()
            throw PortalClientError.unexpectedHandshake("expected binary WELCOME/REJECT frame")
        }
        let result = try DataFrameCodec.decodeServerHandshake(frame)
        switch result {
        case .success(let welcome):
            self.connection = conn
            self.resumeToken = welcome.token
            self.retentionMS = welcome.retentionMS
            self.channelNonce = welcome.nonce
            packetContinuation.yield(.welcome(welcome))
            startReader(iterator: iterator)
        case .failure(let reason):
            await conn.forceDisconnect()
            throw PortalClientError.dataRejected(reason)
        }
    }

    private func startReader(iterator: AsyncStream<WebSocketMessage>.Iterator) {
        readerTask?.cancel()
        let box = WebSocketIteratorBox(iterator)
        readerTask = Task { [weak self] in
            while let msg = await box.iterator.next() {
                guard let self else { return }
                switch msg {
                case .binary(let data):
                    await self.handleBinaryFrame(data)
                case .text(let text):
                    await self.handleBinaryFrame(Data(text.utf8))
                case .closed:
                    await self.handleDisconnect()
                    return
                }
            }
            await self?.handleDisconnect()
        }
    }

    private func handleBinaryFrame(_ data: Data) {
        // GHOSTSNP snapshots are raw binary frames starting with magic + u16 LE version (0x01, 0x00).
        let magic = PortalProtocol.snapshotMagic
        if data.count >= magic.count + 2,
           data.prefix(magic.count) == magic,
           data[data.startIndex + magic.count] == 0x01,
           data[data.startIndex + magic.count + 1] == 0x00 {
            snapshotCount += 1
            packetContinuation.yield(.snapshot(data))
            return
        }

        let (controls, rawBytes) = Rex1Codec.splitFrame(data)
        for ctrl in controls {
            controlFrameCount += 1
            packetContinuation.yield(.control(ctrl))
        }
        if !rawBytes.isEmpty {
            appliedCount += UInt64(rawBytes.count)
            packetContinuation.yield(.rawBytes(rawBytes))
        }
    }

    private func handleDisconnect() {
        connection = nil
        packetContinuation.yield(.disconnected)
    }

    public func forceDisconnect() async {
        readerTask?.cancel()
        readerTask = nil
        if let conn = connection {
            connection = nil
            await conn.forceDisconnect()
        }
    }

    public func close() async {
        readerTask?.cancel()
        readerTask = nil
        if let conn = connection {
            connection = nil
            await conn.close()
        }
        packetContinuation.finish()
    }
}

// MARK: - Bulk Byte Stream Actor (`rex.data.bytes.v1`)

public actor BytesDataStream {
    public let endpoint: WebSocketEndpoint
    public let subprotocol: String
    private let eventLoopGroup: MultiThreadedEventLoopGroup
    private var connection: NIOWebSocketConnection?
    private var iteratorBox: WebSocketIteratorBox?

    public init(
        endpoint: WebSocketEndpoint,
        subprotocol: String = BytesStreamProtocol.subprotocol,
        eventLoopGroup: MultiThreadedEventLoopGroup
    ) {
        self.endpoint = endpoint
        self.subprotocol = subprotocol
        self.eventLoopGroup = eventLoopGroup
    }

    public func connect(ticket: DataToken) async throws {
        let conn = try await NIOWebSocketConnection.connect(
            endpoint: endpoint,
            subprotocol: subprotocol,
            eventLoopGroup: eventLoopGroup
        )
        try await conn.sendBinary(DataFrameCodec.encodeHello(ticket: ticket))

        var iter = conn.messages.makeAsyncIterator()
        guard let first = await iter.next() else {
            await conn.forceDisconnect()
            throw PortalClientError.connectionClosed
        }
        guard case .binary(let frame) = first else {
            await conn.forceDisconnect()
            throw PortalClientError.unexpectedHandshake("expected binary WELCOME/REJECT frame on bytes channel")
        }
        let result = try DataFrameCodec.decodeServerHandshake(frame)
        switch result {
        case .success:
            self.connection = conn
            self.iteratorBox = WebSocketIteratorBox(iter)
        case .failure(let reason):
            await conn.forceDisconnect()
            throw PortalClientError.dataRejected(reason)
        }
    }

    public func sendFrame(_ data: Data) async throws {
        guard let conn = connection else {
            throw PortalClientError.connectionClosed
        }
        try await conn.sendBinary(data)
    }

    public func sendEndOfStream() async throws {
        try await sendFrame(BytesStreamProtocol.endOfStreamMarker)
    }

    /// Reads the next binary chunk from `rex.data.bytes.v1`.
    /// Returns `nil` when end-of-stream (`Data()`) or disconnect is observed.
    public func nextChunk() async -> Data? {
        guard let box = iteratorBox else { return nil }
        while let msg = await box.iterator.next() {
            switch msg {
            case .binary(let data):
                if data.isEmpty {
                    return nil
                }
                return data
            case .text:
                continue
            case .closed:
                return nil
            }
        }
        return nil
    }

    /// Reads all remaining bytes until the explicit empty EOF marker (`Data()`).
    public func readAll(maxBytes: Int = 256 * 1024 * 1024) async throws -> Data {
        var result = Data()
        while let chunk = await nextChunk() {
            try Task.checkCancellation()
            if result.count + chunk.count > maxBytes {
                throw PortalClientError.invalidResponse("stream exceeded \(maxBytes)-byte safety cap")
            }
            result.append(chunk)
        }
        return result
    }

    public func close() async {
        iteratorBox = nil
        if let conn = connection {
            connection = nil
            await conn.close()
        }
    }
}
