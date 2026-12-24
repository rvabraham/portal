import ClientCore
import Foundation
import XCTest

final class ClientCoreTests: XCTestCase {
    func testDataFrameHelloResumeAndWelcomeRoundTrip() throws {
        let rawToken = Data((0..<16).map { UInt8($0 + 1) })
        let token = try DataToken(raw: rawToken)

        let hello = DataFrameCodec.encodeHello(ticket: token)
        XCTAssertEqual(hello.count, 17)
        XCTAssertEqual(hello[0], 0x01)
        XCTAssertEqual(hello.subdata(in: 1..<17), rawToken)

        let resume = DataFrameCodec.encodeResume(token: token, appliedCount: 123456)
        XCTAssertEqual(resume.count, 25)
        XCTAssertEqual(resume[0], 0x02)
        XCTAssertEqual(resume.subdata(in: 1..<17), rawToken)

        var welcome = Data([0x81])
        welcome.append(rawToken)
        welcome.append(contentsOf: [0, 0, 0])
        var retMS = UInt32(60_000).littleEndian
        welcome.append(Data(bytes: &retMS, count: 4))
        var nonce = UInt64(0x1122334455667788).littleEndian
        welcome.append(Data(bytes: &nonce, count: 8))

        let decoded = try DataFrameCodec.decodeServerHandshake(welcome)
        guard case .success(let frame) = decoded else {
            return XCTFail("expected welcome frame")
        }
        XCTAssertEqual(frame.token, token)
        XCTAssertEqual(frame.retentionMS, 60_000)
        XCTAssertEqual(frame.nonce, 0x1122334455667788)

        let reject = Data([0x82, DataRejectReason.offsetOutsideRing.rawValue])
        guard case .failure(let reason) = try DataFrameCodec.decodeServerHandshake(reject) else {
            return XCTFail("expected reject frame")
        }
        XCTAssertEqual(reason, .offsetOutsideRing)
    }

    func testRex1FrameSplitting() {
        let apc = Data("\u{1b}_rex1;42;{\"type\":\"resize\",\"cols\":120,\"rows\":40,\"cell_width_px\":9,\"cell_height_px\":18}\u{1b}\\hello".utf8)
        let (controls, raw) = Rex1Codec.splitFrame(apc)
        XCTAssertEqual(controls.count, 1)
        XCTAssertEqual(controls[0].nonce, 42)
        XCTAssertEqual(controls[0].type, "resize")
        XCTAssertEqual(String(decoding: raw, as: UTF8.self), "hello")
    }

    func testAPIRevisionCompatibilityOracle() {
        XCTAssertEqual(PortalProtocol.apiRevision, 69)
        XCTAssertTrue(APIRevisionLog.isCompatible(serverMin: 0, serverMax: 57))
        XCTAssertTrue(APIRevisionLog.isCompatible(serverMin: 40, serverMax: 57))
        XCTAssertTrue(APIRevisionLog.isCompatible(serverMin: 0, serverMax: 64))
        XCTAssertTrue(APIRevisionLog.isCompatible(serverMin: 58, serverMax: 64))
        XCTAssertTrue(APIRevisionLog.isCompatible(serverMin: 0, serverMax: 65))
        XCTAssertTrue(APIRevisionLog.isCompatible(serverMin: 64, serverMax: 65))
        XCTAssertTrue(APIRevisionLog.isCompatible(serverMin: 0, serverMax: 69))
        XCTAssertTrue(APIRevisionLog.isCompatible(serverMin: 65, serverMax: 69))
        XCTAssertFalse(APIRevisionLog.isCompatible(serverMin: 900, serverMax: 999))
        XCTAssertNotNil(APIRevisionLog.compatibilityError(serverMin: 900, serverMax: 999))
    }

