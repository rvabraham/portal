import CoreGraphics
import Foundation

public enum ParkingCorner: String, CaseIterable, Codable, Sendable {
    case topLeft = "top_left"
    case topRight = "top_right"
    case bottomLeft = "bottom_left"
    case bottomRight = "bottom_right"
}

public struct FloatingPane: Identifiable, Equatable, Sendable {
    public let id: String
    public var title: String
    public var frame: CGRect
    public var zIndex: Int
    public var isMinimized: Bool
    public var windowID: String

    public init(
        id: String,
        title: String,
        frame: CGRect,
        zIndex: Int = 0,
        isMinimized: Bool = false,
        windowID: String
    ) {
        self.id = id
        self.title = title
        self.frame = frame
        self.zIndex = zIndex
        self.isMinimized = isMinimized
        self.windowID = windowID
    }
}

public struct ClosedPaneRecord: Identifiable, Equatable, Sendable {
    public let id: String
    public let blockID: String
    public let sessionID: String
    public let windowID: String
    public let label: String
    public let closedAt: Date

    public init(
        id: String = UUID().uuidString,
        blockID: String,
        sessionID: String,
        windowID: String,
        label: String,
        closedAt: Date = Date()
    ) {
        self.id = id
        self.blockID = blockID
        self.sessionID = sessionID
        self.windowID = windowID
        self.label = label
        self.closedAt = closedAt
    }
}

/// Manages floating pane layers, z-ordering, minimize/parking capsules, and undo-close history.
public struct FloatingPaneManager: Sendable {
    public private(set) var panes: [FloatingPane] = []
    public private(set) var closedHistory: [ClosedPaneRecord] = []
    public var parkingCorner: ParkingCorner = .bottomRight
    public var undoCloseTTLSeconds: TimeInterval = 300
    private var nextZ: Int = 1

    public init() {}

    @discardableResult
    public mutating func floatPane(id: String, title: String, windowID: String, frame: CGRect = CGRect(x: 80, y: 80, width: 520, height: 320)) -> FloatingPane {
        if let idx = panes.firstIndex(where: { $0.id == id }) {
            panes[idx].isMinimized = false
            panes[idx].zIndex = nextZ
            nextZ += 1
            return panes[idx]
        }
        let fp = FloatingPane(id: id, title: title, frame: frame, zIndex: nextZ, isMinimized: false, windowID: windowID)
        nextZ += 1
        panes.append(fp)
        return fp
    }

    public mutating func unfloat(id: String) {
        panes.removeAll { $0.id == id }
    }

    public mutating func bringToFront(id: String) {
        guard let idx = panes.firstIndex(where: { $0.id == id }) else { return }
        panes[idx].zIndex = nextZ
        nextZ += 1
    }

    public mutating func toggleMinimize(id: String) {
        guard let idx = panes.firstIndex(where: { $0.id == id }) else { return }
        panes[idx].isMinimized.toggle()
        if !panes[idx].isMinimized {
            panes[idx].zIndex = nextZ
            nextZ += 1
        }
    }

    /// Minimizes all floating panes in a tab if any are visible, otherwise restores all.
    public mutating func toggleMinimizeAll(in windowID: String) {
        let matching = panes.indices.filter { panes[$0].windowID == windowID }
        guard !matching.isEmpty else { return }
        let anyVisible = matching.contains { !panes[$0].isMinimized }
        for idx in matching {
            panes[idx].isMinimized = anyVisible
        }
    }

    public mutating func clampFrame(id: String, in container: CGSize) {
        guard let idx = panes.firstIndex(where: { $0.id == id }) else { return }
        var f = panes[idx].frame
        f.size.width = max(180, min(f.size.width, max(180, container.width)))
        f.size.height = max(120, min(f.size.height, max(120, container.height)))
        f.origin.x = max(0, min(f.origin.x, max(0, container.width - f.size.width)))
        f.origin.y = max(0, min(f.origin.y, max(0, container.height - f.size.height)))
        panes[idx].frame = f
    }

    public func visiblePanes(in windowID: String) -> [FloatingPane] {
        panes.filter { $0.windowID == windowID && !$0.isMinimized }.sorted { $0.zIndex < $1.zIndex }
    }

    public func parkedPanes(in windowID: String) -> [FloatingPane] {
        panes.filter { $0.windowID == windowID && $0.isMinimized }
    }

    // MARK: - Undo Close Ring Buffer

    public mutating func recordClosed(_ record: ClosedPaneRecord) {
        closedHistory.insert(record, at: 0)
        if closedHistory.count > 25 {
            closedHistory = Array(closedHistory.prefix(25))
        }
    }

    public mutating func popUndoClose(now: Date = Date()) -> ClosedPaneRecord? {
        while let first = closedHistory.first {
            closedHistory.removeFirst()
            if undoCloseTTLSeconds <= 0 { return nil }
            if now.timeIntervalSince(first.closedAt) <= undoCloseTTLSeconds {
                return first
            }
        }
        return nil
    }
}
