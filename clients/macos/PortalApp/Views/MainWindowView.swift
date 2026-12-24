import Actions
import ClientCore
import Features
import GhosttyRender
import Keymap
import SplitEngine
import SwiftUI
import Sync
import UniformTypeIdentifiers

private final class DroppedURLCollector: @unchecked Sendable {
    private let lock = NSLock()
    private var items: [URL] = []

    func append(_ url: URL) {
        lock.lock()
        items.append(url)
        lock.unlock()
    }

    func snapshot() -> [URL] {
        lock.lock()
        defer { lock.unlock() }
        return items
    }
}

struct MainWindowView: View {
    @Bindable var controller: AppController
    @State private var hoveredTabID: String?
    @State private var hoveredPaneID: String?

    private var isDark: Bool { controller.store.isDarkAppearance }
    private var bgCanvas: Color {
        isDark ? Color(red: 0.039, green: 0.043, blue: 0.059) : Color(red: 0.925, green: 0.933, blue: 0.949)
    }
    private var bgSidebar: Color {
        isDark ? Color(red: 0.059, green: 0.067, blue: 0.090) : Color(red: 0.961, green: 0.965, blue: 0.973)
    }
    private var bgCard: Color {
        isDark ? Color(red: 0.071, green: 0.082, blue: 0.110) : Color.white
    }
    private var bgCardHeader: Color {
        isDark ? Color(red: 0.082, green: 0.094, blue: 0.125) : Color(red: 0.980, green: 0.982, blue: 0.988)
    }
    private var borderSubtle: Color {
        isDark ? Color.white.opacity(0.085) : Color.black.opacity(0.085)
    }
    private var borderActive: Color {
        let activeDoc = controller.activeThemeDocument().toPortalTheme()
        let b = activeDoc.paneBorderActive
        return Color(red: Double(b.r) / 255, green: Double(b.g) / 255, blue: Double(b.b) / 255)
    }
    private var textPrimary: Color {
        isDark ? Color(red: 0.906, green: 0.922, blue: 0.953) : Color(red: 0.082, green: 0.098, blue: 0.133)
    }
    private var textMuted: Color {
        isDark ? Color(red: 0.510, green: 0.545, blue: 0.620) : Color(red: 0.400, green: 0.435, blue: 0.506)
    }
    private var accentBlue: Color {
        isDark ? Color(red: 0.369, green: 0.612, blue: 1.0) : Color(red: 0.145, green: 0.388, blue: 0.922)
    }

