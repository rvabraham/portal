import Actions
import ClientCore
import Features
import Foundation
import Keymap
import PortalMigrate
import Settings
import XCTest

final class PortalM6Tests: XCTestCase {
    // MARK: - Ground-Truth Catalog Counts

    func testCatalogCountsMatchOracle() {
        XCTAssertEqual(DefaultKeymap.entries.count, 133, "Expected 133 default macOS keymap rows")
        XCTAssertEqual(ActionCatalog.all.count, 238, "Expected 238 dotted macOS action IDs")
        XCTAssertEqual(ActionCatalog.all.filter { !$0.isSetting }.count, 151)
        XCTAssertEqual(ActionCatalog.all.filter(\.isSetting).count, 87)
        // Oracle actions.txt has 31 non-empty lines = 1 header row + 30 block methods (matching api-list-preview-table.txt 30/30).
        XCTAssertEqual(BlockActionCatalog.all.count, 30, "Expected 30 block methods matching portal actions")
        XCTAssertEqual(SettingsCatalog.all.count, 150, "Expected 150 macOS settings rows")
        XCTAssertEqual(Set(ActionCatalog.all.map(\.id)).count, 238)
        XCTAssertEqual(Set(SettingsCatalog.all.map(\.key)).count, 150)
    }

    // MARK: - ActionDispatcher & Command Palette

    @MainActor
    func testActionDispatcherAndRemoteControlGate() {
        let dispatcher = ActionDispatcher()
        let settings = SettingsStore(loadFromDisk: false)
        dispatcher.registerPrefix("client.setting.") { id, args, _ in
            settings.applySettingAction(id: id, args: args)
        }

        let r1 = dispatcher.dispatchCLI(arguments: ["client.setting.terminal.typography.size", "value=18"])
        XCTAssertTrue(r1.handled)
        XCTAssertEqual(settings.double(for: "terminal.typography.size"), 18)

        let rStatus = dispatcher.dispatch("client.setting.notifications.activity.status_blocked", args: ["sound": "false", "sound_name": "warning"])
        XCTAssertTrue(rStatus.handled)
        XCTAssertFalse(settings.statusPreference(for: "blocked").sound)
        XCTAssertEqual(settings.statusPreference(for: "blocked").soundName, .warning)

        // Remote control gate
        dispatcher.remoteControlEnabled = false
        let denied = dispatcher.dispatchCLI(arguments: ["pane.split.right"])
        XCTAssertFalse(denied.handled)

        // Unknown action rejected
        let unknown = dispatcher.dispatch("nonexistent.action")
        XCTAssertFalse(unknown.handled)

        // Palette fuzzy search & recents
        let matches = dispatcher.palette.search("spr")
        XCTAssertTrue(matches.contains { $0.action.id == "pane.split.right" })
    }

    // MARK: - Settings Persistence & Clamping

    @MainActor
    func testSettingsPersistenceAndClamping() throws {
        let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("portal-settings-\(UUID().uuidString).json")
        defer { try? FileManager.default.removeItem(at: tmp) }

        let store = SettingsStore(fileURL: tmp, loadFromDisk: false)
        store.setDouble(999, for: "terminal.typography.size")
        XCTAssertEqual(store.double(for: "terminal.typography.size"), 36.0)

        let cycle1 = store.applySettingAction(id: "client.setting.interface.appearance.scheme")
        XCTAssertTrue(cycle1.handled)
        XCTAssertEqual(store.string(for: "interface.appearance.scheme"), "light")
        try store.save()

        let reloaded = SettingsStore(fileURL: tmp, loadFromDisk: true)
        XCTAssertEqual(reloaded.double(for: "terminal.typography.size"), 36.0)
        XCTAssertEqual(reloaded.string(for: "interface.appearance.scheme"), "light")
    }

    // MARK: - Activity, Capsules, Attention & Dock Badge

