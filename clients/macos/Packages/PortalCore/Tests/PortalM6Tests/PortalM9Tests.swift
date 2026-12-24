import Actions
import ClientCore
import Features
import Foundation
import Settings
import Sync
import XCTest

private actor MockBlockOpenTransport: BlockOpenTransport {
    var creators: [BlockCreatorInfo]
    var probeHandler: @Sendable (String, String, [OpenItemInput], Int) async throws -> ViewerOpenResponse
    var openHandler: @Sendable (SessionOpenItemsRequest) async throws -> SessionOpenItemsResponse
    var selectedResponse: FSSelectedResponse
    private(set) var openCalls: [SessionOpenItemsRequest] = []
    private(set) var probedFlavors: [String] = []

    init(
        creators: [BlockCreatorInfo],
        selectedResponse: FSSelectedResponse = FSSelectedResponse(items: nil),
        probeHandler: @escaping @Sendable (String, String, [OpenItemInput], Int) async throws -> ViewerOpenResponse = { _, _, _, _ in
            ViewerOpenResponse(declined: false)
        },
        openHandler: @escaping @Sendable (SessionOpenItemsRequest) async throws -> SessionOpenItemsResponse = { req in
            SessionOpenItemsResponse(block_id: "blk-new", flavor: req.with ?? PortalProtocol.flavorViewerFile, mime: "text/csv", revision: 42)
        }
    ) {
        self.creators = creators
        self.selectedResponse = selectedResponse
        self.probeHandler = probeHandler
        self.openHandler = openHandler
    }

    func listCreators() async throws -> [BlockCreatorInfo] { creators }

    func openItems(_ request: SessionOpenItemsRequest) async throws -> SessionOpenItemsResponse {
        openCalls.append(request)
        return try await openHandler(request)
    }

    func fsSelected(sessionID: String, blockID: String) async throws -> FSSelectedResponse {
        selectedResponse
    }

    func probeOpen(sessionID: String, flavor: String, items: [OpenItemInput], index: Int) async throws -> ViewerOpenResponse {
        probedFlavors.append(flavor)
        return try await probeHandler(sessionID, flavor, items, index)
    }
}

private actor MockDropContentTransport: DropContentTransport {
    let dragResponse: BlockDragResponse
    let dropResponse: BlockDropResponse
    let streamBytesByRef: [String: Int]
    private(set) var receivedDropItems: [DragDropItem] = []
    private(set) var receivedDropAt: DropCell?
    private(set) var streamedTransfers: [(sourceRef: String, targetRef: String)] = []

    init(
        dragResponse: BlockDragResponse,
        dropResponse: BlockDropResponse,
        streamBytesByRef: [String: Int] = [:]
    ) {
        self.dragResponse = dragResponse
        self.dropResponse = dropResponse
        self.streamBytesByRef = streamBytesByRef
    }

    func drag(sessionID: String, blockID: String, at: DropCell) async throws -> BlockDragResponse {
        dragResponse
    }

    func drop(sessionID: String, blockID: String, at: DropCell?, items: [DragDropItem]) async throws -> BlockDropResponse {
        receivedDropAt = at
        receivedDropItems = items
        return dropResponse
    }

    func streamContent(
        sessionID: String,
        sourceBlockID: String,
        sourceRef: String,
        targetBlockID: String,
        targetRef: String
    ) async throws -> Int {
        streamedTransfers.append((sourceRef, targetRef))
        return streamBytesByRef[sourceRef] ?? 0
    }
}

final class PortalM9Tests: XCTestCase {
    // MARK: - Rev 64 Wire Types & Open Claims

