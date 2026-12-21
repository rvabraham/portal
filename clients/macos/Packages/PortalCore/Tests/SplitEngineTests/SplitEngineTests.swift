import SplitEngine
import XCTest

final class SplitEngineTests: XCTestCase {
    func testSplitLayoutResizeFocusAndZoom() {
        var tree = SplitTreeState(root: .leaf(paneID: "p1"))
        tree.split(anchorID: "p1", newPaneID: "p2", splitID: "s1", direction: .horizontal, side: .after, ratio: 0.5)
        XCTAssertEqual(tree.focusedPaneID, "p2")

        let rects = tree.layoutRects(width: 1000, height: 600)
        XCTAssertEqual(rects.count, 2)
        XCTAssertEqual(rects[0].paneID, "p1")
        XCTAssertEqual(rects[0].width, 500, accuracy: 0.01)
        XCTAssertEqual(rects[1].paneID, "p2")
        XCTAssertEqual(rects[1].x, 500, accuracy: 0.01)

        // Split right pane vertically.
        tree.split(anchorID: "p2", newPaneID: "p3", splitID: "s2", direction: .vertical, side: .after, ratio: 0.4)
        XCTAssertEqual(tree.root?.paneIDs, ["p1", "p2", "p3"])

        // Divider drag clamps safely into [0.1, 0.9].
        tree.dragDivider(splitID: "s1", deltaPoints: 900, containerSize: 1000)
        XCTAssertEqual(tree.findRatio(splitID: "s1") ?? 0, SplitTreeState.maxRatio, accuracy: 0.001)
        tree.dragDivider(splitID: "s1", deltaPoints: -2000, containerSize: 1000)
        XCTAssertEqual(tree.findRatio(splitID: "s1") ?? 0, SplitTreeState.minRatio, accuracy: 0.001)
        tree.setRatio(splitID: "s1", ratio: 0.5)

        // Geometric focus navigation.
        tree.focusedPaneID = "p1"
        XCTAssertNotEqual(tree.focus(.right, width: 1000, height: 600), "p1")
        XCTAssertEqual(tree.focus(.left, width: 1000, height: 600), "p1")

        // Zoom collapses layout to focused pane only.
        tree.toggleZoom(paneID: "p3")
        let zoomedRects = tree.layoutRects(width: 1000, height: 600)
        XCTAssertEqual(zoomedRects.count, 1)
        XCTAssertEqual(zoomedRects[0].paneID, "p3")
        XCTAssertEqual(zoomedRects[0].width, 1000, accuracy: 0.01)
        XCTAssertTrue(tree.dividers(width: 1000, height: 600).isEmpty)

        tree.toggleZoom(paneID: "p3")
        XCTAssertNil(tree.zoomedPaneID)
        XCTAssertEqual(tree.dividers(width: 1000, height: 600).count, 2)

        // Removing a pane collapses its parent split cleanly.
        tree.remove(paneID: "p2")
        XCTAssertEqual(tree.root?.paneIDs, ["p1", "p3"])
    }
}
