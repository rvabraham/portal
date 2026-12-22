import AppKit
import ClientCore
import Features
import SwiftUI

/// Global slide-down NSPanel hosting Portal's Quick Terminal overlay.
@MainActor
public final class QuickTerminalPanelController {
    private var panel: NSPanel?

    public init() {}

    public func toggle(visible: Bool, config: QuickTerminalConfig, content: () -> AnyView) {
        if visible {
            show(config: config, content: content())
        } else {
            hide()
        }
    }

    public func show(config: QuickTerminalConfig, content: AnyView) {
        let screen = NSScreen.main ?? NSScreen.screens.first
        let visibleFrame = screen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let targetFrame = config.panelFrame(in: visibleFrame)

        if panel == nil {
            let p = NSPanel(
                contentRect: targetFrame,
                styleMask: [.nonactivatingPanel, .titled, .fullSizeContentView, .resizable],
                backing: .buffered,
                defer: false
            )
            p.level = .floating
            p.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
            p.titleVisibility = .hidden
            p.titlebarAppearsTransparent = true
            p.isOpaque = false
            p.backgroundColor = NSColor.windowBackgroundColor.withAlphaComponent(CGFloat(config.transparency))
            p.hidesOnDeactivate = config.closeOnFocusLoss
            self.panel = p
        }

        if let panel {
            panel.sharingType = config.hideDuringScreenSharing ? .none : .readOnly
            panel.contentView = NSHostingView(rootView: content)
            panel.setFrame(targetFrame, display: true, animate: true)
            panel.makeKeyAndOrderFront(nil)
        }
    }

    public func hide() {
        panel?.orderOut(nil)
    }
}

/// Content view rendered inside Portal's slide-down Quick Terminal NSPanel.
struct QuickTerminalContentView: View {
    @Bindable var controller: AppController

    var body: some View {
        let isDark = controller.store.isDarkAppearance
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Image(systemName: "bolt.horizontal.fill")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Text("Quick Terminal")
                    .font(.system(size: 12, weight: .semibold))
                Text(controller.store.activeSession?.label ?? "shell")
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(.secondary)
                Spacer()
                Button {
                    controller.performAction("client.quick_terminal.toggle")
                } label: {
                    Image(systemName: "xmark")
                        .font(.caption)
                }
                .buttonStyle(.borderless)
                .accessibilityIdentifier("portal.quickTerminal.close")
                .accessibilityLabel("Hide Quick Terminal")
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 8)
            .background(isDark ? Color.white.opacity(0.04) : Color.black.opacity(0.04))

            Divider()

            VStack(alignment: .leading, spacing: 6) {
                if let win = controller.store.activeWindow, let pid = win.splitTree.focusedPaneID {
                    TerminalPaneRepresentable(
                        paneID: pid,
                        isFSBrowser: win.blocks[pid]?.flavor == PortalProtocol.flavorFSBrowser,
                        controller: controller,
                        surface: controller.surface(for: pid),
                        isActive: true,
                        theme: controller.activeThemeDocument().toPortalTheme(),
                        fontFamily: controller.store.terminalFontFamily,
                        fontSize: CGFloat(controller.store.fontSizePoints),
                        paddingX: CGFloat(controller.store.panePaddingX),
                        paddingY: CGFloat(controller.store.panePaddingY),
                        minimumContrast: controller.store.improveTextContrast ? 3.0 : 1.0,
                        inactiveContentOpacity: 1.0,
                        onKeyEvent: { controller.handleKeyEvent($0) }
                    )
                } else {
                    Text("No active terminal pane.")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            }
        }
        .accessibilityIdentifier("portal.quickTerminal.panel")
    }
}
