import SwiftUI

@main
struct PortalApp: App {
    @State private var controller = AppController()

    init() {
        if let cfg = PortalSnapshotRunner.liveSmokeArguments() {
            PortalSnapshotRunner.runLiveSmokeAndExit(socketPath: cfg.socketPath, outputDir: cfg.outputDir)
        } else if let dir = PortalSnapshotRunner.argumentOutputDir() {
            PortalSnapshotRunner.runAndExit(outputDir: dir)
        }
    }

    var body: some Scene {
        WindowGroup("Portal") {
            MainWindowView(controller: controller)
                .frame(minWidth: 960, minHeight: 620)
                .preferredColorScheme(controller.store.isDarkAppearance ? .dark : .light)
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
                Button("New Tab") { controller.performAction("client.tab.new") }
                    .keyboardShortcut("t", modifiers: [.command])
                Button("Switch Session…") { controller.performAction("session.switch") }
                    .keyboardShortcut("k", modifiers: [.command])
            }
            CommandMenu("Pane") {
                Button("Split Right") { controller.performAction("pane.split.right") }
                    .keyboardShortcut("d", modifiers: [.command])
                Button("Split Down") { controller.performAction("pane.split.down") }
                    .keyboardShortcut("d", modifiers: [.command, .shift])
                Button("Balance Splits") { controller.performAction("pane.balance") }
                Button("Zoom Pane") { controller.performAction("pane.zoom") }
                    .keyboardShortcut(.return, modifiers: [.command, .shift])
                Divider()
                Button("Enter Copy Mode") { controller.performAction("pane.copy_mode.enter") }
                Button("Float Pane") { controller.performAction("pane.float") }
                Divider()
                Button("Close Pane") { controller.performAction("pane.close") }
                    .keyboardShortcut("w", modifiers: [.command])
            }
            CommandMenu("View") {
                Button("Toggle Sidebar") { controller.performAction("client.sidebar.toggle") }
                    .keyboardShortcut("/", modifiers: [.command])
                Button("Toggle Activity View") { controller.performAction("client.sidebar.activity.toggle") }
                Button("Toggle Tab Style") { controller.performAction("client.tab_style.toggle") }
                Divider()
                Button("Go to Anything") { controller.performAction("pane.go_to") }
                    .keyboardShortcut("p", modifiers: [.command])
                Button("Command Palette") { controller.performAction("client.palette.toggle") }
                    .keyboardShortcut("p", modifiers: [.command, .shift])
                Button("Find") { controller.performAction("client.find.open") }
                    .keyboardShortcut("f", modifiers: [.command])
                Divider()
                Button("Toggle Quick Terminal") { controller.performAction("client.quick_terminal.toggle") }
                Button("Port Forwarding…") { controller.performAction("client.host.forward_port") }
                Button("Audio Controls…") { controller.store.audioControlsOpen.toggle() }
                Divider()
                Button("Increase Font Size") { controller.performAction("client.font.increase") }
                    .keyboardShortcut("+", modifiers: [.command])
                Button("Decrease Font Size") { controller.performAction("client.font.decrease") }
                    .keyboardShortcut("-", modifiers: [.command])
                Button("Reset Font Size") { controller.performAction("client.font.reset") }
                    .keyboardShortcut("0", modifiers: [.command])
            }
            CommandMenu("Navigate") {
                Button("Back") { controller.performAction("client.navigate.back") }
                    .keyboardShortcut("[", modifiers: [.command])
                Button("Forward") { controller.performAction("client.navigate.forward") }
                    .keyboardShortcut("]", modifiers: [.command])
                Divider()
                Button("Previous Tab") { controller.performAction("client.tab.previous") }
                Button("Next Tab") { controller.performAction("client.tab.next") }
            }
        }

        Settings {
            PreferencesView(controller: controller)
                .preferredColorScheme(controller.store.isDarkAppearance ? .dark : .light)
        }
    }
}
