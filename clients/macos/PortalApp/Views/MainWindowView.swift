import Actions
import ClientCore
import Features
import Keymap
import SplitEngine
import SwiftUI
import Sync
import UniformTypeIdentifiers

struct MainWindowView: View {
    @Bindable var controller: AppController

    private let bgBase = Color(red: 0.043, green: 0.051, blue: 0.071)
    private let bgSidebar = Color(red: 0.067, green: 0.082, blue: 0.114)
    private let borderColor = Color(red: 0.118, green: 0.145, blue: 0.196)
    private let accentBlue = Color(red: 0.369, green: 0.612, blue: 1.0)

    var body: some View {
        @Bindable var store = controller.store
        ZStack {
            HStack(spacing: 0) {
                if controller.store.sidebarVisible {
                    sidebarView
                        .frame(width: 256)
                        .background(bgSidebar)
                    Rectangle()
                        .fill(borderColor)
                        .frame(width: 1)
                }

                VStack(spacing: 0) {
                    topBarView
                        .frame(height: 42)
                        .background(bgSidebar.opacity(0.85))
                    Rectangle()
                        .fill(borderColor)
                        .frame(height: 1)

                    if controller.store.findBarOpen {
                        findBarView
                        Rectangle().fill(borderColor).frame(height: 1)
                    }

                    if controller.store.copyMode.isActive {
                        copyModeBanner
                        Rectangle().fill(borderColor).frame(height: 1)
                    }

                    workspaceView
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .background(bgBase)
                        .onDrop(of: [.fileURL], isTargeted: nil) { providers in
                            for provider in providers {
                                _ = provider.loadObject(ofClass: URL.self) { url, _ in
                                    if let url {
                                        Task { @MainActor in
                                            controller.handleDroppedFiles([url])
                                        }
                                    }
                                }
                            }
                            return true
                        }
                }
            }
            .background(bgBase)

            // Floating in-app notice toast
            if let notice = controller.store.activity.notices.first {
                VStack {
                    HStack {
                        Spacer()
                        noticeToast(notice)
                            .padding(16)
                    }
                    Spacer()
                }
            }

            // Session Switcher (`cmd+k`)
            if controller.store.sessionPickerOpen {
                overlayModal(title: "Switch Session", query: $controller.commandQuery) {
                    ForEach(controller.store.sortedSessions) { sess in
                        Button {
                            controller.store.sessionPickerOpen = false
                            Task { await controller.selectSession(hostID: sess.hostID, sessionID: sess.id) }
                        } label: {
                            HStack {
                                Image(systemName: "terminal")
                                    .foregroundStyle(accentBlue)
                                Text(sess.label)
                                Spacer()
                                Text(sess.hostID)
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                            }
                            .padding(.vertical, 6)
                        }
                        .buttonStyle(.plain)
                    }
                } onDismiss: {
                    controller.store.sessionPickerOpen = false
                }
            }

            // Go to Anything (`cmd+p`)
            if controller.store.goToAnythingOpen {
                overlayModal(title: "Go to Anything", query: $controller.goToQuery) {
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
                            HStack {
                                Text(item.kind.rawValue.uppercased())
                                    .font(.system(size: 9, weight: .bold, design: .monospaced))
                                    .padding(.horizontal, 5)
                                    .padding(.vertical, 2)
                                    .background(accentBlue.opacity(0.2))
                                    .clipShape(RoundedRectangle(cornerRadius: 3))
                                VStack(alignment: .leading) {
                                    Text(item.title).font(.system(size: 12, weight: .medium))
                                    if !item.subtitle.isEmpty {
                                        Text(item.subtitle).font(.caption2).foregroundStyle(.secondary)
                                    }
                                }
                                Spacer()
                            }
                            .padding(.vertical, 4)
                        }
                        .buttonStyle(.plain)
                    }
                } onDismiss: {
                    controller.store.goToAnythingOpen = false
                }
            }

