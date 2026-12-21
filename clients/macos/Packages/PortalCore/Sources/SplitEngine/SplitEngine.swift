import Foundation

public enum SplitDirection: String, Codable, Equatable, Sendable {
    case horizontal
    case vertical
}

public enum SplitSide: String, Codable, Equatable, Sendable {
    case before
    case after
}

public enum FocusDirection: String, Equatable, Sendable {
    case left
    case right
    case up
    case down
}

public struct PaneRect: Equatable, Sendable {
    public let paneID: String
    public let x: Double
    public let y: Double
    public let width: Double
    public let height: Double

    public var midX: Double { x + width * 0.5 }
    public var midY: Double { y + height * 0.5 }
    public var maxX: Double { x + width }
    public var maxY: Double { y + height }

    public init(paneID: String, x: Double, y: Double, width: Double, height: Double) {
        self.paneID = paneID
        self.x = x
        self.y = y
        self.width = width
        self.height = height
    }
}

public struct DividerRect: Equatable, Sendable {
    public let splitID: String
    public let direction: SplitDirection
    public let beforeID: String?
    public let afterID: String?
    public let ratio: Double
    public let x: Double
    public let y: Double
    public let width: Double
    public let height: Double
}

public indirect enum SplitNode: Equatable, Sendable {
    case leaf(paneID: String)
    case split(id: String, direction: SplitDirection, ratio: Double, before: SplitNode, after: SplitNode)

    public var paneIDs: [String] {
        switch self {
        case .leaf(let id):
            return [id]
        case .split(_, _, _, let before, let after):
            return before.paneIDs + after.paneIDs
        }
    }

    public var firstPaneID: String {
        switch self {
        case .leaf(let id): return id
        case .split(_, _, _, let before, _): return before.firstPaneID
        }
    }

    public var lastPaneID: String {
        switch self {
        case .leaf(let id): return id
        case .split(_, _, _, _, let after): return after.lastPaneID
        }
    }

    public func contains(paneID: String) -> Bool {
        paneIDs.contains(paneID)
    }
}

public struct SplitTreeState: Equatable, Sendable {
    public var root: SplitNode?
    public var focusedPaneID: String?
    public var zoomedPaneID: String?

    public static let minRatio: Double = 0.1
    public static let maxRatio: Double = 0.9

    public init(root: SplitNode? = nil, focusedPaneID: String? = nil, zoomedPaneID: String? = nil) {
        self.root = root
        self.focusedPaneID = focusedPaneID ?? root?.firstPaneID
        self.zoomedPaneID = zoomedPaneID
    }

    public func layoutRects(width: Double = 1.0, height: Double = 1.0) -> [PaneRect] {
        guard let root else { return [] }
        if let zoomed = zoomedPaneID, root.contains(paneID: zoomed) {
            return [PaneRect(paneID: zoomed, x: 0, y: 0, width: width, height: height)]
        }
        var out: [PaneRect] = []
        Self.collectRects(node: root, x: 0, y: 0, w: width, h: height, out: &out)
        return out
    }

    public func dividers(width: Double = 1.0, height: Double = 1.0, thickness: Double = 4.0) -> [DividerRect] {
        guard let root, zoomedPaneID == nil else { return [] }
        var out: [DividerRect] = []
        Self.collectDividers(node: root, x: 0, y: 0, w: width, h: height, thickness: thickness, out: &out)
        return out
    }

    public mutating func split(
        anchorID: String,
        newPaneID: String,
        splitID: String,
        direction: SplitDirection,
        side: SplitSide = .after,
        ratio: Double = 0.5,
        focus: Bool = true
    ) {
        let clamped = Self.clampRatio(ratio)
        let newLeaf = SplitNode.leaf(paneID: newPaneID)
        guard let current = root else {
            root = newLeaf
            if focus { focusedPaneID = newPaneID }
            return
        }
        root = Self.insertSplit(
            in: current,
            anchorID: anchorID,
            newLeaf: newLeaf,
            splitID: splitID,
            direction: direction,
            side: side,
            ratio: clamped
        )
        if focus {
            focusedPaneID = newPaneID
        }
        zoomedPaneID = nil
    }

