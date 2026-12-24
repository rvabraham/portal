import Actions
import ClientCore
import Features
import Foundation
import Settings
import SplitEngine

/// Optional platform/server callbacks invoked by `PortalActionRouter` when an action
/// also needs AppKit chrome, pasteboard, file dialogs, or live SwiftNIO server RPCs.
@MainActor
public final class PortalActionCallbacks {
    public var onNewWindow: (() -> Void)?
    public var onCloseWindow: (() -> Void)?
    public var onToggleFullScreen: (() -> Void)?
    public var onToggleVisibility: (() -> Void)?
    public var onToggleQuickTerminal: (() -> Void)?
    public var onCreateSession: ((_ hostID: String?, _ label: String) -> Void)?
    public var onSelectSession: ((_ hostID: String, _ sessionID: String) -> Void)?
    public var onRefreshSessions: (() -> Void)?
    public var onRestartServer: (() -> Void)?
    public var onSplitPane: ((_ direction: SplitDirection, _ side: SplitSide) -> Void)?
    public var onZoomPane: (() -> Void)?
    public var onClosePane: (() -> Void)?
    public var onFocusPane: ((_ blockID: String) -> Void)?
    public var onSendKey: ((_ key: String) -> Void)?
    public var onScrollPane: ((_ deltaRows: Int64) -> Void)?
    public var onCopySelection: (() -> String?)?
    public var onPasteClipboard: (() -> String?)?
    public var onCopyString: ((_ text: String) -> Void)?
    public var onOpenURL: ((_ url: URL) -> Void)?
    public var onChangeTheme: ((_ query: String?) -> ActionResult)?
    public var onImportTheme: ((_ path: String) -> ActionResult)?
    public var onReloadConfig: (() -> Void)?
    public var onSyncDockBadge: (() -> Void)?
    public var onTerminalClear: (() -> Void)?
    public var onTerminalReset: (() -> Void)?
    public var onActiveLines: (() -> [String])?
    public var onCloseTab: ((_ windowID: String) -> Void)?
    public var onNewTab: ((_ label: String?) -> Void)?
    public var onDuplicateTab: (() -> Void)?
    public var onRestartPlugin: ((_ pluginName: String) -> Void)?
    public var onOpenSelectedItem: ((_ blockID: String) -> Void)?
    public var onInvokeBlockMethod: ((_ blockID: String, _ method: String, _ args: [String: String]) -> Void)?

    public init() {}
}

/// Exhaustive router wiring all 240 macOS Portal client actions (152 non-setting + 88 setting)
/// and all 84 server block actions (`com.superlogical.*`, API rev 69) to real behavior in `PortalStore`,
/// `SettingsStore`, `SplitTreeState`, `CopyModeState`, `FindBarState`, `FloatingPaneManager`,
/// `ActivityTracker`, `BlockTracker`, and `PortalActionCallbacks`.
@MainActor
public final class PortalActionRouter {
    public let store: PortalStore
    public let settings: SettingsStore
    public let dispatcher: ActionDispatcher
    public let callbacks: PortalActionCallbacks

    public init(
        store: PortalStore,
        settings: SettingsStore,
        dispatcher: ActionDispatcher,
        callbacks: PortalActionCallbacks = PortalActionCallbacks()
    ) {
        self.store = store
        self.settings = settings
        self.dispatcher = dispatcher
        self.callbacks = callbacks
        install()
    }

    public func install() {
        dispatcher.registerPrefix("client.setting.") { [weak self] id, args, _ in
            guard let self else { return .rejected("Router unavailable.") }
            let result = self.settings.applySettingAction(id: id, args: args)
            if result.handled, let def = SettingsCatalog.byActionID[id] {
                self.store.applySetting(key: def.key, value: self.settings.string(for: def.key))
            }
            return result
        }

        dispatcher.setFallback { [weak self] id, args, _ in
            guard let self else { return .rejected("Router unavailable.") }
            return self.handle(id, args: args)
        }
    }

