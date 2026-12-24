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

public struct ViewerPreviewSnapshot {
    public let image: CGImage
    public let headerLeft: String
    public let headerRight: String
    public let siblings: [String]
    public let selectedIndex: Int
    public let footerHint: String
}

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
    /// Optional lines per block ID used by snapshot fixtures and Find/Copy Mode previews.
    public var previewLinesByBlock: [String: [String]] = [:]
    /// Optional native Kitty/Metal raster viewer previews (used by snapshot showcase).
    public var viewerPreviewByBlock: [String: ViewerPreviewSnapshot] = [:]
    /// Explicit gate separating seeded snapshot fixtures from live-attached Metal surfaces.
    public var isSnapshotFixtureMode: Bool = false

    private let serverManager = BundledServerManager()
    private var clients: [String: PortalClient] = [:]
    private var streams: [String: TerminalDataStream] = [:]
    private var streamTasks: [String: Task<Void, Never>] = [:]
    private var transferTasks: [String: Task<Void, Never>] = [:]
    private var surfaces: [String: TerminalSurface] = [:]
    private var actionRouter: PortalActionRouter?

    public init() {
        store.syncAllSettings(from: settings)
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

        // Keep dispatcher remote-control gate and all live store properties synced with Settings.
        dispatcher.remoteControlEnabled = settings.bool(for: "general.client_info.remote_control")
        settings.onChange = { [weak self] ev in
            guard let self else { return }
            self.store.applySetting(key: ev.key, value: ev.value)
            if ev.key == "general.client_info.remote_control" {
                self.dispatcher.remoteControlEnabled = self.settings.bool(for: ev.key)
            } else if ev.key == "quick.terminal.shortcut" {
                self.quickTerminal.registerGlobalHotKey(shortcut: ev.value) { [weak self] in
                    self?.performAction("client.quick_terminal.toggle", source: .keyboard)
                }
            } else if ev.key == "themes.dark.palette" || ev.key == "themes.light.palette" || ev.key == "interface.appearance.scheme" {
                if let doc = ThemeLibrary.shared.theme(id: self.store.activeThemeID) {
                    self.applyTheme(doc, persistSetting: false)
                }
            }
        }
        let initialHotKey = settings.string(for: "quick.terminal.shortcut")
        if !initialHotKey.isEmpty {
            quickTerminal.registerGlobalHotKey(shortcut: initialHotKey) { [weak self] in
                self?.performAction("client.quick_terminal.toggle", source: .keyboard)
            }
        }
    }

    private func registerActionHandlers() {
        let callbacks = PortalActionCallbacks()
        callbacks.onCreateSession = { [weak self] hostID, label in
            guard let self else { return }
            let targetHost = hostID ?? self.store.activeHostID ?? "local"
            if self.clients[targetHost] != nil {
                Task { await self.createSession(hostID: hostID, label: label) }
            } else {
                _ = self.store.createLocalSession(hostID: targetHost, label: label)
            }
        }
        callbacks.onSelectSession = { [weak self] hostID, sessionID in
            guard let self else { return }
            if self.clients[hostID] != nil {
                Task { await self.selectSession(hostID: hostID, sessionID: sessionID) }
            } else {
                self.store.activeHostID = hostID
                self.store.activeSessionID = sessionID
                self.store.recordNavigationVisit()
            }
        }
        callbacks.onSplitPane = { [weak self] dir, side in
            guard let self else { return }
            if let hid = self.store.activeHostID, self.clients[hid] != nil {
                Task { await self.splitFocusedPane(direction: dir, side: side) }
            } else if let sid = self.store.activeSessionID,
                      var sess = self.store.sessions[sid],
                      let widx = sess.windows.firstIndex(where: { $0.id == sess.activeWindow?.id }),
                      let anchor = sess.windows[widx].splitTree.focusedPaneID {
                let newID = "pane-\(UUID().uuidString.prefix(6).lowercased())"
                sess.windows[widx].splitTree.split(
                    anchorID: anchor,
                    newPaneID: newID,
                    splitID: "sp-\(UUID().uuidString.prefix(6).lowercased())",
                    direction: dir,
                    side: side
                )
                sess.windows[widx].blocks[newID] = BlockState(
                    from: ViewBlock(block_id: newID, label: "shell", creator_name: PortalProtocol.creatorTerminal, flavor: PortalProtocol.flavorTerminalShell)
                )
                self.store.sessions[sid] = sess
            }
        }
        callbacks.onZoomPane = { [weak self] in
            guard let self else { return }
            if let hid = self.store.activeHostID, self.clients[hid] != nil {
                Task { await self.toggleZoomFocusedPane() }
            } else {
                self.store.updateActiveWindowSplitTree { $0.toggleZoom() }
            }
        }
        callbacks.onClosePane = { [weak self] in
            guard let self else { return }
            let win = self.store.activeWindow
            let pid = win?.splitTree.focusedPaneID
            guard self.confirmCloseIfNeeded(targetDescription: "this pane", windowID: win?.id, paneID: pid) else {
                return
            }
            if let hid = self.store.activeHostID, self.clients[hid] != nil {
                Task { await self.closeFocusedPane() }
            } else {
                self.store.updateActiveWindowSplitTree { tree in
                    if let pid = tree.focusedPaneID { tree.remove(paneID: pid) }
                }
            }
        }
        callbacks.onFocusPane = { [weak self] bid in
            guard let self else { return }
            if let hid = self.store.activeHostID, self.clients[hid] != nil {
                Task { await self.focusPane(blockID: bid) }
            } else {
                self.store.updateActiveWindowSplitTree { $0.focusedPaneID = bid }
            }
        }
        callbacks.onToggleQuickTerminal = { [weak self] in
            guard let self else { return }
            self.quickTerminal.toggle(visible: self.store.quickTerminalVisible, config: self.store.quickTerminalConfig) {
                AnyView(QuickTerminalContentView(controller: self))
            }
        }
        callbacks.onChangeTheme = { [weak self] query in
            guard let self else { return .rejected("Controller unavailable.") }
            if let q = query, let doc = ThemeLibrary.shared.fuzzyMatch(q, custom: self.customThemes).first {
                self.applyTheme(doc)
                return .ok("Theme set to \(doc.name)")
            }
            self.store.preferencesOpen = true
            return .ok("Opened theme picker")
        }
        callbacks.onImportTheme = { [weak self] path in
            guard let self else { return .rejected("Controller unavailable.") }
            do {
                let doc = try ThemeImporter.importFile(at: URL(fileURLWithPath: path))
                self.customThemes.append(doc)
                self.applyTheme(doc)
                return .ok("Imported theme \(doc.name)")
            } catch {
                return .rejected(error.localizedDescription)
            }
        }
        callbacks.onOpenURL = { url in
            NSWorkspace.shared.open(url)
        }
        callbacks.onCopyString = { text in
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(text, forType: .string)
        }
        callbacks.onPasteClipboard = {
            NSPasteboard.general.string(forType: .string)
        }
        callbacks.onSendKey = { [weak self] key in
            guard let self, let bid = self.store.activeWindow?.splitTree.focusedPaneID else { return }
            self.surfaces[bid]?.sendText(key)
        }
        callbacks.onScrollPane = { [weak self] delta in
            guard let self, let bid = self.store.activeWindow?.splitTree.focusedPaneID else { return }
            self.surfaces[bid]?.scrollDelta(delta)
        }
        callbacks.onTerminalClear = { [weak self] in
            guard let self, let bid = self.store.activeWindow?.splitTree.focusedPaneID else { return }
            self.surfaces[bid]?.sendText("\u{0C}")
        }
        callbacks.onTerminalReset = { [weak self] in
            guard let self, let bid = self.store.activeWindow?.splitTree.focusedPaneID else { return }
            self.surfaces[bid]?.sendText("\u{1B}c")
        }
        callbacks.onSyncDockBadge = { [weak self] in
            self?.syncDockBadge()
        }
        callbacks.onCloseWindow = {
            NSApp?.keyWindow?.performClose(nil)
        }
        callbacks.onActiveLines = { [weak self] in
            guard let self, let bid = self.store.activeWindow?.splitTree.focusedPaneID else { return [] }
            return self.previewLinesByBlock[bid] ?? []
        }
        callbacks.onRestartPlugin = { [weak self] pluginName in
            Task { @MainActor in
                await self?.restartPlugin(name: pluginName)
            }
        }
        callbacks.onOpenSelectedItem = { [weak self] blockID in
            Task { @MainActor in
                await self?.openSelectedItemInBrowser(blockID: blockID)
            }
        }
        callbacks.onInvokeBlockMethod = { [weak self] blockID, method, args in
            Task { @MainActor in
                guard let self,
                      let hid = self.store.activeHostID,
                      let sid = self.store.activeSessionID,
                      let client = self.clients[hid] else { return }
                var forwardArgs = args
                forwardArgs.removeValue(forKey: "block_id")
                do {
                    try await client.invokeBlockMethodVoid(
                        sessionID: sid,
                        blockID: blockID,
                        method: method,
                        args: forwardArgs
                    )
                } catch {
                    self.lastError = error.localizedDescription
                }
            }
        }
        callbacks.onDuplicateTab = { [weak self] in
            guard let self else { return }
            if let hid = self.store.activeHostID,
               let sid = self.store.activeSessionID,
               let current = self.store.activeWindow,
               let client = self.clients[hid] {
                Task { @MainActor in
                    do {
                        try await client.newWindow(sessionID: sid, label: "\(current.label) Copy")
                        let view = try await client.sessionView(id: sid)
                        self.store.applyView(hostID: hid, view: view)
                        for win in view.windows {
                            for layer in win.layers {
                                for blk in layer.blocks {
                                    await self.attachTerminalStream(hostID: hid, sessionID: sid, blockID: blk.block_id)
                                }
                            }
                        }
                    } catch {
                        self.lastError = error.localizedDescription
                    }
                }
            } else {
                _ = self.store.duplicateActiveTab()
            }
        }

        self.actionRouter = PortalActionRouter(
            store: store,
            settings: settings,
            dispatcher: dispatcher,
            callbacks: callbacks
        )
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
        quickTerminal.unregisterGlobalHotKey()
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

        Task { [weak self] in
            let events = await client.eventStream()
            for await event in events {
                await MainActor.run {
                    self?.store.applyControlEvent(event)
                }
            }
        }

        do {
            _ = try await client.connect()
            if let creators = try? await client.listBlockCreators() {
                store.applyBlockCreatorsChanged(creators)
            }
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
                guard let self else { return }
                if let sid = self.store.sessions.values.first(where: { sess in
                    sess.windows.contains(where: { $0.blocks[blockID] != nil })
                })?.id ?? self.store.activeSessionID {
                    self.store.updateBlockTitle(sessionID: sid, blockID: blockID, title: title)
                }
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

    public func applyTheme(_ doc: PortalThemeDocument, persistSetting: Bool = true) {
        store.activeThemeID = doc.id
        let theme = doc.toPortalTheme()
        for surface in surfaces.values {
            surface.setDefaultTheme(theme)
        }
        if persistSetting {
            settings.set(doc.id, for: doc.isDark ? "themes.dark.palette" : "themes.light.palette")
        }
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

    // MARK: - API Rev 64: Custom Blocks, Open Items & Plugin Lifecycle

    public func restartPlugin(name: String) async {
        store.markPluginRestarting(name: name)
        guard let hid = store.activeHostID, let client = clients[hid] else {
            store.lastStatusMessage = "Restart requested for \(name) (offline)"
            return
        }
        do {
            try await client.pluginRestart(name: name)
            store.markPluginHealthy(name: name)
            if let creators = try? await client.listBlockCreators() {
                store.applyBlockCreatorsChanged(creators)
            }
        } catch {
            lastError = error.localizedDescription
            store.lastStatusMessage = "Failed to restart \(name): \(error.localizedDescription)"
        }
    }

    public func openSelectedItemInBrowser(blockID: String) async {
        guard let hid = store.activeHostID,
              let sid = store.activeSessionID,
              let client = clients[hid] else {
            store.lastStatusMessage = "Open selected requires an active connection"
            return
        }
        let scheduler = BlockOpenScheduler(transport: ClientBlockOpenTransport(client: client))
        do {
            if let resp = try await scheduler.openSelectedFromFSBrowser(
                sessionID: sid,
                browserBlockID: blockID,
                openerBlockID: blockID,
                hostID: hid
            ) {
                store.lastStatusMessage = "Opened \(resp.mime) in \(resp.flavor)"
            } else {
                store.lastStatusMessage = "Nothing selected in file browser"
            }
        } catch {
            lastError = error.localizedDescription
            store.lastStatusMessage = error.localizedDescription
        }
    }

    // MARK: - File Drag-and-Drop & Cross-Block Transfers (`rex.data.bytes.v1`)

    public func cancelTransfer(id: String) {
        transferTasks[id]?.cancel()
        transferTasks.removeValue(forKey: id)
        if let idx = store.activeUploads.firstIndex(where: { $0.id == id }) {
            store.activeUploads[idx].phase = .cancelled
        }
        store.lastStatusMessage = "Cancelled transfer"
    }

    public func prepareFSBrowserDrag(blockID: String, at cell: DropCell) async -> PortalDragPayload? {
        guard let hid = store.activeHostID,
              let sid = store.activeSessionID,
              let client = clients[hid] else {
            return nil
        }
        if let resp = try? await client.blockDrag(sessionID: sid, blockID: blockID, at: cell),
           let items = resp.items, !items.isEmpty {
            return PortalDragPayload(
                sourceHostID: hid,
                sourceSessionID: sid,
                sourceBlockID: blockID,
                cell: cell,
                items: items
            )
        }
        // Fall back to structured `fs.selected` metadata if no cell-hit item was returned.
        if let selected = try? await client.fsSelected(sessionID: sid, blockID: blockID),
           let selItems = selected.items, !selItems.isEmpty {
            let dragItems = selItems.map { item in
                DragDropItem(
                    kind: item.kind,
                    name: item.name,
                    mime: item.mime,
                    size: item.size,
                    path: item.path
                )
            }
            return PortalDragPayload(
                sourceHostID: hid,
                sourceSessionID: sid,
                sourceBlockID: blockID,
                cell: cell,
                items: dragItems
            )
        }
        return nil
    }

    public func writePromisedFile(from payload: PortalDragPayload, itemIndex: Int, to destinationURL: URL) async throws {
        guard itemIndex >= 0 && itemIndex < payload.items.count else {
            throw BlockDropError.invalidSendItemIndex(index: itemIndex, count: payload.items.count)
        }
        let item = payload.items[itemIndex]
        if let inlineB64 = item.data, let inlineBytes = Data(base64Encoded: inlineB64) {
            try inlineBytes.write(to: destinationURL, options: .atomic)
            return
        }
        guard let sourceHostID = payload.sourceHostID,
              let client = clients[sourceHostID] else {
            throw PortalClientError.connectionClosed
        }
        let transferID = "download:\(UUID().uuidString.lowercased())"
        let displayName = item.name ?? destinationURL.lastPathComponent
        let total = Int(item.size ?? 0)
        store.activeUploads.append(FileUploadState(
            id: transferID,
            fileName: displayName,
            totalBytes: total,
            direction: .download,
            sourceBlockID: payload.sourceBlockID,
            phase: .queued
        ))

        do {
            let ref: String
            if let existingRef = item.ref, !existingRef.isEmpty {
                ref = existingRef
            } else if let remotePath = item.path, !remotePath.isEmpty {
                ref = transferID
                try await client.fsDownloadBegin(
                    sessionID: payload.sourceSessionID,
                    blockID: payload.sourceBlockID,
                    ref: ref,
                    paths: [remotePath],
                    recursive: item.kind == "directory"
                )
            } else {
                throw BlockDropError.missingSourceRef(itemIndex: itemIndex)
            }

            let stream = try await client.openBytesDataStream(
                sessionID: payload.sourceSessionID,
                blockID: payload.sourceBlockID,
                dataRefID: ref
            )
            defer { Task { await stream.close() } }
            try await stream.sendEndOfStream()

            var raw = Data()
            while let chunk = await stream.nextChunk() {
                try Task.checkCancellation()
                raw.append(chunk)
                updateTransferPhase(id: transferID, phase: .uploading(bytesSent: raw.count, totalBytes: max(total, raw.count)))
            }

            // `fs.download_begin` returns a POSIX ustar tar archive; unpack single file cleanly for Finder.
            if item.kind != "directory",
               let entries = try? USTARTarFileReader().readEntries(from: raw),
               let fileEntry = entries.first(where: { $0.kind == .file }) {
                try fileEntry.data.write(to: destinationURL, options: .atomic)
            } else if item.kind == "directory",
                      let entries = try? USTARTarFileReader().readEntries(from: raw) {
                try FileManager.default.createDirectory(at: destinationURL, withIntermediateDirectories: true)
                for entry in entries {
                    let target = destinationURL.appendingPathComponent(entry.path)
                    if entry.kind == .directory {
                        try FileManager.default.createDirectory(at: target, withIntermediateDirectories: true)
                    } else if entry.kind == .file {
                        try FileManager.default.createDirectory(at: target.deletingLastPathComponent(), withIntermediateDirectories: true)
                        try entry.data.write(to: target, options: .atomic)
                    }
                }
            } else {
                try raw.write(to: destinationURL, options: .atomic)
            }
            updateTransferPhase(id: transferID, phase: .completed(remotePath: destinationURL.path))
        } catch is CancellationError {
            updateTransferPhase(id: transferID, phase: .cancelled)
            throw CancellationError()
        } catch {
            updateTransferPhase(id: transferID, phase: .failed(error.localizedDescription))
            throw error
        }
    }

    public func handlePortalBlockDrop(_ payload: PortalDragPayload, onto targetBlockID: String, at cell: DropCell? = nil) {
        guard let targetHostID = store.activeHostID,
              let targetSessionID = store.activeSessionID,
              let targetClient = clients[targetHostID],
              let sourceHostID = payload.sourceHostID,
              let sourceClient = clients[sourceHostID] else {
            let id = "drop:\(UUID().uuidString.lowercased())"
            let firstName = payload.items.first?.name ?? "item"
            store.activeUploads.append(FileUploadState(
                id: id,
                fileName: firstName,
                totalBytes: Int(payload.items.first?.size ?? 0),
                direction: .crossHost,
                sourceBlockID: payload.sourceBlockID,
                targetBlockID: targetBlockID,
                phase: .failed("No active connection for drag-and-drop transfer")
            ))
            store.lastStatusMessage = "Drop requires active host connection"
            return
        }

        let targetBlock = store.activeWindow?.blocks[targetBlockID]
        let sameHost = (sourceHostID == targetHostID)
        let batchID = UUID().uuidString.lowercased()

        let task = Task { @MainActor [weak self] in
            guard let self else { return }
            defer { self.transferTasks.removeValue(forKey: batchID) }

            // Terminal pane drop: paste shell-quoted paths (staging remote items first when cross-host).
            if targetBlock?.isTerminalShell == true {
                if sameHost {
                    let paths = payload.items.compactMap(\.path)
                    if !paths.isEmpty {
                        let pasted = paths.map(BlockDrop.shellQuotePath).joined(separator: " ")
                        try? await targetClient.terminalInput(sessionID: targetSessionID, blockID: targetBlockID, parts: [.paste(pasted)])
                        self.store.lastStatusMessage = "Pasted \(paths.count) path(s)"
                    }
                    return
                }
                var stagedPaths: [String] = []
                for (idx, item) in payload.items.enumerated() {
                    let name = item.name ?? item.path.map { ($0 as NSString).lastPathComponent } ?? "file-\(idx)"
                    let xferID = "upload:\(UUID().uuidString.lowercased())"
                    let expectedSize = Int(item.size ?? 0)
                    self.store.activeUploads.append(FileUploadState(
                        id: xferID,
                        fileName: name,
                        totalBytes: expectedSize,
                        batchID: batchID,
                        index: idx,
                        count: payload.items.count,
                        direction: .crossHost,
                        sourceBlockID: payload.sourceBlockID,
                        targetBlockID: targetBlockID,
                        phase: .queued
                    ))
                    do {
                        let fileData = try await self.readSourceItemBytes(
                            client: sourceClient,
                            sessionID: payload.sourceSessionID,
                            blockID: payload.sourceBlockID,
                            item: item
                        )
                        try await self.uploadBytesToTerminal(
                            client: targetClient,
                            sessionID: targetSessionID,
                            blockID: targetBlockID,
                            uploadID: xferID,
                            fileName: name,
                            data: fileData,
                            batchID: batchID,
                            index: idx,
                            count: payload.items.count
                        )
                        stagedPaths.append("./\(name)")
                        self.updateTransferPhase(id: xferID, phase: .completed(remotePath: "./\(name)"))
                    } catch is CancellationError {
                        self.updateTransferPhase(id: xferID, phase: .cancelled)
                        return
                    } catch {
                        self.updateTransferPhase(id: xferID, phase: .failed(error.localizedDescription))
                        self.lastError = error.localizedDescription
                    }
                }
                if !stagedPaths.isEmpty {
                    let pasted = stagedPaths.map(BlockDrop.shellQuotePath).joined(separator: " ")
                    try? await targetClient.terminalInput(sessionID: targetSessionID, blockID: targetBlockID, parts: [.paste(pasted)])
                }
                return
            }

            // Non-terminal block drop: run DropContentSender (`drag` -> sanitized `drop` -> `rex.data.bytes.v1`).
            let firstName = payload.items.first?.name ?? "dropped item"
            let totalSize = payload.items.reduce(0) { $0 + Int($1.size ?? 0) }
            let xferID = "drop:\(UUID().uuidString.lowercased())"
            self.store.activeUploads.append(FileUploadState(
                id: xferID,
                fileName: payload.items.count == 1 ? firstName : "\(firstName) (+\(payload.items.count - 1))",
                totalBytes: totalSize,
                batchID: batchID,
                index: 0,
                count: payload.items.count,
                direction: sameHost ? .upload : .crossHost,
                sourceBlockID: payload.sourceBlockID,
                targetBlockID: targetBlockID,
                phase: .queued
            ))

            let transport = LiveDropContentTransport(
                sourceClient: sourceClient,
                targetClient: targetClient,
                sourceSessionID: payload.sourceSessionID,
                targetSessionID: targetSessionID
            ) { [weak self] sent, total in
                Task { @MainActor [weak self] in
                    self?.updateTransferPhase(id: xferID, phase: .uploading(bytesSent: sent, totalBytes: max(total, sent)))
                }
            }
            let sender = DropContentSender(transport: transport)
            do {
                let outcome = try await sender.perform(
                    query: BlockDrag.Query(
                        sessionID: payload.sourceSessionID,
                        sourceBlockID: payload.sourceBlockID,
                        sourceHostID: sourceHostID,
                        at: BlockDrag.Cell(x: payload.cell.x, y: payload.cell.y)
                    ),
                    target: BlockDrop.Target(
                        sessionID: targetSessionID,
                        blockID: targetBlockID,
                        hostID: targetHostID,
                        at: cell
                    )
                )
                self.updateTransferPhase(id: xferID, phase: .completed(remotePath: nil))
                self.store.lastStatusMessage = "Transferred \(outcome.droppedItemCount) item(s) (\(outcome.totalBytesTransferred) B)"
            } catch is CancellationError {
                self.updateTransferPhase(id: xferID, phase: .cancelled)
            } catch {
                self.updateTransferPhase(id: xferID, phase: .failed(error.localizedDescription))
                self.lastError = error.localizedDescription
                self.store.lastStatusMessage = "Drop failed: \(error.localizedDescription)"
            }
            self.syncDockBadge()
        }
        transferTasks[batchID] = task
    }

    public func handleDroppedFiles(_ urls: [URL]) {
        handleDroppedFiles(urls, onto: nil, at: nil)
    }

    public func handleDroppedFiles(_ urls: [URL], onto targetBlockID: String? = nil, at cell: DropCell? = nil) {
        guard !urls.isEmpty else { return }
        let resolvedBlockID = targetBlockID ?? store.activeWindow?.splitTree.focusedPaneID
        guard let targetHostID = store.activeHostID,
              let targetSessionID = store.activeSessionID,
              let blockID = resolvedBlockID,
              let client = clients[targetHostID] else {
            for (idx, url) in urls.enumerated() {
                let size = (try? FileManager.default.attributesOfItem(atPath: url.path)[.size] as? Int) ?? 0
                store.activeUploads.append(FileUploadState(
                    fileName: url.lastPathComponent,
                    totalBytes: size,
                    index: idx,
                    count: urls.count,
                    direction: .upload,
                    targetBlockID: resolvedBlockID,
                    phase: .failed("No active connection to target host")
                ))
            }
            store.lastStatusMessage = "Connect to a host to transfer dropped files"
            return
        }

        let targetHostIsLocal = store.hosts.first(where: { $0.id == targetHostID })?.isLocal ?? false
        let targetBlock = store.activeWindow?.blocks[blockID]
        let batchID = UUID().uuidString.lowercased()

        let task = Task { @MainActor [weak self] in
            guard let self else { return }
            defer { self.transferTasks.removeValue(forKey: batchID) }

            // Terminal pane drop: paste local shell-quoted paths directly; upload real bytes for remote hosts.
            if targetBlock?.isTerminalShell == true {
                if targetHostIsLocal {
                    let quoted = urls.map { BlockDrop.shellQuotePath($0.path) }.joined(separator: " ")
                    try? await client.terminalInput(sessionID: targetSessionID, blockID: blockID, parts: [.paste(quoted)])
                    self.store.lastStatusMessage = "Pasted \(urls.count) path(s)"
                    return
                }
                var uploadedPaths: [String] = []
                for (idx, url) in urls.enumerated() {
                    let fileName = url.lastPathComponent
                    let fileSize = (try? FileManager.default.attributesOfItem(atPath: url.path)[.size] as? Int) ?? 0
                    let xferID = "upload:\(UUID().uuidString.lowercased())"
                    self.store.activeUploads.append(FileUploadState(
                        id: xferID,
                        fileName: fileName,
                        totalBytes: fileSize,
                        batchID: batchID,
                        index: idx,
                        count: urls.count,
                        direction: .upload,
                        targetBlockID: blockID,
                        phase: .queued
                    ))
                    do {
                        let data = try Data(contentsOf: url)
                        try await self.uploadBytesToTerminal(
                            client: client,
                            sessionID: targetSessionID,
                            blockID: blockID,
                            uploadID: xferID,
                            fileName: fileName,
                            data: data,
                            batchID: batchID,
                            index: idx,
                            count: urls.count
                        )
                        uploadedPaths.append("./\(fileName)")
                        self.updateTransferPhase(id: xferID, phase: .completed(remotePath: "./\(fileName)"))
                    } catch is CancellationError {
                        self.updateTransferPhase(id: xferID, phase: .cancelled)
                        return
                    } catch {
                        self.updateTransferPhase(id: xferID, phase: .failed(error.localizedDescription))
                        self.lastError = error.localizedDescription
                    }
                }
                if !uploadedPaths.isEmpty {
                    let pasted = uploadedPaths.map(BlockDrop.shellQuotePath).joined(separator: " ")
                    try? await client.terminalInput(sessionID: targetSessionID, blockID: blockID, parts: [.paste(pasted)])
                }
                return
            }

            // Non-terminal block drop (`fs.browser`, `viewer.file`, custom plugin): call `drop` + stream real file bytes.
            let localItems: [(url: URL, item: BlockDrag.Item, size: Int)] = urls.map { url in
                var isDir: ObjCBool = false
                FileManager.default.fileExists(atPath: url.path, isDirectory: &isDir)
                let size = (try? FileManager.default.attributesOfItem(atPath: url.path)[.size] as? Int) ?? 0
                let mime = isDir.boolValue
                    ? "inode/directory"
                    : (UTType(filenameExtension: url.pathExtension)?.preferredMIMEType ?? "application/octet-stream")
                let item = BlockDrag.Item(
                    kind: isDir.boolValue ? "directory" : "file",
                    name: url.lastPathComponent,
                    mime: mime,
                    size: Int64(size),
                    path: url.path
                )
                return (url, item, size)
            }

            do {
                let prepared = try BlockDrop.prepareItems(
                    from: localItems.map(\.item),
                    sourceHostID: targetHostIsLocal ? targetHostID : nil,
                    targetHostID: targetHostID
                )
                let dropResp = try await client.blockDrop(
                    sessionID: targetSessionID,
                    blockID: blockID,
                    at: cell,
                    items: prepared
                )
                let sendEntries = dropResp.send ?? []
                for entry in sendEntries {
                    guard entry.item >= 0 && entry.item < localItems.count else { continue }
                    let local = localItems[entry.item]
                    let xferID = "upload:\(UUID().uuidString.lowercased())"
                    self.store.activeUploads.append(FileUploadState(
                        id: xferID,
                        fileName: local.url.lastPathComponent,
                        totalBytes: local.size,
                        batchID: batchID,
                        index: entry.item,
                        count: max(1, sendEntries.count),
                        direction: .upload,
                        targetBlockID: blockID,
                        phase: .queued
                    ))
                    do {
                        let data = try Data(contentsOf: local.url)
                        let stream = try await client.openBytesDataStream(
                            sessionID: targetSessionID,
                            blockID: blockID,
                            dataRefID: entry.ref
                        )
                        defer { Task { await stream.close() } }
                        let frames = BytesStreamCodec.encodeUploadFrames(data: data)
                        var sent = 0
                        for frame in frames {
                            try Task.checkCancellation()
                            try await stream.sendFrame(frame)
                            if !frame.isEmpty {
                                sent += frame.count
                                self.updateTransferPhase(id: xferID, phase: .uploading(bytesSent: sent, totalBytes: max(1, data.count)))
                            }
                        }
                        self.updateTransferPhase(id: xferID, phase: .completed(remotePath: nil))
                    } catch is CancellationError {
                        self.updateTransferPhase(id: xferID, phase: .cancelled)
                        return
                    } catch {
                        self.updateTransferPhase(id: xferID, phase: .failed(error.localizedDescription))
                        self.lastError = error.localizedDescription
                    }
                }
                self.store.lastStatusMessage = "Dropped \(urls.count) item(s)"
            } catch {
                self.lastError = error.localizedDescription
                self.store.lastStatusMessage = "Drop failed: \(error.localizedDescription)"
            }
            self.syncDockBadge()
        }
        transferTasks[batchID] = task
    }

    public func handleDroppedText(_ dropped: DroppedText, onto targetBlockID: String? = nil, at cell: DropCell? = nil) {
        guard !dropped.text.isEmpty else { return }
        let resolvedBlockID = targetBlockID ?? store.activeWindow?.splitTree.focusedPaneID
        guard let targetHostID = store.activeHostID,
              let targetSessionID = store.activeSessionID,
              let blockID = resolvedBlockID,
              let client = clients[targetHostID] else {
            store.lastStatusMessage = "Connect to a host to drop text"
            return
        }

        let targetBlock = store.activeWindow?.blocks[blockID]
        Task { @MainActor [weak self] in
            guard let self else { return }
            do {
                if targetBlock?.isTerminalShell == true {
                    try await client.terminalInput(
                        sessionID: targetSessionID,
                        blockID: blockID,
                        parts: [.paste(dropped.text)]
                    )
                    self.store.lastStatusMessage = "Pasted \(dropped.utf8ByteCount) byte(s)"
                } else {
                    let item = try dropped.toPreparedItem()
                    _ = try await client.blockDrop(
                        sessionID: targetSessionID,
                        blockID: blockID,
                        at: cell,
                        items: [item]
                    )
                    self.store.lastStatusMessage = "Dropped text (\(dropped.utf8ByteCount) B)"
                }
            } catch {
                self.lastError = error.localizedDescription
                self.store.lastStatusMessage = "Text drop failed: \(error.localizedDescription)"
            }
        }
    }

    private func updateTransferPhase(id: String, phase: FileUploadState.Phase) {
        if let idx = store.activeUploads.firstIndex(where: { $0.id == id }) {
            store.activeUploads[idx].phase = phase
        }
    }

    private func readSourceItemBytes(
        client: PortalClient,
        sessionID: String,
        blockID: String,
        item: DragDropItem
    ) async throws -> Data {
        if let b64 = item.data, let raw = Data(base64Encoded: b64) {
            return raw
        }
        let ref: String
        if let existing = item.ref, !existing.isEmpty {
            ref = existing
        } else if let path = item.path, !path.isEmpty {
            ref = "download:\(UUID().uuidString.lowercased())"
            try await client.fsDownloadBegin(sessionID: sessionID, blockID: blockID, ref: ref, paths: [path], recursive: false)
        } else {
            throw BlockDropError.missingSourceRef(itemIndex: 0)
        }
        let stream = try await client.openBytesDataStream(sessionID: sessionID, blockID: blockID, dataRefID: ref)
        defer { Task { await stream.close() } }
        try await stream.sendEndOfStream()
        let raw = try await stream.readAll()
        if let entries = try? USTARTarFileReader().readEntries(from: raw),
           let firstFile = entries.first(where: { $0.kind == .file }) {
            return firstFile.data
        }
        return raw
    }

    private func uploadBytesToTerminal(
        client: PortalClient,
        sessionID: String,
        blockID: String,
        uploadID: String,
        fileName: String,
        data: Data,
        batchID: String,
        index: Int,
        count: Int
    ) async throws {
        try await client.terminalUploadBegin(
            sessionID: sessionID,
            blockID: blockID,
            args: TerminalUploadBeginArgs(
                ref: uploadID,
                name: fileName,
                size: data.count,
                batch: batchID,
                index: index,
                count: count
            )
        )
        let stream = try await client.openBytesDataStream(
            sessionID: sessionID,
            blockID: blockID,
            dataRefID: uploadID
        )
        defer { Task { await stream.close() } }
        var sent = 0
        for frame in BytesStreamCodec.encodeUploadFrames(data: data) {
            try Task.checkCancellation()
            try await stream.sendFrame(frame)
            if !frame.isEmpty {
                sent += frame.count
                updateTransferPhase(id: uploadID, phase: .uploading(bytesSent: sent, totalBytes: max(1, data.count)))
            }
        }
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
        let targetSessionID = sessionID ?? store.activeSessionID
        let targetHost = targetSessionID.flatMap { store.sessions[$0]?.hostID } ?? store.activeHostID ?? "local"
        Task { @MainActor in
            guard let client = self.clients[targetHost] else {
                self.lastError = "No connected Portal server for host '\(targetHost)'."
                return
            }
            do {
                let resolvedSID: String
                if let existing = targetSessionID, self.store.sessions[existing] != nil {
                    resolvedSID = existing
                } else {
                    let label = folder.map { URL(fileURLWithPath: $0).lastPathComponent } ?? "command"
                    let created = try await client.createSession(label: label)
                    resolvedSID = created.session_id
                }
                let opts: [String: String] = folder.map { ["working_dir": $0] } ?? [:]
                let newBlk = try await client.newBlock(
                    sessionID: resolvedSID,
                    flavor: PortalProtocol.flavorTerminalShell,
                    label: command.split(separator: " ").first.map(String.init) ?? "shell",
                    options: opts
                )
                try await client.terminalInput(
                    sessionID: resolvedSID,
                    blockID: newBlk.block_id,
                    parts: [.text(command + "\r")]
                )
                let view = try await client.sessionView(id: resolvedSID)
                self.store.activeHostID = targetHost
                self.store.activeSessionID = resolvedSID
                self.store.applyView(hostID: targetHost, view: view)
                await self.attachTerminalStream(hostID: targetHost, sessionID: resolvedSID, blockID: newBlk.block_id)
            } catch {
                self.lastError = error.localizedDescription
            }
        }
        return targetSessionID.flatMap { sid in
            guard let s = store.sessions[sid] else { return nil }
            let host = store.hosts.first(where: { $0.id == s.hostID })
            return PortalSessionDTO(
                id: s.id,
                name: s.label,
                hostID: s.hostID,
                hostName: host?.name ?? s.hostID,
                isRemote: !(host?.isLocal ?? true)
            )
        } ?? currentSession()
    }

    public func confirmCloseIfNeeded(
        targetDescription: String,
        windowID: String? = nil,
        paneID: String? = nil,
        sessionID: String? = nil
    ) -> Bool {
        guard !isSnapshotFixtureMode,
              let reason = store.closeReason(in: windowID, paneID: paneID, sessionID: sessionID) else {
            return true
        }
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = "Close \(targetDescription)?"
        alert.informativeText = reason
        alert.addButton(withTitle: "Close")
        alert.addButton(withTitle: "Cancel")
        return alert.runModal() == .alertFirstButtonReturn
    }

    public func addPortForward(_ rule: PortForwardRule) async throws {
        guard let client = clients[rule.hostID],
              let sid = store.sessions.values.first(where: { $0.hostID == rule.hostID })?.id ?? store.activeSessionID else {
            throw PortalClientError.notConnected
        }
        struct TunnelOpts: Encodable {
            let address: String
            let port: Int
            let client_target: String
        }
        let blk = try await client.newBlock(
            sessionID: sid,
            flavor: rule.direction.flavor,
            label: rule.label,
            options: TunnelOpts(
                address: rule.bindAddress,
                port: rule.listenPort,
                client_target: "\(rule.targetHost):\(rule.targetPort)"
            )
        )
        var attachedRule = rule
        attachedRule.blockID = blk.block_id
        attachedRule.status = .active(connections: 0)
        if let info = try? await client.tunnelInfo(sessionID: sid, blockID: blk.block_id) {
            attachedRule.status = .active(connections: info.connections ?? 0)
        }
        try store.portForwards.add(attachedRule)
    }

    public func removePortForward(id: String) async throws {
        guard let rule = store.portForwards.rules.first(where: { $0.id == id }) else {
            throw PortForwardError.notFound(id)
        }
        if let blockID = rule.blockID {
            guard let client = clients[rule.hostID],
                  let sid = store.sessions.values.first(where: { $0.hostID == rule.hostID })?.id ?? store.activeSessionID else {
                throw PortalClientError.notConnected
            }
            try await client.closeBlock(sessionID: sid, blockID: blockID)
        }
        try store.portForwards.remove(id: id)
    }

    public func connectedClient(for hostID: String) -> PortalClient? {
        clients[hostID]
    }

    public func liveSurface(for blockID: String) -> TerminalSurface? {
        surfaces[blockID]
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

private struct ClientBlockOpenTransport: BlockOpenTransport {
    let client: PortalClient

    func listCreators() async throws -> [BlockCreatorInfo] {
        try await client.listBlockCreators()
    }

    func openItems(_ request: SessionOpenItemsRequest) async throws -> SessionOpenItemsResponse {
        try await client.openItems(request)
    }

    func fsSelected(sessionID: String, blockID: String) async throws -> FSSelectedResponse {
        try await client.fsSelected(sessionID: sessionID, blockID: blockID)
    }
}

private struct LiveDropContentTransport: DropContentTransport {
    let sourceClient: PortalClient
    let targetClient: PortalClient
    let sourceSessionID: String
    let targetSessionID: String
    let onProgress: @Sendable (Int, Int) -> Void

    func drag(sessionID: String, blockID: String, at: DropCell) async throws -> BlockDragResponse {
        try await sourceClient.blockDrag(sessionID: sourceSessionID, blockID: blockID, at: at)
    }

    func drop(sessionID: String, blockID: String, at: DropCell?, items: [DragDropItem]) async throws -> BlockDropResponse {
        try await targetClient.blockDrop(sessionID: targetSessionID, blockID: blockID, at: at, items: items)
    }

    func streamContent(
        sessionID: String,
        sourceBlockID: String,
        sourceRef: String,
        targetBlockID: String,
        targetRef: String
    ) async throws -> Int {
        let srcStream = try await sourceClient.openBytesDataStream(
            sessionID: sourceSessionID,
            blockID: sourceBlockID,
            dataRefID: sourceRef
        )
        let dstStream = try await targetClient.openBytesDataStream(
            sessionID: targetSessionID,
            blockID: targetBlockID,
            dataRefID: targetRef
        )
        defer {
            Task {
                await srcStream.close()
                await dstStream.close()
            }
        }
        try await srcStream.sendEndOfStream()
        var total = 0
        while let chunk = await srcStream.nextChunk() {
            try Task.checkCancellation()
            try await dstStream.sendFrame(chunk)
            total += chunk.count
            onProgress(total, total)
        }
        try await dstStream.sendEndOfStream()
        return total
    }
}

private extension PortalThemeDocument {
    static let fallbackObsidian = ThemeLibrary.shared.builtInThemes.first!
}