    public mutating func remove(paneID: String) {
        guard let current = root else { return }
        let updated = Self.removeLeaf(in: current, paneID: paneID)
        root = updated
        if zoomedPaneID == paneID {
            zoomedPaneID = nil
        }
        if focusedPaneID == paneID {
            focusedPaneID = updated?.firstPaneID
        }
    }

    public mutating func setRatio(splitID: String, ratio: Double) {
        guard let current = root else { return }
        root = Self.updateRatio(in: current, splitID: splitID, ratio: Self.clampRatio(ratio))
    }

    public mutating func dragDivider(splitID: String, deltaPoints: Double, containerSize: Double) {
        guard containerSize > 1, let currentRatio = findRatio(splitID: splitID) else { return }
        setRatio(splitID: splitID, ratio: currentRatio + deltaPoints / containerSize)
    }

    public func findRatio(splitID: String) -> Double? {
        guard let root else { return nil }
        return Self.lookupRatio(in: root, splitID: splitID)
    }

    public mutating func toggleZoom(paneID: String? = nil) {
        let target = paneID ?? focusedPaneID
        guard let target, root?.contains(paneID: target) == true else {
            zoomedPaneID = nil
            return
        }
        if zoomedPaneID == target {
            zoomedPaneID = nil
        } else {
            zoomedPaneID = target
            focusedPaneID = target
        }
    }

    public mutating func focus(_ direction: FocusDirection, width: Double = 1000, height: Double = 700) -> String? {
        guard zoomedPaneID == nil,
              let fromID = focusedPaneID,
              let rects = Optional(layoutRects(width: width, height: height)),
              let origin = rects.first(where: { $0.paneID == fromID }) else {
            return focusedPaneID
        }

        var bestCandidate: (id: String, score: Double)?
        for rect in rects where rect.paneID != fromID {
            let valid: Bool
            let primary: Double
            let secondary: Double
            switch direction {
            case .left:
                valid = rect.maxX <= origin.x + 1.0
                primary = origin.x - rect.maxX
                secondary = abs(rect.midY - origin.midY)
            case .right:
                valid = rect.x >= origin.maxX - 1.0
                primary = rect.x - origin.maxX
                secondary = abs(rect.midY - origin.midY)
            case .up:
                valid = rect.maxY <= origin.y + 1.0
                primary = origin.y - rect.maxY
                secondary = abs(rect.midX - origin.midX)
            case .down:
                valid = rect.y >= origin.maxY - 1.0
                primary = rect.y - origin.maxY
                secondary = abs(rect.midX - origin.midX)
            }
            guard valid else { continue }
            let score = primary * 10.0 + secondary
            if let current = bestCandidate {
                if score < current.score { bestCandidate = (rect.paneID, score) }
            } else {
                bestCandidate = (rect.paneID, score)
            }
        }
        if let best = bestCandidate {
            focusedPaneID = best.id
        }
        return focusedPaneID
    }

    public mutating func focusNext() -> String? {
        guard let ids = root?.paneIDs, !ids.isEmpty else { return nil }
        guard let cur = focusedPaneID, let idx = ids.firstIndex(of: cur) else {
            focusedPaneID = ids[0]
            return focusedPaneID
        }
        focusedPaneID = ids[(idx + 1) % ids.count]
        return focusedPaneID
    }

    public mutating func focusPrevious() -> String? {
        guard let ids = root?.paneIDs, !ids.isEmpty else { return nil }
        guard let cur = focusedPaneID, let idx = ids.firstIndex(of: cur) else {
            focusedPaneID = ids[0]
            return focusedPaneID
        }
        focusedPaneID = ids[(idx - 1 + ids.count) % ids.count]
        return focusedPaneID
    }

    public static func clampRatio(_ ratio: Double) -> Double {
        min(max(ratio, minRatio), maxRatio)
    }

    // MARK: - Private Tree Helpers

    private static func collectRects(
        node: SplitNode,
        x: Double,
        y: Double,
        w: Double,
        h: Double,
        out: inout [PaneRect]
    ) {
        switch node {
        case .leaf(let id):
            out.append(PaneRect(paneID: id, x: x, y: y, width: w, height: h))
        case .split(_, let dir, let ratio, let before, let after):
            let r = clampRatio(ratio)
            switch dir {
            case .horizontal:
                let bw = w * r
                collectRects(node: before, x: x, y: y, w: bw, h: h, out: &out)
                collectRects(node: after, x: x + bw, y: y, w: w - bw, h: h, out: &out)
            case .vertical:
                let bh = h * r
                collectRects(node: before, x: x, y: y, w: w, h: bh, out: &out)
                collectRects(node: after, x: x, y: y + bh, w: w, h: h - bh, out: &out)
            }
        }
    }

