import Foundation
import NIOCore
import NIOPosix
import NIOHTTP1
import NIOWebSocket

public enum WebSocketEndpoint: Equatable, Sendable {
    case unix(socketPath: String, path: String = PortalProtocol.controlPath)
    case tcp(host: String, port: Int, path: String = PortalProtocol.controlPath, hostHeader: String? = nil)

    public var requestURI: String {
        switch self {
        case .unix(_, let path), .tcp(_, _, let path, _):
            return path
        }
    }

    public var hostHeader: String {
        switch self {
        case .unix:
            return "portal.local"
        case .tcp(let host, let port, _, let custom):
            return custom ?? "\(host):\(port)"
        }
    }

    public func withPath(_ newPath: String) -> WebSocketEndpoint {
        switch self {
        case .unix(let socketPath, _):
            return .unix(socketPath: socketPath, path: newPath)
        case .tcp(let host, let port, _, let hostHeader):
            return .tcp(host: host, port: port, path: newPath, hostHeader: hostHeader)
        }
    }
}

public enum WebSocketMessage: Sendable {
    case text(String)
    case binary(Data)
    case closed(code: UInt16?, reason: String)
}

public enum WebSocketClientError: Error, Sendable {
    case upgradeFailed(String)
    case notConnected
    case closed(code: UInt16?, reason: String)
}

/// Pure SwiftNIO WebSocket client supporting both Unix domain sockets and TCP
/// with exact subprotocol negotiation and RFC 6455 close code preservation.
public final class NIOWebSocketConnection: @unchecked Sendable {
    private let group: EventLoopGroup
    private let ownsGroup: Bool
    private var channel: Channel?
    public let negotiatedSubprotocol: String?
    public let messages: AsyncStream<WebSocketMessage>
    private let continuation: AsyncStream<WebSocketMessage>.Continuation

    private init(
        group: EventLoopGroup,
        ownsGroup: Bool,
        channel: Channel,
        negotiatedSubprotocol: String?,
        messages: AsyncStream<WebSocketMessage>,
        continuation: AsyncStream<WebSocketMessage>.Continuation
    ) {
        self.group = group
        self.ownsGroup = ownsGroup
        self.channel = channel
        self.negotiatedSubprotocol = negotiatedSubprotocol
        self.messages = messages
        self.continuation = continuation
    }

    public static func connect(
        endpoint: WebSocketEndpoint,
        subprotocol: String,
        eventLoopGroup: EventLoopGroup? = nil
    ) async throws -> NIOWebSocketConnection {
        let group = eventLoopGroup ?? MultiThreadedEventLoopGroup(numberOfThreads: 1)
        let ownsGroup = (eventLoopGroup == nil)

        var streamContinuation: AsyncStream<WebSocketMessage>.Continuation!
        let stream = AsyncStream<WebSocketMessage> { cont in
            streamContinuation = cont
        }

        let upgradePromise = group.next().makePromise(of: String?.self)
        let wsKeyBytes = (0..<16).map { _ in UInt8.random(in: 0...255) }
        let wsKey = Data(wsKeyBytes).base64EncodedString()

        let wsHandler = WebSocketInboundHandler(continuation: streamContinuation)
        let wsHandlerBox = UncheckedSendableBox(wsHandler)
        let upgrader = NIOWebSocketClientUpgrader(
            requestKey: wsKey,
            maxFrameSize: 16 * 1024 * 1024,
            automaticErrorHandling: true,
            upgradePipelineHandler: { channel, responseHead in
                let proto = responseHead.headers.first(name: "Sec-WebSocket-Protocol")
                upgradePromise.succeed(proto)
                return channel.eventLoop.makeCompletedFuture {
                    try channel.pipeline.syncOperations.addHandler(wsHandlerBox.value)
                }
            }
        )

        let httpHandler = HTTPUpgradeRequestHandler(
            path: endpoint.requestURI,
            host: endpoint.hostHeader,
            subprotocol: subprotocol,
            upgradePromise: upgradePromise
        )
        let upgraderBox = UncheckedSendableBox(upgrader)
        let httpHandlerBox = UncheckedSendableBox(httpHandler)

        let bootstrap = ClientBootstrap(group: group)
            .channelOption(ChannelOptions.socketOption(.so_reuseaddr), value: 1)
            .channelInitializer { channel in
                let upgradeHandler = NIOHTTPClientUpgradeHandler(
                    upgraders: [upgraderBox.value],
                    httpEncoder: HTTPRequestEncoder(),
                    extraHTTPHandlers: [],
                    upgradeCompletionHandler: { _ in
                        channel.pipeline.syncOperations.removeHandler(httpHandlerBox.value, promise: nil)
                    }
                )
                return channel.eventLoop.makeCompletedFuture {
                    let sync = channel.pipeline.syncOperations
                    try sync.addHandler(HTTPRequestEncoder())
                    try sync.addHandler(ByteToMessageHandler(HTTPResponseDecoder(leftOverBytesStrategy: .forwardBytes)))
                    try sync.addHandler(upgradeHandler)
                    try sync.addHandler(httpHandlerBox.value)
                }
            }

        do {
            let channel: Channel
            switch endpoint {
            case .unix(let socketPath, _):
                channel = try await bootstrap.connect(unixDomainSocketPath: socketPath).get()
            case .tcp(let host, let port, _, _):
                channel = try await bootstrap.connect(host: host, port: port).get()
            }

            let negotiated = try await upgradePromise.futureResult.get()
            return NIOWebSocketConnection(
                group: group,
                ownsGroup: ownsGroup,
                channel: channel,
                negotiatedSubprotocol: negotiated,
                messages: stream,
                continuation: streamContinuation
            )
        } catch {
            streamContinuation.finish()
            if ownsGroup {
                try? await group.shutdownGracefully()
            }
            throw error
        }
    }

