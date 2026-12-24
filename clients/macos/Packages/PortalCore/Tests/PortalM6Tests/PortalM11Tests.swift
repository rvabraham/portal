import Actions
import ClientCore
import Features
import Foundation
import PortalMigrate
import Settings
import SplitEngine
import Sync
import XCTest

final class PortalM11Tests: XCTestCase {
    func testRev65ProtocolAndBlockActionCatalog() {
        XCTAssertGreaterThanOrEqual(PortalProtocol.apiRevision, 65)
        XCTAssertEqual(PortalProtocol.apiMinRevision, 0)
        XCTAssertTrue(APIRevisionLog.milestones.contains { $0.revision == 65 })
        XCTAssertGreaterThanOrEqual(BlockActionCatalog.all.count, 54)

        let expectedNewFSActions = [
            "cancel_read", "clear_filter", "close", "copy_folder_path", "copy_path",
            "enter_folder", "filter", "go_home", "go_parent", "go_to",
            "open_entry", "page_down", "page_up", "reload", "rename",
            "select_first", "select_last", "select_next", "select_previous", "shortcuts",
            "toggle_hidden",
        ].map { "com.superlogical.fs.\($0)" }

        for id in expectedNewFSActions {
            XCTAssertNotNil(BlockActionCatalog.byID[id], "Missing rev 65 block action \(id)")
        }
    }

    @MainActor
    func testRev65FSActionRoutingAndRequiredArgValidation() {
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

        let sess = store.createLocalSession(label: "fs-test")
        let bid = sess.windows[0].splitTree.focusedPaneID!

        // Required argument checks
        XCTAssertFalse(dispatcher.dispatch("com.superlogical.fs.filter", args: [:]).handled)
        XCTAssertFalse(dispatcher.dispatch("com.superlogical.fs.go_to", args: [:]).handled)
        XCTAssertFalse(dispatcher.dispatch("com.superlogical.fs.rename", args: [:]).handled)

        // Valid calls forward cleanly to callback
        XCTAssertTrue(dispatcher.dispatch("com.superlogical.fs.filter", args: ["text": "swift"]).handled)
        XCTAssertTrue(dispatcher.dispatch("com.superlogical.fs.go_to", args: ["path": "/tmp"]).handled)
        XCTAssertTrue(dispatcher.dispatch("com.superlogical.fs.rename", args: ["name": "new.swift"]).handled)
        XCTAssertTrue(dispatcher.dispatch("com.superlogical.fs.toggle_hidden", args: [:]).handled)
        XCTAssertTrue(dispatcher.dispatch("com.superlogical.fs.shortcuts", args: [:]).handled)
        XCTAssertEqual(invoked.count, 5)
        XCTAssertEqual(invoked[0].0, bid)
        XCTAssertEqual(invoked[0].1, "filter")
        XCTAssertEqual(invoked[1].1, "go_to")
        XCTAssertEqual(invoked[2].1, "rename")
    }

    @MainActor
    func testTabDuplicateAndConfirmBeforeClosingPolicy() {
        let store = PortalStore()
        let settings = SettingsStore(loadFromDisk: false)
        let dispatcher = ActionDispatcher()
        let router = PortalActionRouter(store: store, settings: settings, dispatcher: dispatcher)
        router.install()

        let sess = store.createLocalSession(label: "main")
        XCTAssertEqual(store.sessions[sess.id]?.windows.count, 1)

        // Duplicate tab via router
        let dupRes = dispatcher.dispatch("client.tab.duplicate")
        XCTAssertTrue(dupRes.handled)
        XCTAssertEqual(store.sessions[sess.id]?.windows.count, 2)

        // Find close clears query and hides bar
        store.findBarOpen = true
        store.findBar.isOpen = true
        store.findBar.query = "needle"
        XCTAssertTrue(dispatcher.dispatch("client.find.close").handled)
        XCTAssertFalse(store.findBarOpen)
        XCTAssertFalse(store.findBar.isOpen)
        XCTAssertEqual(store.findBar.query, "")

        // Confirm before closing setting & policy
        XCTAssertEqual(store.closeConfirmationPolicy, .automatic)
        XCTAssertTrue(dispatcher.dispatch("client.setting.interface.undo_close.confirm", args: ["value": "always"]).handled)
        XCTAssertEqual(store.closeConfirmationPolicy, .always)
        XCTAssertNotNil(store.closeReason())

        XCTAssertTrue(dispatcher.dispatch("client.setting.interface.undo_close.confirm", args: ["value": "never"]).handled)
        XCTAssertEqual(store.closeConfirmationPolicy, .never)
        XCTAssertNil(store.closeReason())

        XCTAssertTrue(dispatcher.dispatch("client.setting.interface.undo_close.confirm", args: ["value": "automatic"]).handled)
        XCTAssertEqual(store.closeConfirmationPolicy, .automatic)
        let pid = store.activeWindow!.splitTree.focusedPaneID!
        let wid = store.activeWindow!.id
        XCTAssertNil(store.closeReason(in: wid, paneID: pid))

        // Working program triggers automatic close warning
        _ = store.activity.upsert(ProgramActivityReport(
            blockID: pid,
            sessionID: sess.id,
            windowID: wid,
            programName: "cargo",
            state: .working,
            message: "Compiling"
        ))
        let reason = store.closeReason(in: wid, paneID: pid)
        XCTAssertNotNil(reason)
        XCTAssertTrue(reason?.contains("cargo") == true)
    }