    func testActivityCapsulesAndDockBadge() {
        var tracker = ActivityTracker()
        let n1 = tracker.upsert(ProgramActivityReport(blockID: "b1", sessionID: "s1", windowID: "w1", programName: "claude", state: .blocked, blockedKind: .permission, message: "Run rm?"))
        XCTAssertNotNil(n1)
        XCTAssertEqual(tracker.dockBadgeCount, 1)

        _ = tracker.upsert(ProgramActivityReport(blockID: "b2", sessionID: "s1", windowID: "w2", programName: "pytest", state: .done, message: "42 passed"))
        XCTAssertEqual(tracker.dockBadgeCount, 2)

        _ = tracker.toggleMuted(windowID: "w2", explicit: true)
        XCTAssertEqual(tracker.dockBadgeCount, 1)

        let caps = tracker.capsules()
        XCTAssertEqual(caps.first?.state, .blocked)
        XCTAssertEqual(caps.first?.blockedKind, .permission)

        tracker.markSeen(windowID: "w1")
        XCTAssertEqual(tracker.dockBadgeCount, 0)
        XCTAssertNotNil(tracker.dismissTopNotice())
    }

    // MARK: - Copy Mode

    func testCopyModeMotionsSelectionSearchAndYank() {
        let lines = [
            "alpha beta gamma",
            "delta (epsilon) zeta",
            "eta theta iota",
            "kappa lambda mu",
        ]
        var cm = CopyModeState(cols: 40, viewportRows: 4)
        cm.enter(cursor: GridPosition(row: 0, col: 0), viewportTopRow: 0, viewportRows: 4, cols: 40)

        cm.move(.wordForward, lines: lines)
        XCTAssertEqual(cm.cursor, GridPosition(row: 0, col: 6))

        XCTAssertTrue(cm.search(query: "epsilon", forward: true, lines: lines))
        XCTAssertEqual(cm.cursor.row, 1)

        cm.move(.lineStart, lines: lines)
        XCTAssertTrue(cm.findChar("(", forward: true, till: false, lines: lines))
        cm.move(.matchingBracket, lines: lines)
        XCTAssertEqual(lines[cm.cursor.row][lines[cm.cursor.row].index(lines[cm.cursor.row].startIndex, offsetBy: cm.cursor.col)], ")")

        // Line selection yank
        cm.toggleSelection(mode: .line)
        cm.move(.down, lines: lines)
        let yanked = cm.yank(lines: lines)
        XCTAssertEqual(yanked, "delta (epsilon) zeta\neta theta iota")
        XCTAssertFalse(cm.isActive)

        // Block selection
        cm.enter(cursor: GridPosition(row: 0, col: 0), viewportTopRow: 0, viewportRows: 4, cols: 40)
        cm.toggleSelection(mode: .block)
        cm.move(.down, lines: lines)
        cm.move(.right, lines: lines, count: 4)
        XCTAssertEqual(cm.extractSelection(lines: lines), "alpha\ndelta")

        // Swap ends
        cm.swapEnds()
        XCTAssertEqual(cm.cursor, GridPosition(row: 0, col: 0))

        // Copy to line end
        XCTAssertEqual(cm.copyToLineEnd(lines: lines), "alpha beta gamma")
    }

    // MARK: - Find Bar & Go to Anything

    func testFindBarRegexAndWrapping() {
        var find = FindBarState()
        let lines = ["Error: disk full", "info: ok", "error: timeout", "WARN: retry"]
        find.isOpen = true
        find.query = "error"
        find.isCaseSensitive = false
        find.updateMatches(in: lines)
        XCTAssertEqual(find.matches.count, 2)
        XCTAssertEqual(find.statusLabel, "1/2")
        XCTAssertEqual(find.next()?.lineIndex, 2)
        XCTAssertEqual(find.next()?.lineIndex, 0) // wrapped
        XCTAssertEqual(find.previous()?.lineIndex, 2) // wrapped back

        find.isRegex = true
        find.query = "Error|WARN"
        find.isCaseSensitive = true
        find.updateMatches(in: lines)
        XCTAssertEqual(find.matches.count, 2)

        find.query = "[invalid"
        find.updateMatches(in: lines)
        XCTAssertEqual(find.statusLabel, "Invalid regex")
    }

    func testGoToAnythingFuzzyFilter() {
        let items = [
            GoToItem(id: "s1", kind: .session, title: "portal-build", subtitle: "local"),
            GoToItem(id: "p1", kind: .pane, title: "xctest runner", subtitle: "portal-build › main"),
            GoToItem(id: "h1", kind: .host, title: "prod-west", subtitle: "ssh://prod-west"),
        ]
        XCTAssertEqual(GoToAnythingEngine.filter(query: "pb", items: items).first?.id, "s1")
        XCTAssertEqual(GoToAnythingEngine.filter(query: "prod", items: items).first?.id, "h1")
    }