    func testDecodeBlockCreatorWithOpenClaimsAndViewerMetadata() throws {
        let json = """
        {
          "creators": [
            {
              "name": "com.superlogical.viewer",
              "title": "Viewer",
              "host_id": "host-a",
              "flavors": [
                {
                  "name": "file",
                  "flavor": "com.superlogical.viewer.file",
                  "title": "Viewer",
                  "ui": ["terminal"],
                  "drop": ["file", "directory", "text/plain"],
                  "open": [{"types": ["*/*"], "rank": "fallback", "many": true}]
                }
              ]
            },
            {
              "name": "com.example.csv",
              "flavors": [
                {
                  "name": "grid",
                  "flavor": "com.example.csv.grid",
                  "ui": ["terminal"],
                  "open": [{"types": ["text/csv"], "rank": "unknown_rank"}]
                }
              ]
            }
          ]
        }
        """
        let decoded = try JSONDecoder().decode(BlockCreatorListResponse.self, from: Data(json.utf8))
        XCTAssertEqual(decoded.creators.count, 2)
        let viewer = try XCTUnwrap(decoded.creators.first?.flavors.first)
        XCTAssertTrue(viewer.supportsTerminalUI)
        XCTAssertEqual(viewer.dropTypes, ["file", "directory", "text/plain"])
        XCTAssertEqual(viewer.open?.first?.effectiveRank, "fallback")
        XCTAssertEqual(viewer.open?.first?.acceptsMany, true)

        let csvFlavor = try XCTUnwrap(decoded.creators.last?.flavors.first)
        XCTAssertEqual(csvFlavor.open?.first?.effectiveRank, "default")
        XCTAssertEqual(csvFlavor.open?.first?.acceptsMany, false)
    }

    // MARK: - BlockIconResolver

    func testBlockIconResolverDistinctSymbolsAndBadges() {
        let shell = BlockIconResolver.resolve(creatorName: PortalProtocol.creatorTerminal, flavor: PortalProtocol.flavorTerminalShell)
        XCTAssertTrue(shell.isTerminalShell)
        XCTAssertFalse(shell.isCustomPlugin)
        XCTAssertEqual(shell.systemName, "terminal.fill")

        let fs = BlockIconResolver.resolve(creatorName: PortalProtocol.creatorFS, flavor: PortalProtocol.flavorFSBrowser)
        XCTAssertFalse(fs.isTerminalShell)
        XCTAssertEqual(fs.systemName, "folder.fill")
        XCTAssertEqual(fs.badgeLabel, "Files")

        let viewer = BlockIconResolver.resolve(creatorName: PortalProtocol.creatorViewer, flavor: PortalProtocol.flavorViewerFile)
        XCTAssertEqual(viewer.systemName, "doc.text.magnifyingglass")
        XCTAssertEqual(viewer.badgeLabel, "Viewer")

        let mic = BlockIconResolver.resolve(creatorName: PortalProtocol.creatorAudio, flavor: "com.superlogical.audio.microphone")
        XCTAssertEqual(mic.systemName, "mic.fill")

        let tunnel = BlockIconResolver.resolve(creatorName: PortalProtocol.creatorTunnel, flavor: "com.superlogical.tunnel.dial")
        XCTAssertEqual(tunnel.systemName, "arrow.left.arrow.right.circle.fill")

        let guide = BlockIconResolver.resolve(creatorName: PortalProtocol.creatorOnboarding, flavor: "com.superlogical.onboarding.onboarding")
        XCTAssertEqual(guide.systemName, "sparkles")

        let custom = BlockIconResolver.resolve(creatorName: "com.acme.deploy", flavor: "com.acme.deploy.dashboard")
        XCTAssertTrue(custom.isCustomPlugin)
        XCTAssertEqual(custom.systemName, "cloud.fill")
        XCTAssertEqual(custom.badgeLabel, "Dashboard")

        XCTAssertEqual(BlockIconResolver.iconForItem(kind: "directory", name: "src"), "folder.fill")
        XCTAssertEqual(BlockIconResolver.iconForItem(kind: "file", name: "data.csv", mime: "text/csv"), "tablecells")
        XCTAssertEqual(BlockIconResolver.iconForItem(kind: "file", name: "cfg.json", mime: "application/json"), "curlybraces")
        XCTAssertEqual(BlockIconResolver.iconForItem(kind: "file", name: "shot.png", mime: "image/png"), "photo")
    }

    // MARK: - BlockOpenScheduler (`session.open_items` + `fs.selected`)

