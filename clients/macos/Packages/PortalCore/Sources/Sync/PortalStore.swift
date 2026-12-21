import ClientCore
import Features
import Foundation
import Observation
import SplitEngine

public struct HostState: Identifiable, Equatable, Sendable {
    public let id: String
    public var name: String
    public var endpointDescription: String
    public var isLocal: Bool
    public var status: ConnectionStatus

    public enum ConnectionStatus: Equatable, Sendable {
        case disconnected
        case connecting
        case connected
        case reconnecting(Int)
        case error(String)
    }

    public init(
        id: String,
        name: String,
        endpointDescription: String,
        isLocal: Bool,
        status: ConnectionStatus = .disconnected
    ) {
        self.id = id
        self.name = name
        self.endpointDescription = endpointDescription
        self.isLocal = isLocal
        self.status = status
    }
}

public struct BlockState: Identifiable, Equatable, Sendable {
    public let id: String
    public var label: String
    public var title: String
    public var creatorName: String
    public var flavor: String
    public var owner: String?

    public init(from wire: ViewBlock, existingTitle: String? = nil) {
        self.id = wire.block_id
        self.label = wire.label
        self.title = existingTitle ?? (wire.label.isEmpty ? "shell" : wire.label)
        self.creatorName = wire.creator_name
        self.flavor = wire.flavor
        self.owner = wire.owner
    }
}

public struct WindowState: Identifiable, Equatable, Sendable {
    public let id: String
    public var label: String
    public var splitTree: SplitTreeState
    public var blocks: [String: BlockState]

    public init(id: String, label: String, splitTree: SplitTreeState, blocks: [String: BlockState]) {
        self.id = id
        self.label = label
        self.splitTree = splitTree
        self.blocks = blocks
    }
}

public struct SessionState: Identifiable, Equatable, Sendable {
    public let id: String
    public var hostID: String
    public var label: String
    public var revision: UInt64
    public var activeWindowID: String?
    public var windows: [WindowState]

    public init(
        id: String,
        hostID: String,
        label: String,
        revision: UInt64 = 0,
        activeWindowID: String? = nil,
        windows: [WindowState] = []
    ) {
        self.id = id
        self.hostID = hostID
        self.label = label
        self.revision = revision
        self.activeWindowID = activeWindowID
        self.windows = windows
    }

    public var activeWindow: WindowState? {
        if let id = activeWindowID, let match = windows.first(where: { $0.id == id }) {
            return match
        }
        return windows.first
    }
}

@MainActor
@Observable
public final class PortalStore {
    public var hosts: [HostState] = []
    public var sessions: [String: SessionState] = [:]
    public var activeHostID: String?
    public var activeSessionID: String?
    public var sidebarVisible: Bool = true
    public var findBarOpen: Bool = false
    public var sessionPickerOpen: Bool = false
    public var commandPaletteOpen: Bool = false
    public var goToAnythingOpen: Bool = false
    public var preferencesOpen: Bool = false
    public var portForwardSheetOpen: Bool = false
    public var audioControlsOpen: Bool = false
    public var activitySidebarMode: Bool = false
    public var fontSizePoints: Double = 13.0
    public var activeThemeID: String = "portal-obsidian"

    public var activity = ActivityTracker()
    public var copyMode = CopyModeState()
    public var findBar = FindBarState()
    public var quickTerminalConfig = QuickTerminalConfig()
    public var quickTerminalVisible: Bool = false
    public var floatingPanes = FloatingPaneManager()
    public var portForwards = PortForwardManager()
    public var audioStatus = AudioStatus()
    public var clipboardPolicy = ClipboardPolicyController()
    public var updateConfig = UpdateFeedConfig()
    public var activeUploads: [FileUploadState] = []

    public init() {
        let local = HostState(
            id: "local",
            name: "This Mac",
            endpointDescription: "Bundled Portal Server",
            isLocal: true,
            status: .disconnected
        )
        hosts = [local]
        activeHostID = local.id
    }

    public var activeSession: SessionState? {
        guard let id = activeSessionID else { return nil }
        return sessions[id]
    }

    public var activeWindow: WindowState? {
        activeSession?.activeWindow
    }