    var body: some View {
        @Bindable var store = controller.store
        ZStack {
            HStack(spacing: 0) {
                if controller.store.sidebarVisible && controller.store.toolbarLayout == "left" {
                    sidebarView
                        .frame(width: 244)
                        .background(bgSidebar)
                    Rectangle()
                        .fill(borderSubtle)
                        .frame(width: 1)
                }

                VStack(spacing: 0) {
                    if controller.store.toolbarLayout == "above" || !controller.store.sidebarVisible {
                        horizontalTabBar
                            .frame(height: 44)
                            .background(bgSidebar)
                        Rectangle()
                            .fill(borderSubtle)
                            .frame(height: 1)
                    }

                    if controller.store.findBarOpen {
                        findBarView
                        Rectangle().fill(borderSubtle).frame(height: 1)
                    }

                    if controller.store.copyMode.isActive {
                        copyModeBanner
                        Rectangle().fill(borderSubtle).frame(height: 1)
                    }

                    workspaceView
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .background(bgCanvas)
                }
            }
            .background(bgCanvas)

            // Floating in-app notice toast (bottom-right so top-right pane headers stay clear)
            if let notice = controller.store.activity.notices.first {
                VStack {
                    Spacer()
                    HStack {
                        Spacer()
                        noticeToast(notice)
                            .padding(16)
                    }
                }
            }

            // Session Switcher (`cmd+k`)
            if controller.store.sessionPickerOpen {
                overlayModal(
                    title: "Switch Session",
                    subtitle: "\(controller.store.sortedSessions.count) active",
                    query: $controller.commandQuery,
                    shortcutHint: "⌘K",
                    modalIdentifier: "portal.modal.sessionPicker"
                ) {
                    let q = controller.commandQuery.lowercased()
                    ForEach(controller.store.sortedSessions.filter { q.isEmpty || $0.label.lowercased().contains(q) }) { sess in
                        let active = sess.id == controller.store.activeSessionID
                        Button {
                            controller.store.sessionPickerOpen = false
                            Task { await controller.selectSession(hostID: sess.hostID, sessionID: sess.id) }
                        } label: {
                            HStack(spacing: 10) {
                                Image(systemName: active ? "checkmark.circle.fill" : "terminal")
                                    .foregroundStyle(active ? accentBlue : textMuted)
                                    .frame(width: 16)
                                VStack(alignment: .leading, spacing: 1) {
                                    Text(sess.label)
                                        .font(.system(size: 13, weight: active ? .semibold : .medium))
                                        .foregroundStyle(textPrimary)
                                    Text("\(sess.windows.count) tab\(sess.windows.count == 1 ? "" : "s") · \(sess.hostID)")
                                        .font(.system(size: 10.5))
                                        .foregroundStyle(textMuted)
                                }
                                Spacer()
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 7)
                            .background(
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .fill(active ? accentBlue.opacity(isDark ? 0.18 : 0.12) : Color.clear)
                            )
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("portal.sessionPicker.item.\(sess.id)")
                    }
                } onDismiss: {
                    controller.store.sessionPickerOpen = false
                }
            }

            // Go to Anything (`cmd+p`)
            if controller.store.goToAnythingOpen {
                overlayModal(
                    title: "Go to Anything",
                    subtitle: "Hosts, sessions, tabs, panes & activity",
                    query: $controller.goToQuery,
                    shortcutHint: "⌘P",
                    modalIdentifier: "portal.modal.goToAnything"
                ) {
                    let results = GoToAnythingEngine.filter(query: controller.goToQuery, items: controller.goToItems())
                    ForEach(results) { item in
                        Button {
                            controller.store.goToAnythingOpen = false
                            if let aid = item.actionID {
                                controller.performAction(aid)
                            } else if let sid = item.sessionID {
                                Task {
                                    await controller.selectSession(hostID: item.hostID ?? "local", sessionID: sid)
                                    if let bid = item.blockID { await controller.focusPane(blockID: bid) }
                                }
                            }
                        } label: {
                            HStack(spacing: 10) {
                                Text(item.kind.rawValue.uppercased())
                                    .font(.system(size: 9, weight: .bold, design: .monospaced))
                                    .foregroundStyle(accentBlue)
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 2)
                                    .background(accentBlue.opacity(isDark ? 0.18 : 0.12))
                                    .clipShape(RoundedRectangle(cornerRadius: 4, style: .continuous))
                                VStack(alignment: .leading, spacing: 1) {
                                    Text(item.title)
                                        .font(.system(size: 12.5, weight: .medium))
                                        .foregroundStyle(textPrimary)
                                    if !item.subtitle.isEmpty {
                                        Text(item.subtitle)
                                            .font(.system(size: 10.5))
                                            .foregroundStyle(textMuted)
                                    }
                                }
                                Spacer()
                            }
                            .padding(.horizontal, 8)
                            .padding(.vertical, 5)
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("portal.goTo.item.\(item.id)")
                    }
                } onDismiss: {
                    controller.store.goToAnythingOpen = false
                }
            }

            // Command Palette (`cmd+shift+p`) over all 238 actions
            if controller.store.commandPaletteOpen {
                overlayModal(
                    title: "Command Palette",
                    subtitle: "\(ActionCatalog.all.count) actions · \(BlockActionCatalog.all.count) block methods",
                    query: $controller.commandQuery,
                    shortcutHint: "⌘⇧P",
                    modalIdentifier: "portal.modal.commandPalette"
                ) {
                    let matches = controller.dispatcher.palette.search(controller.commandQuery, limit: 18)
                    ForEach(Array(matches.enumerated()), id: \.element.id) { idx, match in
                        let isTop = (idx == 0)
                        Button {
                            controller.store.commandPaletteOpen = false
                            controller.performAction(match.action.id, source: .palette)
                        } label: {
                            HStack(spacing: 10) {
                                Image(systemName: actionIcon(for: match.action.group))
                                    .font(.system(size: 12))
                                    .foregroundStyle(isTop ? accentBlue : textMuted)
                                    .frame(width: 18)
                                VStack(alignment: .leading, spacing: 1) {
                                    Text(match.action.title)
                                        .font(.system(size: 12.5, weight: isTop ? .semibold : .medium))
                                        .foregroundStyle(textPrimary)
                                    Text("\(match.action.group) · \(match.action.id)")
                                        .font(.system(size: 10, design: .monospaced))
                                        .foregroundStyle(textMuted)
                                }
                                Spacer()
                                if let sc = match.action.defaultShortcuts.first {
                                    shortcutCap(sc)
                                }
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 6.5)
                            .background(
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .fill(isTop ? accentBlue.opacity(isDark ? 0.20 : 0.12) : Color.clear)
                            )
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("portal.palette.action.\(match.action.id)")
                    }
                } onDismiss: {
                    controller.store.commandPaletteOpen = false
                }
            }
        }
        .accessibilityIdentifier("portal.mainWindow.root")
        .sheet(isPresented: $controller.showAddHostSheet) {
            AddSSHHostSheet { config in
                controller.showAddHostSheet = false
                controller.store.addHostSheetOpen = false
                Task { await controller.connectHost(config) }
            } onCancel: {
                controller.showAddHostSheet = false
                controller.store.addHostSheetOpen = false
            }
        }
        .sheet(isPresented: $store.addHostSheetOpen) {
            AddSSHHostSheet { config in
                controller.store.addHostSheetOpen = false
                Task { await controller.connectHost(config) }
            } onCancel: {
                controller.store.addHostSheetOpen = false
            }
        }
        .sheet(isPresented: $store.portForwardSheetOpen) {
            PortForwardingSheet(controller: controller)
        }
        .sheet(isPresented: $store.preferencesOpen) {
            PreferencesView(controller: controller)
        }
    }

    // MARK: - Left Sidebar (Rex 1:1 Layout)

    private var sidebarView: some View {
        VStack(alignment: .leading, spacing: 0) {
            // Titlebar row with macOS traffic light clearance
            HStack(spacing: 6) {
                if controller.store.activitySidebarMode {
                    Button {
                        controller.store.activitySidebarMode = false
                    } label: {
                        Image(systemName: "sidebar.left")
                            .font(.system(size: 12))
                            .foregroundStyle(textMuted)
                            .frame(width: 24, height: 24)
                    }
                    .buttonStyle(.borderless)
                    .accessibilityIdentifier("portal.sidebar.collapse")
                    .accessibilityLabel("Toggle Sidebar")
                } else {
                    Spacer().frame(width: 58)
                }

                Spacer()

                // Activity Eye toggle with unread dot/count
                Button {
                    controller.performAction("client.sidebar.activity.toggle")
                } label: {
                    ZStack(alignment: .topTrailing) {
                        Image(systemName: controller.store.activitySidebarMode ? "eye.fill" : "eye")
                            .font(.system(size: 12.5))
                            .foregroundStyle(controller.store.activitySidebarMode ? accentBlue : textMuted)
                            .frame(width: 26, height: 26)
                            .background(
                                Circle()
                                    .fill(controller.store.activitySidebarMode
                                          ? (isDark ? Color.white.opacity(0.11) : Color.black.opacity(0.08))
                                          : Color.clear)
                            )
                        let badge = controller.store.activity.dockBadgeCount
                        if badge > 0 {
                            Circle()
                                .fill(accentBlue)
                                .frame(width: 7, height: 7)
                                .offset(x: -3, y: 4)
                        }
                    }
                }
                .buttonStyle(.borderless)
                .help("Activity View")
                .accessibilityIdentifier("portal.sidebar.activityToggle")
                .accessibilityLabel("Toggle Activity View")

                Button {
                    controller.performAction("client.palette.toggle")
                } label: {
                    Image(systemName: "command")
                        .font(.system(size: 12))
                        .foregroundStyle(textMuted)
                        .frame(width: 24, height: 24)
                }
                .buttonStyle(.borderless)
                .help("Command Palette (⌘⇧P)")
                .accessibilityIdentifier("portal.sidebar.paletteButton")
                .accessibilityLabel("Open Command Palette")

                Button {
                    controller.performAction("session.new")
                } label: {
                    Image(systemName: "plus")
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(textMuted)
                        .frame(width: 24, height: 24)
                }
                .buttonStyle(.borderless)
                .help("New Session (⌘N)")
                .accessibilityIdentifier("portal.sidebar.newSession")
                .accessibilityLabel("New Session")
            }
            .padding(.horizontal, 10)
            .padding(.top, 10)
            .padding(.bottom, 8)

            // Main Sidebar Scroll Area
            ScrollView {
                if controller.store.activitySidebarMode {
                    activitySidebarContent
                } else {
                    workspaceSidebarContent
                }
            }

            let degraded = controller.store.blockTracker.degradedPlugins
            if !degraded.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(degraded, id: \.name) { entry in
                        HStack(spacing: 6) {
                            Image(systemName: "exclamationmark.triangle.fill")
                                .font(.system(size: 10))
                                .foregroundStyle(Color.orange)
                            VStack(alignment: .leading, spacing: 0.5) {
                                Text(entry.name)
                                    .font(.system(size: 10.5, weight: .semibold))
                                    .foregroundStyle(textPrimary)
                                    .lineLimit(1)
                                Text(Self.compactPluginStatus(entry.state))
                                    .font(.system(size: 9.5))
                                    .foregroundStyle(Color.orange)
                                    .lineLimit(1)
                            }
                            Spacer()
                            Button("Restart") {
                                Task { await controller.restartPlugin(name: entry.name) }
                            }
                            .buttonStyle(.borderless)
                            .font(.system(size: 9.5, weight: .semibold))
                            .foregroundStyle(accentBlue)
                            .accessibilityIdentifier("portal.sidebar.plugin.restart.\(entry.name)")
                        }
                        .padding(.horizontal, 8)
                        .padding(.vertical, 6)
                        .background(
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .fill(Color.orange.opacity(isDark ? 0.14 : 0.10))
                        )
                        .overlay(
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .stroke(Color.orange.opacity(0.35), lineWidth: 1)
                        )
                        .accessibilityIdentifier("portal.plugin.status.\(entry.name)")
                    }
                }
                .padding(.horizontal, 10)
                .padding(.bottom, 6)
            }

            Rectangle().fill(borderSubtle).frame(height: 1)

            // Bottom Footer Toolbar
            HStack(spacing: 10) {
                Button {
                    controller.performAction("client.settings")
                } label: {
                    Image(systemName: "gearshape")
                        .font(.system(size: 12.5))
                        .foregroundStyle(textMuted)
                }
                .buttonStyle(.borderless)
                .help("Settings (⌘,)")
                .accessibilityIdentifier("portal.sidebar.settings")
                .accessibilityLabel("Settings")

                Button {
                    controller.store.portForwardSheetOpen = true
                } label: {
                    Image(systemName: "point.3.connected.trianglepath.dotted")
                        .font(.system(size: 12))
                        .foregroundStyle(textMuted)
                }
                .buttonStyle(.borderless)
                .help("Port Forwarding")
                .accessibilityIdentifier("portal.sidebar.portForward")
                .accessibilityLabel("Port Forwarding")

                Spacer()

                Button {
                    controller.store.audioControlsOpen.toggle()
                } label: {
                    Image(systemName: controller.store.audioStatus.microphoneEnabled ? "waveform.circle.fill" : "waveform")
                        .font(.system(size: 12.5))
                        .foregroundStyle(controller.store.audioStatus.microphoneEnabled ? accentBlue : textMuted)
                }
                .buttonStyle(.borderless)
                .help("Audio Controls")
                .accessibilityIdentifier("portal.sidebar.audio")
                .popover(isPresented: Bindable(controller.store).audioControlsOpen) {
                    AudioControlsView(controller: controller)
                }

                Button {
                    controller.performAction("client.tab_style.toggle")
                } label: {
                    Image(systemName: "dock.rectangle")
                        .font(.system(size: 12.5))
                        .foregroundStyle(textMuted)
                }
                .buttonStyle(.borderless)
                .help("Switch to Top Tab Bar")
                .accessibilityIdentifier("portal.sidebar.tabStyleToggle")

                Button {
                    controller.showAddHostSheet = true
                } label: {
                    Image(systemName: "globe")
                        .font(.system(size: 12.5))
                        .foregroundStyle(textMuted)
                }
                .buttonStyle(.borderless)
                .help("Add Remote Host…")
                .accessibilityIdentifier("portal.sidebar.addHost")
                .accessibilityLabel("Add Remote Host")
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 9)
        }
        .accessibilityIdentifier("portal.sidebar.root")
    }

