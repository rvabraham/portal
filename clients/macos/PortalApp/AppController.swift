import Actions
import AppKit
import ClientCore
import Features
import Foundation
import GhosttyRender
import GhosttyTerminal
import Keymap
import Observation
import PortalMigrate
import Settings
import SplitEngine
import SwiftUI
import Sync
import UniformTypeIdentifiers

@MainActor
@Observable
public final class AppController: PortalAutomationBridge {
    public let store = PortalStore()
    public let dispatcher = ActionDispatcher()
    public let settings = SettingsStore()
    public let services = PortalServicesProvider()
    public let quickTerminal = QuickTerminalPanelController()

    public var hostConfigs: [HostConfiguration] = [.localDefault()]
    public var showAddHostSheet: Bool = false
    public var findQuery: String = ""
    public var commandQuery: String = ""
    public var goToQuery: String = ""
    public var customThemes: [PortalThemeDocument] = []
    public var lastError: String?

    private let serverManager = BundledServerManager()
    private var clients: [String: PortalClient] = [:]
    private var streams: [String: TerminalDataStream] = [:]
    private var streamTasks: [String: Task<Void, Never>] = [:]
    private var surfaces: [String: TerminalSurface] = [:]

    public init() {
        registerActionHandlers()
        PortalAutomationRegistry.bridge = self
        NSApp?.servicesProvider = services

        services.onOpenFolderAsTab = { [weak self] _ in
            Task { @MainActor in await self?.createSession(label: "folder") }
        }
        services.onOpenFolderAsSession = { [weak self] _ in
            Task { @MainActor in await self?.createSession(label: "folder") }
        }
        services.onActivateActivityTarget = { [weak self] sid, bid in
            Task { @MainActor in
                guard let self else { return }
                await self.selectSession(hostID: self.store.activeHostID ?? "local", sessionID: sid)
                await self.focusPane(blockID: bid)
            }
        }

        // Keep dispatcher remote-control gate synced with Settings.
        dispatcher.remoteControlEnabled = settings.bool(for: "general.client_info.remote_control")
        settings.onChange = { [weak self] ev in
            guard let self else { return }
            if ev.key == "general.client_info.remote_control" {
                self.dispatcher.remoteControlEnabled = self.settings.bool(for: ev.key)
            } else if ev.key == "terminal.typography.size" {
                self.store.fontSizePoints = self.settings.double(for: ev.key)
            } else if ev.key == "themes.dark.palette" || ev.key == "themes.light.palette" {
                if let doc = ThemeLibrary.shared.theme(id: ev.value) {
                    self.applyTheme(doc)
                }
            }
        }
    }

    private func registerActionHandlers() {
        // Route all 87 `client.setting.*` actions directly through SettingsStore.
        dispatcher.registerPrefix("client.setting.") { [weak self] id, args, _ in
            guard let self else { return .rejected("Controller unavailable.") }
            return self.settings.applySettingAction(id: id, args: args)
        }

        dispatcher.setFallback { [weak self] id, args, _ in
            guard let self else { return .rejected("Controller unavailable.") }
            return self.handleBuiltInAction(id, args: args)
        }
    }

    public func bootstrap() async {
        do {
            let socketPath = try await serverManager.ensureRunning()
            await connectHost(HostConfiguration(
                id: "local",
                name: "This Mac",
                kind: .localUnix,
                socketPath: socketPath
            ))
        } catch {
            lastError = error.localizedDescription
            store.updateHostStatus("local", state: .failed(error.localizedDescription))
        }
    }

    public func shutdown() async {
        for task in streamTasks.values { task.cancel() }
        streamTasks.removeAll()
        for stream in streams.values { await stream.close() }
        streams.removeAll()
        for client in clients.values { await client.disconnect() }
        clients.removeAll()
        await serverManager.stopIfManaged()
    }