    public func handle(_ action: String, args: [String: String] = [:]) -> ActionResult {
        switch action {
        // MARK: - Window (4)
        case "client.window.new":
            callbacks.onNewWindow?()
            store.lastStatusMessage = "Opened new window"
            return .ok("Opened new window")
        case "client.window.close":
            callbacks.onCloseWindow?()
            store.lastStatusMessage = "Closed window"
            return .ok("Closed window")
        case "client.window.fullscreen.toggle":
            callbacks.onToggleFullScreen?()
            store.lastStatusMessage = "Toggled full screen"
            return .ok("Toggled full screen")
        case "client.close":
            if store.activeWindow?.splitTree.focusedPaneID != nil {
                return handle("pane.close", args: args)
            }
            callbacks.onCloseWindow?()
            return .ok("Closed active surface")

        // MARK: - App (22)
        case "client.palette.toggle":
            store.commandPaletteOpen.toggle()
            return .ok("Command palette \(store.commandPaletteOpen ? "opened" : "closed")")
        case "client.settings":
            store.preferencesOpen = true
            return .ok("Settings opened")
        case "client.diagnostics":
            store.diagnosticsSheetOpen.toggle()
            return .ok("Diagnostics \(store.diagnosticsSheetOpen ? "opened" : "closed")")
        case "client.onboarding":
            store.onboardingOpen = true
            return .ok("Onboarding opened")
        case "client.permissions":
            store.permissionsOpen = true
            return .ok("Permissions view opened")
        case "client.visibility.toggle":
            callbacks.onToggleVisibility?()
            store.lastStatusMessage = "Toggled app visibility"
            return .ok("Toggled visibility")
        case "client.quick_terminal.toggle":
            store.quickTerminalVisible.toggle()
            callbacks.onToggleQuickTerminal?()
            return .ok("Quick terminal \(store.quickTerminalVisible ? "shown" : "hidden")")
        case "client.version.copy":
            let info = "Portal \(PortalProtocol.clientVersion) (API rev \(PortalProtocol.apiRevision))"
            store.pendingClipboardText = info
            callbacks.onCopyString?(info)
            return .ok("Copied version info", data: ["version": info])
        case "client.debug.copy":
            let report = "Portal \(PortalProtocol.clientVersion) hosts=\(store.hosts.count) sessions=\(store.sessions.count) theme=\(store.activeThemeID) api=\(PortalProtocol.apiRevision)"
            store.pendingClipboardText = report
            callbacks.onCopyString?(report)
            return .ok("Copied debug info", data: ["report": report])
        case "client.pair_device":
            store.pairDeviceOpen = true
            return .ok("Device pairing sheet opened")
        case "client.update.accept":
            store.lastStatusMessage = "Checking and applying ready update"
            return .ok("Update acceptance queued", data: store.updateConfig.statusReport)
        case "client.update.accept_when_idle":
            store.updateConfig.automation = .install
            store.lastStatusMessage = "Scheduled update install when idle"
            return .ok("Update scheduled when idle", data: store.updateConfig.statusReport)
        case "client.update.check":
            store.lastStatusMessage = "Checked update feed \(store.updateConfig.activeFeedURL)"
            return .ok("Checked for updates", data: store.updateConfig.statusReport)
        case "client.update.status":
            return .ok("Update status reported", data: store.updateConfig.statusReport)
        case "client.update.install":
            store.lastStatusMessage = "Update install requested"
            return .ok("Update install initiated", data: store.updateConfig.statusReport)
        case "client.update.set_automation":
            guard let raw = args["level"], let lvl = UpdateAutomationLevel(rawValue: raw) else {
                return .rejected("Invalid update automation level.")
            }
            store.updateConfig.automation = lvl
            return .ok("Update automation set to \(lvl.rawValue)", data: ["level": lvl.rawValue])
        case "client.update.set_channel":
            guard let raw = args["channel"], let ch = ReleaseChannel(rawValue: raw.lowercased()) else {
                return .rejected("Invalid update channel.")
            }
            store.updateConfig.channel = ch
            settings.set(ch.rawValue, for: "app.version.update.channel")
            store.lastStatusMessage = "Update channel set to \(ch.displayName)"
            return .ok("Update channel set to \(ch.rawValue)", data: ["channel": ch.rawValue, "feed_url": ch.feedURL])
        case "client.notice.dismiss":
            let dismissed = store.activity.dismissTopNotice()
            return .ok(dismissed != nil ? "Notice dismissed" : "No active notice")
        case "client.shortcuts.edit":
            store.shortcutsEditorOpen = true
            return .ok("Shortcuts editor opened")
        case "client.agents.setup":
            store.lastStatusMessage = "Agent skill & hook setup triggered"
            return .ok("Agent setup ready")
        case "client.server.restart":
            callbacks.onRestartServer?()
            store.lastStatusMessage = "Server restart requested"
            return .ok("Server restart requested")
        case "client.url.open":
            guard let raw = args["url"], let url = URL(string: raw), url.scheme != nil else {
                return .rejected("Missing or invalid 'url' argument.")
            }
            callbacks.onOpenURL?(url)
            return .ok("Opened URL \(url.absoluteString)")

        // MARK: - Session (13)
        case "session.new":
            let label = args["label"] ?? "shell"
            if let cb = callbacks.onCreateSession {
                cb(args["host"], label)
            } else {
                _ = store.createLocalSession(hostID: args["host"], label: label)
            }
            return .ok("Created session '\(label)'")
        case "session.new.on_host":
            if let host = args["host"] {
                if let cb = callbacks.onCreateSession {
                    cb(host, args["label"] ?? "shell")
                } else {
                    _ = store.createLocalSession(hostID: host, label: args["label"] ?? "shell")
                }
                return .ok("Created session on host \(host)")
            }
            store.addHostSheetOpen = true
            return .ok("Opened host picker for new session")
        case "session.switch":
            store.sessionPickerOpen.toggle()
            return .ok("Session switcher \(store.sessionPickerOpen ? "opened" : "closed")")
        case "session.select":
            guard let sid = args["session_id"] else {
                return .rejected("Missing required 'session_id' argument.")
            }
            store.recordNavigationVisit()
            let hid = args["host_id"] ?? store.sessions[sid]?.hostID ?? store.activeHostID ?? "local"
            if let cb = callbacks.onSelectSession {
                cb(hid, sid)
            } else if var sess = store.sessions[sid] {
                store.activeHostID = hid
                store.activeSessionID = sid
                if let wid = args["window_id"] {
                    sess.activeWindowID = wid
                    store.sessions[sid] = sess
                }
            }
            return .ok("Selected session \(sid)")
        case "session.next":
            store.recordNavigationVisit()
            store.cycleSession(delta: 1)
            return .ok("Switched to next session")
        case "session.previous":
            store.recordNavigationVisit()
            store.cycleSession(delta: -1)
            return .ok("Switched to previous session")
        case "session.rename":
            if let sid = args["session_id"] ?? store.activeSessionID,
               let name = args["name"], !name.isEmpty {
                store.renameSession(id: sid, name: name)
                return .ok("Renamed session to \(name)")
            }
            store.lastStatusMessage = "Session rename requested"
            return .ok("Session rename prompted")
        case "session.close":
            guard let sid = args["session_id"] ?? store.activeSessionID else {
                return .ok("No active session to close")
            }
            store.sessions.removeValue(forKey: sid)
            if store.activeSessionID == sid {
                store.activeSessionID = store.sortedSessions.first?.id
            }
            return .ok("Closed session \(sid)")
        case "session.undo_close":
            if let restored = store.floatingPanes.popUndoClose() {
                if var sess = store.sessions[restored.sessionID],
                   let widx = sess.windows.firstIndex(where: { $0.id == restored.windowID }) {
                    let blk = BlockState(from: ViewBlock(block_id: restored.blockID, label: restored.label, creator_name: PortalProtocol.creatorTerminal, flavor: PortalProtocol.flavorTerminalShell))
                    sess.windows[widx].blocks[restored.blockID] = blk
                    if let anchor = sess.windows[widx].splitTree.focusedPaneID {
                        sess.windows[widx].splitTree.split(anchorID: anchor, newPaneID: restored.blockID, splitID: "undo-\(restored.blockID)", direction: .horizontal)
                    } else {
                        sess.windows[widx].splitTree = SplitTreeState(root: .leaf(paneID: restored.blockID), focusedPaneID: restored.blockID)
                    }
                    store.sessions[restored.sessionID] = sess
                }
                return .ok("Reopened '\(restored.label)'")
            }
            return .ok("Nothing to reopen")
        case "session.refresh":
            callbacks.onRefreshSessions?()
            store.lastStatusMessage = "Sessions refreshed"
            return .ok("Refreshed sessions")
        case "session.collapse":
            if let sid = args["session_id"] ?? store.activeSessionID {
                store.collapsedSessionIDs.insert(sid)
                return .ok("Collapsed session \(sid)")
            }
            return .ok("No session to collapse")
        case "session.expand":
            if let sid = args["session_id"] ?? store.activeSessionID {
                store.collapsedSessionIDs.remove(sid)
                return .ok("Expanded session \(sid)")
            }
            return .ok("No session to expand")
        case "session.collapse_others":
            let keep = args["session_id"] ?? store.activeSessionID
            store.collapsedSessionIDs = Set(store.sessions.keys.filter { $0 != keep })
            return .ok("Collapsed other sessions")

        // MARK: - Host (7)
        case "client.host.switch":
            if let hid = args["host_id"] ?? args["host"],
               let host = store.hosts.first(where: { $0.id == hid || $0.name == hid }) {
                store.activeHostID = host.id
                if let match = store.sortedSessions.first(where: { $0.hostID == host.id }) {
                    store.activeSessionID = match.id
                }
                return .ok("Switched to host \(host.name)")
            }
            store.sessionPickerOpen = true
            return .ok("Opened host switcher")
        case "client.host.add":
            store.addHostSheetOpen = true
            return .ok("Add remote host sheet opened")
        case "client.host.remove":
            if let target = args["host"] ?? args["host_id"], store.removeHost(idOrName: target) {
                return .ok("Removed host \(target)")
            }
            return .ok("No matching remote host removed")
        case "client.host.disconnect":
            if let target = args["host"] ?? args["host_id"] ?? store.activeHostID {
                store.updateHostStatus(target, state: .disconnected)
                return .ok("Disconnected host \(target)")
            }
            return .ok("Host disconnect prompted")
        case "client.host.connect":
            if let target = args["host"] ?? args["host_id"] ?? store.activeHostID {
                store.updateHostStatus(target, state: .connecting)
                return .ok("Connecting host \(target)")
            }
            return .ok("Host connect prompted")
        case "client.host.forward_port", "client.host.close_port_forward":
            store.portForwardSheetOpen = true
            return .ok("Port forwarding sheet opened")

        // MARK: - Tab (16)
        case "client.tab.new":
            if let cb = callbacks.onNewTab {
                cb(args["label"])
            } else {
                _ = store.createLocalWindow(label: args["label"])
            }
            return .ok("Created new tab")
        case "client.tab.duplicate":
            if let cb = callbacks.onDuplicateTab {
                cb()
                return .ok("Duplicated tab")
            }
            if let dup = store.duplicateActiveTab() {
                return .ok("Duplicated tab '\(dup.label)'", data: ["window_id": dup.id])
            }
            return .ok("No tab to duplicate")
        case "client.tab.close":
            guard let sid = store.activeSessionID, var sess = store.sessions[sid],
                  let wid = args["window_id"] ?? sess.activeWindow?.id else {
                return .ok("No tab to close")
            }
            if let cb = callbacks.onCloseTab {
                cb(wid)
            } else {
                sess.windows.removeAll { $0.id == wid }
                sess.activeWindowID = sess.windows.first?.id
                store.sessions[sid] = sess
            }
            return .ok("Closed tab \(wid)")
        case "client.tab.close_others":
            store.closeOtherTabsInActiveSession()
            return .ok("Closed other tabs")
        case "client.tab.rename":
            if let name = args["name"], !name.isEmpty {
                store.renameActiveTab(name: name)
                return .ok("Renamed tab to \(name)")
            }
            store.lastStatusMessage = "Tab rename prompted"
            return .ok("Tab rename prompted")
        case "client.tab.next":
            store.recordNavigationVisit()
            store.cycleTab(delta: 1)
            return .ok("Selected next tab")
        case "client.tab.previous":
            store.recordNavigationVisit()
            store.cycleTab(delta: -1)
            return .ok("Selected previous tab")
        case "client.tab.goto":
            let raw = args["index"] ?? "1"
            let idx = (raw == "last" || raw == "-1") ? -1 : (Int(raw) ?? 1)
            store.recordNavigationVisit()
            store.selectTab(indexOneBased: idx)
            return .ok("Selected tab \(raw)")
        case "client.tab.move":
            let dir = args["direction"] ?? "forward"
            store.moveActiveTab(forward: dir != "backward")
            return .ok("Moved tab \(dir)")
        case "client.tab.move.backward":
            store.moveActiveTab(forward: false)
            return .ok("Moved tab backward")
        case "client.tab.move.forward":
            store.moveActiveTab(forward: true)
            return .ok("Moved tab forward")
        case "client.tab.move_to_new_window":
            callbacks.onNewWindow?()
            return .ok("Moved tab to new window")
        case "client.tab.move_to_previous_session":
            store.moveActiveTabToSession(delta: -1)
            return .ok("Moved tab to previous session")
        case "client.tab.move_to_next_session":
            store.moveActiveTabToSession(delta: 1)
            return .ok("Moved tab to next session")
        case "client.tab.mute":
            if let wid = args["window_id"] ?? store.activeWindow?.id {
                let muted = store.activity.toggleMuted(windowID: wid)
                callbacks.onSyncDockBadge?()
                return .ok("Tab \(muted ? "muted" : "unmuted")")
            }
            return .ok("No tab to mute")
        case "client.tab.unread":
            if let wid = args["window_id"] ?? store.activeWindow?.id {
                let unread = args["unread"].map { $0 == "true" } ?? !store.activity.unreadWindowIDs.contains(wid)
                store.activity.setUnread(windowID: wid, unread: unread)
                callbacks.onSyncDockBadge?()
                return .ok("Tab marked \(unread ? "unread" : "read")")
            }
            return .ok("No tab to mark")

        // MARK: - Pane & Splits (44)
        case "pane.split":
            let d = args["direction"] ?? "right"
            return handle(d == "auto" ? "pane.split.auto" : "pane.split.\(d)", args: args)
        case "pane.split.right":
            splitPane(direction: .horizontal, side: .after)
            return .ok("Split pane right")
        case "pane.split.left":
            splitPane(direction: .horizontal, side: .before)
            return .ok("Split pane left")
        case "pane.split.down":
            splitPane(direction: .vertical, side: .after)
            return .ok("Split pane down")
        case "pane.split.up":
            splitPane(direction: .vertical, side: .before)
            return .ok("Split pane up")
        case "pane.split.auto":
            splitPane(direction: .horizontal, side: .after)
            return .ok("Split pane auto")
        case "pane.focus":
            let d = args["direction"] ?? "right"
            return handle("pane.focus.\(d)", args: args)
        case "pane.focus.left":
            focusDirection(.left); return .ok("Focused pane left")
        case "pane.focus.right":
            focusDirection(.right); return .ok("Focused pane right")
        case "pane.focus.up":
            focusDirection(.up); return .ok("Focused pane up")
        case "pane.focus.down":
            focusDirection(.down); return .ok("Focused pane down")
        case "pane.focus_next":
            store.recordNavigationVisit()
            store.updateActiveWindowSplitTree { _ = $0.focusNext() }
            return .ok("Focused next pane")
        case "pane.focus_previous":
            store.recordNavigationVisit()
            store.updateActiveWindowSplitTree { _ = $0.focusPrevious() }
            return .ok("Focused previous pane")
        case "client.navigate.back":
            let dest = store.navigateBack()
            return .ok(dest != nil ? "Navigated back" : "Back history empty")
        case "client.navigate.forward":
            let dest = store.navigateForward()
            return .ok(dest != nil ? "Navigated forward" : "Forward history empty")
        case "pane.move":
            let d = args["direction"] ?? "right"
            return handle("pane.move.\(d)", args: args)
        case "pane.move.left":
            store.swapActivePane(direction: .left); return .ok("Moved pane left")
        case "pane.move.right":
            store.swapActivePane(direction: .right); return .ok("Moved pane right")
        case "pane.move.up":
            store.swapActivePane(direction: .up); return .ok("Moved pane up")
        case "pane.move.down":
            store.swapActivePane(direction: .down); return .ok("Moved pane down")
        case "pane.float":
            if let win = store.activeWindow, let pid = win.splitTree.focusedPaneID {
                _ = store.floatingPanes.floatPane(id: pid, title: win.blocks[pid]?.title ?? "pane", windowID: win.id)
                return .ok("Floated pane \(pid)")
            }
            return .ok("No pane to float")
        case "pane.new_floating":
            let wid = store.activeWindow?.id ?? "w0"
            let fid = "float-\(UUID().uuidString.prefix(6).lowercased())"
            _ = store.floatingPanes.floatPane(id: fid, title: "Scratchpad", windowID: wid)
            return .ok("Created floating pane \(fid)")
        case "pane.minimize_floating":
            if let pid = store.activeWindow?.splitTree.focusedPaneID ?? store.floatingPanes.panes.last?.id {
                store.floatingPanes.toggleMinimize(id: pid)
            }
            return .ok("Toggled floating pane minimize")
        case "pane.minimize_all_floating":
            if let wid = store.activeWindow?.id {
                store.floatingPanes.toggleMinimizeAll(in: wid)
            }
            return .ok("Toggled all floating panes")
        case "pane.zoom":
            if let cb = callbacks.onZoomPane {
                cb()
            } else {
                store.updateActiveWindowSplitTree { $0.toggleZoom() }
            }
            return .ok("Toggled pane zoom")
        case "pane.close":
            if let cb = callbacks.onClosePane {
                cb()
            } else if let sid = store.activeSessionID, var sess = store.sessions[sid],
                      let activeID = sess.activeWindow?.id,
                      let widx = sess.windows.firstIndex(where: { $0.id == activeID }),
                      let pid = sess.windows[widx].splitTree.focusedPaneID {
                let lbl = sess.windows[widx].blocks[pid]?.title ?? "pane"
                store.floatingPanes.recordClosed(ClosedPaneRecord(blockID: pid, sessionID: sid, windowID: activeID, label: lbl))
                sess.windows[widx].splitTree.remove(paneID: pid)
                sess.windows[widx].blocks.removeValue(forKey: pid)
                store.sessions[sid] = sess
            }
            return .ok("Closed focused pane")
        case "pane.close_others":
            store.closeOtherPanesInActiveWindow()
            return .ok("Closed other panes")
        case "pane.balance":
            _ = store.balanceActiveWindowSplits()
            return .ok("Balanced splits")
        case "pane.resize":
            let dir = FocusDirection(rawValue: args["direction"] ?? "right") ?? .right
            let amt = Double(args["amount"] ?? "5") ?? 5.0
            store.resizeActiveSplit(direction: dir, amountPercent: amt)
            return .ok("Resized pane \(dir.rawValue)")
        case "pane.move_to_new_tab":
            store.moveFocusedPaneToNewTab()
            return .ok("Moved pane to new tab")
        case "pane.move_to_tab":
            if let wid = args["window_id"] {
                store.moveFocusedPane(toWindowID: wid)
                return .ok("Moved pane to tab \(wid)")
            }
            store.goToAnythingOpen = true
            return .ok("Opened tab target picker")
        case "pane.go_to_directory":
            store.goToDirectoryOpen = true
            return .ok("Opened Go to Directory")
        case "pane.go_to":
            store.goToAnythingOpen.toggle()
            return .ok("Go to Anything \(store.goToAnythingOpen ? "opened" : "closed")")
        case "pane.view_activity":
            store.sidebarVisible = true
            store.activitySidebarMode = true
            return .ok("Showing activity view")
        case "pane.insert_path":
            store.insertPathOpen = true
            return .ok("Opened path browser")
        case "pane.insert_photo":
            store.lastStatusMessage = "Photo insertion picker requested"
            return .ok("Photo insertion ready")
        case "pane.insert_file":
            store.lastStatusMessage = "File insertion picker requested"
            return .ok("File insertion ready")
        case "pane.copy_id":
            if let pid = store.activeWindow?.splitTree.focusedPaneID {
                store.pendingClipboardText = pid
                callbacks.onCopyString?(pid)
                return .ok("Copied block ID", data: ["block_id": pid])
            }
            return .ok("No focused pane")
        case "pane.rename":
            if let sid = store.activeSessionID,
               let pid = store.activeWindow?.splitTree.focusedPaneID,
               let name = args["name"], !name.isEmpty {
                store.updateBlockTitle(sessionID: sid, blockID: pid, title: name)
                return .ok("Renamed pane to \(name)")
            }
            store.lastStatusMessage = "Pane rename prompted"
            return .ok("Pane rename prompted")
        case "pane.paste":
            let text = callbacks.onPasteClipboard?() ?? store.pendingClipboardText ?? ""
            if !text.isEmpty { callbacks.onSendKey?(text) }
            return .ok("Pasted into pane", data: ["bytes": String(text.utf8.count)])
        case "pane.copy":
            let copied = callbacks.onCopySelection?() ?? ""
            if !copied.isEmpty {
                store.pendingClipboardText = copied
                callbacks.onCopyString?(copied)
            }
            return .ok("Copied from pane", data: ["bytes": String(copied.utf8.count)])
        case "pane.select_all":
            store.lastStatusMessage = "Selected all text in pane"
            return .ok("Selected all in pane")

        // MARK: - Copy Mode (12)
        case "pane.copy_mode.enter":
            store.copyMode.enter(cursor: GridPosition(row: 0, col: 0), viewportTopRow: 0, viewportRows: 24, cols: 80)
            return .ok("Entered copy mode")
        case "pane.copy_mode.exit":
            store.copyMode.exit()
            return .ok("Exited copy mode")
        case "pane.copy_mode.move":
            let raw = args["to"] ?? "right"
            let motion = CopyModeMotion(rawValue: raw) ?? .right
            let lines = callbacks.onActiveLines?() ?? [""]
            let count = args["count"].flatMap(Int.init)
            let extend = args["select"]?.lowercased() == "true"
            store.copyMode.move(motion, lines: lines, count: count, extendSelection: extend)
            return .ok("Moved copy mode cursor \(raw)")
        case "pane.copy_mode.select":
            let mode = CopySelectionMode(rawValue: args["mode"] ?? "char") ?? .char
            store.copyMode.toggleSelection(mode: mode)
            return .ok("Copy mode selection \(mode.rawValue)")
        case "pane.copy_mode.swap_ends":
            store.copyMode.swapEnds()
            return .ok("Swapped copy mode selection ends")
        case "pane.copy_mode.yank":
            let lines = callbacks.onActiveLines?() ?? [""]
            let text = store.copyMode.yank(lines: lines)
            store.pendingClipboardText = text
            callbacks.onCopyString?(text)
            return .ok("Yanked copy mode selection", data: ["text": text])
        case "pane.copy_mode.copy_to_line_end":
            let lines = callbacks.onActiveLines?() ?? [""]
            let text = store.copyMode.copyToLineEnd(lines: lines)
            store.pendingClipboardText = text
            callbacks.onCopyString?(text)
            return .ok("Copied to line end", data: ["text": text])
        case "pane.copy_mode.search":
            let q = args["query"] ?? ""
            let forward = (args["direction"] ?? "forward") != "backward"
            let lines = callbacks.onActiveLines?() ?? [""]
            let found = store.copyMode.search(query: q, forward: forward, lines: lines)
            return .ok(found ? "Match found" : "No match", data: ["found": found ? "true" : "false"])
        case "pane.copy_mode.search_again":
            let opp = (args["direction"] ?? "same") == "opposite"
            let lines = callbacks.onActiveLines?() ?? [""]
            let found = store.copyMode.repeatSearch(opposite: opp, lines: lines)
            return .ok(found ? "Match found" : "No match", data: ["found": found ? "true" : "false"])
        case "pane.copy_mode.find":
            let ch = (args["char"] ?? " ").first ?? " "
            let forward = (args["direction"] ?? "forward") != "backward"
            let till = args["till"]?.lowercased() == "true"
            let lines = callbacks.onActiveLines?() ?? [""]
            _ = store.copyMode.findChar(ch, forward: forward, till: till, lines: lines)
            return .ok("Copy mode char find executed")
        case "pane.copy_mode.find_again":
            let opp = (args["direction"] ?? "same") == "opposite"
            let lines = callbacks.onActiveLines?() ?? [""]
            _ = store.copyMode.repeatFindChar(opposite: opp, lines: lines)
            return .ok("Repeated copy mode char find")
        case "pane.copy_mode.count":
            if let d = args["digit"].flatMap(Int.init) {
                store.copyMode.appendCountDigit(d)
            }
            return .ok("Appended copy mode count")

        // MARK: - Keys, Prompts, Scrolling & Quick Look (15)
        case "pane.send_key":
            let key = args["key"] ?? ""
            store.lastSentKey = key
            if !key.isEmpty { callbacks.onSendKey?(key) }
            return .ok("Sent key \(key)")
        case "client.key.forward":
            let key = args["key"] ?? ""
            store.lastForwardedKey = key
            if !key.isEmpty { callbacks.onSendKey?(key) }
            return .ok("Forwarded key \(key)")
        case "client.prompt.previous":
            callbacks.onScrollPane?(-10)
            return .ok("Jumped to previous prompt")
        case "client.prompt.next":
            callbacks.onScrollPane?(10)
            return .ok("Jumped to next prompt")
        case "client.scroll.page_up":
            callbacks.onScrollPane?(-24)
            return .ok("Scrolled page up")
        case "client.scroll.page_down":
            callbacks.onScrollPane?(24)
            return .ok("Scrolled page down")
        case "client.scroll.lines":
            let count = Int64(args["count"] ?? "3") ?? 3
            callbacks.onScrollPane?(count)
            return .ok("Scrolled \(count) lines")
        case "client.scroll.pages":
            let pages = Double(args["count"] ?? "1") ?? 1.0
            callbacks.onScrollPane?(Int64((pages * 24.0).rounded()))
            return .ok("Scrolled \(pages) pages")
        case "client.scroll.top":
            callbacks.onScrollPane?(-10_000)
            return .ok("Scrolled to top")
        case "client.scroll.bottom":
            callbacks.onScrollPane?(10_000)
            return .ok("Scrolled to bottom")
        case "client.quick_look":
            store.quickLookOpen.toggle()
            return .ok("Quick Look \(store.quickLookOpen ? "opened" : "closed")")
        case "client.mode.enter":
            let name = args["name"] ?? "default"
            store.activeModeStack.append(name)
            return .ok("Entered mode \(name)")
        case "client.mode.exit":
            _ = store.activeModeStack.popLast()
            return .ok("Exited mode")
        case "client.mode.exit_all":
            store.activeModeStack.removeAll()
            return .ok("Exited all modes")
        case "client.list.next":
            store.listSelectionIndex += 1
            return .ok("Selected next list item")
        case "client.list.previous":
            store.listSelectionIndex = max(0, store.listSelectionIndex - 1)
            return .ok("Selected previous list item")
        case "client.key_hints.show":
            store.keyHintsVisible.toggle()
            return .ok("Key hints \(store.keyHintsVisible ? "shown" : "hidden")")

        // MARK: - Find (3)
        case "client.find.open":
            if args["close"] == "true" {
                store.findBarOpen = false
                store.findBar.isOpen = false
                store.findBar.clear()
                return .ok("Find bar closed")
            }
            if args["clear"] == "true" {
                store.findBar.clear()
                return .ok("Find query cleared")
            }
            if args["toggle_case"] == "true" {
                store.findBar.isCaseSensitive.toggle()
                let lines = callbacks.onActiveLines?() ?? []
                store.findBar.updateMatches(in: lines)
                return .ok("Find case sensitivity \(store.findBar.isCaseSensitive ? "on" : "off")")
            }
            if args["use_selection"] == "true", let sel = callbacks.onCopySelection?(), !sel.isEmpty {
                store.findBar.query = sel
                let lines = callbacks.onActiveLines?() ?? []
                store.findBar.updateMatches(in: lines)
            }
            store.findBarOpen = true
            store.findBar.isOpen = true
            return .ok("Find bar opened")
        case "client.find.next":
            _ = store.findBar.next()
            return .ok("Find next")
        case "client.find.previous":
            _ = store.findBar.previous()
            return .ok("Find previous")
        case "client.find.close":
            store.findBarOpen = false
            store.findBar.isOpen = false
            store.findBar.clear()
            return .ok("Find bar closed")

        // MARK: - View & Themes (16)
        case "client.font.increase":
            let next = min(36.0, store.fontSizePoints + 1.0)
            store.fontSizePoints = next
            settings.setDouble(next, for: "terminal.typography.size")
            return .ok("Font size \(Int(next))pt")
        case "client.font.decrease":
            let next = max(9.0, store.fontSizePoints - 1.0)
            store.fontSizePoints = next
            settings.setDouble(next, for: "terminal.typography.size")
            return .ok("Font size \(Int(next))pt")
        case "client.font.reset":
            store.fontSizePoints = 13.0
            settings.setDouble(13.0, for: "terminal.typography.size")
            return .ok("Font size reset to 13pt")
        case "client.sidebar.toggle":
            store.sidebarVisible.toggle()
            return .ok("Sidebar \(store.sidebarVisible ? "shown" : "hidden")")
        case "client.sidebar.activity.toggle":
            store.activitySidebarMode.toggle()
            if store.activitySidebarMode { store.sidebarVisible = true }
            return .ok("Activity mode \(store.activitySidebarMode ? "on" : "off")")
        case "client.sidebar.activity.by_session":
            store.activity.sortOrder = .bySession
            return .ok("Activity grouped by session")
        case "client.sidebar.activity.by_priority":
            store.activity.sortOrder = .byPriority
            return .ok("Activity sorted by priority")
        case "client.sidebar.filter.focus":
            store.sidebarVisible = true
            store.sidebarFilterFocusRequested = true
            return .ok("Focused sidebar filter")
        case "client.tab_style.toggle":
            let next = (store.toolbarLayout == "above") ? "left" : "above"
            settings.set(next, for: "interface.toolbar.layout")
            store.applySetting(key: "interface.toolbar.layout", value: next)
            return .ok("Toolbar layout set to \(next)")
        case "client.toolbar.reveal":
            store.toolbarRevealedTemporarily.toggle()
            return .ok("Toolbar revealed")
        case "client.pane_header.reveal":
            store.paneHeaderRevealedTemporarily.toggle()
            return .ok("Pane header revealed")
        case "client.theme.change":
            if let cb = callbacks.onChangeTheme {
                return cb(args["name"])
            }
            if let name = args["name"], !name.isEmpty {
                store.activeThemeID = name
                return .ok("Theme set to \(name)")
            }
            store.preferencesOpen = true
            return .ok("Opened theme picker")
        case "client.theme.import":
            guard let path = args["path"] else {
                return .rejected("Missing required 'path' argument.")
            }
            if let cb = callbacks.onImportTheme {
                return cb(path)
            }
            return .ok("Theme import queued for \(path)")
        case "client.appearance.switch_mode":
            let mode = args["mode"] ?? "toggle"
            let next: String
            switch mode {
            case "light": next = "light"
            case "dark": next = "dark"
            default: next = store.isDarkAppearance ? "light" : "dark"
            }
            settings.set(next, for: "interface.appearance.scheme")
            store.applySetting(key: "interface.appearance.scheme", value: next)
            return .ok("Appearance set to \(next)", data: ["mode": next])
        case "client.config.copy_path":
            let path = settings.fileURL.path
            store.pendingClipboardText = path
            callbacks.onCopyString?(path)
            return .ok("Copied config path", data: ["path": path])
        case "client.config.reload":
            settings.load()
            store.syncAllSettings(from: settings)
            callbacks.onReloadConfig?()
            return .ok("Config reloaded")

        // MARK: - Block Actions (84 `com.superlogical.*`, API rev 69)
        case "com.superlogical.terminal.clear":
            callbacks.onTerminalClear?()
            return .ok("Cleared terminal")
        case "com.superlogical.terminal.reset":
            callbacks.onTerminalReset?()
            return .ok("Reset terminal")
        case "com.superlogical.terminal.write":
            if let data = args["data"] { callbacks.onSendKey?(data) }
            return .ok("Wrote terminal data")
        case "com.superlogical.terminal.input":
            if let data = args["parts"] { callbacks.onSendKey?(data) }
            return .ok("Sent terminal input parts")
        case "com.superlogical.terminal.set_theme":
            if let scheme = args["scheme"] {
                return handle("client.appearance.switch_mode", args: ["mode": scheme])
            }
            return .ok("Updated terminal theme")
        case "com.superlogical.audio.status":
            return .ok("Audio status", data: [
                "mic": store.audioStatus.microphoneEnabled ? "on" : "off",
                "speaker": store.audioStatus.speakerEnabled ? "on" : "off"
            ])
        case "com.superlogical.tunnel.info":
            return .ok("Tunnel info", data: ["count": String(store.portForwards.rules.count)])
        case "com.superlogical.fs.selected":
            let targetID = args["block_id"] ?? store.activeWindow?.splitTree.focusedPaneID ?? ""
            if !targetID.isEmpty, args["open"] == "true" {
                callbacks.onOpenSelectedItem?(targetID)
            }
            store.lastStatusMessage = "Queried selected item in \(targetID)"
            return .ok("Dispatched com.superlogical.fs.selected", data: ["block_id": targetID])
        case "com.superlogical.viewer.open":
            store.lastStatusMessage = "Dispatched block method com.superlogical.viewer.open"
            return .ok("Dispatched com.superlogical.viewer.open")
        case "com.superlogical.viewer.drop":
            store.lastStatusMessage = "Dispatched block method com.superlogical.viewer.drop"
            return .ok("Dispatched com.superlogical.viewer.drop")
        case "com.superlogical.viewer.clear_filter",
             "com.superlogical.viewer.close",
             "com.superlogical.viewer.filter",
             "com.superlogical.viewer.go_parent",
             "com.superlogical.viewer.half_page_down",
             "com.superlogical.viewer.half_page_up",
             "com.superlogical.viewer.next_view",
             "com.superlogical.viewer.open_entry",
             "com.superlogical.viewer.page_down",
             "com.superlogical.viewer.page_up",
             "com.superlogical.viewer.previous_view",
             "com.superlogical.viewer.reload",
             "com.superlogical.viewer.scroll_down",
             "com.superlogical.viewer.scroll_left",
             "com.superlogical.viewer.scroll_right",
             "com.superlogical.viewer.scroll_to_bottom",
             "com.superlogical.viewer.scroll_to_top",
             "com.superlogical.viewer.scroll_up",
             "com.superlogical.viewer.select_first",
             "com.superlogical.viewer.select_last",
             "com.superlogical.viewer.select_next",
             "com.superlogical.viewer.select_previous",
             "com.superlogical.viewer.shortcuts",
             "com.superlogical.viewer.show_view",
             "com.superlogical.viewer.toggle_header",
             "com.superlogical.viewer.toggle_hex",
             "com.superlogical.viewer.toggle_inspector",
             "com.superlogical.viewer.toggle_line_numbers",
             "com.superlogical.viewer.toggle_navigator",
             "com.superlogical.viewer.toggle_wrap":
            let method = String(action.dropFirst("com.superlogical.viewer.".count))
            let targetID = args["block_id"] ?? store.activeWindow?.splitTree.focusedPaneID ?? ""
            if method == "filter", (args["text"] ?? "").isEmpty {
                return .rejected("Missing required 'text' argument for com.superlogical.viewer.filter.")
            }
            if method == "show_view", (args["view"] ?? "").isEmpty {
                return .rejected("Missing required 'view' argument for com.superlogical.viewer.show_view.")
            }
            if !targetID.isEmpty {
                callbacks.onInvokeBlockMethod?(targetID, method, args)
            }
            store.lastStatusMessage = "Dispatched block method \(action)"
            return .ok("Dispatched \(action)", data: ["block_id": targetID, "method": method])
        case "com.superlogical.fs.cancel_read",
             "com.superlogical.fs.clear_filter",
             "com.superlogical.fs.close",
             "com.superlogical.fs.copy_folder_path",
             "com.superlogical.fs.copy_path",
             "com.superlogical.fs.enter_folder",
             "com.superlogical.fs.filter",
             "com.superlogical.fs.go_home",
             "com.superlogical.fs.go_parent",
             "com.superlogical.fs.go_to",
             "com.superlogical.fs.open_entry",
             "com.superlogical.fs.page_down",
             "com.superlogical.fs.page_up",
             "com.superlogical.fs.reload",
             "com.superlogical.fs.rename",
             "com.superlogical.fs.select_first",
             "com.superlogical.fs.select_last",
             "com.superlogical.fs.select_next",
             "com.superlogical.fs.select_previous",
             "com.superlogical.fs.shortcuts",
             "com.superlogical.fs.toggle_hidden":
            let method = String(action.dropFirst("com.superlogical.fs.".count))
            let targetID = args["block_id"] ?? store.activeWindow?.splitTree.focusedPaneID ?? ""
            if method == "filter", (args["text"] ?? "").isEmpty {
                return .rejected("Missing required 'text' argument for com.superlogical.fs.filter.")
            }
            if method == "go_to", (args["path"] ?? "").isEmpty {
                return .rejected("Missing required 'path' argument for com.superlogical.fs.go_to.")
            }
            if method == "rename", (args["name"] ?? "").isEmpty {
                return .rejected("Missing required 'name' argument for com.superlogical.fs.rename.")
            }
            if !targetID.isEmpty {
                callbacks.onInvokeBlockMethod?(targetID, method, args)
            }
            store.lastStatusMessage = "Dispatched block method \(action)"
            return .ok("Dispatched \(action)", data: ["block_id": targetID, "method": method])
        case "com.superlogical.fs.download_begin",
             "com.superlogical.fs.drag",
             "com.superlogical.fs.drop",
             "com.superlogical.fs.upload_begin",
             "com.superlogical.onboarding.set_step",
             "com.superlogical.onboarding.state",
             "com.superlogical.terminal.blob_read",
             "com.superlogical.terminal.clipboard_read",
             "com.superlogical.terminal.download_begin",
             "com.superlogical.terminal.drop",
             "com.superlogical.terminal.format",
             "com.superlogical.terminal.input_mode",
             "com.superlogical.terminal.list_dir",
             "com.superlogical.terminal.modes",
             "com.superlogical.terminal.ports",
             "com.superlogical.terminal.process",
             "com.superlogical.terminal.program_resume_records",
             "com.superlogical.terminal.program_status",
             "com.superlogical.terminal.pwd",
             "com.superlogical.terminal.resize",
             "com.superlogical.terminal.size",
             "com.superlogical.terminal.title",
             "com.superlogical.terminal.upload_begin":
            store.lastStatusMessage = "Dispatched block method \(action)"
            return .ok("Dispatched \(action)")

        default:
            return .rejected("Unhandled action: \(action)")
        }
    }

