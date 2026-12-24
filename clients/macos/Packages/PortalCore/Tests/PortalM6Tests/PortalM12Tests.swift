import Actions
import ClientCore
import Features
import Foundation
import Keymap
import Settings
import SplitEngine
import Sync
import XCTest

final class PortalM12Tests: XCTestCase {
    func testRev69ProtocolAndAll84BlockActions() {
        XCTAssertEqual(PortalProtocol.apiRevision, 69)
        XCTAssertEqual(PortalProtocol.apiMinRevision, 0)
        for rev in 66...69 {
            XCTAssertTrue(APIRevisionLog.milestones.contains { $0.revision == rev }, "Missing APIRevisionLog milestone \(rev)")
        }
        XCTAssertEqual(BlockActionCatalog.all.count, 84)
        XCTAssertEqual(Set(BlockActionCatalog.all.map(\.id)).count, 84)

        let expectedViewerActions = [
            "clear_filter", "close", "drop", "filter", "go_parent",
            "half_page_down", "half_page_up", "next_view", "open", "open_entry",
            "page_down", "page_up", "previous_view", "reload", "scroll_down",
            "scroll_left", "scroll_right", "scroll_to_bottom", "scroll_to_top", "scroll_up",
            "select_first", "select_last", "select_next", "select_previous", "shortcuts",
            "show_view", "toggle_header", "toggle_hex", "toggle_inspector", "toggle_line_numbers",
            "toggle_navigator", "toggle_wrap",
        ].map { "com.superlogical.viewer.\($0)" }

        for id in expectedViewerActions {
            XCTAssertNotNil(BlockActionCatalog.byID[id], "Missing rev 69 viewer action \(id)")
        }
    }

    @MainActor
    func testRev69ViewerActionRoutingAndRequiredArgValidation() {
        let store = PortalStore()
        let settings = SettingsStore(loadFromDisk: false)
        let dispatcher = ActionDispatcher()
        let callbacks = PortalActionCallbacks()
        var invoked: [(String, String, [String: String])] = []
        callbacks.onInvokeBlockMethod = { bid, method, args in
            invoked.append((bid, method, args))
        }
        let router = PortalActionRouter(store: store, settings: settings, dispatcher: dispatcher, callbacks: callbacks)
        router.install()

        let sess = store.createLocalSession(label: "viewer-test")
        let bid = sess.windows[0].splitTree.focusedPaneID!

        // Required arg validation
        XCTAssertFalse(dispatcher.dispatch("com.superlogical.viewer.filter", args: [:]).handled)
        XCTAssertFalse(dispatcher.dispatch("com.superlogical.viewer.show_view", args: [:]).handled)

        // Valid calls forward cleanly to callback
        XCTAssertTrue(dispatcher.dispatch("com.superlogical.viewer.filter", args: ["text": "oracle"]).handled)
        XCTAssertTrue(dispatcher.dispatch("com.superlogical.viewer.show_view", args: ["view": "hex"]).handled)
        XCTAssertTrue(dispatcher.dispatch("com.superlogical.viewer.toggle_hex", args: [:]).handled)
        XCTAssertTrue(dispatcher.dispatch("com.superlogical.viewer.select_next", args: [:]).handled)
        XCTAssertTrue(dispatcher.dispatch("com.superlogical.viewer.shortcuts", args: [:]).handled)

        XCTAssertEqual(invoked.count, 5)
        XCTAssertEqual(invoked[0].0, bid)
        XCTAssertEqual(invoked[0].1, "filter")
        XCTAssertEqual(invoked[1].1, "show_view")
        XCTAssertEqual(invoked[2].1, "toggle_hex")
        XCTAssertEqual(invoked[3].1, "select_next")
        XCTAssertEqual(invoked[4].1, "shortcuts")
    }

