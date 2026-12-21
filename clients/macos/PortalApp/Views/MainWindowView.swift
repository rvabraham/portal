import ClientCore
import Keymap
import SplitEngine
import SwiftUI
import Sync

struct MainWindowView: View {
    @Bindable var controller: AppController

    private let bgBase = Color(red: 0.043, green: 0.051, blue: 0.071)
    private let bgSidebar = Color(red: 0.067, green: 0.082, blue: 0.114)
    private let borderColor = Color(red: 0.118, green: 0.145, blue: 0.196)
    private let accentBlue = Color(red: 0.369, green: 0.612, blue: 1.0)

    var body: some View {
        ZStack {
            HStack(spacing: 0) {
                if controller.store.sidebarVisible {
                    sidebarView
                        .frame(width: 248)
                        .background(bgSidebar)
                    Rectangle()
                        .fill(borderColor)
                        .frame(width: 1)
                }

                VStack(spacing: 0) {
                    topBarView
                        .frame(height: 40)
                        .background(bgSidebar.opacity(0.85))
                    Rectangle()
                        .fill(borderColor)
                        .frame(height: 1)

                    if controller.store.findBarOpen {
                        findBarView
                        Rectangle().fill(borderColor).frame(height: 1)
                    }

                    workspaceView
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .background(bgBase)
                }
            }
            .background(bgBase)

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

            if controller.store.commandPaletteOpen {
                overlayModal(title: "Command Palette", query: $controller.commandQuery) {
                    ForEach(DefaultKeymap.entries.prefix(24), id: \.id) { entry in
                        Button {
                            controller.store.commandPaletteOpen = false
                            controller.performAction(entry.action)
                        } label: {
                            HStack {
                                Text(entry.summary.capitalized)
                                Spacer()
                                Text(entry.key)
                                    .font(.system(.caption, design: .monospaced))
                                    .foregroundStyle(.secondary)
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
    }

    private var sidebarView: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Text("PORTAL")
                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                    .foregroundStyle(.secondary)
                Spacer()
                Button {
                    Task { await controller.createSession() }
                } label: {
                    Image(systemName: "plus")
                }
                .buttonStyle(.borderless)
            }
            .padding(.horizontal, 14)
            .padding(.top, 18)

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
        }
    }

    private var topBarView: some View {
        HStack(spacing: 10) {
            Button {
                controller.performAction("client.sidebar.toggle")
            } label: {
                Image(systemName: "sidebar.left")
            }
            .buttonStyle(.borderless)

            Text(controller.store.activeSession?.label ?? "Portal")
                .font(.system(size: 13, weight: .medium))
            Spacer()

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
        }
        .padding(.horizontal, 14)
    }

    private var findBarView: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass").foregroundStyle(.secondary)
            TextField("Find in terminal…", text: $controller.findQuery)
                .textFieldStyle(.plain)
            Button { controller.performAction("client.find.close") } label: {
                Image(systemName: "xmark")
            }
            .buttonStyle(.borderless)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 6)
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
                .frame(maxHeight: 280)
            }
            .padding(16)
            .frame(width: 440)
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
