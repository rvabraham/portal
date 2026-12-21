import AppKit
import GhosttyRender
import GhosttyTerminal
import SwiftUI

struct TerminalPaneRepresentable: NSViewRepresentable {
    let surface: TerminalSurface
    let isActive: Bool
    let onKeyEvent: (NSEvent) -> Bool

    func makeNSView(context: Context) -> TerminalSurfaceView {
        let view = TerminalSurfaceView(surface: surface, theme: .portalObsidian)
        view.isActivePane = isActive
        view.onKeyEvent = onKeyEvent
        return view
    }

    func updateNSView(_ nsView: TerminalSurfaceView, context: Context) {
        nsView.isActivePane = isActive
        nsView.onKeyEvent = onKeyEvent
    }
}
