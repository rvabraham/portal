import CoreGraphics
import Foundation

public enum QuickTerminalEdge: String, CaseIterable, Codable, Sendable {
    case top
    case bottom
    case left
    case right
}

public enum QuickTerminalDisplayPolicy: String, CaseIterable, Codable, Sendable {
    case mouseScreen = "mouse"
    case activeWindowScreen = "active_window"
    case menuBarScreen = "menu_bar"
}

public struct QuickTerminalConfig: Codable, Equatable, Sendable {
    public var shortcut: String
    public var hostID: String
    public var closeOnFocusLoss: Bool
    public var displayPolicy: QuickTerminalDisplayPolicy
    public var pinnedEdge: QuickTerminalEdge
    public var widthPercent: Double
    public var heightPercent: Double
    public var hideDuringScreenSharing: Bool
    public var inheritStyle: Bool
    public var transparency: Double

    public init(
        shortcut: String = "ctrl+shift+space",
        hostID: String = "local",
        closeOnFocusLoss: Bool = true,
        displayPolicy: QuickTerminalDisplayPolicy = .mouseScreen,
        pinnedEdge: QuickTerminalEdge = .top,
        widthPercent: Double = 100.0,
        heightPercent: Double = 45.0,
        hideDuringScreenSharing: Bool = false,
        inheritStyle: Bool = true,
        transparency: Double = 0.92
    ) {
        self.shortcut = shortcut
        self.hostID = hostID
        self.closeOnFocusLoss = closeOnFocusLoss
        self.displayPolicy = displayPolicy
        self.pinnedEdge = pinnedEdge
        self.widthPercent = min(100, max(20, widthPercent))
        self.heightPercent = min(100, max(15, heightPercent))
        self.hideDuringScreenSharing = hideDuringScreenSharing
        self.inheritStyle = inheritStyle
        self.transparency = min(1, max(0.3, transparency))
    }

    public func panelFrame(in visibleFrame: CGRect) -> CGRect {
        let w = (visibleFrame.width * CGFloat(widthPercent / 100.0)).rounded()
        let h = (visibleFrame.height * CGFloat(heightPercent / 100.0)).rounded()
        switch pinnedEdge {
        case .top:
            return CGRect(x: visibleFrame.midX - w / 2, y: visibleFrame.maxY - h, width: w, height: h)
        case .bottom:
            return CGRect(x: visibleFrame.midX - w / 2, y: visibleFrame.minY, width: w, height: h)
        case .left:
            return CGRect(x: visibleFrame.minX, y: visibleFrame.midY - h / 2, width: w, height: h)
        case .right:
            return CGRect(x: visibleFrame.maxX - w, y: visibleFrame.midY - h / 2, width: w, height: h)
        }
    }
}
