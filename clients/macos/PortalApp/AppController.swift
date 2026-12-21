import AppKit
import ClientCore
import Foundation
import GhosttyRender
import GhosttyTerminal
import Keymap
import Observation
import SplitEngine
import Sync

@MainActor
@Observable
public final class AppController {
    public let store = PortalStore()
    public var hostConfigs: [HostConfiguration] = [.localDefault()]
    public var showAddHostSheet: Bool = false
    public var findQuery: String = ""
    public var commandQuery: String = ""
    public var lastError: String?

    private let serverManager = BundledServerManager()
    private var clients: [String: PortalClient] = [:]
    private var streams: [String: TerminalDataStream] = [:]
    private var streamTasks: [String: Task<Void, Never>] = [:]
    private var surfaces: [String: TerminalSurface] = [:]

    public init() {}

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
            endpoint = .unixSocket(path: config.socketPath ?? HostConfiguration.defaultLocalSocketPath())
        case .ssh:
            // SSH direct-tcpip forwarding attaches to localhost forwarded endpoint.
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
                for layer in win.layers {
                    for block in layer.blocks {
                        await attachTerminalStream(hostID: hostID, sessionID: sessionID, blockID: block.block_id)
                    }
                }
            }
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func surface(for blockID: String) -> TerminalSurface {
        if let existing = surfaces[blockID] {
            return existing
        }
        let created = try! TerminalSurface(blockID: blockID, cols: 100, rows: 32)
        created.setDefaultTheme(.portalObsidian)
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
              let paneID = store.activeWindow?.splitTree.focusedPaneID,
              let client = clients[hid] else { return }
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

    public func performAction(_ action: String) {
        switch action {
        case "session.new":
            Task { await createSession() }
        case "session.switch":
            store.sessionPickerOpen.toggle()
        case "client.palette.toggle":
            store.commandPaletteOpen.toggle()
        case "client.sidebar.toggle":
            store.sidebarVisible.toggle()
        case "client.find.open":
            store.findBarOpen = true
        case "client.find.close":
            store.findBarOpen = false
        case "client.font.increase":
            store.fontSizePoints = min(28, store.fontSizePoints + 1)
        case "client.font.decrease":
            store.fontSizePoints = max(9, store.fontSizePoints - 1)
        case "client.font.reset":
            store.fontSizePoints = 13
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
        case "pane.close":
            Task { await closeFocusedPane() }
        case "client.close":
            NSApp.keyWindow?.performClose(nil)
        default:
            break
        }
    }

    public func handleURL(_ url: URL) {
        guard url.scheme?.lowercased() == PortalProtocol.urlScheme else { return }
        if url.host == "session", let sid = url.pathComponents.dropFirst().first, !sid.isEmpty {
            Task { await selectSession(hostID: store.activeHostID ?? "local", sessionID: sid) }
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
            copyMode: false
        )
        guard let binding = DefaultKeymap.resolve(KeyChord(modifiers: mods, key: keyName), context: context) else {
            return false
        }
        performAction(binding.action)
        return true
    }
}