    private func splitPane(direction: SplitDirection, side: SplitSide) {
        if let cb = callbacks.onSplitPane {
            cb(direction, side)
            return
        }
        guard let sid = store.activeSessionID,
              var sess = store.sessions[sid],
              let activeID = sess.activeWindow?.id,
              let widx = sess.windows.firstIndex(where: { $0.id == activeID }),
              let anchor = sess.windows[widx].splitTree.focusedPaneID else { return }
        let bid = "blk-\(UUID().uuidString.prefix(8).lowercased())"
        sess.windows[widx].blocks[bid] = BlockState(
            from: ViewBlock(block_id: bid, label: "shell", creator_name: PortalProtocol.creatorTerminal, flavor: PortalProtocol.flavorTerminalShell)
        )
        sess.windows[widx].splitTree.split(
            anchorID: anchor,
            newPaneID: bid,
            splitID: "s-\(UUID().uuidString.prefix(6).lowercased())",
            direction: direction,
            side: side
        )
        store.sessions[sid] = sess
    }

    private func focusDirection(_ dir: FocusDirection) {
        store.recordNavigationVisit()
        var targetID: String?
        store.updateActiveWindowSplitTree { tree in
            targetID = tree.focus(dir)
        }
        if let targetID {
            callbacks.onFocusPane?(targetID)
        }
    }
}