    func testBlockOpenSchedulerSpecificityRankingDeclineFallbackAndRefusal() async throws {
        let creators = [
            BlockCreatorInfo(name: "com.superlogical.viewer", flavors: [
                BlockCreatorFlavorInfo(name: "file", flavor: PortalProtocol.flavorViewerFile, open: [
                    FlavorOpenClaim(types: ["*/*"], rank: "fallback", many: true),
                ]),
            ]),
            BlockCreatorInfo(name: "com.acme.text", flavors: [
                BlockCreatorFlavorInfo(name: "editor", flavor: "com.acme.text.editor", open: [
                    FlavorOpenClaim(types: ["text/*"], rank: "default", many: false),
                ]),
            ]),
            BlockCreatorInfo(name: "com.acme.csv", flavors: [
                BlockCreatorFlavorInfo(name: "grid", flavor: "com.acme.csv.grid", open: [
                    FlavorOpenClaim(types: ["text/csv"], rank: "fallback", many: false),
                ]),
            ]),
        ]

        // Specificity MUST beat rank: text/csv (fallback) > text/* (default) > */* (fallback).
        let ranked = BlockOpenScheduler.rankCandidates(forMIME: "text/csv", creators: creators)
        XCTAssertEqual(ranked.map(\.flavor), [
            "com.acme.csv.grid",
            "com.acme.text.editor",
            PortalProtocol.flavorViewerFile,
        ])

        // Declined candidate falls back to next match.
        let fallbackTransport = MockBlockOpenTransport(creators: creators) { _, flavor, _, _ in
            ViewerOpenResponse(declined: flavor == "com.acme.csv.grid")
        }
        let fallbackScheduler = BlockOpenScheduler(transport: fallbackTransport)
        let resp = try await fallbackScheduler.probeAndOpen(
            sessionID: "s1",
            items: [OpenItemInput(kind: "file", name: "report.csv", path: "/tmp/report.csv")],
            mime: "text/csv"
        )
        XCTAssertEqual(resp.flavor, "com.acme.text.editor")
        let probed = await fallbackTransport.probedFlavors
        XCTAssertEqual(probed, ["com.acme.csv.grid", "com.acme.text.editor"])

        // Refused error stops immediately without trying fallback flavors.
        let refusedTransport = MockBlockOpenTransport(creators: creators) { _, flavor, _, _ in
            if flavor == "com.acme.csv.grid" {
                throw ControlResponseError(code: "refused", message: "corrupted CSV header")
            }
            return ViewerOpenResponse(declined: false)
        }
        let refusedScheduler = BlockOpenScheduler(transport: refusedTransport)
        do {
            _ = try await refusedScheduler.probeAndOpen(
                sessionID: "s1",
                items: [OpenItemInput(kind: "file", name: "bad.csv", path: "/tmp/bad.csv")],
                mime: "text/csv"
            )
            XCTFail("expected refusal error")
        } catch let err as BlockOpenError {
            XCTAssertEqual(err, .refused(flavor: "com.acme.csv.grid", message: "corrupted CSV header"))
        }
        let refusedProbes = await refusedTransport.probedFlavors
        XCTAssertEqual(refusedProbes, ["com.acme.csv.grid"])

        // Idempotency key deduplicates calls; cancelAll rejects subsequent opens.
        let idemTransport = MockBlockOpenTransport(creators: creators)
        let idemScheduler = BlockOpenScheduler(transport: idemTransport)
        let req = SessionOpenItemsRequest(
            session_id: "s1",
            items: [OpenItemInput(kind: "file", name: "a.csv", path: "/tmp/a.csv")],
            idempotency_key: "key-123"
        )
        _ = try await idemScheduler.open(req)
        _ = try await idemScheduler.open(req)
        let openCallCount = await idemTransport.openCalls.count
        XCTAssertEqual(openCallCount, 1)

        await idemScheduler.cancelAll(reason: "socket closed")
        do {
            _ = try await idemScheduler.open(SessionOpenItemsRequest(
                session_id: "s1",
                items: [OpenItemInput(kind: "file", name: "b.csv", path: "/tmp/b.csv")]
            ))
            XCTFail("expected cancellation error")
        } catch let err as BlockOpenError {
            XCTAssertEqual(err, .cancelled(reason: "socket closed"))
        }
    }

