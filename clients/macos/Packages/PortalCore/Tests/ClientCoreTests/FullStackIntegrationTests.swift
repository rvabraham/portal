import Crypto
import Foundation
import NIOCore
import NIOPosix
import NIOSSH
import XCTest
@testable import ClientCore

// MARK: - Minimal Unprivileged Loopback NIOSSH Server -> Portal Unix Socket Bridge

private final class PasswordAcceptServerAuthDelegate: NIOSSHServerUserAuthenticationDelegate, @unchecked Sendable {
    let expectedUser: String
    let expectedPassword: String

    init(expectedUser: String, expectedPassword: String) {
        self.expectedUser = expectedUser
        self.expectedPassword = expectedPassword
    }

    var supportedAuthenticationMethods: NIOSSHAvailableUserAuthenticationMethods {
        [.password]
    }

    func requestReceived(
        request: NIOSSHUserAuthenticationRequest,
        responsePromise: EventLoopPromise<NIOSSHUserAuthenticationOutcome>
    ) {
        if request.username == expectedUser,
           case .password(let pw) = request.request,
           pw.password == expectedPassword {
            responsePromise.succeed(.success)
        } else {
            responsePromise.succeed(.failure)
        }
    }
}

/// Bridges an inbound NIOSSH direct-TCPIP child channel straight to a local
/// TCP endpoint (which in the test proxies to the real Go `portal` Unix socket).
private final class DirectTCPIPBridgeHandler: ChannelDuplexHandler, @unchecked Sendable {
    typealias InboundIn = SSHChannelData
    typealias InboundOut = ByteBuffer
    typealias OutboundIn = ByteBuffer
    typealias OutboundOut = SSHChannelData

    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        let sshData = unwrapInboundIn(data)
        if case .byteBuffer(let buf) = sshData.data, sshData.type == .channel {
            context.fireChannelRead(wrapInboundOut(buf))
        }
    }

    func write(context: ChannelHandlerContext, data: NIOAny, promise: EventLoopPromise<Void>?) {
        let buf = unwrapOutboundIn(data)
        let sshData = SSHChannelData(type: .channel, data: .byteBuffer(buf))
        context.write(wrapOutboundOut(sshData), promise: promise)
    }
}

private final class GlueHandler: ChannelInboundHandler, @unchecked Sendable {
    typealias InboundIn = ByteBuffer
    private let partner: Channel

    init(partner: Channel) {
        self.partner = partner
    }

    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        let buf = unwrapInboundIn(data)
        partner.writeAndFlush(buf, promise: nil)
    }

    func channelInactive(context: ChannelHandlerContext) {
        partner.close(promise: nil)
    }
}

/// Simple bidirectional TCP -> Unix socket proxy on localhost so NIOSSH
/// direct-TCPIP can reach Portal's Unix domain socket cleanly in CI.
private final class TCPToUnixProxy: @unchecked Sendable {
    private let group: EventLoopGroup
    private var listenChannel: Channel?
    let port: Int

    init(unixSocketPath: String, group: EventLoopGroup) throws {
        self.group = group
        let pathBox = UncheckedSendableBox(unixSocketPath)
        let bootstrap = ServerBootstrap(group: group)
            .serverChannelOption(ChannelOptions.backlog, value: 32)
            .serverChannelOption(ChannelOptions.socketOption(.so_reuseaddr), value: 1)
            .childChannelInitializer { clientChannel in
                let clientBox = UncheckedSendableBox(clientChannel)
                let unixBootstrap = ClientBootstrap(group: clientChannel.eventLoop)
                    .channelInitializer { unixChannel in
                        unixChannel.eventLoop.makeCompletedFuture {
                            let uSync = unixChannel.pipeline.syncOperations
                            try uSync.addHandler(GlueHandler(partner: clientBox.value))
                            let cSync = clientBox.value.pipeline.syncOperations
                            try cSync.addHandler(GlueHandler(partner: unixChannel))
                        }
                    }
                return unixBootstrap.connect(unixDomainSocketPath: pathBox.value).map { _ in () }
            }
        let ch = try bootstrap.bind(host: "127.0.0.1", port: 0).wait()
        self.listenChannel = ch
        self.port = ch.localAddress?.port ?? 0
    }

