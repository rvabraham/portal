import ClientCore
import CoreGraphics
import Features
import Foundation
import Observation
import Settings
import SplitEngine

public enum CloseConfirmationPolicy: String, CaseIterable, Codable, Sendable {
    case never
    case automatic
    case always

    public var displayName: String {
        switch self {
        case .never: return "Never"
        case .automatic: return "Automatic"
        case .always: return "Always"
        }
    }
}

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
    public var ui: [String]?
    public var drop: [String]?
    public var pluginName: String?

    public init(from wire: ViewBlock, existingTitle: String? = nil, pluginName: String? = nil) {
        self.id = wire.block_id
        self.label = wire.label
        self.title = existingTitle ?? (wire.label.isEmpty ? "shell" : wire.label)
        self.creatorName = wire.creator_name
        self.flavor = wire.flavor
        self.owner = wire.owner
        self.ui = wire.ui
        self.drop = wire.drop
        self.pluginName = pluginName ?? BlockTracker.defaultPluginName(forCreator: wire.creator_name)
    }

    public var isTerminalShell: Bool {
        flavor == PortalProtocol.flavorTerminalShell || creatorName == PortalProtocol.creatorTerminal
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

    /// Live tab pill title: follows the focused block's title and falls back to `label` only when empty.
    public var displayTitle: String {
        if let focusedID = splitTree.focusedPaneID, let block = blocks[focusedID] {
            let trimmed = block.title.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty {
                return trimmed
            }
        }
        return label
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

    // Live UI & chrome state backed by Actions & Settings
    public var collapsedSessionIDs: Set<String> = []
    public var toolbarLayout: String = "left" // "left", "right", "above"
    public var toolbarBehavior: String = "always_show" // "always_show", "on_hover", "hidden"
    public var toolbarRevealedTemporarily: Bool = false
    public var paneHeaderBehavior: String = "always_show" // "always_show", "on_hover", "hidden"
    public var paneHeaderRevealedTemporarily: Bool = false
    public var paneDensity: String = "comfortable" // "comfortable", "compact"
    public var panePaddingX: Double = 12.0
    public var panePaddingY: Double = 8.0
    public var activePaneBorderEnabled: Bool = true
    public var activePaneBorderColor: String = "accent"
    public var activePaneBorderOpacity: Double = 0.75
    public var inactivePaneContentOpacity: Double = 0.88
    public var inactivePaneSurfaceOpacity: Double = 0.95
    public var tabFillAvailableSpace: Bool = false
    public var tabIconCount: Int = 3
    public var tabIconColorMode: String = "always"
    public var appearanceScheme: String = "dark" // "auto", "light", "dark"
    public var darkThemeID: String = "portal-obsidian"
    public var lightThemeID: String = "portal-daylight"
    public var interfaceStyle: String = "glass" // "glass", "classic"
    public var tintWithTheme: Bool = true
    public var sidebarTextSize: Double = 12.0
    public var sidebarFilterQuery: String = ""
    public var sidebarFilterFocusRequested: Bool = false
    public var autobalanceSplits: Bool = false
    public var focusFollowsMouse: Bool = false
    public var animationStyle: String = "snappy"
    public var developerModeEnabled: Bool = false
    public var quickSwitcherExperiment: Bool = false
    public var notificationPosition: String = "top_right"
    public var showTabActivity: Bool = true
    public var activitySoundsEnabled: Bool = true
    public var activitySoundVolume: Double = 0.7
    public var terminalNotificationsEnabled: Bool = true
    public var confirmClose: Bool = true
    public var closeConfirmationPolicy: CloseConfirmationPolicy = .automatic

    // Live terminal renderer & input settings
    public var terminalFontFamily: String = "Menlo"
    public var lineHeight: Double = 1.15
    public var characterSpacingPx: Double = 0.0
    public var ligaturesEnabled: Bool = true
    public var boldItalicMode: String = "both"
    public var synthesizeStyles: Bool = false
    public var fontSmoothing: Bool = true
    public var fallbackFonts: String = ""
    public var improveTextContrast: Bool = true
    public var forceThemePalette: Bool = false
    public var boldBrightMode: String = "off"
    public var displayP3Enabled: Bool = true
    public var cursorBlinkSpeed: String = "normal"
    public var cursorBlinkIntervalMS: Double = 530.0
    public var cursorStyle: String = "block"
    public var forceCursorStyle: Bool = false
    public var cursorShadersEnabled: Bool = true
    public var cursorShaderName: String = "comet"
    public var sequenceHintsEnabled: Bool = true
    public var optionKeyMode: String = "automatic"
    public var smoothScrolling: Bool = true
    public var smoothResizing: Bool = true
    public var copyOnSelect: Bool = false
    public var playAnimationOnCopy: Bool = true
    public var selectionRoundedCorners: Bool = true
    public var preferGeneratedTitles: Bool = false
    public var defaultNewSessionFolder: String = "~"
    public var startupShellCommand: String = ""
    public var terminalAnchor: String = "top"
    public var sshAgentMode: String = "system"
    public var sshAgentCustomPath: String = ""
    public var windowBackgroundOpacity: Double = 1.0
    public var scrollbackLines: Int = 10_000
    public var bellEnabled: Bool = true

    // Modal, key-mode & focus-history state
    public var activeModeStack: [String] = []
    public var keyHintsVisible: Bool = false
    public var diagnosticsSheetOpen: Bool = false
    public var onboardingOpen: Bool = false
    public var permissionsOpen: Bool = false
    public var pairDeviceOpen: Bool = false
    public var shortcutsEditorOpen: Bool = false
    public var quickLookOpen: Bool = false
    public var addHostSheetOpen: Bool = false
    public var goToDirectoryOpen: Bool = false
    public var insertPathOpen: Bool = false
    public var listSelectionIndex: Int = 0
    public var lastStatusMessage: String = ""
    public var pendingClipboardText: String?
    public var navigationBackStack: [NavigationTarget] = []
    public var navigationForwardStack: [NavigationTarget] = []
    public var lastForwardedKey: String?
    public var lastSentKey: String?

    public struct NavigationTarget: Equatable, Sendable {
        public let sessionID: String
        public let windowID: String
        public let blockID: String

        public init(sessionID: String, windowID: String, blockID: String) {
            self.sessionID = sessionID
            self.windowID = windowID
            self.blockID = blockID
        }
    }

    public var isDarkAppearance: Bool {
        switch appearanceScheme.lowercased() {
        case "light": return false
        case "dark": return true
        default: return activeThemeID != lightThemeID
        }
    }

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
    public var blockTracker = BlockTracker()
    public var activePaneDragID: String?
    public var activePaneDragTitle: String?
    public var activePaneDragZone: PaneDropZone?
    public var activePaneDragPreviewLocation: CGPoint?
    public var activeDropTargetPaneID: String?
    public var transferPopoverPaneID: String?

    public func transfers(forPaneID paneID: String) -> [FileUploadState] {
        activeUploads.filter { upload in
            upload.sourceBlockID == paneID || upload.targetBlockID == paneID || (upload.sourceBlockID == nil && upload.targetBlockID == nil)
        }
    }

    public func hasActiveTransfers(forPaneID paneID: String) -> Bool {
        transfers(forPaneID: paneID).contains(where: \.isActive)
    }

    public var activeTransferCount: Int {
        activeUploads.filter(\.isActive).count
    }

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
                    blockTracker.registerBlock(blockID: wireBlock.block_id, creatorName: wireBlock.creator_name)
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

    public func removeHost(idOrName: String) -> Bool {
        guard let idx = hosts.firstIndex(where: { ($0.id == idOrName || $0.name == idOrName) && !$0.isLocal }) else {
            return false
        }
        let removed = hosts.remove(at: idx)
        sessions = sessions.filter { $0.value.hostID != removed.id }
        if activeHostID == removed.id {
            activeHostID = hosts.first?.id
            activeSessionID = sortedSessions.first?.id
        }
        return true
    }

    // MARK: - Live Settings Synchronization

    public func syncAllSettings(from store: SettingsStore) {
        for (key, value) in store.values {
            applySetting(key: key, value: value)
        }
    }

    public func applySetting(key: String, value: String) {
        let asBool = { () -> Bool in
            let v = value.lowercased()
            return v == "true" || v == "1" || v == "yes"
        }
        let asDouble = { (fallback: Double) -> Double in
            Double(value) ?? fallback
        }

        switch key {
        case "interface.appearance.scheme":
            appearanceScheme = value
            if value == "light" {
                activeThemeID = lightThemeID
            } else if value == "dark" {
                activeThemeID = darkThemeID
            }
        case "interface.appearance.style":
            interfaceStyle = value
        case "interface.appearance.tint":
            tintWithTheme = asBool()
        case "interface.toolbar.layout":
            toolbarLayout = value
            if value == "above" {
                sidebarVisible = false
            } else if value == "left" || value == "right" {
                sidebarVisible = true
            }
        case "interface.toolbar.auto_hide_toolbar":
            toolbarBehavior = value
            toolbarRevealedTemporarily = (value == "always_show")
        case "interface.tab_behavior.fill":
            tabFillAvailableSpace = asBool()
        case "interface.tabs.color":
            tabIconColorMode = value
        case "interface.tabs.count":
            tabIconCount = max(0, min(5, Int(asDouble(3))))
        case "interface.panes.density":
            paneDensity = value
        case "interface.panes.headers":
            paneHeaderBehavior = value
            paneHeaderRevealedTemporarily = (value == "always_show")
        case "interface.window.sidebar_text_size":
            sidebarTextSize = max(10, min(18, asDouble(12)))
        case "interface.pane_padding.horizontal":
            panePaddingX = max(0, min(48, asDouble(12)))
        case "interface.pane_padding.vertical":
            panePaddingY = max(0, min(48, asDouble(8)))
        case "interface.active_panes.active_border":
            activePaneBorderEnabled = asBool()
        case "interface.active_panes.active_border_color":
            activePaneBorderColor = value
        case "interface.active_panes.active_border_opacity":
            activePaneBorderOpacity = max(0, min(1, asDouble(0.75)))
        case "interface.inactive_panes.content_opacity":
            inactivePaneContentOpacity = max(0.2, min(1, asDouble(0.88)))
        case "interface.inactive_panes.surface_opacity":
            inactivePaneSurfaceOpacity = max(0.2, min(1, asDouble(0.95)))
        case "interface.splits_focus.autobalance":
            autobalanceSplits = asBool()
        case "interface.splits_focus.focus_follows_mouse":
            focusFollowsMouse = asBool()
        case "interface.animation.style":
            animationStyle = value
        case "themes.dark.palette":
            darkThemeID = value
            if isDarkAppearance || appearanceScheme == "dark" {
                activeThemeID = value
            }
        case "themes.light.palette":
            lightThemeID = value
            if !isDarkAppearance || appearanceScheme == "light" {
                activeThemeID = value
            }
        case "terminal.typography.font":
            if !value.isEmpty { terminalFontFamily = value }
        case "terminal.typography.size":
            fontSizePoints = max(9, min(36, asDouble(13)))
        case "terminal.typography.line_height":
            lineHeight = max(0.8, min(2.2, asDouble(1.15)))
        case "terminal.advanced_fonts.character_spacing":
            let cleaned = value.replacingOccurrences(of: "px", with: "").trimmingCharacters(in: .whitespaces)
            characterSpacingPx = max(-4, min(12, Double(cleaned) ?? 0))
        case "terminal.advanced_fonts.ligatures":
            ligaturesEnabled = asBool()
        case "terminal.advanced_fonts.bold_italic":
            boldItalicMode = value
        case "terminal.advanced_fonts.synthesize":
            synthesizeStyles = asBool()
        case "terminal.advanced_fonts.smoothing":
            fontSmoothing = asBool()
        case "terminal.advanced_fonts.fallback_fonts":
            fallbackFonts = value
        case "terminal.colors.contrast":
            improveTextContrast = asBool()
        case "terminal.colors.palette":
            forceThemePalette = asBool()
        case "terminal.colors.bold_bright":
            boldBrightMode = value
        case "terminal.colors.display_p3":
            displayP3Enabled = asBool()
        case "terminal.cursor.blink":
            cursorBlinkSpeed = value
        case "terminal.cursor.interval":
            cursorBlinkIntervalMS = max(150, min(1500, asDouble(530)))
        case "terminal.cursor.style":
            cursorStyle = value
        case "terminal.cursor.force":
            forceCursorStyle = asBool()
        case "terminal.cursor.shaders":
            cursorShadersEnabled = asBool()
        case "terminal.cursor.shader":
            cursorShaderName = value
        case "terminal.keyboard.sequence_hints":
            sequenceHintsEnabled = asBool()
        case "terminal.keyboard.option":
            optionKeyMode = value
        case "terminal.scrolling.smooth":
            smoothScrolling = asBool()
        case "terminal.resizing.smooth":
            smoothResizing = asBool()
        case "terminal.selection.copy_on_select":
            copyOnSelect = asBool()
        case "terminal.selection.play_animation_on_copy":
            playAnimationOnCopy = asBool()
        case "terminal.selection.corners":
            selectionRoundedCorners = asBool()
        case "terminal.titles.prefer_generated":
            preferGeneratedTitles = asBool()
        case "terminal.new_sessions.default_folder":
            defaultNewSessionFolder = value
        case "terminal.shell.command":
            startupShellCommand = value
        case "remote_hosts.ssh.agent":
            sshAgentMode = value
        case "remote_hosts.ssh.custom_path":
            sshAgentCustomPath = value
        case "developer.mode.enabled":
            developerModeEnabled = asBool()
        case "developer.experimental.terminal_anchor":
            terminalAnchor = value
        case "developer.experimental.new_quick_switcher":
            quickSwitcherExperiment = asBool()
        case "notifications.overview.position":
            notificationPosition = value
        case "notifications.activity.tab_activity":
            showTabActivity = asBool()
        case "notifications.activity.idle_in_activity":
            activity.includeIdleInActivity = asBool()
        case "notifications.activity.system_notifications":
            activity.systemNotificationsEnabled = asBool()
        case "notifications.activity.dock_badge":
            activity.dockBadgeEnabled = asBool()
        case "notifications.activity.sounds":
            activitySoundsEnabled = asBool()
        case "notifications.activity.sound_volume":
            activitySoundVolume = max(0, min(2, asDouble(0.7)))
        case "notifications.macos.terminal_notifications":
            terminalNotificationsEnabled = asBool()
        case "interface.quick_terminal_window.pin_to":
            if let edge = QuickTerminalEdge(rawValue: value) {
                quickTerminalConfig.pinnedEdge = edge
            }
        case "interface.quick_terminal_window.width":
            quickTerminalConfig.widthPercent = max(20, min(100, asDouble(100)))
        case "interface.quick_terminal_window.height":
            quickTerminalConfig.heightPercent = max(15, min(100, asDouble(45)))
        case "interface.quick_terminal_window.hide_during_screen_sharing":
            quickTerminalConfig.hideDuringScreenSharing = asBool()
        case "interface.quick_terminal.close_when_focus_is_lost":
            quickTerminalConfig.closeOnFocusLoss = asBool()
        case "override.window.appearance.window.transparency":
            windowBackgroundOpacity = max(0.3, min(1.0, asDouble(1.0)))
        case "ghostty.scrollback":
            scrollbackLines = max(100, Int(asDouble(10_000)))
        case "confirm.close":
            confirmClose = asBool()
            closeConfirmationPolicy = confirmClose ? .automatic : .never
        case "interface.undo_close.confirm":
            if let policy = CloseConfirmationPolicy(rawValue: value.lowercased()) {
                closeConfirmationPolicy = policy
                confirmClose = (policy != .never)
            }
        case "app.version.update.channel":
            if let ch = ReleaseChannel(rawValue: value.lowercased()) {
                updateConfig.channel = ch
            }
        default:
            break
        }
    }

    // MARK: - Plugin Lifecycle & Block Creator Events (API rev 64)

    public func applyControlEvent(_ event: ControlEvent) {
        let decoder = JSONDecoder()
        let payloadData = Self.eventPayloadData(from: event.rawJSON)
        switch event.type {
        case "block_creators_changed":
            if let payload = try? decoder.decode(BlockCreatorsChangedEvent.self, from: payloadData),
               let creators = payload.creators {
                applyBlockCreatorsChanged(creators)
            }
        case "block_unavailable":
            if let payload = try? decoder.decode(BlockUnavailableEvent.self, from: payloadData) {
                applyBlockUnavailable(payload)
            }
        case "plugin_crashed":
            if let payload = try? decoder.decode(PluginCrashedEvent.self, from: payloadData) {
                applyPluginCrashed(payload)
            }
        case "plugin_failed":
            if let payload = try? decoder.decode(PluginFailedEvent.self, from: payloadData) {
                applyPluginFailed(payload)
            }
        default:
            break
        }
    }

    private static func eventPayloadData(from rawJSON: Data) -> Data {
        if let obj = try? JSONSerialization.jsonObject(with: rawJSON) as? [String: Any],
           let payload = obj["payload"] as? [String: Any],
           let payloadData = try? JSONSerialization.data(withJSONObject: payload) {
            return payloadData
        }
        return rawJSON
    }

    public func applyBlockCreatorsChanged(_ creators: [BlockCreatorInfo]) {
        blockTracker.applyCreatorsChanged(creators)
        lastStatusMessage = "Updated block creators (\(creators.count))"
    }

    public func applyBlockUnavailable(_ event: BlockUnavailableEvent) {
        blockTracker.applyBlockUnavailable(event)
        lastStatusMessage = event.message ?? "Block \(event.block_id) unavailable"
    }

    public func applyPluginCrashed(_ event: PluginCrashedEvent) {
        blockTracker.applyPluginCrashed(event)
        let backoff = event.backoff_seconds ?? BlockTracker.defaultBackoffSeconds(forAttempt: event.attempt ?? 1)
        lastStatusMessage = "Plugin \(event.plugin) crashed (retrying in \(backoff)s)"
    }

    public func applyPluginFailed(_ event: PluginFailedEvent) {
        blockTracker.applyPluginFailed(event)
        lastStatusMessage = "Plugin \(event.plugin) failed"
    }

    public func markPluginRestarting(name: String) {
        blockTracker.markPluginRestarting(name: name)
        lastStatusMessage = "Restarting plugin \(name)…"
    }

    public func markPluginHealthy(name: String) {
        blockTracker.markPluginHealthy(name: name)
        lastStatusMessage = "Plugin \(name) healthy"
    }

    // MARK: - Local Workspace Mutations (Tabs, Sessions, Splits, Navigation)

    public func currentNavigationTarget() -> NavigationTarget? {
        guard let sid = activeSessionID,
              let win = activeWindow,
              let bid = win.splitTree.focusedPaneID else {
            return nil
        }
        return NavigationTarget(sessionID: sid, windowID: win.id, blockID: bid)
    }

    public func recordNavigationVisit() {
        guard let cur = currentNavigationTarget() else { return }
        if navigationBackStack.last != cur {
            navigationBackStack.append(cur)
            if navigationBackStack.count > 50 {
                navigationBackStack.removeFirst(navigationBackStack.count - 50)
            }
            navigationForwardStack.removeAll()
        }
    }

    @discardableResult
    public func navigateBack() -> NavigationTarget? {
        guard let prev = navigationBackStack.popLast() else { return nil }
        if let cur = currentNavigationTarget() {
            navigationForwardStack.append(cur)
        }
        applyNavigationTarget(prev)
        return prev
    }

    @discardableResult
    public func navigateForward() -> NavigationTarget? {
        guard let next = navigationForwardStack.popLast() else { return nil }
        if let cur = currentNavigationTarget() {
            navigationBackStack.append(cur)
        }
        applyNavigationTarget(next)
        return next
    }

    private func applyNavigationTarget(_ target: NavigationTarget) {
        if var sess = sessions[target.sessionID] {
            activeSessionID = target.sessionID
            activeHostID = sess.hostID
            sess.activeWindowID = target.windowID
            if let idx = sess.windows.firstIndex(where: { $0.id == target.windowID }) {
                sess.windows[idx].splitTree.focusedPaneID = target.blockID
            }
            sessions[target.sessionID] = sess
        }
    }

    public func updateActiveWindowSplitTree(_ mutate: (inout SplitTreeState) -> Void) {
        guard let sid = activeSessionID,
              var sess = sessions[sid],
              let activeID = sess.activeWindow?.id,
              let idx = sess.windows.firstIndex(where: { $0.id == activeID }) else {
            return
        }
        mutate(&sess.windows[idx].splitTree)
        sessions[sid] = sess
    }

    @discardableResult
    public func balanceActiveWindowSplits() -> Bool {
        guard let sid = activeSessionID,
              var sess = sessions[sid],
              let activeID = sess.activeWindow?.id,
              let idx = sess.windows.firstIndex(where: { $0.id == activeID }),
              let root = sess.windows[idx].splitTree.root else {
            return false
        }
        sess.windows[idx].splitTree.root = Self.balancedNode(root)
        sessions[sid] = sess
        return true
    }

    private static func balancedNode(_ node: SplitNode) -> SplitNode {
        switch node {
        case .leaf:
            return node
        case .split(let id, let dir, _, let before, let after):
            return .split(id: id, direction: dir, ratio: 0.5, before: balancedNode(before), after: balancedNode(after))
        }
    }

    public func resizeActiveSplit(direction: FocusDirection, amountPercent: Double = 5.0) {
        let delta = max(0.01, min(0.4, amountPercent / 100.0))
        updateActiveWindowSplitTree { tree in
            guard let root = tree.root else { return }
            let wantDir: SplitDirection = (direction == .left || direction == .right) ? .horizontal : .vertical
            let sign: Double = (direction == .right || direction == .down) ? 1.0 : -1.0
            tree.root = Self.adjustRatio(in: root, direction: wantDir, delta: delta * sign)
        }
    }

    private static func adjustRatio(in node: SplitNode, direction: SplitDirection, delta: Double) -> SplitNode {
        switch node {
        case .leaf:
            return node
        case .split(let id, let dir, let ratio, let before, let after):
            if dir == direction {
                return .split(id: id, direction: dir, ratio: SplitTreeState.clampRatio(ratio + delta), before: before, after: after)
            }
            return .split(
                id: id,
                direction: dir,
                ratio: ratio,
                before: adjustRatio(in: before, direction: direction, delta: delta),
                after: adjustRatio(in: after, direction: direction, delta: delta)
            )
        }
    }

    public func swapActivePane(direction: FocusDirection) {
        updateActiveWindowSplitTree { tree in
            guard let from = tree.focusedPaneID else { return }
            let prev = from
            guard let target = tree.focus(direction), target != prev, let root = tree.root else { return }
            tree.root = Self.swapLeaves(in: root, a: prev, b: target)
            tree.focusedPaneID = prev
        }
    }

    private static func swapLeaves(in node: SplitNode, a: String, b: String) -> SplitNode {
        switch node {
        case .leaf(let id):
            if id == a { return .leaf(paneID: b) }
            if id == b { return .leaf(paneID: a) }
            return node
        case .split(let id, let dir, let ratio, let before, let after):
            return .split(id: id, direction: dir, ratio: ratio, before: swapLeaves(in: before, a: a, b: b), after: swapLeaves(in: after, a: a, b: b))
        }
    }

    /// Rearranges panes in the active window when a pane header is dropped onto a target drop zone.
    @discardableResult
    public func movePane(sourceID: String, targetID: String, position: DropZonePosition) -> Bool {
        guard sourceID != targetID else { return false }
        var moved = false
        updateActiveWindowSplitTree { tree in
            guard let root = tree.root, root.contains(paneID: sourceID), root.contains(paneID: targetID) else { return }
            if position == .center {
                tree.root = Self.swapLeaves(in: root, a: sourceID, b: targetID)
                tree.focusedPaneID = sourceID
                moved = true
                return
            }
            let dir: SplitDirection = (position == .left || position == .right) ? .horizontal : .vertical
            let side: SplitSide = (position == .left || position == .top) ? .before : .after
            tree.remove(paneID: sourceID)
            tree.split(
                anchorID: targetID,
                newPaneID: sourceID,
                splitID: "sp-\(UUID().uuidString.prefix(6).lowercased())",
                direction: dir,
                side: side,
                ratio: 0.5,
                focus: true
            )
            moved = true
        }
        return moved
    }

    public func closeOtherPanesInActiveWindow() {
        guard let sid = activeSessionID,
              var sess = sessions[sid],
              let activeID = sess.activeWindow?.id,
              let idx = sess.windows.firstIndex(where: { $0.id == activeID }),
              let keep = sess.windows[idx].splitTree.focusedPaneID else {
            return
        }
        for (bid, blk) in sess.windows[idx].blocks where bid != keep {
            floatingPanes.recordClosed(ClosedPaneRecord(blockID: bid, sessionID: sid, windowID: activeID, label: blk.title))
            sess.windows[idx].blocks.removeValue(forKey: bid)
        }
        sess.windows[idx].splitTree = SplitTreeState(root: .leaf(paneID: keep), focusedPaneID: keep)
        sessions[sid] = sess
    }

    public func closeReason(
        in windowID: String? = nil,
        paneID: String? = nil,
        sessionID: String? = nil,
        now: Date = Date()
    ) -> String? {
        switch closeConfirmationPolicy {
        case .never:
            return nil
        case .always:
            return "Confirm before closing is set to Always."
        case .automatic:
            let matchingTransfers = activeUploads.filter { xfer in
                guard xfer.isActive else { return false }
                let blockIDs = [xfer.sourceBlockID, xfer.targetBlockID].compactMap { $0 }
                if let paneID { return blockIDs.contains(paneID) }
                if let windowID, let win = sessions.values.flatMap(\.windows).first(where: { $0.id == windowID }) {
                    return blockIDs.contains { win.blocks[$0] != nil }
                }
                if let sessionID, let sess = sessions[sessionID] {
                    return sess.windows.contains { win in blockIDs.contains { win.blocks[$0] != nil } }
                }
                return false
            }
            if !matchingTransfers.isEmpty {
                return "\(matchingTransfers.count) active file transfer\(matchingTransfers.count == 1 ? "" : "s") in progress."
            }

            let reports = activity.reports.values.filter { rep in
                if let paneID { return rep.blockID == paneID }
                if let windowID { return rep.windowID == windowID }
                if let sessionID { return rep.sessionID == sessionID }
                return false
            }
            for rep in reports {
                switch rep.state {
                case .working:
                    return "\(rep.programName) is still working."
                case .blocked:
                    return "\(rep.programName) is waiting for your response."
                case .error:
                    return "\(rep.programName) reported an error."
                case .done:
                    if now.timeIntervalSince(rep.updatedAt) < 120 {
                        return "\(rep.programName) just finished."
                    }
                case .idle:
                    continue
                }
            }
            return nil
        }
    }

    @discardableResult
    public func duplicateActiveTab() -> WindowState? {
        guard let sid = activeSessionID, var sess = sessions[sid], let current = sess.activeWindow else {
            return nil
        }
        let newWID = "win-\(UUID().uuidString.prefix(8).lowercased())"
        var blockMap: [String: String] = [:]
        var newBlocks: [String: BlockState] = [:]
        for (oldBID, blk) in current.blocks {
            let newBID = "blk-\(UUID().uuidString.prefix(8).lowercased())"
            blockMap[oldBID] = newBID
            newBlocks[newBID] = BlockState(
                from: ViewBlock(
                    block_id: newBID,
                    label: blk.label,
                    creator_name: blk.creatorName,
                    flavor: blk.flavor,
                    owner: blk.owner,
                    ui: blk.ui,
                    drop: blk.drop
                ),
                existingTitle: blk.title,
                pluginName: blk.pluginName
            )
        }
        func remap(_ node: SplitNode) -> SplitNode {
            switch node {
            case .leaf(let pid):
                return .leaf(paneID: blockMap[pid] ?? pid)
            case .split(let id, let dir, let ratio, let before, let after):
                return .split(id: id + "-dup", direction: dir, ratio: ratio, before: remap(before), after: remap(after))
            }
        }
        let newRoot = current.splitTree.root.map(remap)
        let newFocus = current.splitTree.focusedPaneID.flatMap { blockMap[$0] } ?? newBlocks.keys.sorted().first
        let dup = WindowState(
            id: newWID,
            label: "\(current.label) Copy",
            splitTree: SplitTreeState(root: newRoot, focusedPaneID: newFocus),
            blocks: newBlocks
        )
        if let idx = sess.windows.firstIndex(where: { $0.id == current.id }) {
            sess.windows.insert(dup, at: idx + 1)
        } else {
            sess.windows.append(dup)
        }
        sess.activeWindowID = newWID
        sessions[sid] = sess
        return dup
    }

    public func createLocalWindow(label: String? = nil) -> WindowState? {
        guard let sid = activeSessionID, var sess = sessions[sid] else { return nil }
        let idx = sess.windows.count + 1
        let wid = "win-\(UUID().uuidString.prefix(8).lowercased())"
        let bid = "blk-\(UUID().uuidString.prefix(8).lowercased())"
        let block = BlockState(
            from: ViewBlock(block_id: bid, label: label ?? "shell", creator_name: PortalProtocol.creatorTerminal, flavor: PortalProtocol.flavorTerminalShell)
        )
        let win = WindowState(
            id: wid,
            label: label ?? "Tab \(idx)",
            splitTree: SplitTreeState(root: .leaf(paneID: bid), focusedPaneID: bid),
            blocks: [bid: block]
        )
        sess.windows.append(win)
        sess.activeWindowID = wid
        sessions[sid] = sess
        return win
    }

    public func selectTab(indexOneBased: Int) {
        guard let sid = activeSessionID, var sess = sessions[sid], !sess.windows.isEmpty else { return }
        let targetIdx: Int
        if indexOneBased < 0 {
            targetIdx = sess.windows.count - 1
        } else {
            targetIdx = max(0, min(sess.windows.count - 1, indexOneBased - 1))
        }
        sess.activeWindowID = sess.windows[targetIdx].id
        sessions[sid] = sess
        activity.markSeen(windowID: sess.windows[targetIdx].id)
    }

    public func cycleTab(delta: Int) {
        guard let sid = activeSessionID, var sess = sessions[sid], !sess.windows.isEmpty else { return }
        let cur = sess.windows.firstIndex(where: { $0.id == sess.activeWindowID }) ?? 0
        let next = (cur + delta + sess.windows.count) % sess.windows.count
        sess.activeWindowID = sess.windows[next].id
        sessions[sid] = sess
        activity.markSeen(windowID: sess.windows[next].id)
    }

    public func moveActiveTab(forward: Bool) {
        guard let sid = activeSessionID, var sess = sessions[sid], sess.windows.count > 1,
              let cur = sess.windows.firstIndex(where: { $0.id == sess.activeWindowID }) else { return }
        let dst = forward ? min(sess.windows.count - 1, cur + 1) : max(0, cur - 1)
        guard dst != cur else { return }
        let item = sess.windows.remove(at: cur)
        sess.windows.insert(item, at: dst)
        sessions[sid] = sess
    }

    public func closeOtherTabsInActiveSession() {
        guard let sid = activeSessionID, var sess = sessions[sid],
              let active = sess.activeWindow else { return }
        sess.windows = [active]
        sessions[sid] = sess
    }

    public func moveActiveTabToSession(delta: Int) {
        let list = sortedSessions
        guard list.count > 1,
              let sid = activeSessionID,
              let curSessIdx = list.firstIndex(where: { $0.id == sid }),
              var src = sessions[sid],
              let win = src.activeWindow else { return }
        let dstIdx = (curSessIdx + delta + list.count) % list.count
        let dstID = list[dstIdx].id
        guard var dst = sessions[dstID] else { return }
        src.windows.removeAll { $0.id == win.id }
        src.activeWindowID = src.windows.first?.id
        dst.windows.append(win)
        dst.activeWindowID = win.id
        sessions[sid] = src
        sessions[dstID] = dst
        activeSessionID = dstID
    }

    public func moveFocusedPaneToNewTab() {
        guard let sid = activeSessionID,
              var sess = sessions[sid],
              let activeID = sess.activeWindow?.id,
              let idx = sess.windows.firstIndex(where: { $0.id == activeID }),
              let pid = sess.windows[idx].splitTree.focusedPaneID,
              let block = sess.windows[idx].blocks[pid],
              sess.windows[idx].blocks.count > 1 else { return }
        sess.windows[idx].splitTree.remove(paneID: pid)
        sess.windows[idx].blocks.removeValue(forKey: pid)
        let newWID = "win-\(UUID().uuidString.prefix(8).lowercased())"
        let newWin = WindowState(
            id: newWID,
            label: block.title,
            splitTree: SplitTreeState(root: .leaf(paneID: pid), focusedPaneID: pid),
            blocks: [pid: block]
        )
        sess.windows.append(newWin)
        sess.activeWindowID = newWID
        sessions[sid] = sess
    }

    public func moveFocusedPane(toWindowID targetWID: String) {
        guard let sid = activeSessionID,
              var sess = sessions[sid],
              let activeID = sess.activeWindow?.id,
              activeID != targetWID,
              let srcIdx = sess.windows.firstIndex(where: { $0.id == activeID }),
              let dstIdx = sess.windows.firstIndex(where: { $0.id == targetWID }),
              let pid = sess.windows[srcIdx].splitTree.focusedPaneID,
              let block = sess.windows[srcIdx].blocks[pid] else { return }
        sess.windows[srcIdx].splitTree.remove(paneID: pid)
        sess.windows[srcIdx].blocks.removeValue(forKey: pid)
        if let anchor = sess.windows[dstIdx].splitTree.focusedPaneID {
            sess.windows[dstIdx].splitTree.split(
                anchorID: anchor,
                newPaneID: pid,
                splitID: "s-\(UUID().uuidString.prefix(6).lowercased())",
                direction: .horizontal
            )
        } else {
            sess.windows[dstIdx].splitTree = SplitTreeState(root: .leaf(paneID: pid), focusedPaneID: pid)
        }
        sess.windows[dstIdx].blocks[pid] = block
        sess.activeWindowID = targetWID
        sessions[sid] = sess
    }

    public func cycleSession(delta: Int) {
        let list = sortedSessions
        guard !list.isEmpty else { return }
        let cur = list.firstIndex(where: { $0.id == activeSessionID }) ?? 0
        let next = list[(cur + delta + list.count) % list.count]
        activeSessionID = next.id
        activeHostID = next.hostID
    }

    public func renameSession(id: String, name: String) {
        guard var sess = sessions[id], !name.isEmpty else { return }
        sess.label = name
        sessions[id] = sess
    }

    public func renameActiveTab(name: String) {
        guard let sid = activeSessionID, var sess = sessions[sid],
              let activeID = sess.activeWindow?.id,
              let idx = sess.windows.firstIndex(where: { $0.id == activeID }),
              !name.isEmpty else { return }
        sess.windows[idx].label = name
        sessions[sid] = sess
    }

    public func createLocalSession(hostID: String? = nil, label: String = "shell") -> SessionState {
        let hid = hostID ?? activeHostID ?? hosts.first?.id ?? "local"
        let sid = "sess-\(UUID().uuidString.prefix(8).lowercased())"
        let wid = "win-\(UUID().uuidString.prefix(8).lowercased())"
        let bid = "blk-\(UUID().uuidString.prefix(8).lowercased())"
        let blk = BlockState(
            from: ViewBlock(block_id: bid, label: label, creator_name: PortalProtocol.creatorTerminal, flavor: PortalProtocol.flavorTerminalShell)
        )
        let win = WindowState(
            id: wid,
            label: "Tab 1",
            splitTree: SplitTreeState(root: .leaf(paneID: bid), focusedPaneID: bid),
            blocks: [bid: blk]
        )
        let sess = SessionState(id: sid, hostID: hid, label: label, revision: 1, activeWindowID: wid, windows: [win])
        sessions[sid] = sess
        activeHostID = hid
        activeSessionID = sid
        return sess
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