    public var sortedSessions: [SessionState] {
        sessions.values.sorted { lhs, rhs in
            if lhs.hostID != rhs.hostID { return lhs.hostID < rhs.hostID }
            if lhs.label != rhs.label { return lhs.label < rhs.label }
            return lhs.id < rhs.id
        }
    }

    public func updateHostStatus(_ hostID: String, state: ConnectionState) {
        guard let idx = hosts.firstIndex(where: { $0.id == hostID }) else { return }
        switch state {
        case .disconnected:
            hosts[idx].status = .disconnected
        case .connecting:
            hosts[idx].status = .connecting
        case .connected:
            hosts[idx].status = .connected
        case .reconnecting(let attempt):
            hosts[idx].status = .reconnecting(attempt)
        case .failed(let msg):
            hosts[idx].status = .error(msg)
        }
    }

    public func applySessionList(hostID: String, entries: [SessionEntry]) {
        for entry in entries {
            if var existing = sessions[entry.session_id] {
                existing.label = entry.label
                sessions[entry.session_id] = existing
            } else {
                sessions[entry.session_id] = SessionState(
                    id: entry.session_id,
                    hostID: hostID,
                    label: entry.label
                )
            }
        }
        if activeSessionID == nil {
            activeSessionID = entries.first?.session_id
        }
    }

    public func applyView(hostID: String, view: ViewResponse) {
        let existing = sessions[view.session_id]
        let existingBlocks = existing?.windows.reduce(into: [String: BlockState]()) { acc, win in
            for (k, v) in win.blocks { acc[k] = v }
        } ?? [:]

        let windows = view.windows.map { wireWin -> WindowState in
            var blocks: [String: BlockState] = [:]
            var rootNode: SplitNode?
            for layer in wireWin.layers {
                for wireBlock in layer.blocks {
                    blocks[wireBlock.block_id] = BlockState(
                        from: wireBlock,
                        existingTitle: existingBlocks[wireBlock.block_id]?.title
                    )
                }
                if layer.kind == "tiled", let layout = layer.layout {
                    rootNode = Self.convertViewNode(layout, fallbackID: layer.layer_id)
                }
            }
            let tree = SplitTreeState(
                root: rootNode,
                focusedPaneID: wireWin.focused_block_id,
                zoomedPaneID: wireWin.tiled_zoomed_block_id ?? wireWin.zoomed_block_id
            )
            return WindowState(
                id: wireWin.window_id,
                label: wireWin.label,
                splitTree: tree,
                blocks: blocks
            )
        }

        sessions[view.session_id] = SessionState(
            id: view.session_id,
            hostID: hostID,
            label: view.label,
            revision: view.revision,
            activeWindowID: view.active_window_id,
            windows: windows
        )
        if activeSessionID == nil {
            activeSessionID = view.session_id
        }
    }

    public func updateBlockTitle(sessionID: String, blockID: String, title: String) {
        guard var sess = sessions[sessionID] else { return }
        for idx in sess.windows.indices {
            if var block = sess.windows[idx].blocks[blockID] {
                block.title = title
                sess.windows[idx].blocks[blockID] = block
            }
        }
        sessions[sessionID] = sess
    }

    public func upsertHost(_ host: HostState) {
        if let idx = hosts.firstIndex(where: { $0.id == host.id }) {
            hosts[idx] = host
        } else {
            hosts.append(host)
        }
    }

    public static func convertViewNode(_ node: ViewNode, fallbackID: String = "root") -> SplitNode? {
        if let blockID = node.block_id {
            return .leaf(paneID: blockID)
        }
        if let split = node.split,
           let before = split.before,
           let after = split.after,
           let beforeNode = convertViewNode(before, fallbackID: "\(fallbackID).b"),
           let afterNode = convertViewNode(after, fallbackID: "\(fallbackID).a") {
            let dir: SplitDirection = (split.direction == "vertical") ? .vertical : .horizontal
            return .split(
                id: split.split_id ?? "\(fallbackID).s",
                direction: dir,
                ratio: split.ratio,
                before: beforeNode,
                after: afterNode
            )
        }
        return nil
    }
}