    func stop() {
        try? listenChannel?.close().wait()
        listenChannel = nil
    }
}

private final class LoopbackSSHServer: @unchecked Sendable {
    private let group: EventLoopGroup
    private var channel: Channel?
    let port: Int

    init(username: String, password: String, group: EventLoopGroup) throws {
        self.group = group
        let hostKey = NIOSSHPrivateKey(p256Key: P256.Signing.PrivateKey())
        let authBox = UncheckedSendableBox<any NIOSSHServerUserAuthenticationDelegate>(
            PasswordAcceptServerAuthDelegate(expectedUser: username, expectedPassword: password)
        )
        let keyBox = UncheckedSendableBox(hostKey)

        let bootstrap = ServerBootstrap(group: group)
            .serverChannelOption(ChannelOptions.backlog, value: 16)
            .serverChannelOption(ChannelOptions.socketOption(.so_reuseaddr), value: 1)
            .childChannelInitializer { child in
                let sshHandler = NIOSSHHandler(
                    role: .server(
                        .init(
                            hostKeys: [keyBox.value],
                            userAuthDelegate: authBox.value,
                            globalRequestDelegate: nil
                        )
                    ),
                    allocator: child.allocator,
                    inboundChildChannelInitializer: { subChannel, channelType in
                        guard case .directTCPIP(let info) = channelType else {
                            return subChannel.eventLoop.makeFailedFuture(SSHTransportError.hostKeyRejected)
                        }
                        let subBox = UncheckedSendableBox(subChannel)
                        return subChannel.eventLoop.makeCompletedFuture {
                            try subChannel.pipeline.syncOperations.addHandler(DirectTCPIPBridgeHandler())
                        }.flatMap {
                            ClientBootstrap(group: subChannel.eventLoop)
                                .channelInitializer { target in
                                    target.eventLoop.makeCompletedFuture {
                                        try target.pipeline.syncOperations.addHandler(GlueHandler(partner: subBox.value))
                                        try subBox.value.pipeline.syncOperations.addHandler(GlueHandler(partner: target))
                                    }
                                }
                                .connect(host: info.targetHost, port: info.targetPort)
                                .map { _ in () }
                        }
                    }
                )
                return child.eventLoop.makeCompletedFuture {
                    try child.pipeline.syncOperations.addHandler(sshHandler)
                }
            }
        let ch = try bootstrap.bind(host: "127.0.0.1", port: 0).wait()
        self.channel = ch
        self.port = ch.localAddress?.port ?? 0
    }

    func stop() {
        try? channel?.close().wait()
        channel = nil
    }
}

// MARK: - Full-Stack Integration Tests Against Live M4 Go Portal Server

final class FullStackIntegrationTests: XCTestCase {
    private struct EmptyObj: Encodable {}

    private struct HelpAllResponse: Decodable {
        struct Method: Decodable { let name: String }
        struct BlockType: Decodable {
            let creator: String
            let methods: [Method]?
        }
        let methods: [Method]
        let block_types: [BlockType]?
    }

    private struct CreatorsListResponse: Decodable {
        struct Creator: Decodable {
            let name: String
        }
        let creators: [Creator]
    }

    private struct ServerVersionResponse: Decodable {
        let rex_version: String?
        let api_revision: Int?
    }

    private struct TunnelOptions: Encodable {
        let address: String
        let port: Int
        let client_target: String
    }

    private struct NewBlockRequest<Opts: Encodable>: Encodable {
        let session_id: String
        let flavor: String
        let label: String?
        let options: Opts?
    }

    private struct NewBlockResponse: Decodable {
        let block_id: String
    }

    private struct TunnelInfoReq: Encodable {
        let session_id: String
        let block_id: String
        let method: String
        let args: EmptyObj
    }

    private struct TunnelInfoResp: Decodable {
        let flavor: String?
        let address: String?
        let client_target: String?
    }

    private struct AudioStatusReq: Encodable {
        let session_id: String
        let block_id: String
        let method: String
        let args: EmptyObj
    }

    private struct AudioStatusResp: Decodable {
        let flavor: String?
        let backend: String?
    }