    /// Live end-to-end SwiftNIO-to-Go integration test.
    /// Runs whenever PORTAL_SERVER_BIN points at a built Go `portal` binary
    /// (always set in CI; skipped cleanly if unset locally).
    func testLiveSwiftNIOToGoServerSnapshotAndResume() async throws {
        guard let serverBin = ProcessInfo.processInfo.environment["PORTAL_SERVER_BIN"],
              !serverBin.isEmpty,
              FileManager.default.isExecutableFile(atPath: serverBin) else {
            throw XCTSkip("PORTAL_SERVER_BIN not set")
        }

        let tempRoot = FileManager.default.temporaryDirectory
            .appendingPathComponent("portal-m5-\(UUID().uuidString.prefix(8))", isDirectory: true)
        let runtimeDir = tempRoot.appendingPathComponent("run", isDirectory: true)
        let stateDir = tempRoot.appendingPathComponent("state", isDirectory: true)
        let configDir = tempRoot.appendingPathComponent("cfg", isDirectory: true)
        try FileManager.default.createDirectory(at: runtimeDir, withIntermediateDirectories: true)
        try FileManager.default.createDirectory(at: stateDir, withIntermediateDirectories: true)
        try FileManager.default.createDirectory(at: configDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempRoot) }

        let socketPath = runtimeDir.appendingPathComponent("portal/server.sock").path
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: serverBin)
        proc.arguments = ["server", "run", "--socket", socketPath, "--state-dir", stateDir.path]
        var env = ProcessInfo.processInfo.environment
        env["XDG_RUNTIME_DIR"] = runtimeDir.path
        env["REX_RUNTIME_DIR"] = runtimeDir.appendingPathComponent("portal").path
        env["XDG_STATE_HOME"] = stateDir.path
        env["XDG_CONFIG_HOME"] = configDir.path
        env["SHELL"] = "/bin/sh"
        proc.environment = env

        let logPipe = Pipe()
        proc.standardOutput = logPipe
        proc.standardError = logPipe
        try proc.run()
        defer {
            if proc.isRunning {
                proc.terminate()
                proc.waitUntilExit()
            }
        }

        // Wait for Unix socket to appear.
        var ready = false
        for _ in 0..<100 {
            if FileManager.default.fileExists(atPath: socketPath) {
                ready = true
                break
            }
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        XCTAssertTrue(ready, "Go portal server socket did not appear at \(socketPath)")

        let client = PortalClient(endpoint: .unix(socketPath: socketPath))
        let welcome = try await client.connect(autoReconnect: false)
        XCTAssertEqual(welcome.protocol, PortalProtocol.subprotocolControl)
        XCTAssertTrue(
            (57...PortalProtocol.apiRevision).contains(welcome.api_server_revision),
            "expected server revision in 57...\(PortalProtocol.apiRevision), got \(welcome.api_server_revision)"
        )

        let status = try await client.serverStatus()
        XCTAssertEqual(status.api_revision, welcome.api_server_revision)

        let created = try await client.createSession(label: "m5-live-test")
        let attached = try await client.attachSession(id: created.session_id)
        let blockID = try XCTUnwrap(
            attached.view.windows.first?.layers.first?.blocks.first?.block_id
        )

        let dataStream = try await client.openTerminalDataStream(
            sessionID: created.session_id,
            blockID: blockID
        )

        let pump = PacketPump(stream: dataStream.packets)
        await pump.start()
        var sawGhostSNP = false
        var sawResizeControl = false
        var collected = Data()

        // Drain initial GHOSTSNP snapshot + rex1 frames.
        for _ in 0..<12 {
            let next = await pump.next(timeoutSeconds: 3)
            guard let pkt = next else { break }
            switch pkt {
            case .snapshot(let snap):
                if snap.prefix(8) == PortalProtocol.snapshotMagic {
                    sawGhostSNP = true
                }
            case .control(let ctrl):
                if ctrl.type == "resize" { sawResizeControl = true }
            case .rawBytes(let bytes):
                collected.append(bytes)
            default:
                break
            }
            if sawGhostSNP && sawResizeControl { break }
        }
        XCTAssertTrue(sawGhostSNP, "expected GHOSTSNP snapshot on terminal data channel")
        XCTAssertTrue(sawResizeControl, "expected rex1 resize control frame on terminal data channel")

        // Send command #1 and verify output arrives.
        let marker1 = "PORTAL_M5_BEFORE_\(UUID().uuidString.prefix(6))"
        try await client.terminalWrite(sessionID: created.session_id, blockID: blockID, data: "echo \(marker1)\n")
        collected.append(await drainUntil(marker: marker1, pump: pump, timeoutSeconds: 5))
        XCTAssertTrue(String(decoding: collected, as: UTF8.self).contains(marker1), "missing marker1 in PTY output")

        let countBeforeDrop = await dataStream.appliedCount
        XCTAssertGreaterThan(countBeforeDrop, 0)

        // Force disconnect, write marker2 while disconnected, then RESUME.
        await dataStream.forceDisconnect()
        try await Task.sleep(nanoseconds: 150_000_000)

        let marker2 = "PORTAL_M5_AFTER_\(UUID().uuidString.prefix(6))"
        try await client.terminalWrite(sessionID: created.session_id, blockID: blockID, data: "echo \(marker2)\n")
        try await Task.sleep(nanoseconds: 250_000_000)

        try await dataStream.resume()
        let resumeCount = await dataStream.resumeCount
        XCTAssertEqual(resumeCount, 1)

        var replayed = Data()
        replayed.append(await drainUntil(marker: marker2, pump: pump, timeoutSeconds: 5))
        XCTAssertTrue(String(decoding: replayed, as: UTF8.self).contains(marker2), "RESUME missed marker2 bytes")

        await dataStream.close()
        await client.disconnect()
    }

    private func drainUntil(
        marker: String,
        pump: PacketPump,
        timeoutSeconds: TimeInterval
    ) async -> Data {
        var buffer = Data()
        let deadline = Date().addingTimeInterval(timeoutSeconds)
        while Date() < deadline {
            let remaining = max(0.1, deadline.timeIntervalSinceNow)
            guard let pkt = await pump.next(timeoutSeconds: remaining) else {
                break
            }
            if case .rawBytes(let bytes) = pkt {
                buffer.append(bytes)
                if String(decoding: buffer, as: UTF8.self).contains(marker) {
                    return buffer
                }
            }
        }
        return buffer
    }
}

