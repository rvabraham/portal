import AppKit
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