    func testFSSelectedOpensItemViaSessionOpenItems() async throws {
        let transport = MockBlockOpenTransport(
            creators: [],
            selectedResponse: FSSelectedResponse(items: [
                FSSelectedItem(kind: "file", name: "metrics.csv", path: "/code/metrics.csv", mime: "text/csv", size: 48211),
            ])
        )
        let scheduler = BlockOpenScheduler(transport: transport)
        let result = try await scheduler.openSelectedFromFSBrowser(
            sessionID: "sess-1",
            browserBlockID: "blk-fs",
            hostID: "host-1",
            direction: "horizontal"
        )
        XCTAssertNotNil(result)
        let calls = await transport.openCalls
        XCTAssertEqual(calls.count, 1)
        XCTAssertEqual(calls[0].opener, "blk-fs")
        XCTAssertEqual(calls[0].direction, "horizontal")
        XCTAssertEqual(calls[0].items.first?.path, "/code/metrics.csv")
        XCTAssertEqual(calls[0].items.first?.host_id, "host-1")
    }

    // MARK: - BlockDrag, BlockDrop & DropContentSender

    func testBlockDropPathRulesNeverForwardRefAnd64KiBCap() throws {
        let source = [
            BlockDrag.Item(
                kind: "file",
                name: "report.pdf",
                mime: "application/pdf",
                size: 1024,
                path: "/home/dev/report.pdf",
                inlineData: Data("tiny".utf8),
                sourceRef: "drag:secret-source-ref"
            ),
        ]

        // Same host: path preserved, ref stripped.
        let sameHost = try BlockDrop.prepareItems(from: source, sourceHostID: "host-1", targetHostID: "host-1")
        XCTAssertEqual(sameHost.first?.path, "/home/dev/report.pdf")
        XCTAssertNil(sameHost.first?.ref)
        XCTAssertEqual(sameHost.first?.data, Data("tiny".utf8).base64EncodedString())

        // Cross host: BOTH path and ref stripped.
        let crossHost = try BlockDrop.prepareItems(from: source, sourceHostID: "host-1", targetHostID: "host-2")
        XCTAssertNil(crossHost.first?.path)
        XCTAssertNil(crossHost.first?.ref)

        // Missing host ID: treated as cross-host, path stripped.
        let missingHost = try BlockDrop.prepareItems(from: source, sourceHostID: nil, targetHostID: "host-1")
        XCTAssertNil(missingHost.first?.path)
        XCTAssertNil(missingHost.first?.ref)

        // Enforce 64 KiB total inline payload limit across all items.
        let oversized = [
            BlockDrag.Item(kind: "data", inlineData: Data(repeating: 0x41, count: 40_000)),
            BlockDrag.Item(kind: "data", inlineData: Data(repeating: 0x42, count: 30_000)),
        ]
        XCTAssertThrowsError(try BlockDrop.prepareItems(from: oversized, sourceHostID: "h1", targetHostID: "h1")) { err in
            guard case BlockDropError.inlineDataLimitExceeded(let total, let limit) = err else {
                return XCTFail("unexpected error: \(err)")
            }
            XCTAssertEqual(total, 70_000)
            XCTAssertEqual(limit, 65_536)
        }
    }

    func testDropContentSenderStreamsRequestedRefs() async throws {
        let transport = MockDropContentTransport(
            dragResponse: BlockDragResponse(items: [
                DragDropItem(kind: "file", name: "a.bin", mime: "application/octet-stream", size: 2048, path: "/src/a.bin", ref: "drag:ref-a"),
            ]),
            dropResponse: BlockDropResponse(send: [
                BlockDropSendEntry(item: 0, ref: "drop:target-a"),
            ]),
            streamBytesByRef: ["drag:ref-a": 2048]
        )
        let sender = DropContentSender(transport: transport)
        let outcome = try await sender.perform(
            query: BlockDrag.Query(sessionID: "s1", sourceBlockID: "blk-fs", sourceHostID: "host-a", at: BlockDrag.Cell(x: 4, y: 7)),
            target: BlockDrop.Target(sessionID: "s1", blockID: "blk-viewer", hostID: "host-b", at: DropCell(x: 2, y: 1))
        )
        XCTAssertEqual(outcome.droppedItemCount, 1)
        XCTAssertEqual(outcome.streamedItems, 1)
        XCTAssertEqual(outcome.totalBytesTransferred, 2048)

        let dropped = await transport.receivedDropItems
        XCTAssertNil(dropped.first?.path, "cross-host drop must omit source path")
        XCTAssertNil(dropped.first?.ref, "drop must never forward source ref")

        let transfers = await transport.streamedTransfers
        XCTAssertEqual(transfers.count, 1)
        XCTAssertEqual(transfers[0].sourceRef, "drag:ref-a")
        XCTAssertEqual(transfers[0].targetRef, "drop:target-a")
    }