            // Command Palette (`cmd+shift+p`) over all 238 actions
            if controller.store.commandPaletteOpen {
                overlayModal(title: "Command Palette (238 actions)", query: $controller.commandQuery) {
                    let matches = controller.dispatcher.palette.search(controller.commandQuery, limit: 40)
                    ForEach(matches) { match in
                        Button {
                            controller.store.commandPaletteOpen = false
                            controller.performAction(match.action.id, source: .palette)
                        } label: {
                            HStack {
                                VStack(alignment: .leading, spacing: 1) {
                                    Text(match.action.title)
                                        .font(.system(size: 12, weight: .medium))
                                    Text("\(match.action.group) · \(match.action.id)")
                                        .font(.system(size: 10, design: .monospaced))
                                        .foregroundStyle(.secondary)
                                }
                                Spacer()
                                if let sc = match.action.defaultShortcuts.first {
                                    Text(sc)
                                        .font(.system(.caption2, design: .monospaced))
                                        .padding(.horizontal, 5)
                                        .padding(.vertical, 2)
                                        .background(Color.white.opacity(0.08))
                                        .clipShape(RoundedRectangle(cornerRadius: 4))
                                }
                            }
                            .padding(.vertical, 4)
                        }
                        .buttonStyle(.plain)
                    }
                } onDismiss: {
                    controller.store.commandPaletteOpen = false
                }
            }
        }
        .sheet(isPresented: $controller.showAddHostSheet) {
            AddSSHHostSheet { config in
                controller.showAddHostSheet = false
                Task { await controller.connectHost(config) }
            } onCancel: {
                controller.showAddHostSheet = false
            }
        }
        .sheet(isPresented: $store.portForwardSheetOpen) {
            PortForwardingSheet(controller: controller)
        }
        .sheet(isPresented: $store.preferencesOpen) {
            PreferencesView(controller: controller)
        }
    }

    private var sidebarView: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Text("PORTAL")
                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                    .foregroundStyle(.secondary)
                Spacer()
                Button {
                    controller.store.activitySidebarMode.toggle()
                } label: {
                    Image(systemName: controller.store.activitySidebarMode ? "bell.badge.fill" : "bell")
                }
                .buttonStyle(.borderless)
                Button {
                    Task { await controller.createSession() }
                } label: {
                    Image(systemName: "plus")
                }
                .buttonStyle(.borderless)
            }
            .padding(.horizontal, 14)
            .padding(.top, 18)

            // Activity Capsules section
            let capsules = controller.store.activity.capsules()
            if !capsules.isEmpty || controller.store.activitySidebarMode {
                VStack(alignment: .leading, spacing: 4) {
                    Text("ACTIVITY")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(.secondary)
                        .padding(.horizontal, 14)
                    if capsules.isEmpty {
                        Text("All quiet")
                            .font(.caption2)
                            .foregroundStyle(.tertiary)
                            .padding(.horizontal, 14)
                    } else {
                        ForEach(capsules.prefix(5)) { cap in
                            HStack(spacing: 6) {
                                Circle()
                                    .fill(activityColor(cap.state))
                                    .frame(width: 7, height: 7)
                                Text(cap.label)
                                    .font(.caption.weight(.medium))
                                    .lineLimit(1)
                                Spacer()
                                Text(cap.blockedKind?.rawValue ?? cap.state.rawValue)
                                    .font(.system(size: 9, design: .monospaced))
                                    .foregroundStyle(activityColor(cap.state))
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(activityColor(cap.state).opacity(0.12))
                            .clipShape(Capsule())
                            .padding(.horizontal, 8)
                        }
                    }
                }
            }

            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Text("HOSTS")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(.secondary)
                    Spacer()
                    Button("Add SSH") { controller.showAddHostSheet = true }
                        .font(.caption2)
                        .buttonStyle(.borderless)
                }
                .padding(.horizontal, 14)

                ForEach(controller.store.hosts) { host in
                    HStack(spacing: 8) {
                        Circle()
                            .fill(hostStatusColor(host.status))
                            .frame(width: 7, height: 7)
                        Text(host.name)
                            .font(.system(size: 12, weight: .medium))
                        Spacer()
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 4)
                }
            }

            VStack(alignment: .leading, spacing: 4) {
                Text("SESSIONS")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(.secondary)
                    .padding(.horizontal, 14)

                ScrollView {
                    LazyVStack(spacing: 2) {
                        ForEach(controller.store.sortedSessions) { sess in
                            let selected = sess.id == controller.store.activeSessionID
                            Button {
                                Task { await controller.selectSession(hostID: sess.hostID, sessionID: sess.id) }
                            } label: {
                                HStack(spacing: 8) {
                                    Image(systemName: "rectangle.split.2x1")
                                        .font(.caption)
                                        .foregroundStyle(selected ? accentBlue : .secondary)
                                    Text(sess.label)
                                        .font(.system(size: 12, weight: selected ? .semibold : .regular))
                                        .lineLimit(1)
                                    Spacer()
                                }
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .background(selected ? accentBlue.opacity(0.16) : Color.clear)
                                .clipShape(RoundedRectangle(cornerRadius: 6))
                            }
                            .buttonStyle(.plain)
                            .padding(.horizontal, 8)
                        }
                    }
                }
            }
            Spacer()

            HStack {
                Button {
                    controller.store.preferencesOpen = true
                } label: {
                    Label("Settings", systemImage: "gearshape")
                        .font(.caption)
                }
                .buttonStyle(.borderless)
                Spacer()
                Text(controller.store.activeThemeID)
                    .font(.system(size: 9, design: .monospaced))
                    .foregroundStyle(.tertiary)
            }
            .padding(.horizontal, 14)
            .padding(.bottom, 12)
        }
    }

    @ViewBuilder
    private var topBarView: some View {
        @Bindable var store = controller.store
        HStack(spacing: 10) {
            Button { controller.performAction("client.sidebar.toggle") } label: {
                Image(systemName: "sidebar.left")
            }
            .buttonStyle(.borderless)

            Text(controller.store.activeSession?.label ?? "Portal")
                .font(.system(size: 13, weight: .medium))

            if controller.store.activity.dockBadgeCount > 0 {
                Text("\(controller.store.activity.dockBadgeCount)")
                    .font(.system(size: 10, weight: .bold))
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(Color.orange)
                    .foregroundStyle(.black)
                    .clipShape(Capsule())
            }

            Spacer()

            Button { controller.store.portForwardSheetOpen = true } label: {
                Image(systemName: "point.3.connected.trianglepath.dotted")
            }
            .buttonStyle(.borderless)
            .help("Port Forwarding")

            Button { controller.store.audioControlsOpen.toggle() } label: {
                Image(systemName: controller.store.audioStatus.microphoneEnabled ? "waveform.circle.fill" : "waveform")
            }
            .buttonStyle(.borderless)
            .popover(isPresented: $store.audioControlsOpen) {
                AudioControlsView(controller: controller)
            }

            Button { controller.performAction("pane.split.right") } label: {
                Image(systemName: "rectangle.split.2x1")
            }
            .buttonStyle(.borderless)
            Button { controller.performAction("pane.split.down") } label: {
                Image(systemName: "rectangle.split.1x2")
            }
            .buttonStyle(.borderless)
            Button { controller.performAction("pane.zoom") } label: {
                Image(systemName: "arrow.up.left.and.arrow.down.right")
            }
            .buttonStyle(.borderless)
            Button { controller.performAction("client.palette.toggle") } label: {
                Image(systemName: "command")
            }
            .buttonStyle(.borderless)
            .help("Command Palette (⌘⇧P)")
        }
        .padding(.horizontal, 14)
    }

    @ViewBuilder
    private var findBarView: some View {
        @Bindable var store = controller.store
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass").foregroundStyle(.secondary)
            TextField("Find in terminal…", text: $store.findBar.query)
                .textFieldStyle(.plain)
            Toggle("Aa", isOn: $store.findBar.isCaseSensitive)
                .toggleStyle(.button)
                .font(.caption2)
            Toggle(".*", isOn: $store.findBar.isRegex)
                .toggleStyle(.button)
                .font(.caption2)
            if !controller.store.findBar.statusLabel.isEmpty {
                Text(controller.store.findBar.statusLabel)
                    .font(.system(.caption2, design: .monospaced))
                    .foregroundStyle(.secondary)
            }
            Button { controller.performAction("client.find.previous") } label: { Image(systemName: "chevron.up") }
                .buttonStyle(.borderless)
            Button { controller.performAction("client.find.next") } label: { Image(systemName: "chevron.down") }
                .buttonStyle(.borderless)
            Button { controller.performAction("client.find.close") } label: { Image(systemName: "xmark") }
                .buttonStyle(.borderless)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 6)
        .background(bgSidebar)
    }

    private var copyModeBanner: some View {
        HStack(spacing: 8) {
            Text(controller.store.copyMode.statusMessage)
                .font(.system(size: 11, weight: .bold, design: .monospaced))
                .foregroundStyle(.black)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background(Color.yellow)
                .clipShape(RoundedRectangle(cornerRadius: 4))
            Text("hjkl move · v/V/^v select · y yank · / search · q exit")
                .font(.caption2)
                .foregroundStyle(.secondary)
            Spacer()
            Button("Exit") { controller.performAction("pane.copy_mode.exit") }
                .buttonStyle(.borderless)
                .font(.caption)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 5)
        .background(bgSidebar)
    }

    @ViewBuilder
    private var workspaceView: some View {
        if let win = controller.store.activeWindow, win.splitTree.root != nil {
            GeometryReader { geo in
                let rects = win.splitTree.layoutRects(
                    width: Double(geo.size.width),
                    height: Double(geo.size.height)
                )
                ZStack(alignment: .topLeading) {
                    ForEach(rects, id: \.paneID) { rect in
                        let isFocused = (rect.paneID == win.splitTree.focusedPaneID)
                        TerminalPaneRepresentable(
                            surface: controller.surface(for: rect.paneID),
                            isActive: isFocused,
                            onKeyEvent: { controller.handleKeyEvent($0) }
                        )
                        .frame(width: max(1, rect.width - 2), height: max(1, rect.height - 2))
                        .overlay(
                            RoundedRectangle(cornerRadius: 4)
                                .stroke(isFocused ? accentBlue.opacity(0.65) : borderColor, lineWidth: isFocused ? 1.5 : 0.75)
                        )
                        .offset(x: rect.x + 1, y: rect.y + 1)
                        .onTapGesture {
                            Task { await controller.focusPane(blockID: rect.paneID) }
                        }
                    }

                    // Parked floating pane capsules
                    let parked = controller.store.floatingPanes.parkedPanes(in: win.id)
                    if !parked.isEmpty {
                        VStack {
                            Spacer()
                            HStack {
                                Spacer()
                                ForEach(parked) { fp in
                                    Button {
                                        controller.store.floatingPanes.toggleMinimize(id: fp.id)
                                    } label: {
                                        Label(fp.title, systemImage: "macwindow")
                                            .font(.caption)
                                            .padding(.horizontal, 10)
                                            .padding(.vertical, 5)
                                            .background(bgSidebar.opacity(0.95))
                                            .clipShape(Capsule())
                                            .overlay(Capsule().stroke(accentBlue.opacity(0.5), lineWidth: 1))
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                            .padding(12)
                        }
                    }
                }
            }
        } else {
            VStack(spacing: 10) {
                Text("No active terminal")
                    .font(.headline)
                    .foregroundStyle(.secondary)
                if let err = controller.lastError {
                    Text(err)
                        .font(.caption)
                        .foregroundStyle(.red.opacity(0.85))
                }
                Button("New Session") {
                    Task { await controller.createSession() }
                }
            }
        }
    }

    private func noticeToast(_ notice: InAppNotice) -> some View {
        HStack(spacing: 10) {
            Circle().fill(activityColor(notice.state)).frame(width: 8, height: 8)
            VStack(alignment: .leading, spacing: 2) {
                Text(notice.title).font(.caption.weight(.semibold))
                if !notice.body.isEmpty {
                    Text(notice.body).font(.caption2).foregroundStyle(.secondary)
                }
            }
            Button {
                controller.performAction("client.notice.dismiss")
            } label: {
                Image(systemName: "xmark")
            }
            .buttonStyle(.borderless)
        }
        .padding(10)
        .background(bgSidebar.opacity(0.96))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(borderColor, lineWidth: 1))
        .clipShape(RoundedRectangle(cornerRadius: 8))
    }

    private func overlayModal<Content: View>(
        title: String,
        query: Binding<String>,
        @ViewBuilder content: () -> Content,
        onDismiss: @escaping () -> Void
    ) -> some View {
        ZStack {
            Color.black.opacity(0.55)
                .ignoresSafeArea()
                .onTapGesture(perform: onDismiss)

            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Text(title).font(.headline)
                    Spacer()
                    Button(action: onDismiss) { Image(systemName: "xmark") }.buttonStyle(.borderless)
                }
                TextField("Filter…", text: query)
                    .textFieldStyle(.roundedBorder)
                ScrollView {
                    VStack(alignment: .leading, spacing: 2) {
                        content()
                    }
                }
                .frame(maxHeight: 320)
            }
            .padding(16)
            .frame(width: 500)
            .background(bgSidebar)
            .overlay(RoundedRectangle(cornerRadius: 10).stroke(borderColor, lineWidth: 1))
            .clipShape(RoundedRectangle(cornerRadius: 10))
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
            TextField("Hostname", text: $host)
            TextField("Username", text: $user)
            TextField("Port", text: $port)
            TextField("Remote socket path", text: $remoteSocket)
            Picker("SSH Agent", selection: $agent) {
                ForEach(SSHAgentChoice.allCases, id: \.self) { choice in
                    Text(choice.displayName).tag(choice)
                }
            }
            HStack {
                Spacer()
                Button("Cancel", action: onCancel)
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
            }
        }
        .padding(20)
        .frame(width: 400)
    }
}