    func testAllEightMigratorsParseSampleConfigs() {
        XCTAssertEqual(MigrationSource.allCases.count, 8)
        let inputs = [
            MigrationInput(source: .tmux, fileName: "tmux.conf", content: "bind % split-window -h\n"),
            MigrationInput(source: .iterm2, fileName: "iterm.json", content: "{\"GlobalKeyMap\":{\"0x7d-0x120000\":{\"Action\":1}}}"),
            MigrationInput(source: .ghostty, fileName: "config", content: "keybind = cmd+d=new_split:right\n"),
            MigrationInput(source: .wezterm, fileName: ".wezterm.lua", content: "{ key = 'p', mods = 'CMD|SHIFT', action = act.ActivateCommandPalette }"),
            MigrationInput(source: .kitty, fileName: "kitty.conf", content: "map ctrl+shift+n new_os_window\n"),
            MigrationInput(source: .alacritty, fileName: "alacritty.toml", content: """
                [[keyboard.bindings]]
                key = "T"
                mods = "Command"
                action = "CreateNewTab"
                """),
            MigrationInput(source: .herdr, fileName: "herdr.toml", content: "ctrl+shift+p = command_palette\nalt+enter = split_right\n"),
            MigrationInput(source: .zellij, fileName: "config.kdl", content: """
                bind "Ctrl t" { NewTab; }
                bind "Ctrl p" { SwitchToMode "pane"; }
                """),
        ]
        let result = MigrationEngine.migrate(inputs: inputs)
        XCTAssertTrue(result.migrated.contains { $0.source == .tmux })
        XCTAssertTrue(result.migrated.contains { $0.source == .iterm2 })
        XCTAssertTrue(result.migrated.contains { $0.source == .ghostty })
        XCTAssertTrue(result.migrated.contains { $0.source == .wezterm })
        XCTAssertTrue(result.migrated.contains { $0.source == .kitty })
        XCTAssertTrue(result.migrated.contains { $0.source == .alacritty && $0.action == "client.tab.new" })
        XCTAssertTrue(result.migrated.contains { $0.source == .herdr && $0.action == "client.palette.toggle" })
        XCTAssertTrue(result.migrated.contains { $0.source == .zellij && $0.action == "client.tab.new" })
        XCTAssertTrue(result.modes.contains("pane"))
    }

    @MainActor
    func testEveryPerformActionCallInPortalAppResolves() throws {
        // Locate clients/macos/PortalApp relative to this test file.
        let testFile = URL(fileURLWithPath: #filePath)
        let macosRoot = testFile
            .deletingLastPathComponent() // PortalM6Tests
            .deletingLastPathComponent() // Tests
            .deletingLastPathComponent() // PortalCore
            .deletingLastPathComponent() // Packages
            .deletingLastPathComponent() // macos
        let portalAppDir = macosRoot.appendingPathComponent("PortalApp", isDirectory: true)
        guard FileManager.default.fileExists(atPath: portalAppDir.path) else {
            throw XCTSkip("PortalApp directory not found at \(portalAppDir.path)")
        }

        let enumerator = FileManager.default.enumerator(at: portalAppDir, includingPropertiesForKeys: nil)
        let pattern = #"performAction\("([^"]+)"(?:\s*,|\))"#
        let regex = try NSRegularExpression(pattern: pattern)
        var discoveredIDs: Set<String> = []

        while let fileURL = enumerator?.nextObject() as? URL {
            guard fileURL.pathExtension == "swift" else { continue }
            let text = try String(contentsOf: fileURL, encoding: .utf8)
            let ns = text as NSString
            for match in regex.matches(in: text, range: NSRange(location: 0, length: ns.length)) {
                discoveredIDs.insert(ns.substring(with: match.range(at: 1)))
            }
        }

        XCTAssertFalse(discoveredIDs.isEmpty, "Expected to find performAction(\"...\") call sites in PortalApp/")

        let store = PortalStore()
        _ = store.createLocalSession(label: "verify")
        let settings = SettingsStore(loadFromDisk: false)
        let dispatcher = ActionDispatcher()
        let router = PortalActionRouter(store: store, settings: settings, dispatcher: dispatcher)
        router.install()

        for id in discoveredIDs.sorted() {
            let res = dispatcher.dispatch(id, source: .palette)
            XCTAssertTrue(res.handled, "PortalApp performAction(\"\(id)\") was not handled: \(res.message)")
            XCTAssertFalse(res.message.hasPrefix("Unhandled action"), "PortalApp performAction(\"\(id)\") fell through unhandled")
        }
    }
}