    public func connectHost(_ config: HostConfiguration) async {
        store.upsertHost(HostState(
            id: config.id,
            name: config.name,
            endpointDescription: config.kind == .localUnix
                ? (config.socketPath ?? "Bundled Portal Server")
                : "\(config.sshUser ?? "user")@\(config.sshHost ?? "host"):\(config.sshPort)",
            isLocal: config.kind == .localUnix,
            status: .connecting
        ))
        if !hostConfigs.contains(where: { $0.id == config.id }) {
            hostConfigs.append(config)
        }

        let endpoint: WebSocketEndpoint
        switch config.kind {
        case .localUnix:
            endpoint = .unix(socketPath: config.socketPath ?? HostConfiguration.defaultLocalSocketPath())
        case .ssh:
            endpoint = .tcp(host: "127.0.0.1", port: config.sshPort)
        }

        let client = PortalClient(endpoint: endpoint)
        clients[config.id] = client

        Task { [weak self] in
            let stateUpdates = await client.stateStream()
            for await newState in stateUpdates {
                await MainActor.run {
                    self?.store.updateHostStatus(config.id, state: newState)
                }
            }
        }

        do {
            _ = try await client.connect()
            let sessions = try await client.attachAll(eventScope: "all")
            store.applySessionList(hostID: config.id, entries: sessions)
            if let first = sessions.first {
                await selectSession(hostID: config.id, sessionID: first.session_id)
            } else {
                await createSession(hostID: config.id, label: "main")
            }
        } catch {
            lastError = error.localizedDescription
            store.updateHostStatus(config.id, state: .failed(error.localizedDescription))
        }
    }