    func testRev66PairingGuestAndAdmitCodable() throws {
        let statusJSON = Data("""
        {
            "api_revision": 69,
            "api_min_revision": 0,
            "pairing": {
                "state": "on",
                "devices": [{"id": "nodekey:dev1", "name": "Phone", "connected": true}],
                "guests": [{"id": "nodekey:guest1", "client_id": "client:abc", "admitted_at": "2026-12-23T12:00:00Z", "connected": true}]
            }
        }
        """.utf8)
        let status = try JSONDecoder().decode(ServerStatusResponse.self, from: statusJSON)
        XCTAssertEqual(status.pairing?.state, "on")
        XCTAssertEqual(status.pairing?.devices?.count, 1)
        XCTAssertEqual(status.pairing?.guests?.count, 1)
        XCTAssertEqual(status.pairing?.guests?.first?.id, "nodekey:guest1")
        XCTAssertEqual(status.pairing?.guests?.first?.client_id, "client:abc")
        XCTAssertEqual(status.pairing?.guests?.first?.connected, true)

        let req = ServerPairingAdmitRequest(device_id: "nodekey:guest1", session_id: "session:1", block_id: "block:1")
        let encoded = try JSONEncoder().encode(req)
        let decoded = try JSONDecoder().decode(ServerPairingAdmitRequest.self, from: encoded)
        XCTAssertEqual(decoded, req)

        let resp = try JSONDecoder().decode(
            ServerPairingAdmitResponse.self,
            from: Data(#"{"address":"rxAQEgNyZXgtcmVsYXktYS5leGFtcGxlLmNvbTo0NDM"}"#.utf8)
        )
        XCTAssertFalse(resp.address.isEmpty)
    }

    func testRev68FocusHistoryReverseNegotiation() throws {
        XCTAssertEqual(PortalClient.focusHistoryReverseMethodName(forServerRevision: 69), "server.focus_history.reverse")
        XCTAssertEqual(PortalClient.focusHistoryReverseMethodName(forServerRevision: 68), "server.focus_history.reverse")
        XCTAssertEqual(PortalClient.focusHistoryReverseMethodName(forServerRevision: 67), "focus_history.reverse")
        XCTAssertEqual(PortalClient.focusHistoryReverseMethodName(forServerRevision: 65), "focus_history.reverse")

        let req = FocusHistoryReverseRequest(session_id: "session:1", not_window_id: "window:2", cursor: 41)
        let reqData = try JSONEncoder().encode(req)
        let reqDecoded = try JSONDecoder().decode(FocusHistoryReverseRequest.self, from: reqData)
        XCTAssertEqual(reqDecoded, req)

        let respData = Data(#"{"reversed":true,"cursor":40,"session_id":"session:1","window_id":"window:1","block_id":"block:9"}"#.utf8)
        let resp = try JSONDecoder().decode(FocusHistoryReverseResponse.self, from: respData)
        XCTAssertTrue(resp.reversed)
        XCTAssertEqual(resp.cursor, 40)
        XCTAssertEqual(resp.block_id, "block:9")
    }

    func testRev69BlockKeysActionMetadataAndKeymapBlockType() throws {
        let creatorJSON = Data("""
        {
            "name": "com.superlogical.viewer",
            "title": "Viewer",
            "flavors": [{"name": "file", "flavor": "com.superlogical.viewer.file", "ui": ["terminal"], "drop": ["file", "directory", "text/plain"]}],
            "api": {
                "methods": {
                    "toggle_hex": {
                        "description": "Toggle hex view.",
                        "action": {"title": "Toggle Hex", "category": "Viewer", "keywords": "hex bytes", "repeats": false}
                    }
                },
                "keys": [
                    {"key": "x", "action": "toggle_hex", "title": "Toggle Hex"},
                    {"key": "v", "action": "show_view", "args": {"view": "hex", "level": 1}, "title": "Show as Hex"}
                ]
            }
        }
        """.utf8)
        let creator = try JSONDecoder().decode(BlockCreatorInfo.self, from: creatorJSON)
        XCTAssertEqual(creator.api?.keys?.count, 2)
        XCTAssertEqual(creator.api?.keys?.first?.key, "x")
        XCTAssertEqual(creator.api?.keys?.last?.args?["view"], .string("hex"))
        XCTAssertEqual(creator.api?.keys?.last?.args?["level"], .number(1))
        XCTAssertEqual(creator.api?.methods?["toggle_hex"]?.action?.title, "Toggle Hex")

        let describeJSON = Data("""
        {
            "block_id": "block:1",
            "creator_name": "com.superlogical.fs",
            "flavor": "com.superlogical.fs.browser",
            "api": {
                "keys": [{"key": "r", "action": "rename", "title": "Rename"}]
            }
        }
        """.utf8)
        let described = try JSONDecoder().decode(DescribeBlockResponse.self, from: describeJSON)
        XCTAssertEqual(described.api?.keys?.first?.action, "rename")

        let keymapJSON = Data("""
        {
            "bindings": [
                {"keys": ["n"], "action": "com.superlogical.fs.rename", "source": "init.lua:12", "block_type": "com.superlogical.fs"}
            ],
            "actions": [
                {"name": "com.superlogical.fs.rename", "kind": "block", "keys": [{"key": "n", "title": "Rename"}]}
            ],
            "config": {
                "exists": true,
                "generation": 1,
                "hash": "abc123"
            }
        }
        """.utf8)
        let keymap = try JSONDecoder().decode(ClientKeymapResponse.self, from: keymapJSON)
        XCTAssertEqual(keymap.bindings.first?.block_type, "com.superlogical.fs")
        XCTAssertEqual(keymap.actions?.first?.keys?.first?.key, "n")
        XCTAssertEqual(keymap.config?.hash, "abc123")

        let inspect = try JSONDecoder().decode(ClientInspectResponse.self, from: Data("""
        {"actions": [{"name": "com.superlogical.viewer.reload", "kind": "block", "keys": [{"key": "R"}]}]}
        """.utf8))
        XCTAssertEqual(inspect.actions?.first?.keys?.first?.key, "R")
    }

    func testDroppedTextModelAndShellDropTypes() throws {
        XCTAssertEqual(BlockDrop.shellDropTypes, ["file", "directory", "text/plain"])
        XCTAssertEqual(PortalProtocol.terminalShellDropTypes, ["file", "directory", "text/plain"])

        let dropped = DroppedText(text: "hello portal\n", name: "snippet.txt")
        XCTAssertEqual(dropped.mime, "text/plain")
        XCTAssertEqual(dropped.utf8ByteCount, 13)
        let item = try dropped.toPreparedItem()
        XCTAssertEqual(item.kind, "text/plain")
        XCTAssertEqual(item.mime, "text/plain")
        XCTAssertEqual(item.size, 13)
        XCTAssertEqual(item.data.flatMap { Data(base64Encoded: $0) }, Data("hello portal\n".utf8))

        let oversized = DroppedText(text: String(repeating: "x", count: BlockDrop.maxInlineBytes + 1))
        XCTAssertThrowsError(try oversized.toPreparedItem())
    }

    @MainActor
    func testCopyModeMatchingBracketBindingAndNavigation() {
        let pctChord = KeyChord.parse("%")!
        let resolvedPct = DefaultKeymap.resolve(pctChord, context: KeymapContext(copyMode: true))
        XCTAssertEqual(resolvedPct?.action, "pane.copy_mode.move")
        XCTAssertEqual(resolvedPct?.args["to"], "matching_bracket")

        let shift5Chord = KeyChord.parse("shift+5")!
        let resolvedShift5 = DefaultKeymap.resolve(shift5Chord, context: KeymapContext(copyMode: true))
        XCTAssertEqual(resolvedShift5?.action, "pane.copy_mode.move")
        XCTAssertEqual(resolvedShift5?.args["to"], "matching_bracket")

        // Outside copy mode, % must not trigger copy-mode motion.
        XCTAssertNil(DefaultKeymap.resolve(pctChord, context: KeymapContext(copyMode: false)))

        let lines = ["let x = (a + (b * c))"]
        let store = PortalStore()
        let settings = SettingsStore(loadFromDisk: false)
        let dispatcher = ActionDispatcher()
        let callbacks = PortalActionCallbacks()
        callbacks.onActiveLines = { lines }
        let router = PortalActionRouter(store: store, settings: settings, dispatcher: dispatcher, callbacks: callbacks)
        router.install()

        store.copyMode.enter(cursor: GridPosition(row: 0, col: 8), viewportTopRow: 0, viewportRows: 24, cols: 80)
        XCTAssertTrue(dispatcher.dispatch("pane.copy_mode.move", args: ["to": "matching_bracket"]).handled)
        XCTAssertEqual(store.copyMode.cursor, GridPosition(row: 0, col: 20))
        XCTAssertTrue(dispatcher.dispatch("pane.copy_mode.move", args: ["to": "matching_bracket"]).handled)
        XCTAssertEqual(store.copyMode.cursor, GridPosition(row: 0, col: 8))
    }
}