    // MARK: - TarFileReader, DirectDataRouteFinder, NetworkPluginDialer

    func testUSTARTarFileReaderParsesAndRejectsUnsafePaths() throws {
        func makeTarHeader(name: String, size: Int, type: UInt8) -> Data {
            var block = Data(count: 512)
            block.replaceSubrange(0..<name.utf8.count, with: name.utf8)
            let octal = String(size, radix: 8)
            let padded = String(repeating: "0", count: max(0, 11 - octal.count)) + octal + "\0"
            block.replaceSubrange(124..<(124 + padded.utf8.count), with: padded.utf8)
            block[156] = type
            return block
        }

        var archive = Data()
        let body = Data("hello portal tar".utf8)
        archive.append(makeTarHeader(name: "dir/hello.txt", size: body.count, type: UInt8(ascii: "0")))
        archive.append(body)
        archive.append(Data(count: 512 - body.count))
        archive.append(Data(count: 1024)) // EOF zero blocks

        let reader: any TarFileReader = USTARTarFileReader()
        let entries = try reader.readEntries(from: archive)
        XCTAssertEqual(entries.count, 1)
        XCTAssertEqual(entries[0].path, "dir/hello.txt")
        XCTAssertEqual(entries[0].kind, .file)
        XCTAssertEqual(entries[0].data, body)

        var unsafe = makeTarHeader(name: "../escape.txt", size: 0, type: UInt8(ascii: "0"))
        unsafe.append(Data(count: 1024))
        XCTAssertThrowsError(try reader.readEntries(from: unsafe)) { err in
            XCTAssertEqual(err as? TarFileReaderError, .unsafePath("../escape.txt"))
        }
    }

    func testDirectDataRouteFinderAndNetworkPluginDialer() async throws {
        let expected = DirectDataRoute(hostID: "host-eu", scheme: "tailscale", address: "100.64.0.9:443", isDirect: true)
        let finder: any DirectDataRouteFinder = DefaultDirectDataRouteFinder(routesByHost: ["host-eu": expected])
        let found = await finder.findDirectRoute(for: "host-eu", dataRef: "upload:abc")
        XCTAssertEqual(found, expected)
        let missing = await finder.findDirectRoute(for: "host-unknown", dataRef: "upload:abc")
        XCTAssertNil(missing)

        let dialer: any NetworkPluginDialer = DefaultNetworkPluginDialer()
        XCTAssertTrue(dialer.supportedSchemes().contains("tailscale"))
        XCTAssertTrue(dialer.supportedSchemes().contains("pair"))
        let conn = try await dialer.dial(NetworkPluginDialRequest(scheme: "tailscale", target: "portal-eu:7443", hostID: "host-eu"))
        XCTAssertEqual(conn.pluginName, "portal-net-tailscale")

        do {
            _ = try await dialer.dial(NetworkPluginDialRequest(scheme: "unknown", target: "x"))
            XCTFail("expected unsupported scheme error")
        } catch let err as NetworkPluginDialError {
            XCTAssertEqual(err, .unsupportedScheme("unknown"))
        }
    }

    // MARK: - Plugin Lifecycle State Machine & ReleaseChannel Switcher