    // MARK: - Quick Terminal & Floating/Parking Panes

    func testQuickTerminalAndFloatingPanes() {
        let screen = CGRect(x: 0, y: 0, width: 1000, height: 800)
        let cfg = QuickTerminalConfig(pinnedEdge: .top, widthPercent: 80, heightPercent: 50)
        let frame = cfg.panelFrame(in: screen)
        XCTAssertEqual(frame, CGRect(x: 100, y: 400, width: 800, height: 400))

        var mgr = FloatingPaneManager()
        let f1 = mgr.floatPane(id: "p1", title: "Logs", windowID: "w1")
        let f2 = mgr.floatPane(id: "p2", title: "REPL", windowID: "w1")
        XCTAssertLessThan(f1.zIndex, f2.zIndex)
        mgr.bringToFront(id: "p1")
        XCTAssertEqual(mgr.visiblePanes(in: "w1").last?.id, "p1")

        mgr.toggleMinimizeAll(in: "w1")
        XCTAssertEqual(mgr.parkedPanes(in: "w1").count, 2)
        mgr.toggleMinimizeAll(in: "w1")
        XCTAssertEqual(mgr.visiblePanes(in: "w1").count, 2)

        mgr.recordClosed(ClosedPaneRecord(blockID: "b9", sessionID: "s1", windowID: "w1", label: "vim"))
        XCTAssertEqual(mgr.popUndoClose()?.blockID, "b9")
    }

    // MARK: - Drag-and-Drop Bytes.v1 Framing, Port Forwards, URL Scheme, Audio PCM, Clipboard

    func testBytesV1EmptyMarkerFraming() {
        let payload = Data(repeating: 0x41, count: 150)
        let frames = BytesStreamCodec.encodeUploadFrames(data: payload, chunkSize: 64)
        XCTAssertEqual(frames.count, 4) // 64 + 64 + 22 + empty marker
        XCTAssertTrue(frames.last?.isEmpty == true)

        let complete = BytesStreamCodec.decodeStreamFrames(frames)
        XCTAssertTrue(complete.completed)
        XCTAssertEqual(complete.data, payload)

        let incomplete = BytesStreamCodec.decodeStreamFrames(Array(frames.dropLast()))
        XCTAssertFalse(incomplete.completed)
    }

    func testPortForwardingManager() throws {
        var mgr = PortForwardManager()
        let rule = try mgr.add(PortForwardRule(hostID: "local", direction: .local, listenPort: 8080, targetPort: 3000))
        XCTAssertEqual(rule.direction.flavor, "com.superlogical.tunnel.dial")
        XCTAssertThrowsError(try mgr.add(PortForwardRule(hostID: "local", direction: .local, listenPort: 8080, targetPort: 3001)))
        mgr.recordConnectionRequested(ruleID: rule.id, event: TunnelConnectionRequestedEvent(ref: "conn:abc", peer: "127.0.0.1:50000", client: "c1"))
        XCTAssertEqual(mgr.rules.first?.status, .active(connections: 1))
        try mgr.remove(id: rule.id)
        XCTAssertTrue(mgr.rules.isEmpty)
    }

    func testURLSchemeRouter() {
        let connect = URL(string: "portal://connect/devbox.local?port=2222&user=alice")!
        XCTAssertEqual(URLSchemeRouter.parse(connect), .connectHost(host: "devbox.local", port: 2222, user: "alice", socketPath: nil))

        let block = URLSchemeRouter.parse(URL(string: "portal://session/s1/block/b2?host=h1")!)
        XCTAssertEqual(block, .attachSession(sessionID: "s1", hostID: "h1", blockID: "b2"))

        let pair = URLSchemeRouter.makePairURL(endpoint: "https://mac.ts.net", token: "tok123", label: "Mac")!
        XCTAssertEqual(URLSchemeRouter.parse(pair), .pair(endpoint: "https://mac.ts.net", token: "tok123", label: "Mac"))

        let act = URLSchemeRouter.parse(URL(string: "portal://action/pane.split.right?direction=right")!)
        XCTAssertEqual(act, .performAction(actionID: "pane.split.right", args: ["direction": "right"]))
    }