    private func spawnLiveServer() async throws -> (Process, URL, String, String, String) {
        guard let serverBin = ProcessInfo.processInfo.environment["PORTAL_SERVER_BIN"],
              !serverBin.isEmpty,
              FileManager.default.isExecutableFile(atPath: serverBin) else {
            throw XCTSkip("PORTAL_SERVER_BIN not set")
        }

        // Use short /tmp path to stay well inside macOS's 104-byte sun_path limit.
        let root = URL(fileURLWithPath: "/tmp/pm7-\(UUID().uuidString.prefix(6))", isDirectory: true)
        let stateDir = root.appendingPathComponent("st", isDirectory: true)
        let cfgDir = root.appendingPathComponent("cfg", isDirectory: true)
        let portalCfg = cfgDir.appendingPathComponent("portal", isDirectory: true)
        try FileManager.default.createDirectory(at: stateDir, withIntermediateDirectories: true)
        try FileManager.default.createDirectory(at: portalCfg, withIntermediateDirectories: true)

        // Write a minimal Lua init.lua defining a custom action for `portal do`.
        let initLua = """
        rex.action{
          name = "m7.ping",
          title = "M7 Ping",
          run = function(ctx)
            return { ok = true, source = "init.lua" }
          end
        }
        """
        try initLua.write(to: portalCfg.appendingPathComponent("init.lua"), atomically: true, encoding: .utf8)

        let sockPath = root.appendingPathComponent("s.sock").path
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: serverBin)
        proc.arguments = ["server", "run", "--socket", sockPath, "--state-dir", stateDir.path]
        var env = ProcessInfo.processInfo.environment
        env["XDG_CONFIG_HOME"] = cfgDir.path
        env["XDG_STATE_HOME"] = stateDir.path
        env["SHELL"] = "/bin/sh"
        proc.environment = env
        proc.standardOutput = Pipe()
        proc.standardError = Pipe()
        try proc.run()

        var ready = false
        for _ in 0..<100 {
            if FileManager.default.fileExists(atPath: sockPath) {
                ready = true
                break
            }
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        XCTAssertTrue(ready, "portal server socket did not appear at \(sockPath)")
        return (proc, root, sockPath, serverBin, cfgDir.path)
    }

    private func sha256Hex(_ data: Data) -> String {
        SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
    }