    private static func collectDividers(
        node: SplitNode,
        x: Double,
        y: Double,
        w: Double,
        h: Double,
        thickness: Double,
        out: inout [DividerRect]
    ) {
        guard case .split(let id, let dir, let ratio, let before, let after) = node else { return }
        let r = clampRatio(ratio)
        switch dir {
        case .horizontal:
            let bw = w * r
            out.append(DividerRect(
                splitID: id,
                direction: dir,
                beforeID: before.lastPaneID,
                afterID: after.firstPaneID,
                ratio: r,
                x: x + bw - thickness * 0.5,
                y: y,
                width: thickness,
                height: h
            ))
            collectDividers(node: before, x: x, y: y, w: bw, h: h, thickness: thickness, out: &out)
            collectDividers(node: after, x: x + bw, y: y, w: w - bw, h: h, thickness: thickness, out: &out)
        case .vertical:
            let bh = h * r
            out.append(DividerRect(
                splitID: id,
                direction: dir,
                beforeID: before.lastPaneID,
                afterID: after.firstPaneID,
                ratio: r,
                x: x,
                y: y + bh - thickness * 0.5,
                width: w,
                height: thickness
            ))
            collectDividers(node: before, x: x, y: y, w: w, h: bh, thickness: thickness, out: &out)
            collectDividers(node: after, x: x, y: y + bh, w: w, h: h - bh, thickness: thickness, out: &out)
        }
    }

    private static func insertSplit(
        in node: SplitNode,
        anchorID: String,
        newLeaf: SplitNode,
        splitID: String,
        direction: SplitDirection,
        side: SplitSide,
        ratio: Double
    ) -> SplitNode {
        switch node {
        case .leaf(let id):
            guard id == anchorID else { return node }
            let before = side == .before ? newLeaf : node
            let after = side == .before ? node : newLeaf
            return .split(id: splitID, direction: direction, ratio: ratio, before: before, after: after)
        case .split(let id, let dir, let r, let before, let after):
            return .split(
                id: id,
                direction: dir,
                ratio: r,
                before: insertSplit(in: before, anchorID: anchorID, newLeaf: newLeaf, splitID: splitID, direction: direction, side: side, ratio: ratio),
                after: insertSplit(in: after, anchorID: anchorID, newLeaf: newLeaf, splitID: splitID, direction: direction, side: side, ratio: ratio)
            )
        }
    }

    private static func removeLeaf(in node: SplitNode, paneID: String) -> SplitNode? {
        switch node {
        case .leaf(let id):
            return id == paneID ? nil : node
        case .split(let id, let dir, let r, let before, let after):
            let newBefore = removeLeaf(in: before, paneID: paneID)
            let newAfter = removeLeaf(in: after, paneID: paneID)
            switch (newBefore, newAfter) {
            case (nil, nil): return nil
            case (let b?, nil): return b
            case (nil, let a?): return a
            case (let b?, let a?): return .split(id: id, direction: dir, ratio: r, before: b, after: a)
            }
        }
    }

    private static func updateRatio(in node: SplitNode, splitID: String, ratio: Double) -> SplitNode {
        switch node {
        case .leaf:
            return node
        case .split(let id, let dir, let r, let before, let after):
            let nextRatio = (id == splitID) ? ratio : r
            return .split(
                id: id,
                direction: dir,
                ratio: nextRatio,
                before: updateRatio(in: before, splitID: splitID, ratio: ratio),
                after: updateRatio(in: after, splitID: splitID, ratio: ratio)
            )
        }
    }

    private static func lookupRatio(in node: SplitNode, splitID: String) -> Double? {
        switch node {
        case .leaf:
            return nil
        case .split(let id, _, let r, let before, let after):
            if id == splitID { return r }
            return lookupRatio(in: before, splitID: splitID) ?? lookupRatio(in: after, splitID: splitID)
        }
    }
}