    @MainActor
    func testPluginLifecycleEventsAndRestartInPortalStore() throws {
        let store = PortalStore()
        let block = ViewBlock(block_id: "blk-p", label: "Deploy", creator_name: "com.acme.deploy", flavor: "com.acme.deploy.dashboard", ui: ["terminal"])
        store.blockTracker.registerBlock(blockID: block.block_id, creatorName: block.creator_name)

        // Backoff progression matches Rex: 2, 2, 4, 8, 16 seconds.
        XCTAssertEqual((1...5).map { BlockTracker.defaultBackoffSeconds(forAttempt: $0) }, [2, 2, 4, 8, 16])

        let crashJSON = try JSONEncoder().encode(PluginCrashedEvent(plugin: "com.acme.deploy", exit_code: 137, attempt: 3))
        store.applyControlEvent(ControlEvent(seq: 1, type: "plugin_crashed", rawJSON: crashJSON))
        guard case .pluginCrashed(let plugin, let attempt, let backoff, _) = store.blockTracker.status(for: "blk-p") else {
            return XCTFail("expected pluginCrashed status")
        }
        XCTAssertEqual(plugin, "com.acme.deploy")
        XCTAssertEqual(attempt, 3)
        XCTAssertEqual(backoff, 4)
        XCTAssertEqual(store.blockTracker.degradedPlugins.count, 1)

        let failJSON = try JSONEncoder().encode(PluginFailedEvent(plugin: "com.acme.deploy", attempts: 5, error: "crash loop"))
        store.applyControlEvent(ControlEvent(seq: 2, type: "plugin_failed", rawJSON: failJSON))
        guard case .pluginFailed = store.blockTracker.status(for: "blk-p") else {
            return XCTFail("expected pluginFailed status")
        }

        // Real PortalClient events wrap fields inside a top-level "payload" object.
        let envelopedCrash = Data(#"{"type":"event","seq":3,"payload":{"type":"plugin_crashed","plugin":"com.acme.deploy","exit_code":1,"attempt":2}}"#.utf8)
        store.applyControlEvent(ControlEvent(seq: 3, type: "plugin_crashed", rawJSON: envelopedCrash))
        guard case .pluginCrashed(let envPlugin, let envAttempt, let envBackoff, _) = store.blockTracker.status(for: "blk-p") else {
            return XCTFail("expected pluginCrashed from enveloped event")
        }
        XCTAssertEqual(envPlugin, "com.acme.deploy")
        XCTAssertEqual(envAttempt, 2)
        XCTAssertEqual(envBackoff, 2)

        let unavailJSON = try JSONEncoder().encode(BlockUnavailableEvent(block_id: "blk-p", reason: "restarting", message: "waiting for plugin"))
        store.applyControlEvent(ControlEvent(seq: 4, type: "block_unavailable", rawJSON: unavailJSON))
        guard case .unavailable = store.blockTracker.status(for: "blk-p") else {
            return XCTFail("expected unavailable status")
        }

        store.markPluginRestarting(name: "com.acme.deploy")
        XCTAssertEqual(store.blockTracker.pluginStates["com.acme.deploy"], .restarting)
        store.markPluginHealthy(name: "com.acme.deploy")
        XCTAssertEqual(store.blockTracker.status(for: "blk-p"), .healthy)
        XCTAssertTrue(store.blockTracker.degradedPlugins.isEmpty)
    }

    @MainActor
    func testReleaseChannelSwitcherAndFeedURLs() {
        let store = PortalStore()
        let settings = SettingsStore(loadFromDisk: false)
        let dispatcher = ActionDispatcher()
        let router = PortalActionRouter(store: store, settings: settings, dispatcher: dispatcher)
        _ = router

        for channel in ReleaseChannel.allCases {
            let res = dispatcher.dispatch("client.update.set_channel", args: ["channel": channel.rawValue])
            XCTAssertTrue(res.handled)
            XCTAssertEqual(store.updateConfig.channel, channel)
            XCTAssertEqual(store.updateConfig.activeFeedURL, channel.feedURL)
            XCTAssertEqual(settings.string(for: "app.version.update.channel"), channel.rawValue)
            XCTAssertTrue(channel.feedURL.hasPrefix("https://api.github.com/repos/rvabraham/portal/"))
        }

        // SettingsStore direct sync also updates PortalStore channel.
        store.applySetting(key: "app.version.update.channel", value: "snapshot")
        XCTAssertEqual(store.updateConfig.channel, .snapshot)
    }
}
