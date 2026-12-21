import ClientCore
import Keymap
import SwiftUI

@main
struct PortalApp: App {
    @State private var controller = AppController()

    var body: some Scene {
        WindowGroup("Portal") {
            MainWindowView(controller: controller)
                .frame(minWidth: 960, minHeight: 620)
                .preferredColorScheme(.dark)
                .task {
                    await controller.bootstrap()
                }
                .onOpenURL { url in
                    controller.handleURL(url)
                }
        }
        .windowStyle(.hiddenTitleBar)
        .commands {
            CommandGroup(replacing: .newItem) {
                Button("New Session") { controller.performAction("session.new") }
                    .keyboardShortcut("n", modifiers: [.command])
                Button("Switch Session…") { controller.performAction("session.switch") }
                    .keyboardShortcut("k", modifiers: [.command])
            }
            CommandMenu("Pane") {
                Button("Split Right") { controller.performAction("pane.split.right") }
                    .keyboardShortcut("d", modifiers: [.command])
                Button("Split Down") { controller.performAction("pane.split.down") }
                    .keyboardShortcut("d", modifiers: [.command, .shift])
                Button("Zoom Pane") { controller.performAction("pane.zoom") }
                    .keyboardShortcut(.return, modifiers: [.command, .shift])
                Divider()
                Button("Close Pane") { controller.performAction("pane.close") }
                    .keyboardShortcut("w", modifiers: [.command])
            }
            CommandMenu("View") {
                Button("Toggle Sidebar") { controller.performAction("client.sidebar.toggle") }
                    .keyboardShortcut("/", modifiers: [.command])
                Button("Command Palette") { controller.performAction("client.palette.toggle") }
                    .keyboardShortcut("p", modifiers: [.command, .shift])
                Button("Find") { controller.performAction("client.find.open") }
                    .keyboardShortcut("f", modifiers: [.command])
            }
        }

        Settings {
            Form {
                Text("Portal \(PortalProtocol.clientVersion)")
                    .font(.headline)
                Text("Bundle ID: \(PortalProtocol.appBundleID)")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Text("API Revision: \(PortalProtocol.apiRevision) (min \(PortalProtocol.apiMinRevision))")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Text("Default Keymap Entries: \(DefaultKeymap.entries.count)")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            .padding(24)
            .frame(width: 380)
        }
    }
}