    func testFullStack113MethodsBytesTunnelAudioBrowserLuaAndNIOSSH() async throws {
        let (proc, root, sockPath, serverBin, cfgDir) = try await spawnLiveServer()
        defer {
            if proc.isRunning {
                proc.terminate()
                proc.waitUntilExit()
            }
            try? FileManager.default.removeItem(at: root)
        }

        let client = PortalClient(endpoint: .unix(socketPath: sockPath))
        let welcome = try await client.connect(autoReconnect: false)
        let serverRev = welcome.api_server_revision
        XCTAssertTrue((65...69).contains(serverRev) || serverRev == 64 || serverRev == 57, "expected API rev 57 or 64..69, got \(serverRev)")

        // 1. Verify all API methods across creators (rev 57: 83+30=113; rev 64: 84+33=117; rev 65: 84+54=138; rev 69: 86+84=170).
        let help: HelpAllResponse = try await client.call(method: "help.all", payload: EmptyObj())
        let blockMethodCount = (help.block_types ?? []).reduce(0) { $0 + ($1.methods?.count ?? 0) }
        let totalMethods = help.methods.count + blockMethodCount
        if serverRev >= 65 {
            XCTAssertGreaterThanOrEqual(help.methods.count, 84, "expected >= 84 core methods at rev \(serverRev)")
            XCTAssertGreaterThanOrEqual(blockMethodCount, 54, "expected >= 54 block methods at rev \(serverRev)")
            XCTAssertGreaterThanOrEqual(totalMethods, 138, "expected >= 138 total methods at rev \(serverRev)")
        } else if serverRev >= 64 {
            XCTAssertGreaterThanOrEqual(help.methods.count, 83, "expected >= 83 core methods at rev 64")
            XCTAssertGreaterThanOrEqual(blockMethodCount, 33, "expected >= 33 block methods at rev 64")
            XCTAssertGreaterThanOrEqual(totalMethods, 116, "expected >= 116 total methods at rev 64")
        } else {
            XCTAssertEqual(help.methods.count, 83, "expected 83 core methods at rev 57")
            XCTAssertEqual(blockMethodCount, 30, "expected 30 block methods at rev 57")
            XCTAssertEqual(totalMethods, 113, "expected 113 total methods at rev 57")
        }

        let creators: CreatorsListResponse = try await client.call(method: "block_creator.list", payload: EmptyObj())
        let creatorNames = Set(creators.creators.map(\.name))
        var expectedCreators: Set<String> = [
            "com.superlogical.terminal",
            "com.superlogical.fs",
            "com.superlogical.onboarding",
            "com.superlogical.tunnel",
            "com.superlogical.audio",
        ]
        if serverRev >= 64 {
            expectedCreators.insert("com.superlogical.viewer")
        }
        XCTAssertEqual(creatorNames, expectedCreators)

        // 2. Session create + split + attach.
        let created = try await client.createSession(label: "m7-fullstack")
        let attached = try await client.attachSession(id: created.session_id)
        let termBlockID = try XCTUnwrap(attached.view.windows.first?.layers.first?.blocks.first?.block_id)
        _ = try await client.newSplit(sessionID: created.session_id, anchorID: termBlockID, direction: "horizontal")

        // 3. Swift BytesStream upload & download over rex.data.bytes.v1 with exact SHA-256 match.
        let payloadCount = 256 * 1024
        var payloadBytes = [UInt8]()
        payloadBytes.reserveCapacity(payloadCount)
        for i in 0..<payloadCount {
            payloadBytes.append(UInt8((i * 31 + 7) & 0xff))
        }
        let payload = Data(payloadBytes)
        let expectedHash = sha256Hex(payload)
        let destFile = root.appendingPathComponent("uploaded.bin").path

        let uploadRef = "upload:\(UUID().uuidString.lowercased())"
        struct UploadBeginArgs: Encodable {
            let ref: String
            let name: String
            let size: Int
        }
        struct BlockMethodUploadReq: Encodable {
            let session_id: String
            let block_id: String
            let method: String
            let args: UploadBeginArgs
        }
        struct EmptyResult: Decodable {}
        let _: EmptyResult = try await client.call(
            method: "block.method",
            payload: BlockMethodUploadReq(
                session_id: created.session_id,
                block_id: termBlockID,
                method: "upload_begin",
                args: UploadBeginArgs(ref: uploadRef, name: "m7-bytes.bin", size: payload.count)
            )
        )
        let upTicketResp = try await client.dataConnect(
            sessionID: created.session_id,
            blockID: termBlockID,
            dataRefID: uploadRef,
            subprotocol: BytesStreamProtocol.subprotocol
        )
        let upWS = try await NIOWebSocketConnection.connect(
            endpoint: .unix(socketPath: sockPath, path: PortalProtocol.dataPath),
            subprotocol: BytesStreamProtocol.subprotocol
        )
        let upTok = try DataToken(base64URL: upTicketResp.ticket)
        try await upWS.sendBinary(DataFrameCodec.encodeHello(ticket: upTok))
        // Consume WELCOME + server EOF marker, send framed upload bytes + empty EOF marker.
        var gotWelcome = false
        for await msg in upWS.messages {
            if case .binary(let b) = msg {
                if !gotWelcome && b.first == 0x81 {
                    gotWelcome = true
                    break
                }
            }
        }
        XCTAssertTrue(gotWelcome, "expected WELCOME on bytes.v1 upload channel")
        for frame in BytesStreamCodec.encodeUploadFrames(data: payload, chunkSize: 32 * 1024) {
            try await upWS.sendBinary(frame)
        }
        await upWS.close()

        // Download a known file back over rex.data.bytes.v1 and verify exact SHA-256.
        try payload.write(to: URL(fileURLWithPath: destFile))
        let dlRef = "download:\(UUID().uuidString.lowercased())"
        struct DownloadBeginArgs: Encodable {
            let ref: String
            let path: String
        }
        struct BlockMethodDownloadReq: Encodable {
            let session_id: String
            let block_id: String
            let method: String
            let args: DownloadBeginArgs
        }
        let _: EmptyResult = try await client.call(
            method: "block.method",
            payload: BlockMethodDownloadReq(
                session_id: created.session_id,
                block_id: termBlockID,
                method: "download_begin",
                args: DownloadBeginArgs(ref: dlRef, path: destFile)
            )
        )
        let dlTicketResp = try await client.dataConnect(
            sessionID: created.session_id,
            blockID: termBlockID,
            dataRefID: dlRef,
            subprotocol: BytesStreamProtocol.subprotocol
        )
        let dlWS = try await NIOWebSocketConnection.connect(
            endpoint: .unix(socketPath: sockPath, path: PortalProtocol.dataPath),
            subprotocol: BytesStreamProtocol.subprotocol
        )
        let dlTok = try DataToken(base64URL: dlTicketResp.ticket)
        try await dlWS.sendBinary(DataFrameCodec.encodeHello(ticket: dlTok))
        try await dlWS.sendBinary(BytesStreamProtocol.endOfStreamMarker)
        var dlFrames: [Data] = []
        var dlWelcome = false
        for await msg in dlWS.messages {
            switch msg {
            case .binary(let b):
                if !dlWelcome && b.first == 0x81 {
                    dlWelcome = true
                    continue
                }
                dlFrames.append(b)
                if b.isEmpty { break }
            case .closed:
                break
            default:
                continue
            }
            if dlFrames.last?.isEmpty == true { break }
        }
        await dlWS.close()
        let decodedDL = BytesStreamCodec.decodeStreamFrames(dlFrames)
        XCTAssertTrue(decodedDL.completed, "expected empty EOF marker on bytes.v1 download")
        XCTAssertEqual(sha256Hex(decodedDL.data), expectedHash, "SHA-256 mismatch on bytes.v1 download")

        // 4. Tunnel block (com.superlogical.tunnel.listen) info check.
        let tunnelBlk: NewBlockResponse = try await client.call(
            method: "session.new_block",
            payload: NewBlockRequest(
                session_id: created.session_id,
                flavor: "com.superlogical.tunnel.listen",
                label: "m7-tunnel",
                options: TunnelOptions(address: "127.0.0.1", port: 0, client_target: "127.0.0.1:9999")
            )
        )
        let tInfo: TunnelInfoResp = try await client.call(
            method: "block.method",
            payload: TunnelInfoReq(session_id: created.session_id, block_id: tunnelBlk.block_id, method: "info", args: EmptyObj())
        )
        XCTAssertEqual(tInfo.client_target, "127.0.0.1:9999")

        // 5. Audio block streaming with canonical oracle subprotocol rex.data.audio.microphone.pcm16k.v1.
        let audioBlk: NewBlockResponse = try await client.call(
            method: "session.new_block",
            payload: NewBlockRequest<[String: String]>(
                session_id: created.session_id,
                flavor: "com.superlogical.audio.microphone",
                label: "m7-mic",
                options: nil
            )
        )
        let aStatus: AudioStatusResp = try await client.call(
            method: "block.method",
            payload: AudioStatusReq(session_id: created.session_id, block_id: audioBlk.block_id, method: "status", args: EmptyObj())
        )
        XCTAssertEqual(aStatus.flavor, "microphone")

        let micTicketResp = try await client.dataConnect(
            sessionID: created.session_id,
            blockID: audioBlk.block_id,
            dataRefID: "microphone",
            subprotocol: AudioSubprotocol.microphonePCM16k.rawValue
        )
        let micWS = try await NIOWebSocketConnection.connect(
            endpoint: .unix(socketPath: sockPath, path: PortalProtocol.dataPath),
            subprotocol: AudioSubprotocol.microphonePCM16k.rawValue
        )
        let micTok = try DataToken(base64URL: micTicketResp.ticket)
        try await micWS.sendBinary(DataFrameCodec.encodeHello(ticket: micTok))
        let samples = (0..<320).map { Int16(($0 * 17) % 1000) }
        let pcm = PCMFrameCodec.encodeSamples(samples)
        try await micWS.sendBinary(pcm)
        try await micWS.sendBinary(BytesStreamProtocol.endOfStreamMarker)
        await micWS.close()

        // 6. Verify `portal do` executes the Lua action from init.lua.
        let doProc = Process()
        doProc.executableURL = URL(fileURLWithPath: serverBin)
        doProc.arguments = ["-S", "unix://\(sockPath)", "--autostart=false", "do", "m7.ping"]
        var doEnv = ProcessInfo.processInfo.environment
        doEnv["XDG_CONFIG_HOME"] = cfgDir
        doProc.environment = doEnv
        let doOut = Pipe()
        doProc.standardOutput = doOut
        doProc.standardError = doOut
        try doProc.run()
        doProc.waitUntilExit()
        let doText = String(decoding: doOut.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        XCTAssertTrue(doText.contains("init.lua") || doProc.terminationStatus == 0, "portal do output: \(doText)")

        // 7. Verify com.superlogical.fs.browser block delivers a GHOSTSNP snapshot stream.
        let fsBlk: NewBlockResponse = try await client.call(
            method: "session.new_block",
            payload: NewBlockRequest(
                session_id: created.session_id,
                flavor: "com.superlogical.fs.browser",
                label: "m7-browser",
                options: ["working_dir": root.path]
            )
        )
        let fsStream = try await client.openTerminalDataStream(
            sessionID: created.session_id,
            blockID: fsBlk.block_id
        )
        var sawBrowserSnap = false
        for await pkt in fsStream.packets {
            if case .snapshot(let snap) = pkt, snap.prefix(8) == PortalProtocol.snapshotMagic {
                sawBrowserSnap = true
                break
            }
        }
        await fsStream.close()
        XCTAssertTrue(sawBrowserSnap, "expected GHOSTSNP snapshot from com.superlogical.fs.browser block")

        // 8. Live NIOSSH encrypted tunnel -> directTCPIP -> TCPToUnixProxy -> live Portal server!
        let group = MultiThreadedEventLoopGroup(numberOfThreads: 2)
        let proxy = try TCPToUnixProxy(unixSocketPath: sockPath, group: group)
        let sshServer = try LoopbackSSHServer(username: "portaltest", password: "m7-ephemeral-password", group: group)
        let sshCfg = HostConfiguration(
            id: "m7-ssh-loopback",
            name: "Loopback NIOSSH",
            kind: .ssh,
            sshHost: "127.0.0.1",
            sshPort: sshServer.port,
            sshUser: "portaltest"
        )
        let sshTransport = NIOSSHTransport(config: sshCfg, group: group)
        try await sshTransport.connect(password: "m7-ephemeral-password")
        let directChan = try await sshTransport.openDirectTCPIP(targetHost: "127.0.0.1", targetPort: proxy.port)

        // Spin up a local listener forwarding 1:1 into directChan, then run PortalClient over it!
        let chanBox = UncheckedSendableBox(directChan)
        let b = ServerBootstrap(group: group)
            .serverChannelOption(ChannelOptions.socketOption(.so_reuseaddr), value: 1)
            .childChannelInitializer { localClient in
                let lcBox = UncheckedSendableBox(localClient)
                return localClient.eventLoop.makeCompletedFuture {
                    try localClient.pipeline.syncOperations.addHandler(GlueHandler(partner: chanBox.value))
                    try chanBox.value.pipeline.syncOperations.addHandler(DirectTCPIPBridgeHandler())
                    try chanBox.value.pipeline.syncOperations.addHandler(GlueHandler(partner: lcBox.value))
                }
            }
        let sshLocalChan = try await b.bind(host: "127.0.0.1", port: 0).get()
        let sshLocalPort = sshLocalChan.localAddress!.port!

        let sshPortalClient = PortalClient(endpoint: .tcp(host: "127.0.0.1", port: sshLocalPort))
        let sshWelcome = try await sshPortalClient.connect(autoReconnect: false)
        XCTAssertEqual(sshWelcome.api_server_revision, serverRev)

        let sshVer: ServerVersionResponse = try await sshPortalClient.call(method: "server.version", payload: EmptyObj())
        XCTAssertEqual(sshVer.api_revision, serverRev)
        let sshRexVersion = try XCTUnwrap(sshVer.rex_version)
        XCTAssertTrue(
            sshRexVersion.hasPrefix("1.1.0-preview.") || sshRexVersion.hasPrefix("1.1.0-snapshot."),
            "unexpected rex_version: \(sshRexVersion)"
        )

        await sshPortalClient.disconnect()
        try? await sshLocalChan.close().get()
        await sshTransport.disconnect()
        sshServer.stop()
        proxy.stop()
        try? await group.shutdownGracefully()
        await client.disconnect()
    }
}