    public func sendText(_ text: String) async throws {
        guard let channel else { throw WebSocketClientError.notConnected }
        var buf = channel.allocator.buffer(capacity: text.utf8.count)
        buf.writeString(text)
        let frame = WebSocketFrame(fin: true, opcode: .text, maskKey: Self.randomMaskKey(), data: buf)
        try await channel.writeAndFlush(frame).get()
    }

    public func sendBinary(_ data: Data) async throws {
        guard let channel else { throw WebSocketClientError.notConnected }
        var buf = channel.allocator.buffer(capacity: data.count)
        buf.writeBytes(data)
        let frame = WebSocketFrame(fin: true, opcode: .binary, maskKey: Self.randomMaskKey(), data: buf)
        try await channel.writeAndFlush(frame).get()
    }

    public func close(code: WebSocketErrorCode = .normalClosure, reason: String = "") async {
        guard let channel else { return }
        self.channel = nil
        var buf = channel.allocator.buffer(capacity: 2 + reason.utf8.count)
        buf.write(webSocketErrorCode: code)
        if !reason.isEmpty {
            buf.writeString(reason)
        }
        let frame = WebSocketFrame(fin: true, opcode: .connectionClose, maskKey: Self.randomMaskKey(), data: buf)
        _ = try? await channel.writeAndFlush(frame).get()
        try? await channel.close().get()
        continuation.finish()
        if ownsGroup {
            try? await group.shutdownGracefully()
        }
    }

    /// Abruptly closes the underlying TCP/Unix socket without sending a WS close frame
    /// (used to test forced disconnect + zero-byte-loss RESUME).
    public func forceDisconnect() async {
        guard let channel else { return }
        self.channel = nil
        try? await channel.close().get()
        continuation.finish()
        if ownsGroup {
            try? await group.shutdownGracefully()
        }
    }

    private static func randomMaskKey() -> WebSocketMaskingKey {
        WebSocketMaskingKey([
            UInt8.random(in: 0...255),
            UInt8.random(in: 0...255),
            UInt8.random(in: 0...255),
            UInt8.random(in: 0...255),
        ])!
    }
}

private final class HTTPUpgradeRequestHandler: ChannelInboundHandler, RemovableChannelHandler, @unchecked Sendable {
    typealias InboundIn = HTTPClientResponsePart
    typealias OutboundOut = HTTPClientRequestPart