private actor PacketPump {
    private let stream: AsyncStream<DataStreamPacket>
    private var buffer: [DataStreamPacket] = []
    private var waiter: CheckedContinuation<DataStreamPacket?, Never>?
    private var finished = false
    private var task: Task<Void, Never>?

    init(stream: AsyncStream<DataStreamPacket>) {
        self.stream = stream
    }

    func start() {
        guard task == nil else { return }
        let input = stream
        task = Task { [weak self] in
            for await pkt in input {
                await self?.enqueue(pkt)
            }
            await self?.finish()
        }
    }

    private func enqueue(_ pkt: DataStreamPacket) {
        if let cont = waiter {
            waiter = nil
            cont.resume(returning: pkt)
        } else {
            buffer.append(pkt)
        }
    }

    private func finish() {
        finished = true
        if let cont = waiter {
            waiter = nil
            cont.resume(returning: nil)
        }
    }

    private func cancelWaiter() {
        if let cont = waiter {
            waiter = nil
            cont.resume(returning: nil)
        }
    }

    func next(timeoutSeconds: TimeInterval) async -> DataStreamPacket? {
        if !buffer.isEmpty {
            return buffer.removeFirst()
        }
        if finished {
            return nil
        }
        let timer = Task {
            try? await Task.sleep(nanoseconds: UInt64(timeoutSeconds * 1_000_000_000))
            if !Task.isCancelled {
                self.cancelWaiter()
            }
        }
        let result = await withCheckedContinuation { (cont: CheckedContinuation<DataStreamPacket?, Never>) in
            if !buffer.isEmpty {
                cont.resume(returning: buffer.removeFirst())
            } else if finished {
                cont.resume(returning: nil)
            } else {
                waiter = cont
            }
        }
        timer.cancel()
        return result
    }
}
