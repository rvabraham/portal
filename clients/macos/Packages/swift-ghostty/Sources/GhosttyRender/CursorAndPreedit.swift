import Foundation
import CoreGraphics

public enum CursorEffectStyle: Float, CaseIterable, Sendable {
    case none = 0
    case sweep = 1
    case comet = 2
    case glow = 3
}

public struct CursorEffectState: Equatable, Sendable {
    public let startRect: CGRect
    public let endRect: CGRect
    public let progress: Float
    public let intensity: Float
    public let glowRadius: Float
    public let style: CursorEffectStyle

    public init(
        startRect: CGRect,
        endRect: CGRect,
        progress: Float,
        intensity: Float = 1.0,
        glowRadius: Float = 14.0,
        style: CursorEffectStyle = .comet
    ) {
        self.startRect = startRect
        self.endRect = endRect
        self.progress = progress
        self.intensity = intensity
        self.glowRadius = glowRadius
        self.style = style
    }
}

public struct CursorEffectTimeline: Sendable {
    public var style: CursorEffectStyle
    public var duration: TimeInterval
    public var glowRadius: Float
    private var lastCursorRect: CGRect?
    private var transitionStartRect: CGRect?
    private var transitionStartTime: TimeInterval = 0

    public init(style: CursorEffectStyle = .comet, duration: TimeInterval = 0.22, glowRadius: Float = 16.0) {
        self.style = style
        self.duration = duration
        self.glowRadius = glowRadius
    }

    public mutating func update(cursorRect: CGRect, at now: TimeInterval) -> CursorEffectState? {
        defer { lastCursorRect = cursorRect }
        guard style != .none else { return nil }
        if style == .glow {
            return CursorEffectState(
                startRect: cursorRect,
                endRect: cursorRect,
                progress: 0,
                intensity: 0.9,
                glowRadius: glowRadius,
                style: .glow
            )
        }
        guard let prev = lastCursorRect else {
            return nil
        }
        if prev != cursorRect {
            transitionStartRect = prev
            transitionStartTime = now
        }
        guard let start = transitionStartRect else { return nil }
        let elapsed = max(0, now - transitionStartTime)
        if elapsed >= duration {
            transitionStartRect = nil
            return nil
        }
        let progress = Float(elapsed / duration)
        return CursorEffectState(
            startRect: start,
            endRect: cursorRect,
            progress: progress,
            intensity: 1.0,
            glowRadius: glowRadius,
            style: style
        )
    }
}

public struct PreeditPlan: Equatable, Sendable {
    public struct Segment: Equatable, Sendable {
        public let text: String
        public let colOffset: Int
        public let widthCells: Int
        public let isSelected: Bool

        public init(text: String, colOffset: Int, widthCells: Int, isSelected: Bool = false) {
            self.text = text
            self.colOffset = colOffset
            self.widthCells = widthCells
            self.isSelected = isSelected
        }
    }

    public let anchorCol: Int
    public let anchorRow: Int
    public let segments: [Segment]
    public let caretOffset: Int

    public init(anchorCol: Int, anchorRow: Int, text: String, selectedRange: NSRange? = nil) {
        self.anchorCol = anchorCol
        self.anchorRow = anchorRow
        self.caretOffset = selectedRange.map { NSMaxRange($0) } ?? text.count
        if let selectedRange, selectedRange.length > 0,
           let range = Range(selectedRange, in: text) {
            var segs: [Segment] = []
            let before = String(text[..<range.lowerBound])
            let active = String(text[range])
            let after = String(text[range.upperBound...])
            var col = 0
            if !before.isEmpty {
                segs.append(Segment(text: before, colOffset: col, widthCells: before.count, isSelected: false))
                col += before.count
            }
            segs.append(Segment(text: active, colOffset: col, widthCells: active.count, isSelected: true))
            col += active.count
            if !after.isEmpty {
                segs.append(Segment(text: after, colOffset: col, widthCells: after.count, isSelected: false))
            }
            self.segments = segs
        } else {
            self.segments = [Segment(text: text, colOffset: 0, widthCells: text.count, isSelected: false)]
        }
    }
}