    private let path: String
    private let host: String
    private let subprotocol: String
    private let upgradePromise: EventLoopPromise<String?>

    init(path: String, host: String, subprotocol: String, upgradePromise: EventLoopPromise<String?>) {
        self.path = path
        self.host = host
        self.subprotocol = subprotocol
        self.upgradePromise = upgradePromise
    }

    func channelActive(context: ChannelHandlerContext) {
        // NIOHTTPClientUpgradeHandler + NIOWebSocketClientUpgrader add Connection,
        // Upgrade, Sec-WebSocket-Key, and Sec-WebSocket-Version automatically.
        var headers = HTTPHeaders()
        headers.add(name: "Host", value: host)
        headers.add(name: "Sec-WebSocket-Protocol", value: subprotocol)

        let head = HTTPRequestHead(version: .http1_1, method: .GET, uri: path, headers: headers)
        context.write(wrapOutboundOut(.head(head)), promise: nil)
        context.writeAndFlush(wrapOutboundOut(.end(nil)), promise: nil)
    }

    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        let part = unwrapInboundIn(data)
        if case .head(let response) = part {
            upgradePromise.fail(WebSocketClientError.upgradeFailed("HTTP \(response.status.code)"))
            context.close(promise: nil)
        }
    }

    func errorCaught(context: ChannelHandlerContext, error: Error) {
        upgradePromise.fail(error)
        context.close(promise: nil)
    }
}

private final class WebSocketInboundHandler: ChannelInboundHandler, @unchecked Sendable {
    typealias InboundIn = WebSocketFrame
    typealias OutboundOut = WebSocketFrame

    private let continuation: AsyncStream<WebSocketMessage>.Continuation
    private var fragmentOpcode: WebSocketOpcode?
    private var fragmentBuffer: ByteBuffer?

    init(continuation: AsyncStream<WebSocketMessage>.Continuation) {
        self.continuation = continuation
    }

    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        let frame = unwrapInboundIn(data)

        switch frame.opcode {
        case .ping:
            let copy = frame.unmaskedData
            let pong = WebSocketFrame(fin: true, opcode: .pong, maskKey: nil, data: copy)
            context.writeAndFlush(wrapOutboundOut(pong), promise: nil)
            return
        case .pong:
            return
        case .connectionClose:
            var d = frame.unmaskedData
            let code = d.readInteger(as: UInt16.self)
            let reason = d.readString(length: d.readableBytes) ?? ""
            continuation.yield(.closed(code: code, reason: reason))
            continuation.finish()
            context.close(promise: nil)
            return
        case .text, .binary:
            if frame.fin {
                emitComplete(opcode: frame.opcode, buffer: frame.unmaskedData)
            } else {
                fragmentOpcode = frame.opcode
                var buf = context.channel.allocator.buffer(capacity: frame.unmaskedData.readableBytes)
                var incoming = frame.unmaskedData
                buf.writeBuffer(&incoming)
                fragmentBuffer = buf
            }
        case .continuation:
            guard var buf = fragmentBuffer, let op = fragmentOpcode else { return }
            var incoming = frame.unmaskedData
            buf.writeBuffer(&incoming)
            if frame.fin {
                fragmentBuffer = nil
                fragmentOpcode = nil
                emitComplete(opcode: op, buffer: buf)
            } else {
                fragmentBuffer = buf
            }
        default:
            break
        }
    }

    private func emitComplete(opcode: WebSocketOpcode, buffer: ByteBuffer) {
        var buf = buffer
        if opcode == .text {
            let text = buf.readString(length: buf.readableBytes) ?? ""
            continuation.yield(.text(text))
        } else if opcode == .binary {
            let bytes = buf.readBytes(length: buf.readableBytes) ?? []
            continuation.yield(.binary(Data(bytes)))
        }
    }

    func channelInactive(context: ChannelHandlerContext) {
        continuation.finish()
        context.fireChannelInactive()
    }

    func errorCaught(context: ChannelHandlerContext, error: Error) {
        continuation.yield(.closed(code: nil, reason: error.localizedDescription))
        continuation.finish()
        context.close(promise: nil)
    }
}