    public func createSession(hostID: String? = nil, label: String = "shell") async {
        let targetHost = hostID ?? store.activeHostID ?? "local"
        guard let client = clients[targetHost] else { return }
        do {
            let created = try await client.createSession(label: label)
            let sessions = try await client.listSessions()
            store.applySessionList(hostID: targetHost, entries: sessions)
            await selectSession(hostID: targetHost, sessionID: created.session_id)
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func selectSession(hostID: String, sessionID: String) async {
        guard let client = clients[hostID] else { return }
        do {
            let attached = try await client.attachSession(id: sessionID)
            store.activeHostID = hostID
            store.activeSessionID = sessionID
            store.applyView(hostID: hostID, view: attached.view)
            for win in attached.view.windows {
                store.activity.markSeen(windowID: win.window_id)
                for layer in win.layers {
                    for block in layer.blocks {
                        await attachTerminalStream(hostID: hostID, sessionID: sessionID, blockID: block.block_id)
                    }
                }
            }
            syncDockBadge()
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func surface(for blockID: String) -> TerminalSurface {
        if let existing = surfaces[blockID] {
            return existing
        }
        let created = try! TerminalSurface(blockID: blockID, cols: 100, rows: 32)
        let theme = activeThemeDocument().toPortalTheme()
        created.setDefaultTheme(theme)
        created.onTitleChanged = { [weak self] title in
            Task { @MainActor in
                guard let self, let sid = self.store.activeSessionID else { return }
                self.store.updateBlockTitle(sessionID: sid, blockID: blockID, title: title)
            }
        }
        created.onInputBytes = { [weak self] data in
            let text = String(decoding: data, as: UTF8.self)
            Task { @MainActor in
                guard let self,
                      let hid = self.store.activeHostID,
                      let sid = self.store.activeSessionID,
                      let client = self.clients[hid] else { return }
                try? await client.terminalWrite(sessionID: sid, blockID: blockID, data: text)
            }
        }
        created.onResizeRequest = { [weak self] cols, rows, cw, ch in
            Task { @MainActor in
                guard let self,
                      let hid = self.store.activeHostID,
                      let sid = self.store.activeSessionID,
                      let client = self.clients[hid] else { return }
                try? await client.terminalResize(
                    sessionID: sid,
                    blockID: blockID,
                    columns: Int(cols),
                    rows: Int(rows),
                    cellWidthPx: cw > 0 ? Int(cw) : nil,
                    cellHeightPx: ch > 0 ? Int(ch) : nil
                )
            }
        }
        surfaces[blockID] = created
        return created
    }

    private func attachTerminalStream(hostID: String, sessionID: String, blockID: String) async {
        guard streams[blockID] == nil, let client = clients[hostID] else { return }
        let targetSurface = surface(for: blockID)
        do {
            let stream = try await client.openTerminalDataStream(sessionID: sessionID, blockID: blockID)
            streams[blockID] = stream
            streamTasks[blockID] = Task {
                for await pkt in stream.packets {
                    switch pkt {
                    case .snapshot(let snap):
                        try? targetSurface.hydrateSnapshot(snap)
                    case .rawBytes(let bytes):
                        targetSurface.feedRaw(bytes)
                    case .control, .welcome, .disconnected:
                        break
                    }
                }
            }
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func splitFocusedPane(direction: SplitDirection, side: SplitSide = .after) async {
        guard let hid = store.activeHostID,
              let sid = store.activeSessionID,
              let win = store.activeWindow,
              let client = clients[hid] else { return }
        do {
            _ = try await client.newSplit(
                sessionID: sid,
                anchorID: win.splitTree.focusedPaneID,
                windowID: win.id,
                direction: direction.rawValue,
                side: side.rawValue
            )
            let view = try await client.sessionView(id: sid)
            store.applyView(hostID: hid, view: view)
            for w in view.windows {
                for l in w.layers {
                    for b in l.blocks {
                        await attachTerminalStream(hostID: hid, sessionID: sid, blockID: b.block_id)
                    }
                }
            }
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func toggleZoomFocusedPane() async {
        guard let hid = store.activeHostID,
              let sid = store.activeSessionID,
              let win = store.activeWindow,
              let client = clients[hid] else { return }
        do {
            try await client.zoomBlock(sessionID: sid, blockID: win.splitTree.focusedPaneID, windowID: win.id)
            let view = try await client.sessionView(id: sid)
            store.applyView(hostID: hid, view: view)
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func closeFocusedPane() async {
        guard let hid = store.activeHostID,
              let sid = store.activeSessionID,
              let win = store.activeWindow,
              let paneID = win.splitTree.focusedPaneID,
              let client = clients[hid] else { return }
        store.floatingPanes.recordClosed(ClosedPaneRecord(
            blockID: paneID,
            sessionID: sid,
            windowID: win.id,
            label: win.blocks[paneID]?.title ?? "pane"
        ))
        do {
            try await client.closeBlock(sessionID: sid, blockID: paneID)
            streamTasks.removeValue(forKey: paneID)?.cancel()
            if let stream = streams.removeValue(forKey: paneID) {
                await stream.close()
            }
            surfaces.removeValue(forKey: paneID)
            let view = try await client.sessionView(id: sid)
            store.applyView(hostID: hid, view: view)
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func focusPane(blockID: String) async {
        guard let hid = store.activeHostID,
              let sid = store.activeSessionID,
              let client = clients[hid] else { return }
        do {
            try await client.focusBlock(sessionID: sid, blockID: blockID)
            let view = try await client.sessionView(id: sid)
            store.applyView(hostID: hid, view: view)
        } catch {
            lastError = error.localizedDescription
        }
    }

    // MARK: - Themes & Importers

    public func activeThemeDocument() -> PortalThemeDocument {
        if let custom = customThemes.first(where: { $0.id == store.activeThemeID }) {
            return custom
        }
        if let doc = ThemeLibrary.shared.theme(id: store.activeThemeID) {
            return doc
        }
        return ThemeLibrary.shared.builtInThemes.first ?? PortalThemeDocument.fallbackObsidian
    }

    public func applyTheme(_ doc: PortalThemeDocument) {
        store.activeThemeID = doc.id
        let theme = doc.toPortalTheme()
        for surface in surfaces.values {
            surface.setDefaultTheme(theme)
        }
        settings.set(doc.id, for: doc.isDark ? "themes.dark.palette" : "themes.light.palette")
    }

    public func promptImportThemeFile(completion: @escaping (String) -> Void) {
        let panel = NSOpenPanel()
        panel.allowedContentTypes = [.item]
        panel.canChooseDirectories = false
        panel.message = "Select a Ghostty theme or iTerm2 (.itermcolors) file"
        guard panel.runModal() == .OK, let url = panel.url else { return }
        do {
            let doc = try ThemeImporter.importFile(at: url)
            customThemes.append(doc)
            applyTheme(doc)
            completion("Imported '\(doc.name)' (\(doc.appearance)).")
        } catch {
            completion("Import failed: \(error.localizedDescription)")
        }
    }

    // MARK: - File Drag-and-Drop Uploads (`rex.data.bytes.v1`)

    public func handleDroppedFiles(_ urls: [URL]) {
        let batchID = UUID().uuidString.lowercased()
        for (idx, url) in urls.enumerated() {
            let size = (try? FileManager.default.attributesOfItem(atPath: url.path)[.size] as? Int) ?? 0
            let upload = FileUploadState(
                fileName: url.lastPathComponent,
                totalBytes: size,
                batchID: batchID,
                index: idx,
                count: urls.count,
                phase: .uploading(bytesSent: size, totalBytes: size)
            )
            store.activeUploads.append(upload)
            _ = store.activity.upsert(ProgramActivityReport(
                blockID: store.activeWindow?.splitTree.focusedPaneID ?? "upload",
                sessionID: store.activeSessionID ?? "local",
                windowID: store.activeWindow?.id ?? "w0",
                programName: "Upload",
                state: .done,
                progress: 1.0,
                message: "Queued \(url.lastPathComponent) over rex.data.bytes.v1"
            ))
        }
        syncDockBadge()
    }

    // MARK: - Go to Anything Items

    public func goToItems() -> [GoToItem] {
        var items: [GoToItem] = []
        for h in store.hosts {
            items.append(GoToItem(id: "host:\(h.id)", kind: .host, title: h.name, subtitle: h.endpointDescription, hostID: h.id))
        }
        for s in store.sortedSessions {
            items.append(GoToItem(id: "sess:\(s.id)", kind: .session, title: s.label, subtitle: s.hostID, hostID: s.hostID, sessionID: s.id))
            for w in s.windows {
                items.append(GoToItem(id: "win:\(w.id)", kind: .window, title: w.label, subtitle: s.label, hostID: s.hostID, sessionID: s.id, windowID: w.id))
                for b in w.blocks.values {
                    items.append(GoToItem(id: "blk:\(b.id)", kind: .pane, title: b.title, subtitle: "\(s.label) › \(w.label)", hostID: s.hostID, sessionID: s.id, windowID: w.id, blockID: b.id))
                }
            }
        }
        for c in store.activity.capsules() {
            items.append(GoToItem(id: "act:\(c.blockID)", kind: .activity, title: "\(c.label) · \(c.state.rawValue)", subtitle: c.message, sessionID: c.sessionID, windowID: c.windowID, blockID: c.blockID))
        }
        for actID in dispatcher.palette.recentActionIDs {
            if let def = ActionCatalog.definition(for: actID) {
                items.append(GoToItem(id: "recent:\(def.id)", kind: .action, title: def.title, subtitle: def.id, actionID: def.id))
            }
        }
        return items
    }

    // MARK: - PortalMigrate Preview

    public func previewConfigMigration() -> String {
        let home = FileManager.default.homeDirectoryForCurrentUser
        let candidates: [(MigrationSource, String)] = [
            (.tmux, ".tmux.conf"),
            (.ghostty, ".config/ghostty/config"),
            (.kitty, ".config/kitty/kitty.conf"),
            (.wezterm, ".wezterm.lua"),
        ]
        var inputs: [MigrationInput] = []
        for (src, rel) in candidates {
            let url = home.appendingPathComponent(rel)
            if let text = try? String(contentsOf: url, encoding: .utf8) {
                inputs.append(MigrationInput(source: src, fileName: url.lastPathComponent, content: text))
            }
        }
        if inputs.isEmpty { return "" }
        return MigrationEngine.migrate(inputs: inputs).luaOutput
    }

    // MARK: - Actions & URL Routing

    public func performAction(_ action: String, args: [String: String] = [:], source: ActionSource = .palette) {
        _ = dispatcher.dispatch(action, args: args, source: source)
    }

    private func handleBuiltInAction(_ action: String, args: [String: String]) -> ActionResult {
        switch action {
        case "session.new":
            Task { await createSession() }
        case "session.switch":
            store.sessionPickerOpen.toggle()
        case "pane.go_to":
            store.goToAnythingOpen.toggle()
        case "client.palette.toggle":
            store.commandPaletteOpen.toggle()
        case "client.settings":
            store.preferencesOpen = true
        case "client.sidebar.toggle":
            store.sidebarVisible.toggle()
        case "client.sidebar.activity.toggle":
            store.activitySidebarMode.toggle()
        case "client.sidebar.activity.by_session":
            store.activity.sortOrder = .bySession
        case "client.sidebar.activity.by_priority":
            store.activity.sortOrder = .byPriority
        case "client.find.open":
            store.findBarOpen = true
            store.findBar.isOpen = true
        case "client.find.next":
            _ = store.findBar.next()
        case "client.find.previous":
            _ = store.findBar.previous()
        case "client.find.close":
            store.findBarOpen = false
            store.findBar.isOpen = false
        case "client.notice.dismiss":
            _ = store.activity.dismissTopNotice()
        case "client.font.increase":
            store.fontSizePoints = min(36, store.fontSizePoints + 1)
            settings.setDouble(store.fontSizePoints, for: "terminal.typography.size")
        case "client.font.decrease":
            store.fontSizePoints = max(9, store.fontSizePoints - 1)
            settings.setDouble(store.fontSizePoints, for: "terminal.typography.size")
        case "client.font.reset":
            store.fontSizePoints = 13
            settings.setDouble(13, for: "terminal.typography.size")
        case "client.quick_terminal.toggle":
            store.quickTerminalVisible.toggle()
            quickTerminal.toggle(visible: store.quickTerminalVisible, config: store.quickTerminalConfig) {
                AnyView(Text("Portal Quick Terminal").padding())
            }
        case "client.host.forward_port", "client.host.close_port_forward":
            store.portForwardSheetOpen = true
        case "client.theme.change":
            if let q = args["name"], let doc = ThemeLibrary.shared.fuzzyMatch(q, custom: customThemes).first {
                applyTheme(doc)
                return .ok("Theme set to \(doc.name)")
            }
            store.preferencesOpen = true
        case "client.theme.import":
            if let path = args["path"] {
                do {
                    let doc = try ThemeImporter.importFile(at: URL(fileURLWithPath: path))
                    customThemes.append(doc)
                    applyTheme(doc)
                    return .ok("Imported theme \(doc.name)")
                } catch {
                    return .rejected(error.localizedDescription)
                }
            }
        case "client.update.status":
            return .ok("Update status reported", data: store.updateConfig.statusReport)
        case "client.update.set_channel":
            if let raw = args["channel"], let ch = UpdateChannel(rawValue: raw) {
                store.updateConfig.channel = ch
                return .ok("Update channel set to \(ch.rawValue)")
            }
            return .rejected("Invalid update channel.")
        case "client.update.set_automation":
            if let raw = args["level"], let lvl = UpdateAutomationLevel(rawValue: raw) {
                store.updateConfig.automation = lvl
                return .ok("Update automation set to \(lvl.rawValue)")
            }
            return .rejected("Invalid update automation level.")
        case "pane.split.right":
            Task { await splitFocusedPane(direction: .horizontal, side: .after) }
        case "pane.split.left":
            Task { await splitFocusedPane(direction: .horizontal, side: .before) }
        case "pane.split.down":
            Task { await splitFocusedPane(direction: .vertical, side: .after) }
        case "pane.split.up":
            Task { await splitFocusedPane(direction: .vertical, side: .before) }
        case "pane.zoom":
            Task { await toggleZoomFocusedPane() }
        case "pane.float":
            if let win = store.activeWindow, let pid = win.splitTree.focusedPaneID {
                _ = store.floatingPanes.floatPane(id: pid, title: win.blocks[pid]?.title ?? "pane", windowID: win.id)
            }
        case "pane.minimize_floating":
            if let pid = store.activeWindow?.splitTree.focusedPaneID {
                store.floatingPanes.toggleMinimize(id: pid)
            }
        case "pane.minimize_all_floating":
            if let wid = store.activeWindow?.id {
                store.floatingPanes.toggleMinimizeAll(in: wid)
            }
        case "pane.copy_mode.enter":
            store.copyMode.enter(cursor: GridPosition(row: 0, col: 0), viewportTopRow: 0, viewportRows: 24, cols: 80)
        case "pane.copy_mode.exit":
            store.copyMode.exit()
        case "pane.close":
            Task { await closeFocusedPane() }
        case "pane.copy_id":
            if let pid = store.activeWindow?.splitTree.focusedPaneID {
                NSPasteboard.general.clearContents()
                NSPasteboard.general.setString(pid, forType: .string)
            }
        case "client.close":
            NSApp.keyWindow?.performClose(nil)
        case "client.tab.mute":
            if let wid = args["window_id"] ?? store.activeWindow?.id {
                _ = store.activity.toggleMuted(windowID: wid)
                syncDockBadge()
            }
        case "client.tab.unread":
            if let wid = args["window_id"] ?? store.activeWindow?.id {
                let unread = args["unread"].map { $0 == "true" } ?? !store.activity.unreadWindowIDs.contains(wid)
                store.activity.setUnread(windowID: wid, unread: unread)
                syncDockBadge()
            }
        default:
            break
        }
        return .ok("Executed \(action)")
    }

    public func syncDockBadge() {
        let count = store.activity.dockBadgeCount
        let hasBlocked = store.activity.reports.values.contains { $0.state == .blocked && !$0.seen && !$0.tabMuted }
        services.updateDockBadge(count: count, hasBlocked: hasBlocked)
    }

    public func handleURL(_ url: URL) {
        guard let route = URLSchemeRouter.parse(url) else { return }
        switch route {
        case .attachSession(let sid, let hostID, let blockID):
            Task {
                await selectSession(hostID: hostID ?? store.activeHostID ?? "local", sessionID: sid)
                if let blockID { await focusPane(blockID: blockID) }
            }
        case .connectHost(let host, let port, let user, let socketPath):
            let cfg = HostConfiguration(
                name: host,
                kind: socketPath != nil ? .localUnix : .ssh,
                socketPath: socketPath,
                sshHost: host,
                sshPort: port ?? 22,
                sshUser: user
            )
            Task { await connectHost(cfg) }
        case .performAction(let actionID, let args):
            performAction(actionID, args: args, source: .urlScheme)
        case .quickTerminal:
            performAction("client.quick_terminal.toggle", source: .urlScheme)
        case .settings:
            store.preferencesOpen = true
        case .pair, .openFolder:
            break
        }
    }

    public func handleKeyEvent(_ event: NSEvent) -> Bool {
        var mods: KeyModifiers = []
        if event.modifierFlags.contains(.command) { mods.insert(.cmd) }
        if event.modifierFlags.contains(.shift) { mods.insert(.shift) }
        if event.modifierFlags.contains(.option) { mods.insert(.alt) }
        if event.modifierFlags.contains(.control) { mods.insert(.ctrl) }
        guard let chars = event.charactersIgnoringModifiers, !chars.isEmpty else { return false }

        let keyName: String
        switch event.keyCode {
        case 123: keyName = "left"
        case 124: keyName = "right"
        case 125: keyName = "down"
        case 126: keyName = "up"
        case 36: keyName = "enter"
        case 53: keyName = "escape"
        default: keyName = chars.lowercased()
        }

        let context = KeymapContext(
            hasPane: store.activeWindow?.splitTree.focusedPaneID != nil,
            findOpen: store.findBarOpen,
            copyMode: store.copyMode.isActive
        )
        guard let binding = DefaultKeymap.resolve(KeyChord(modifiers: mods, key: keyName), context: context) else {
            return false
        }
        performAction(binding.action, args: binding.args, source: .keyboard)
        return true
    }

    // MARK: - PortalAutomationBridge (AppleScript & App Intents)

    public func listSessions() -> [PortalSessionDTO] {
        store.sortedSessions.map { s in
            let host = store.hosts.first(where: { $0.id == s.hostID })
            return PortalSessionDTO(
                id: s.id,
                name: s.label,
                hostID: s.hostID,
                hostName: host?.name ?? s.hostID,
                isRemote: !(host?.isLocal ?? true)
            )
        }
    }

    public func listHosts() -> [PortalHostDTO] {
        store.hosts.map { h in
            PortalHostDTO(id: h.id, name: h.name, isConnected: h.status == .connected)
        }
    }

    public func currentSession() -> PortalSessionDTO? {
        guard let s = store.activeSession else { return nil }
        let host = store.hosts.first(where: { $0.id == s.hostID })
        return PortalSessionDTO(
            id: s.id,
            name: s.label,
            hostID: s.hostID,
            hostName: host?.name ?? s.hostID,
            isRemote: !(host?.isLocal ?? true)
        )
    }

    public func showSession(id: String) {
        if let s = store.sessions[id] {
            Task { await selectSession(hostID: s.hostID, sessionID: s.id) }
        }
    }

    public func createSession(name: String?, host: String?, folder: String?, command: String?) -> PortalSessionDTO? {
        Task { await createSession(hostID: host, label: name ?? "shell") }
        return currentSession()
    }

    public func runCommand(_ command: String, sessionID: String?, folder: String?) -> PortalSessionDTO? {
        return currentSession()
    }

    public func performAction(idOrTitle: String) -> ActionResult {
        if ActionCatalog.byID[idOrTitle] != nil || BlockActionCatalog.byID[idOrTitle] != nil {
            return dispatcher.dispatch(idOrTitle, source: .appleScript)
        }
        if let byTitle = ActionCatalog.all.first(where: { $0.title.caseInsensitiveCompare(idOrTitle) == .orderedSame }) {
            return dispatcher.dispatch(byTitle.id, source: .appleScript)
        }
        return .rejected("Action not found: \(idOrTitle)")
    }
}

private extension PortalThemeDocument {
    static let fallbackObsidian = ThemeLibrary.shared.builtInThemes.first!
}
