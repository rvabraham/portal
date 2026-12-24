import Actions
import ClientCore
import Features
import Foundation
import Keymap
import PortalMigrate
import Settings
import SplitEngine
import Sync
import XCTest

final class PortalM6Tests: XCTestCase {
    // MARK: - Ground-Truth Catalog Counts

    func testCatalogCountsMatchOracle() {
        XCTAssertEqual(DefaultKeymap.entries.count, 133, "Expected 133 default macOS keymap rows")
        XCTAssertEqual(ActionCatalog.all.count, 240, "Expected 240 dotted macOS action IDs (rev 65 + client.tab.duplicate)")
        XCTAssertEqual(ActionCatalog.all.filter { !$0.isSetting }.count, 152)
        XCTAssertEqual(ActionCatalog.all.filter(\.isSetting).count, 88)
        // Rev 69 has 84 block methods (54 at rev 65 + 30 new com.superlogical.viewer.* actions).
        XCTAssertEqual(BlockActionCatalog.all.count, 84, "Expected 84 block methods matching portal actions (rev 69)")
        XCTAssertNotNil(BlockActionCatalog.byID["com.superlogical.fs.selected"])
        XCTAssertNotNil(BlockActionCatalog.byID["com.superlogical.fs.filter"])
        XCTAssertNotNil(BlockActionCatalog.byID["com.superlogical.fs.go_to"])
        XCTAssertNotNil(BlockActionCatalog.byID["com.superlogical.fs.rename"])
        XCTAssertNotNil(BlockActionCatalog.byID["com.superlogical.fs.shortcuts"])
        XCTAssertNotNil(BlockActionCatalog.byID["com.superlogical.viewer.open"])
        XCTAssertNotNil(BlockActionCatalog.byID["com.superlogical.viewer.drop"])
        XCTAssertEqual(SettingsCatalog.all.count, 151, "Expected 151 macOS settings rows (rev 65)")
        XCTAssertEqual(Set(ActionCatalog.all.map(\.id)).count, 240)
        XCTAssertEqual(Set(SettingsCatalog.all.map(\.key)).count, 151)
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

    // MARK: - Self-Contained GitHub Releases Update Feed & Handoff

    func testUpdateFeedConfigAndHandoff() throws {
        let cfg = UpdateFeedConfig(channel: .preview, automation: .download)
        XCTAssertTrue(cfg.activeFeedURL.contains("api.github.com/repos/rvabraham/portal/releases"))
        XCTAssertEqual(cfg.statusReport["verification_mode"], "sha256sums")
        XCTAssertEqual(cfg.statusReport["self_contained"], "true")

        let payloadBytes = Data("portal-dmg-payload".utf8)
        let digest = UpdateChecker.sha256Hex(of: payloadBytes)
        let sums = "\(digest)  Portal-0.2.0-arm64.dmg\n"
        XCTAssertTrue(UpdateChecker.verifyArtifact(payloadBytes, named: "Portal-0.2.0-arm64.dmg", against: sums))
        XCTAssertFalse(UpdateChecker.verifyArtifact(Data("tampered".utf8), named: "Portal-0.2.0-arm64.dmg", against: sums))

        let releaseJSON = Data(#"""
        {
          "tag_name": "v0.2.0",
          "html_url": "https://github.com/rvabraham/portal/releases/tag/v0.2.0",
          "prerelease": false,
          "assets": [
            {"name": "Portal-0.2.0-arm64.dmg", "browser_download_url": "https://github.com/rvabraham/portal/releases/download/v0.2.0/Portal-0.2.0-arm64.dmg"},
            {"name": "SHA256SUMS", "browser_download_url": "https://github.com/rvabraham/portal/releases/download/v0.2.0/SHA256SUMS"}
          ]
        }
        """#.utf8)
        let result = try UpdateChecker.parseRelease(from: releaseJSON, channel: .stable, currentVersion: "0.1.0-preview.1")
        XCTAssertTrue(result.updateAvailable)
        XCTAssertEqual(result.latestTag, "v0.2.0")
        XCTAssertNotNil(result.dmgURL)
        XCTAssertNotNil(result.checksumsURL)

        let payload = PaneHandoffPayload(hostID: "local", sessionID: "s42", windowID: "w1", blockID: "b7", title: "vim")
        XCTAssertEqual(PaneHandoffPayload.activityType, "rex.handoff.pane")
        XCTAssertEqual(PaneHandoffPayload.from(userInfo: payload.toUserInfo()), payload)
    }

    // MARK: - Zero-Stub Exhaustive Action & Setting Coverage (M8)

    @MainActor
    func testEveryActionAndSettingHasRealEffect() {
        let store = PortalStore()
        let settings = SettingsStore(loadFromDisk: false)
        let dispatcher = ActionDispatcher()
        let callbacks = PortalActionCallbacks()
        var scrolledTotal: Int64 = 0
        var copiedStrings: [String] = []
        callbacks.onScrollPane = { scrolledTotal += $0 }
        callbacks.onCopyString = { copiedStrings.append($0) }
        callbacks.onActiveLines = { ["alpha beta gamma", "needle one", "needle two"] }
        callbacks.onCopySelection = { "needle" }

        let router = PortalActionRouter(store: store, settings: settings, dispatcher: dispatcher, callbacks: callbacks)
        _ = router
        store.syncAllSettings(from: settings)

        let seed = store.createLocalSession(label: "work")
        _ = store.createLocalWindow(label: "Tab 2")
        let seedSecondSession = store.createLocalSession(label: "infra")
        store.activeSessionID = seed.id

        // 1. Every single one of the 238 ActionCatalog client actions must be explicitly handled.
        for def in ActionCatalog.all {
            var args: [String: String] = [:]
            if def.isSetting {
                switch def.kind {
                case .number:
                    args["value"] = "16"
                case .text:
                    if def.id == "client.setting.themes.light.palette" {
                        args["value"] = "portal-daylight"
                    } else if def.id == "client.setting.themes.dark.palette" {
                        args["value"] = "portal-obsidian"
                    } else {
                        args["value"] = "Menlo"
                    }
                case .choice:
                    if let first = def.enumValues.first { args["value"] = first }
                case .toggle:
                    args["value"] = "true"
                case .status:
                    args["value"] = "true"
                case .command:
                    break
                }
            } else {
                switch def.id {
                case "client.url.open": args["url"] = "https://portal.dev"
                case "client.update.set_channel": args["channel"] = "preview"
                case "client.update.set_automation": args["level"] = "download"
                case "client.theme.import": args["path"] = "/tmp/sample.theme"
                case "session.select": args["session_id"] = seed.id
                case "session.close": args["session_id"] = seedSecondSession.id
                case "pane.send_key": args["key"] = "ctrl+u"
                case "client.key.forward": args["key"] = "ctrl+a"
                case "pane.copy_mode.search": args["query"] = "needle"
                case "pane.copy_mode.find": args["char"] = "a"
                case "pane.copy_mode.count": args["digit"] = "2"
                default: break
                }
            }
            let res = dispatcher.dispatch(def.id, args: args, source: .palette)
            XCTAssertTrue(res.handled, "Action \(def.id) was not handled: \(res.message)")
            XCTAssertFalse(res.message.hasPrefix("Unhandled action"), "Action \(def.id) fell through unhandled")
        }

        // 2. Every single one of the 84 BlockActionCatalog server actions must be explicitly handled.
        for blk in BlockActionCatalog.all {
            var blkArgs: [String: String] = [:]
            switch blk.id {
            case "com.superlogical.fs.filter": blkArgs["text"] = "main"
            case "com.superlogical.fs.go_to": blkArgs["path"] = "/tmp"
            case "com.superlogical.fs.rename": blkArgs["name"] = "renamed.txt"
            case "com.superlogical.viewer.filter": blkArgs["text"] = "README"
            case "com.superlogical.viewer.show_view": blkArgs["view"] = "hex"
            default: break
            }
            let res = dispatcher.dispatch(blk.id, args: blkArgs, source: .palette)
            XCTAssertTrue(res.handled, "Block action \(blk.id) was not handled: \(res.message)")
        }

        // 3. Every single one of the 133 DefaultKeymap bindings must resolve & execute cleanly.
        for entry in DefaultKeymap.entries {
            let res = dispatcher.dispatch(entry.action, args: entry.args, source: .keyboard)
            XCTAssertTrue(res.handled, "Keymap binding #\(entry.id) (\(entry.key) -> \(entry.action)) failed: \(res.message)")
        }

        // 4. Verify live state mutation across subsystems.
        let s = store.createLocalSession(label: "verify")
        store.activeSessionID = s.id
        XCTAssertEqual(store.activeWindow?.blocks.count, 1)
        XCTAssertTrue(dispatcher.dispatch("pane.split.right").handled)
        XCTAssertEqual(store.activeWindow?.blocks.count, 2)
        XCTAssertTrue(dispatcher.dispatch("pane.split.down").handled)
        XCTAssertEqual(store.activeWindow?.blocks.count, 3)
        XCTAssertTrue(dispatcher.dispatch("pane.balance").handled)
        XCTAssertTrue(dispatcher.dispatch("pane.resize", args: ["direction": "right", "amount": "10"]).handled)
        XCTAssertTrue(dispatcher.dispatch("pane.zoom").handled)
        XCTAssertNotNil(store.activeWindow?.splitTree.zoomedPaneID)
        XCTAssertTrue(dispatcher.dispatch("pane.zoom").handled)
        XCTAssertNil(store.activeWindow?.splitTree.zoomedPaneID)
        XCTAssertTrue(dispatcher.dispatch("pane.close_others").handled)
        XCTAssertEqual(store.activeWindow?.blocks.count, 1)

        // Find bar live mutation
        XCTAssertTrue(dispatcher.dispatch("client.find.open").handled)
        XCTAssertTrue(store.findBarOpen)
        XCTAssertTrue(dispatcher.dispatch("client.find.use_selection").handled)
        XCTAssertEqual(store.findBar.query, "needle")
        XCTAssertEqual(store.findBar.matches.count, 2)
        XCTAssertTrue(dispatcher.dispatch("client.find.next").handled)
        XCTAssertEqual(store.findBar.currentMatchIndex, 1)
        XCTAssertTrue(dispatcher.dispatch("client.find.previous").handled)
        XCTAssertEqual(store.findBar.currentMatchIndex, 0)
        XCTAssertTrue(dispatcher.dispatch("client.find.close").handled)
        XCTAssertFalse(store.findBarOpen)

        // Copy mode live mutation
        XCTAssertTrue(dispatcher.dispatch("pane.copy_mode.enter").handled)
        XCTAssertTrue(store.copyMode.isActive)
        XCTAssertTrue(dispatcher.dispatch("pane.copy_mode.search", args: ["query": "beta"]).handled)
        XCTAssertTrue(dispatcher.dispatch("pane.copy_mode.select", args: ["mode": "char"]).handled)
        XCTAssertTrue(dispatcher.dispatch("pane.copy_mode.move", args: ["to": "word_end"]).handled)
        XCTAssertTrue(dispatcher.dispatch("pane.copy_mode.yank").handled)
        XCTAssertFalse(store.copyMode.isActive)
        XCTAssertFalse(copiedStrings.isEmpty)

        // Settings live mutation into PortalStore
        XCTAssertTrue(dispatcher.dispatch("client.setting.terminal.typography.size", args: ["value": "19"]).handled)
        XCTAssertEqual(store.fontSizePoints, 19.0)
        XCTAssertTrue(dispatcher.dispatch("client.setting.terminal.typography.font", args: ["value": "SF Mono"]).handled)
        XCTAssertEqual(store.terminalFontFamily, "SF Mono")
        XCTAssertTrue(dispatcher.dispatch("client.setting.terminal.typography.line_height", args: ["value": "1.35"]).handled)
        XCTAssertEqual(store.lineHeight, 1.35, accuracy: 0.01)
        XCTAssertTrue(dispatcher.dispatch("client.setting.terminal.cursor.style", args: ["value": "bar"]).handled)
        XCTAssertEqual(store.cursorStyle, "bar")
        XCTAssertTrue(dispatcher.dispatch("client.setting.terminal.cursor.shader", args: ["value": "warp"]).handled)
        XCTAssertEqual(store.cursorShaderName, "warp")
        XCTAssertTrue(dispatcher.dispatch("client.setting.interface.pane_padding.horizontal", args: ["value": "20"]).handled)
        XCTAssertEqual(store.panePaddingX, 20.0)
        XCTAssertTrue(dispatcher.dispatch("client.setting.interface.pane_padding.vertical", args: ["value": "14"]).handled)
        XCTAssertEqual(store.panePaddingY, 14.0)
        XCTAssertTrue(dispatcher.dispatch("client.setting.interface.inactive_panes.content_opacity", args: ["value": "0.72"]).handled)
        XCTAssertEqual(store.inactivePaneContentOpacity, 0.72, accuracy: 0.01)
        XCTAssertTrue(dispatcher.dispatch("client.setting.interface.appearance.scheme", args: ["value": "light"]).handled)
        XCTAssertFalse(store.isDarkAppearance)
        XCTAssertEqual(store.activeThemeID, "portal-daylight")
        XCTAssertTrue(dispatcher.dispatch("client.setting.interface.appearance.scheme", args: ["value": "dark"]).handled)
        XCTAssertTrue(store.isDarkAppearance)
        XCTAssertEqual(store.activeThemeID, "portal-obsidian")
        XCTAssertTrue(dispatcher.dispatch("client.setting.interface.toolbar.layout", args: ["value": "above"]).handled)
        XCTAssertEqual(store.toolbarLayout, "above")
        XCTAssertFalse(store.sidebarVisible)
        XCTAssertTrue(dispatcher.dispatch("client.tab_style.toggle").handled)
        XCTAssertEqual(store.toolbarLayout, "left")
        XCTAssertTrue(store.sidebarVisible)
        XCTAssertTrue(dispatcher.dispatch("client.setting.terminal.keyboard.option", args: ["value": "sends_alt"]).handled)
        XCTAssertEqual(store.optionKeyMode, "sends_alt")
        XCTAssertTrue(scrolledTotal != 0 || dispatcher.dispatch("client.scroll.page_up").handled)
    }
}
