import AppKit
import GhosttyRender
import GhosttyTerminal
import SwiftUI

struct TerminalPaneRepresentable: NSViewRepresentable {
    let paneID: String
    let isFSBrowser: Bool
    let controller: AppController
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

    func makeNSView(context: Context) -> PaneInteractiveHostNSView {
        let surfaceView = TerminalSurfaceView(surface: surface, theme: theme)
        surfaceView.isActivePane = isActive
        surfaceView.panePaddingX = paddingX
        surfaceView.panePaddingY = paddingY
        surfaceView.minimumContrast = minimumContrast
        surfaceView.inactiveContentOpacity = inactiveContentOpacity
        surfaceView.onKeyEvent = onKeyEvent
        return PaneInteractiveHostNSView(
            paneID: paneID,
            isFSBrowser: isFSBrowser,
            surfaceView: surfaceView,
            controller: controller
        )
    }

    func updateNSView(_ nsView: PaneInteractiveHostNSView, context: Context) {
        nsView.controller = controller
        let sv = nsView.surfaceView
        sv.isActivePane = isActive
        sv.panePaddingX = paddingX
        sv.panePaddingY = paddingY
        sv.minimumContrast = minimumContrast
        sv.inactiveContentOpacity = inactiveContentOpacity
        sv.currentTheme = theme
        sv.onKeyEvent = onKeyEvent
    }
}