    private var workspaceSidebarContent: some View {
        VStack(alignment: .leading, spacing: 14) {
            ForEach(controller.store.hosts) { host in
                let hostSessions = controller.store.sortedSessions.filter { $0.hostID == host.id }
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 6) {
                        Image(systemName: host.isLocal ? "display" : "server.rack")
                            .font(.system(size: 10.5))
                            .foregroundStyle(textMuted)
                        Text(host.name)
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(textPrimary.opacity(0.85))
                        Circle()
                            .fill(hostStatusColor(host.status))
                            .frame(width: 5.5, height: 5.5)
                        Spacer()
                    }
                    .padding(.horizontal, 12)

                    ForEach(hostSessions) { sess in
                        VStack(alignment: .leading, spacing: 2) {
                            Text(sess.label)
                                .font(.system(size: 10.5, weight: .medium))
                                .foregroundStyle(textMuted)
                                .padding(.horizontal, 12)
                                .padding(.top, 2)

                            ForEach(sess.windows) { win in
                                let isSelected = (sess.id == controller.store.activeSessionID && win.id == controller.store.activeWindow?.id)
                                let firstBlock = win.splitTree.focusedPaneID.flatMap { win.blocks[$0] } ?? win.blocks.values.first
                                let rowTitle = firstBlock?.title ?? win.label
                                let cap = controller.store.activity.capsules().first { $0.windowID == win.id }
                                Button {
                                    Task {
                                        await controller.selectSession(hostID: sess.hostID, sessionID: sess.id)
                                        controller.store.sessions[sess.id]?.activeWindowID = win.id
                                    }
                                } label: {
                                    HStack(spacing: 8) {
                                        programBadge(title: rowTitle, state: cap?.state, block: firstBlock)
                                        VStack(alignment: .leading, spacing: 0.5) {
                                            HStack(spacing: 4) {
                                                Text(rowTitle)
                                                    .font(.system(size: 12, weight: isSelected ? .semibold : .medium))
                                                    .foregroundStyle(isSelected ? textPrimary : textPrimary.opacity(0.88))
                                                    .lineLimit(1)
                                            }
                                            if let sub = cap?.message, !sub.isEmpty {
                                                Text(sub)
                                                    .font(.system(size: 10))
                                                    .foregroundStyle(activityColor(cap!.state))
                                                    .lineLimit(1)
                                            }
                                        }
                                        Spacer()
                                        if isSelected {
                                            Image(systemName: "ellipsis")
                                                .font(.system(size: 10))
                                                .foregroundStyle(textMuted)
                                        } else if let cap, cap.state == .blocked {
                                            Circle()
                                                .fill(Color.orange)
                                                .frame(width: 6, height: 6)
                                        }
                                    }
                                    .padding(.horizontal, 8)
                                    .padding(.vertical, 5.5)
                                    .background(
                                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                                            .fill(isSelected
                                                  ? (isDark ? Color.white.opacity(0.11) : Color.white)
                                                  : Color.clear)
                                            .shadow(color: isSelected && !isDark ? Color.black.opacity(0.06) : Color.clear, radius: 2, y: 1)
                                    )
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                                            .stroke(isSelected ? borderSubtle : Color.clear, lineWidth: 1)
                                    )
                                }
                                .buttonStyle(.plain)
                                .padding(.horizontal, 8)
                                .accessibilityIdentifier("portal.sidebar.tab.\(win.id)")
                            }
                        }
                    }
                }
            }
        }
        .padding(.vertical, 4)
    }

    private var activitySidebarContent: some View {
        let capsules = controller.store.activity.capsules()
        let working = capsules.filter { $0.state == .working || $0.state == .blocked }
        let done = capsules.filter { $0.state == .done || $0.state == .error || $0.state == .idle }

        return VStack(alignment: .leading, spacing: 14) {
            if capsules.isEmpty {
                VStack(spacing: 6) {
                    Image(systemName: "checkmark.circle")
                        .font(.title3)
                        .foregroundStyle(textMuted)
                    Text("All quiet")
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(textMuted)
                }
                .frame(maxWidth: .infinity)
                .padding(.top, 36)
            } else {
                if !working.isEmpty {
                    activityGroup(title: "Working", items: working)
                }
                if !done.isEmpty {
                    activityGroup(title: "Done", items: done)
                }
            }
        }
        .padding(.vertical, 6)
        .accessibilityIdentifier("portal.sidebar.activityList")
    }

    private func activityGroup(title: String, items: [ActivityCapsule]) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(title)
                .font(.system(size: 10.5, weight: .semibold))
                .foregroundStyle(textMuted)
                .padding(.horizontal, 12)

            ForEach(items) { cap in
                let isSelected = (cap.windowID == controller.store.activeWindow?.id)
                Button {
                    Task {
                        await controller.selectSession(hostID: controller.store.activeHostID ?? "local", sessionID: cap.sessionID)
                        await controller.focusPane(blockID: cap.blockID)
                    }
                } label: {
                    VStack(alignment: .leading, spacing: 5) {
                        HStack(spacing: 8) {
                            programBadge(title: cap.label, state: cap.state)
                            VStack(alignment: .leading, spacing: 1) {
                                Text(cap.label)
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(textPrimary)
                                    .lineLimit(1)
                                Text(cap.sessionID)
                                    .font(.system(size: 10))
                                    .foregroundStyle(textMuted)
                            }
                            Spacer()
                            Circle()
                                .fill(activityColor(cap.state))
                                .frame(width: 6, height: 6)
                        }
                        if !cap.message.isEmpty {
                            Text(cap.message)
                                .font(.system(size: 10.5))
                                .foregroundStyle(textPrimary.opacity(0.82))
                                .padding(.horizontal, 8)
                                .padding(.vertical, 3)
                                .background(
                                    Capsule()
                                        .fill(activityColor(cap.state).opacity(isDark ? 0.16 : 0.12))
                                )
                                .lineLimit(1)
                        }
                    }
                    .padding(9)
                    .background(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .fill(isSelected ? bgCard : Color.clear)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .stroke(isSelected ? borderSubtle : Color.clear, lineWidth: 1)
                    )
                }
                .buttonStyle(.plain)
                .padding(.horizontal, 8)
                .accessibilityIdentifier("portal.activity.capsule.\(cap.blockID)")
            }
        }
    }

    // MARK: - Horizontal Top Tab Bar (Hero Tabs Mode)

    private var horizontalTabBar: some View {
        HStack(spacing: 8) {
            if !controller.store.sidebarVisible {
                Spacer().frame(width: 58)
                Button { controller.performAction("client.sidebar.toggle") } label: {
                    Image(systemName: "sidebar.left")
                        .font(.system(size: 12.5))
                        .foregroundStyle(textMuted)
                }
                .buttonStyle(.borderless)
                .accessibilityIdentifier("portal.topbar.sidebarToggle")
            }

            Button { controller.performAction("session.switch") } label: {
                HStack(spacing: 6) {
                    Image(systemName: "display")
                        .font(.system(size: 11))
                        .foregroundStyle(textMuted)
                    VStack(alignment: .leading, spacing: -1) {
                        Text(controller.store.activeSession?.label ?? "Portal")
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(textPrimary)
                        Text(controller.store.hosts.first(where: { $0.id == controller.store.activeHostID })?.name ?? "This Mac")
                            .font(.system(size: 9))
                            .foregroundStyle(textMuted)
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 4)
                .background(
                    Capsule()
                        .fill(isDark ? Color.white.opacity(0.08) : Color.white)
                )
                .overlay(Capsule().stroke(borderSubtle, lineWidth: 1))
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("portal.topbar.sessionSwitcher")

            if let session = controller.store.activeSession {
                ForEach(session.windows) { win in
                    let active = (win.id == controller.store.activeWindow?.id)
                    let hovered = (hoveredTabID == win.id)
                    HStack(spacing: 5) {
                        Button {
                            controller.store.sessions[session.id]?.activeWindowID = win.id
                        } label: {
                            HStack(spacing: 6) {
                                Circle()
                                    .fill(active ? accentBlue : textMuted.opacity(0.4))
                                    .frame(width: 6, height: 6)
                                Text(win.displayTitle)
                                    .font(.system(size: 11.5, weight: active ? .semibold : .medium))
                                    .foregroundStyle(active ? textPrimary : textMuted)
                                    .lineLimit(1)
                            }
                        }
                        .buttonStyle(.plain)

                        if hovered || (active && session.windows.count > 1) {
                            Menu {
                                Button("Duplicate Tab") { controller.performAction("client.tab.duplicate") }
                                Button("Close Other Tabs") { controller.store.closeOtherTabsInActiveSession() }
                                Divider()
                                Button("Close Tab", role: .destructive) { controller.performAction("client.tab.close") }
                            } label: {
                                Image(systemName: "ellipsis")
                                    .font(.system(size: 9))
                                    .foregroundStyle(textMuted)
                                    .frame(width: 14, height: 14)
                            }
                            .menuStyle(.borderlessButton)
                            .menuIndicator(.hidden)
                            .fixedSize()
                            .accessibilityIdentifier("portal.topbar.tabMenu.\(win.id)")

                            Button {
                                controller.store.sessions[session.id]?.activeWindowID = win.id
                                controller.performAction("client.tab.close")
                            } label: {
                                Image(systemName: "xmark")
                                    .font(.system(size: 8.5, weight: .semibold))
                                    .foregroundStyle(textMuted)
                                    .frame(width: 14, height: 14)
                            }
                            .buttonStyle(.plain)
                            .accessibilityIdentifier("portal.topbar.tabClose.\(win.id)")
                        }
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 5)
                    .background(
                        Capsule()
                            .fill(active ? (isDark ? Color.white.opacity(0.11) : Color.white) : (hovered ? (isDark ? Color.white.opacity(0.06) : Color.black.opacity(0.04)) : Color.clear))
                    )
                    .overlay(Capsule().stroke(active ? borderSubtle : Color.clear, lineWidth: 1))
                    .onHover { isOver in
                        hoveredTabID = isOver ? win.id : (hoveredTabID == win.id ? nil : hoveredTabID)
                    }
                    .accessibilityIdentifier("portal.topbar.tab.\(win.id)")
                }
            }

            Button { controller.performAction("client.tab.new") } label: {
                Image(systemName: "plus")
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(textMuted)
                    .frame(width: 24, height: 24)
            }
            .buttonStyle(.borderless)
            .accessibilityIdentifier("portal.topbar.newTab")

            Spacer()

            Button { controller.performAction("client.palette.toggle") } label: {
                Image(systemName: "command")
                    .font(.system(size: 12))
                    .foregroundStyle(textMuted)
            }
            .buttonStyle(.borderless)
            .accessibilityIdentifier("portal.topbar.palette")
        }
        .padding(.horizontal, 12)
    }

    // MARK: - Find Bar & Copy Mode Banner

    @ViewBuilder
    private var findBarView: some View {
        @Bindable var store = controller.store
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.caption)
                .foregroundStyle(textMuted)
            TextField("Find in terminal…", text: $store.findBar.query)
                .textFieldStyle(.plain)
                .font(.system(size: 12.5))
                .accessibilityIdentifier("portal.findBar.query")
            Toggle("Aa", isOn: $store.findBar.isCaseSensitive)
                .toggleStyle(.button)
                .font(.caption2)
                .accessibilityIdentifier("portal.findBar.caseSensitive")
            Toggle(".*", isOn: $store.findBar.isRegex)
                .toggleStyle(.button)
                .font(.caption2)
                .accessibilityIdentifier("portal.findBar.regex")
            if !controller.store.findBar.statusLabel.isEmpty {
                Text(controller.store.findBar.statusLabel)
                    .font(.system(.caption2, design: .monospaced))
                    .foregroundStyle(textMuted)
            }
            Button { controller.performAction("client.find.previous") } label: { Image(systemName: "chevron.up") }
                .buttonStyle(.borderless)
                .accessibilityIdentifier("portal.findBar.previous")
            Button { controller.performAction("client.find.next") } label: { Image(systemName: "chevron.down") }
                .buttonStyle(.borderless)
                .accessibilityIdentifier("portal.findBar.next")
            Button { controller.performAction("client.find.close") } label: { Image(systemName: "xmark") }
                .buttonStyle(.borderless)
                .accessibilityIdentifier("portal.findBar.close")
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 7)
        .background(bgSidebar)
        .accessibilityIdentifier("portal.findBar.root")
    }

    private var copyModeBanner: some View {
        HStack(spacing: 8) {
            Text(controller.store.copyMode.statusMessage)
                .font(.system(size: 11, weight: .bold, design: .monospaced))
                .foregroundStyle(.black)
                .padding(.horizontal, 7)
                .padding(.vertical, 2)
                .background(Color.yellow)
                .clipShape(RoundedRectangle(cornerRadius: 4, style: .continuous))
            Text("hjkl move · v/V/^v select · y yank · / search · q exit")
                .font(.caption2)
                .foregroundStyle(textMuted)
            Spacer()
            Button("Exit") { controller.performAction("pane.copy_mode.exit") }
                .buttonStyle(.borderless)
                .font(.caption)
                .accessibilityIdentifier("portal.copyMode.exit")
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 6)
        .background(bgSidebar)
        .accessibilityIdentifier("portal.copyMode.banner")
    }

    // MARK: - Split Pane Workspace (Rounded Cards with Minimal Header Bars)

    @ViewBuilder
    private var workspaceView: some View {
        if let win = controller.store.activeWindow, win.splitTree.root != nil {
            GeometryReader { geo in
                let gap: Double = 8
                let rects = win.splitTree.layoutRects(
                    width: max(1, Double(geo.size.width) - gap),
                    height: max(1, Double(geo.size.height) - gap)
                )
                ZStack(alignment: .topLeading) {
                    ForEach(rects, id: \.paneID) { rect in
                        let isFocused = (rect.paneID == win.splitTree.focusedPaneID)
                        let block = win.blocks[rect.paneID]
                        paneCardView(
                            paneID: rect.paneID,
                            title: block?.title ?? "Terminal",
                            block: block,
                            isFocused: isFocused
                        )
                        .frame(width: max(1, rect.width - gap), height: max(1, rect.height - gap))
                        .offset(x: rect.x + gap, y: rect.y + gap)
                        .onTapGesture {
                            Task { await controller.focusPane(blockID: rect.paneID) }
                        }
                    }

                    // Translucent blue drop-target rectangle for pane drags (top/bottom/left/right/center).
                    if let dropZone = controller.store.activePaneDragZone,
                       let targetRect = rects.first(where: { $0.paneID == dropZone.targetPaneID }) {
                        let zoneRect = Self.dropZoneCGRect(for: targetRect, position: dropZone.position, gap: gap)
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .fill(accentBlue.opacity(0.20))
                            .overlay(
                                RoundedRectangle(cornerRadius: 12, style: .continuous)
                                    .stroke(accentBlue.opacity(0.88), lineWidth: 2.0)
                            )
                            .frame(width: max(1, zoneRect.width), height: max(1, zoneRect.height))
                            .offset(x: zoneRect.origin.x, y: zoneRect.origin.y)
                            .allowsHitTesting(false)
                            .accessibilityIdentifier("portal.dropZone.overlay.\(dropZone.targetPaneID)")
                    } else if let hoveredDropID = controller.store.activeDropTargetPaneID,
                              let targetRect = rects.first(where: { $0.paneID == hoveredDropID }) {
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .fill(accentBlue.opacity(0.16))
                            .overlay(
                                RoundedRectangle(cornerRadius: 12, style: .continuous)
                                    .stroke(accentBlue.opacity(0.80), lineWidth: 2.0)
                            )
                            .frame(width: max(1, targetRect.width - gap), height: max(1, targetRect.height - gap))
                            .offset(x: targetRect.x + gap, y: targetRect.y + gap)
                            .allowsHitTesting(false)
                            .accessibilityIdentifier("portal.dropTarget.overlay.\(hoveredDropID)")
                    }

                    // Floating dark grab pill preview (live drag preview uses NSDraggingItem; snapshot uses explicit location).
                    if let dragTitle = controller.store.activePaneDragTitle,
                       let loc = controller.store.activePaneDragPreviewLocation {
                        let dragBlock = controller.store.activePaneDragID.flatMap { win.blocks[$0] }
                        HStack(spacing: 6) {
                            Image(systemName: dragBlock?.isTerminalShell == false ? "dot.square" : "terminal")
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(Color.white.opacity(0.85))
                            Text(dragTitle)
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(Color.white)
                                .lineLimit(1)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 6)
                        .background(
                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                .fill(Color(red: 0.10, green: 0.12, blue: 0.17).opacity(0.95))
                        )
                        .overlay(
                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                .stroke(accentBlue.opacity(0.75), lineWidth: 1.25)
                        )
                        .shadow(color: Color.black.opacity(0.45), radius: 12, y: 4)
                        .position(x: loc.x, y: loc.y)
                        .allowsHitTesting(false)
                        .accessibilityIdentifier("portal.paneDrag.grabPill")
                    }

                    // Parked floating pane capsules
                    let parked = controller.store.floatingPanes.parkedPanes(in: win.id)
                    if !parked.isEmpty {
                        VStack {
                            Spacer()
                            HStack(spacing: 8) {
                                Spacer()
                                ForEach(parked) { fp in
                                    Button {
                                        controller.store.floatingPanes.toggleMinimize(id: fp.id)
                                    } label: {
                                        Label(fp.title, systemImage: "macwindow")
                                            .font(.caption)
                                            .padding(.horizontal, 10)
                                            .padding(.vertical, 5)
                                            .background(bgCard)
                                            .clipShape(Capsule())
                                            .overlay(Capsule().stroke(accentBlue.opacity(0.5), lineWidth: 1))
                                            .shadow(color: Color.black.opacity(0.25), radius: 6, y: 2)
                                    }
                                    .buttonStyle(.plain)
                                    .accessibilityIdentifier("portal.floatingPane.capsule.\(fp.id)")
                                }
                            }
                            .padding(14)
                        }
                    }
                }
            }
        } else {
            VStack(spacing: 12) {
                Image(systemName: "terminal")
                    .font(.largeTitle)
                    .foregroundStyle(textMuted)
                Text("No active terminal")
                    .font(.headline)
                    .foregroundStyle(textPrimary)
                if let err = controller.lastError {
                    Text(err)
                        .font(.caption)
                        .foregroundStyle(.red.opacity(0.85))
                }
                Button("New Session") {
                    Task { await controller.createSession() }
                }
                .buttonStyle(.borderedProminent)
                .accessibilityIdentifier("portal.emptyState.newSession")
            }
        }
    }

    private func paneCardView(paneID: String, title: String, block: BlockState?, isFocused: Bool) -> some View {
        let previewLines = controller.isSnapshotFixtureMode ? controller.previewLinesByBlock[paneID] : nil
        let viewerPreview = controller.isSnapshotFixtureMode ? controller.viewerPreviewByBlock[paneID] : nil
        let runtimeStatus = controller.store.blockTracker.status(for: paneID)
        let isNonTerminal = (block?.isTerminalShell == false)
        let hasActiveXfers = controller.store.hasActiveTransfers(forPaneID: paneID)
        let isPopoverOpen = Binding<Bool>(
            get: { controller.store.transferPopoverPaneID == paneID },
            set: { open in controller.store.transferPopoverPaneID = open ? paneID : nil }
        )
        let showActions = isFocused || hoveredPaneID == paneID
        let cardBorderColor: Color = {
            if runtimeStatus.isDegraded {
                return Color.orange.opacity(isDark ? 0.72 : 0.65)
            }
            if isFocused && controller.store.activePaneBorderEnabled {
                return borderActive.opacity(isDark ? 0.72 : 0.65)
            }
            return borderSubtle
        }()
        let cardBorderWidth: CGFloat = (isFocused && controller.store.activePaneBorderEnabled) || runtimeStatus.isDegraded ? 1.25 : 1.0

        return VStack(spacing: 0) {
            // Minimal per-pane header bar matching Rex demo: icon + title on left; ↑↓ + split-H/V/float/zoom/close on right.
            HStack(spacing: 6) {
                ZStack(alignment: .leading) {
                    HStack(spacing: 6) {
                        Image(systemName: isNonTerminal ? "dot.square" : "terminal")
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(
                                runtimeStatus.isDegraded
                                    ? Color.orange
                                    : (isFocused ? textPrimary.opacity(0.85) : textMuted)
                            )

                        Text(title)
                            .font(.system(size: 11.5, weight: isFocused ? .semibold : .medium))
                            .foregroundStyle(isFocused ? textPrimary : textPrimary.opacity(0.75))
                            .lineLimit(1)

                        if runtimeStatus.isDegraded {
                            Image(systemName: "exclamationmark.triangle.fill")
                                .font(.system(size: 10))
                                .foregroundStyle(Color.orange)
                        }

                        Spacer(minLength: 4)
                    }

                    // Transparent AppKit drag handle for pane-header dragging (closed-hand cursor + grab pill preview).
                    PaneHeaderDragHandle(
                        paneID: paneID,
                        title: title,
                        isNonTerminal: isNonTerminal,
                        controller: controller
                    )
                    .accessibilityIdentifier("portal.pane.dragHandle.\(paneID)")
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)

                if hasActiveXfers || controller.store.transferPopoverPaneID == paneID {
                    Button {
                        controller.store.transferPopoverPaneID = (controller.store.transferPopoverPaneID == paneID) ? nil : paneID
                    } label: {
                        Image(systemName: "arrow.up.arrow.down")
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(accentBlue)
                            .frame(width: 20, height: 20)
                    }
                    .buttonStyle(.borderless)
                    .help("Active Transfers")
                    .accessibilityIdentifier("portal.pane.transfers.\(paneID)")
                    .popover(isPresented: isPopoverOpen, arrowEdge: .bottom) {
                        transferPopoverView(forPaneID: paneID)
                    }
                }

                if showActions {
                    paneHeaderButton(icon: "rectangle.split.2x1", help: "Split Right (⌘D)", id: "portal.pane.splitRight.\(paneID)") {
                        controller.performAction("pane.split.right")
                    }
                    paneHeaderButton(icon: "rectangle.split.1x2", help: "Split Down (⌘⇧D)", id: "portal.pane.splitDown.\(paneID)") {
                        controller.performAction("pane.split.down")
                    }
                    paneHeaderButton(icon: "square.on.square", help: "Float Pane (⌥⌘↩)", id: "portal.pane.float.\(paneID)") {
                        controller.performAction("pane.float")
                    }
                    paneHeaderButton(icon: "arrow.up.left.and.arrow.down.right", help: "Zoom Pane (⌘⇧↩)", id: "portal.pane.zoom.\(paneID)") {
                        controller.performAction("pane.zoom")
                    }
                    paneHeaderButton(icon: "xmark", help: "Close Pane (⌘W)", id: "portal.pane.close.\(paneID)") {
                        controller.performAction("pane.close")
                    }
                }
            }
            .padding(.horizontal, 12)
            .frame(height: 30)
            .background(bgCardHeader)

            Rectangle().fill(borderSubtle.opacity(0.7)).frame(height: 1)

            // Terminal / VT-hosted block content area (zero WebKit)
            ZStack(alignment: .topLeading) {
                if let vp = viewerPreview {
                    viewerPreviewContent(vp)
                        .background(bgCard)
                        .opacity(runtimeStatus.isDegraded ? 0.35 : 1.0)
                } else if let lines = previewLines {
                    ScrollView {
                        VStack(alignment: .leading, spacing: 2.5) {
                            ForEach(Array(lines.enumerated()), id: \.offset) { _, line in
                                coloredPreviewLine(line)
                            }
                        }
                        .padding(.horizontal, CGFloat(controller.store.panePaddingX))
                        .padding(.vertical, CGFloat(controller.store.panePaddingY))
                        .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    .background(bgCard)
                    .opacity(runtimeStatus.isDegraded ? 0.35 : (isFocused ? 1.0 : controller.store.inactivePaneContentOpacity))
                } else {
                    TerminalPaneRepresentable(
                        paneID: paneID,
                        isFSBrowser: block?.flavor == PortalProtocol.flavorFSBrowser,
                        controller: controller,
                        surface: controller.surface(for: paneID),
                        isActive: isFocused,
                        theme: controller.activeThemeDocument().toPortalTheme(),
                        fontFamily: controller.store.terminalFontFamily,
                        fontSize: CGFloat(controller.store.fontSizePoints),
                        paddingX: CGFloat(controller.store.panePaddingX),
                        paddingY: CGFloat(controller.store.panePaddingY),
                        minimumContrast: controller.store.improveTextContrast ? 3.0 : 1.0,
                        inactiveContentOpacity: CGFloat(controller.store.inactivePaneContentOpacity),
                        onKeyEvent: { controller.handleKeyEvent($0) }
                    )
                    .opacity(runtimeStatus.isDegraded ? 0.35 : 1.0)
                }

                if runtimeStatus.isDegraded {
                    pluginLifecycleBanner(paneID: paneID, status: runtimeStatus, fallbackPlugin: block?.pluginName)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .background(bgCard)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .stroke(cardBorderColor, lineWidth: cardBorderWidth)
        )
        .shadow(
            color: isDark ? Color.black.opacity(0.35) : Color.black.opacity(0.06),
            radius: isDark ? 8 : 4,
            y: 2
        )
        .onHover { isOver in
            hoveredPaneID = isOver ? paneID : (hoveredPaneID == paneID ? nil : hoveredPaneID)
        }
        .onDrop(of: [.fileURL, .plainText, .data], isTargeted: Binding(
            get: { controller.store.activeDropTargetPaneID == paneID },
            set: { targeted in
                if targeted {
                    controller.store.activeDropTargetPaneID = paneID
                } else if controller.store.activeDropTargetPaneID == paneID {
                    controller.store.activeDropTargetPaneID = nil
                }
            }
        )) { providers in
            handleSwiftUIPaneDrop(providers: providers, onto: paneID)
        }
        .accessibilityIdentifier("portal.pane.card.\(paneID)")
    }

    private func handleSwiftUIPaneDrop(providers: [NSItemProvider], onto paneID: String) -> Bool {
        var handled = false
        let collector = DroppedURLCollector()
        let group = DispatchGroup()

        for provider in providers {
            if provider.hasItemConformingToTypeIdentifier(PortalDragPasteboardIdentifiers.paneDrag) {
                handled = true
                provider.loadDataRepresentation(forTypeIdentifier: PortalDragPasteboardIdentifiers.paneDrag) { data, _ in
                    guard let data, let payload = try? JSONDecoder().decode(PortalPaneDragPayload.self, from: data) else { return }
                    Task { @MainActor in
                        _ = controller.store.movePane(sourceID: payload.paneID, targetID: paneID, position: .center)
                    }
                }
            } else if provider.hasItemConformingToTypeIdentifier(PortalDragPasteboardIdentifiers.dragItems) {
                handled = true
                provider.loadDataRepresentation(forTypeIdentifier: PortalDragPasteboardIdentifiers.dragItems) { data, _ in
                    guard let data, let payload = try? JSONDecoder().decode(PortalDragPayload.self, from: data) else { return }
                    Task { @MainActor in
                        controller.handlePortalBlockDrop(payload, onto: paneID, at: nil)
                    }
                }
            } else if provider.canLoadObject(ofClass: URL.self) {
                handled = true
                group.enter()
                _ = provider.loadObject(ofClass: URL.self) { url, _ in
                    if let url {
                        collector.append(url)
                    }
                    group.leave()
                }
            } else if provider.canLoadObject(ofClass: NSString.self) {
                handled = true
                _ = provider.loadObject(ofClass: NSString.self) { reading, _ in
                    guard let text = reading as? String, !text.isEmpty else { return }
                    Task { @MainActor in
                        controller.handleDroppedText(DroppedText(text: text), onto: paneID, at: nil)
                    }
                }
            }
        }
        group.notify(queue: .main) {
            let urls = collector.snapshot()
            if !urls.isEmpty {
                Task { @MainActor in
                    controller.handleDroppedFiles(urls, onto: paneID, at: nil)
                }
            }
        }
        return handled
    }

    private func viewerPreviewContent(_ vp: ViewerPreviewSnapshot) -> some View {
        VStack(spacing: 0) {
            HStack {
                Text(vp.headerLeft)
                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                    .foregroundStyle(textPrimary)
                Spacer()
                Text(vp.headerRight)
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(textMuted)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 6)

            HStack(alignment: .top, spacing: 0) {
                VStack(alignment: .leading, spacing: 3) {
                    ForEach(Array(vp.siblings.enumerated()), id: \.offset) { idx, item in
                        let selected = idx == vp.selectedIndex
                        HStack(spacing: 4) {
                            Text(selected ? "❯" : " ")
                                .font(.system(size: 10, weight: .bold, design: .monospaced))
                                .foregroundStyle(accentBlue)
                            Text(item)
                                .font(.system(size: 10.5, weight: selected ? .semibold : .regular, design: .monospaced))
                                .foregroundStyle(selected ? textPrimary : textMuted)
                                .lineLimit(1)
                        }
                    }
                    Spacer()
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .frame(width: 146, alignment: .leading)

                Rectangle()
                    .fill(borderSubtle.opacity(0.9))
                    .frame(width: 1)

                Image(decorative: vp.image, scale: 2.0, orientation: .up)
                    .resizable()
                    .interpolation(.high)
                    .aspectRatio(contentMode: .fit)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .padding(10)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)

            HStack {
                Text(vp.footerHint)
                    .font(.system(size: 10, design: .monospaced))
                    .foregroundStyle(textMuted)
                    .lineLimit(1)
                Spacer()
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 5)
        }
    }

    private func transferPopoverView(forPaneID paneID: String) -> some View {
        let items = controller.store.transfers(forPaneID: paneID)
        return VStack(alignment: .leading, spacing: 10) {
            HStack {
                Image(systemName: "arrow.up.arrow.down")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(accentBlue)
                Text("Transfers")
                    .font(.system(size: 12, weight: .semibold))
                Spacer()
                Text("\(items.filter(\.isActive).count) active")
                    .font(.system(size: 10.5))
                    .foregroundStyle(.secondary)
            }

            if items.isEmpty {
                Text("No active or recent transfers.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else {
                ForEach(items) { xfer in
                    VStack(alignment: .leading, spacing: 4) {
                        HStack {
                            Text(xfer.fileName)
                                .font(.system(size: 11.5, weight: .medium))
                                .lineLimit(1)
                            Spacer()
                            if xfer.isActive {
                                Button("Cancel") {
                                    controller.cancelTransfer(id: xfer.id)
                                }
                                .buttonStyle(.borderless)
                                .font(.system(size: 10.5, weight: .medium))
                                .foregroundStyle(.red)
                            }
                        }
                        if case .uploading(let sent, let total) = xfer.phase {
                            ProgressView(value: min(1.0, Double(sent) / Double(max(1, total))))
                                .progressViewStyle(.linear)
                            Text("\(sent) / \(total) bytes · rex.data.bytes.v1")
                                .font(.system(size: 9.5, design: .monospaced))
                                .foregroundStyle(.secondary)
                        } else if case .completed = xfer.phase {
                            Text("Completed")
                                .font(.system(size: 9.5))
                                .foregroundStyle(.green)
                        } else if case .cancelled = xfer.phase {
                            Text("Cancelled")
                                .font(.system(size: 9.5))
                                .foregroundStyle(.secondary)
                        } else if case .failed(let msg) = xfer.phase {
                            Text(msg)
                                .font(.system(size: 9.5))
                                .foregroundStyle(.red)
                                .lineLimit(2)
                        } else {
                            Text("Queued…")
                                .font(.system(size: 9.5))
                                .foregroundStyle(.secondary)
                        }
                    }
                    .padding(.vertical, 2)
                }
            }
        }
        .padding(12)
        .frame(width: 280)
        .accessibilityIdentifier("portal.transferPopover.\(paneID)")
    }

    private static func dropZoneCGRect(for rect: PaneRect, position: DropZonePosition, gap: Double) -> CGRect {
        let x = rect.x + gap
        let y = rect.y + gap
        let w = max(1, rect.width - gap)
        let h = max(1, rect.height - gap)
        switch position {
        case .center:
            return CGRect(x: x, y: y, width: w, height: h)
        case .left:
            return CGRect(x: x, y: y, width: w * 0.5, height: h)
        case .right:
            return CGRect(x: x + w * 0.5, y: y, width: w * 0.5, height: h)
        case .top:
            return CGRect(x: x, y: y, width: w, height: h * 0.5)
        case .bottom:
            return CGRect(x: x, y: y + h * 0.5, width: w, height: h * 0.5)
        }
    }

    private static func compactPluginStatus(_ state: PluginLifecycleState) -> String {
        switch state {
        case .healthy: return "Healthy"
        case .restarting: return "Restarting…"
        case .crashed(_, let attempt, let backoff, _):
            return "Crashed #\(attempt) · retry \(backoff)s"
        case .failed(let attempts, _):
            return "Failed (\(attempts)x)"
        }
    }

    @ViewBuilder
    private func pluginLifecycleBanner(paneID: String, status: BlockRuntimeStatus, fallbackPlugin: String?) -> some View {
        let plugin = status.pluginName ?? fallbackPlugin
        let (headline, detail, accent): (String, String, Color) = {
            switch status {
            case .healthy:
                return ("Healthy", "", .green)
            case .unavailable(_, let reason, let message):
                return ("Block Unavailable", reason.map { "\($0) · \(message)" } ?? message, .orange)
            case .pluginCrashed(_, let attempt, let backoff, let message):
                return ("Plugin Crashed (attempt \(attempt)/5 · retry in \(backoff)s)", message, .orange)
            case .pluginFailed(_, let attempts, let message):
                return ("Plugin Failed after \(attempts) attempts", message, .red)
            }
        }()

        VStack {
            Spacer()
            HStack(spacing: 12) {
                Image(systemName: "exclamationmark.triangle.fill")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(accent)
                VStack(alignment: .leading, spacing: 2) {
                    Text(headline)
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(textPrimary)
                    if !detail.isEmpty {
                        Text(detail)
                            .font(.system(size: 10.5))
                            .foregroundStyle(textMuted)
                            .lineLimit(2)
                    }
                    if let plugin {
                        Text("Plugin: \(plugin)")
                            .font(.system(size: 9.5, design: .monospaced))
                            .foregroundStyle(textMuted.opacity(0.85))
                    }
                }
                Spacer()
                if let plugin {
                    Button {
                        Task { await controller.restartPlugin(name: plugin) }
                    } label: {
                        Label("Restart Plugin", systemImage: "arrow.clockwise")
                            .font(.system(size: 11, weight: .semibold))
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(accent)
                    .controlSize(.small)
                    .accessibilityIdentifier("portal.plugin.restart.\(plugin)")
                }
            }
            .padding(12)
            .background(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .fill(isDark ? Color(red: 0.11, green: 0.10, blue: 0.12).opacity(0.95) : Color.white.opacity(0.96))
            )
            .overlay(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .stroke(accent.opacity(0.5), lineWidth: 1)
            )
            .shadow(color: Color.black.opacity(isDark ? 0.45 : 0.12), radius: 10, y: 3)
            .padding(12)
        }
        .accessibilityIdentifier("portal.plugin.banner.\(paneID)")
    }

    private func paneHeaderButton(icon: String, help: String, id: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: icon)
                .font(.system(size: 10.5))
                .foregroundStyle(textMuted)
                .frame(width: 20, height: 20)
        }
        .buttonStyle(.borderless)
        .help(help)
        .accessibilityIdentifier(id)
    }

    private func coloredPreviewLine(_ line: String) -> some View {
        let color: Color
        if line.hasPrefix("$ ") || line.hasPrefix("❯ ") || line.hasPrefix("> ") || line.hasPrefix("▸ ") {
            color = accentBlue
        } else if line.contains("✓") || line.contains("PASS") || line.contains("ready") || line.hasPrefix("+ ") || line.contains("200 OK") {
            color = isDark ? Color(red: 0.35, green: 0.85, blue: 0.50) : Color(red: 0.08, green: 0.54, blue: 0.25)
        } else if line.hasPrefix("- ") || line.contains("FAIL") || line.contains("error") || line.contains("plugin_crashed") {
            color = isDark ? Color(red: 0.96, green: 0.42, blue: 0.44) : Color(red: 0.78, green: 0.16, blue: 0.18)
        } else if line.hasPrefix("● ") || line.hasPrefix("• ") || line.hasPrefix("DIR ") || line.hasPrefix("FILE") {
            color = textPrimary
        } else if line.hasPrefix("─") || line.hasPrefix("┌") || line.hasPrefix("└") || line.hasPrefix("│") {
            color = textMuted
        } else if line.hasPrefix("KEY:") || line.contains("open:") || line.contains("claim:") {
            color = isDark ? Color(red: 0.65, green: 0.55, blue: 0.98) : Color(red: 0.40, green: 0.26, blue: 0.78)
        } else {
            color = textPrimary.opacity(0.84)
        }
        return Text(line.isEmpty ? " " : line)
            .font(.system(size: max(9.5, CGFloat(controller.store.fontSizePoints) - 2.0), design: .monospaced))
            .foregroundStyle(color)
            .lineLimit(1)
    }

    // MARK: - Helpers & Styled Badges

    private func programBadge(title: String, state: ProgramStatusState?, block: BlockState? = nil) -> some View {
        let (icon, bg): (String, Color) = {
            if let block, !block.isTerminalShell {
                let resolved = BlockIconResolver.resolve(creatorName: block.creatorName, flavor: block.flavor)
                return (resolved.systemName, colorFromHex(resolved.accentHex))
            }
            let lower = title.lowercased()
            if lower.contains("claude") { return ("sparkle", Color(red: 0.85, green: 0.45, blue: 0.28)) }
            if lower.contains("vite") || lower.contains("dev") { return ("bolt.fill", Color(red: 0.42, green: 0.35, blue: 0.92)) }
            if lower.contains("vercel") || lower.contains("deploy") { return ("triangle.fill", Color(red: 0.16, green: 0.18, blue: 0.22)) }
            if lower.contains("git") { return ("arrow.triangle.branch", Color(red: 0.22, green: 0.68, blue: 0.38)) }
            if lower.contains("docker") { return ("shippingbox.fill", Color(red: 0.12, green: 0.52, blue: 0.90)) }
            if lower.contains("nvim") || lower.contains("vim") { return ("curlybraces", Color(red: 0.18, green: 0.62, blue: 0.46)) }
            if state == .blocked { return ("exclamationmark.bubble.fill", Color.orange) }
            return ("terminal.fill", Color(red: 0.22, green: 0.25, blue: 0.32))
        }()
        return RoundedRectangle(cornerRadius: 5, style: .continuous)
            .fill(bg)
            .frame(width: 19, height: 19)
            .overlay(
                Image(systemName: icon)
                    .font(.system(size: 9.5, weight: .bold))
                    .foregroundStyle(.white)
            )
    }

    private func paneHeaderGlyph(title: String, iconConfig: BlockIconConfiguration?) -> Image {
        if let iconConfig, !iconConfig.isTerminalShell {
            return Image(systemName: iconConfig.systemName)
        }
        return programGlyph(for: title)
    }

    private func colorFromHex(_ hex: String) -> Color {
        let cleaned = hex.trimmingCharacters(in: CharacterSet.alphanumerics.inverted)
        guard cleaned.count == 6, let val = UInt64(cleaned, radix: 16) else { return accentBlue }
        return Color(
            red: Double((val >> 16) & 0xFF) / 255.0,
            green: Double((val >> 8) & 0xFF) / 255.0,
            blue: Double(val & 0xFF) / 255.0
        )
    }

    private func programGlyph(for title: String) -> Image {
        let lower = title.lowercased()
        if lower.contains("claude") { return Image(systemName: "sparkle") }
        if lower.contains("vite") { return Image(systemName: "bolt.fill") }
        if lower.contains("vercel") { return Image(systemName: "triangle.fill") }
        if lower.contains("git") { return Image(systemName: "arrow.triangle.branch") }
        return Image(systemName: "terminal")
    }

    private func actionIcon(for group: String) -> String {
        let g = group.lowercased()
        if g.contains("pane") { return "rectangle.split.2x1" }
        if g.contains("session") || g.contains("tab") { return "square.on.square" }
        if g.contains("theme") || g.contains("appearance") { return "paintpalette" }
        if g.contains("setting") { return "gearshape" }
        if g.contains("find") { return "magnifyingglass" }
        if g.contains("copy") { return "doc.on.doc" }
        if g.contains("audio") { return "waveform" }
        return "command"
    }

    private func shortcutCap(_ raw: String) -> some View {
        let pretty = raw
            .replacingOccurrences(of: "cmd+", with: "⌘")
            .replacingOccurrences(of: "shift+", with: "⇧")
            .replacingOccurrences(of: "ctrl+", with: "⌃")
            .replacingOccurrences(of: "alt+", with: "⌥")
            .replacingOccurrences(of: "enter", with: "↩")
            .uppercased()
        return Text(pretty)
            .font(.system(size: 10, weight: .medium, design: .monospaced))
            .foregroundStyle(textMuted)
            .padding(.horizontal, 6)
            .padding(.vertical, 2.5)
            .background(
                RoundedRectangle(cornerRadius: 5, style: .continuous)
                    .fill(isDark ? Color.white.opacity(0.08) : Color.black.opacity(0.06))
            )
            .overlay(
                RoundedRectangle(cornerRadius: 5, style: .continuous)
                    .stroke(borderSubtle, lineWidth: 0.5)
            )
    }

    private func noticeToast(_ notice: InAppNotice) -> some View {
        HStack(spacing: 10) {
            Circle().fill(activityColor(notice.state)).frame(width: 8, height: 8)
            VStack(alignment: .leading, spacing: 2) {
                Text(notice.title).font(.caption.weight(.semibold)).foregroundStyle(textPrimary)
                if !notice.body.isEmpty {
                    Text(notice.body).font(.caption2).foregroundStyle(textMuted)
                }
            }
            Button {
                controller.performAction("client.notice.dismiss")
            } label: {
                Image(systemName: "xmark")
                    .font(.caption)
                    .foregroundStyle(textMuted)
            }
            .buttonStyle(.borderless)
            .accessibilityIdentifier("portal.notice.dismiss")
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .background(bgCard)
        .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).stroke(borderSubtle, lineWidth: 1))
        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        .shadow(color: Color.black.opacity(isDark ? 0.45 : 0.14), radius: 12, y: 4)
    }

    private func overlayModal<Content: View>(
        title: String,
        subtitle: String,
        query: Binding<String>,
        shortcutHint: String,
        modalIdentifier: String,
        @ViewBuilder content: () -> Content,
        onDismiss: @escaping () -> Void
    ) -> some View {
        ZStack {
            Color.black.opacity(isDark ? 0.52 : 0.28)
                .ignoresSafeArea()
                .onTapGesture(perform: onDismiss)

            VStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 10) {
                    Image(systemName: "magnifyingglass")
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(textMuted)
                    TextField("Type a command or search…", text: query)
                        .textFieldStyle(.plain)
                        .font(.system(size: 14))
                        .foregroundStyle(textPrimary)
                        .accessibilityIdentifier("\(modalIdentifier).searchField")
                    shortcutCap(shortcutHint)
                    Button(action: onDismiss) {
                        Image(systemName: "xmark.circle.fill")
                            .foregroundStyle(textMuted)
                    }
                    .buttonStyle(.borderless)
                    .accessibilityIdentifier("\(modalIdentifier).close")
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 13)

                Rectangle().fill(borderSubtle).frame(height: 1)

                ScrollView {
                    VStack(alignment: .leading, spacing: 2) {
                        content()
                    }
                    .padding(8)
                }
                .frame(maxHeight: 356)

                Rectangle().fill(borderSubtle).frame(height: 1)

                HStack {
                    Text(title)
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(textPrimary.opacity(0.7))
                    Text("· \(subtitle)")
                        .font(.system(size: 10.5))
                        .foregroundStyle(textMuted)
                    Spacer()
                    Text("↩ run  ·  esc dismiss")
                        .font(.system(size: 10, design: .monospaced))
                        .foregroundStyle(textMuted)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .background(bgCardHeader)
            }
            .frame(width: 560)
            .background(bgCard)
            .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).stroke(borderSubtle, lineWidth: 1))
            .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
            .shadow(color: Color.black.opacity(isDark ? 0.62 : 0.22), radius: 28, y: 12)
            .accessibilityIdentifier(modalIdentifier)
        }
    }

    private func hostStatusColor(_ status: HostState.ConnectionStatus) -> Color {
        switch status {
        case .connected: return .green
        case .connecting, .reconnecting: return .orange
        case .disconnected: return .gray
        case .error: return .red
        }
    }

    private func activityColor(_ state: ProgramStatusState) -> Color {
        switch state {
        case .blocked: return .orange
        case .error: return .red
        case .done: return .green
        case .working: return .blue
        case .idle: return .gray
        }
    }
}

