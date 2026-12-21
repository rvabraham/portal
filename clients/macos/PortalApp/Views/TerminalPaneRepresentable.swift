import AppKit
import GhosttyRender
import GhosttyTerminal
import SwiftUI

struct TerminalPaneRepresentable: NSViewRepresentable {
    let surface: TerminalSurface
    let isActive: Bool
    let theme: PortalTheme
    let fontFamily: String
    let fontSize: CGFloat
    let paddingX: CGFloat
    let paddingY: CGFloat
    let minimumContrast: Float
    let inactiveContentOpacity: CGFloat
    let onKeyEvent: (NSEvent) -> Bool

    func makeNSView(context: Context) -> TerminalSurfaceView {
        let view = TerminalSurfaceView(surface: surface, theme: theme)
        view.isActivePane = isActive
        view.panePaddingX = paddingX
        view.panePaddingY = paddingY
        view.minimumContrast = minimumContrast
        view.inactiveContentOpacity = inactiveContentOpacity
        view.onKeyEvent = onKeyEvent
        return view
    }

    func updateNSView(_ nsView: TerminalSurfaceView, context: Context) {
        nsView.isActivePane = isActive
        nsView.panePaddingX = paddingX
        nsView.panePaddingY = paddingY
        nsView.minimumContrast = minimumContrast
        nsView.inactiveContentOpacity = inactiveContentOpacity
        nsView.currentTheme = theme
        nsView.onKeyEvent = onKeyEvent
    }
}