    func testAudioPCMFramingAndClipboardPolicy() throws {
        let samples: [Int16] = [0, 16384, -16384, 32767, -32768]
        let bytes = PCMFrameCodec.encodeSamples(samples)
        let decoded = try PCMFrameCodec.decodeSamples(bytes, subprotocol: .microphonePCM16k)
        XCTAssertEqual(decoded, samples)
        XCTAssertGreaterThan(PCMFrameCodec.rmsLevel(decoded), 0.5)
        XCTAssertThrowsError(try PCMFrameCodec.decodeSamples(Data([1, 2, 3]), subprotocol: .speakerPCM48kStereo))

        var clip = ClipboardPolicyController(readPolicy: .ask, retentionSeconds: 60)
        clip.recordOSC52Write("secret-token")
        XCTAssertEqual(clip.retainedText(), "secret-token")
        let decision = clip.requestRead(blockID: "b1", systemClipboardText: "hello")
        guard case .requiresApproval(let reqID, _) = decision else {
            return XCTFail("Expected approval request")
        }
        XCTAssertEqual(clip.resolve(requestID: reqID, allow: true, systemClipboardText: "hello"), .allowed("hello"))
    }

    // MARK: - PortalMigrate & Reserved-Key Blacklist

    func testPortalMigrateAndReservedKeyBlacklist() {
        XCTAssertTrue(ReservedKeyBlacklist.isReserved("cmd+q"))
        XCTAssertTrue(ReservedKeyBlacklist.isReserved("shift+cmd+5"))
        XCTAssertTrue(ReservedKeyBlacklist.isReserved("ctrl+cmd+q"))
        XCTAssertFalse(ReservedKeyBlacklist.isReserved("cmd+shift+p"))

        let tmux = MigrationInput(source: .tmux, fileName: ".tmux.conf", content: """
        set -g prefix C-a
        bind % split-window -h
        bind -n M-h select-pane -L
        set -g status on
        """)
        let ghostty = MigrationInput(source: .ghostty, fileName: "config", content: """
        keybind = cmd+q=close_surface
        keybind = shift+cmd+5=new_tab
        keybind = cmd+shift+e=new_split:right
        font-family = JetBrains Mono
        """)
        let iterm = MigrationInput(source: .iterm2, fileName: "iterm.json", content: """
        {"GlobalKeyMap":{"0x7d-0x120000":{"Action":1}}}
        """)
        let kitty = MigrationInput(source: .kitty, fileName: "kitty.conf", content: """
        map ctrl+shift+n new_os_window
        """)
        let wez = MigrationInput(source: .wezterm, fileName: ".wezterm.lua", content: """
        { key = 'p', mods = 'CMD|SHIFT', action = act.ActivateCommandPalette }
        """)

        let res = MigrationEngine.migrate(inputs: [tmux, ghostty, iterm, kitty, wez], cmdKPolicy: .clear, pickerKey: "cmd+alt+k")
        XCTAssertFalse(res.luaOutput.contains("rex.bind(\"cmd+q\""), "Reserved cmd+q must never be emitted")
        XCTAssertFalse(res.luaOutput.contains("rex.bind(\"cmd+shift+5\""), "Reserved cmd+shift+5 must never be emitted")
        XCTAssertFalse(res.luaOutput.contains("rex.bind(\"shift+cmd+5\""), "Reserved shift+cmd+5 must never be emitted")
        XCTAssertTrue(res.luaOutput.contains("rex.bind(\"ctrl+a>shift+5\", \"pane.split\", { direction = \"right\" })"))
        XCTAssertTrue(res.luaOutput.contains("rex.bind(\"cmd+k\", \"com.superlogical.terminal.clear\")"))
        XCTAssertTrue(res.luaOutput.contains("rex.bind(\"cmd+alt+k\", \"session.switch\")"))
        XCTAssertTrue(res.skipped.contains { $0.reason == "macOS uses this key itself" })
    }

    // MARK: - Sparkle Feed & Handoff

    func testUpdateFeedConfigAndHandoff() {
        let cfg = UpdateFeedConfig(channel: .preview, automation: .download)
        XCTAssertTrue(cfg.activeFeedURL.contains("preview/appcast.xml"))
        XCTAssertEqual(cfg.statusReport["signed_feed_required"], "true")

        let payload = PaneHandoffPayload(hostID: "local", sessionID: "s42", windowID: "w1", blockID: "b7", title: "vim")
        XCTAssertEqual(PaneHandoffPayload.activityType, "rex.handoff.pane")
        XCTAssertEqual(PaneHandoffPayload.from(userInfo: payload.toUserInfo()), payload)
    }
}