struct AddSSHHostSheet: View {
    @State private var name = ""
    @State private var host = ""
    @State private var user = ""
    @State private var port = "22"
    @State private var remoteSocket = "~/.local/state/portal/server.sock"
    @State private var agent: SSHAgentChoice = .system

    let onAdd: (HostConfiguration) -> Void
    let onCancel: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Add SSH Host").font(.headline)
            TextField("Display name", text: $name)
                .accessibilityIdentifier("portal.addHost.name")
            TextField("Hostname", text: $host)
                .accessibilityIdentifier("portal.addHost.host")
            TextField("Username", text: $user)
                .accessibilityIdentifier("portal.addHost.user")
            TextField("Port", text: $port)
                .accessibilityIdentifier("portal.addHost.port")
            TextField("Remote socket path", text: $remoteSocket)
                .accessibilityIdentifier("portal.addHost.socket")
            Picker("SSH Agent", selection: $agent) {
                ForEach(SSHAgentChoice.allCases, id: \.self) { choice in
                    Text(choice.displayName).tag(choice)
                }
            }
            .accessibilityIdentifier("portal.addHost.agent")
            HStack {
                Spacer()
                Button("Cancel", action: onCancel)
                    .accessibilityIdentifier("portal.addHost.cancel")
                Button("Connect") {
                    let config = HostConfiguration(
                        name: name.isEmpty ? host : name,
                        kind: .ssh,
                        sshHost: host,
                        sshPort: Int(port) ?? 22,
                        sshUser: user.isEmpty ? nil : user,
                        remoteSocketPath: remoteSocket,
                        sshAgent: agent
                    )
                    onAdd(config)
                }
                .disabled(host.isEmpty)
                .buttonStyle(.borderedProminent)
                .accessibilityIdentifier("portal.addHost.connect")
            }
        }
        .padding(20)
        .frame(width: 420)
        .accessibilityIdentifier("portal.addHost.sheet")
    }
}
