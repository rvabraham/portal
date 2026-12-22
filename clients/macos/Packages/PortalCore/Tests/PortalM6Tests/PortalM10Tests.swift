import ClientCore
import Foundation
import SplitEngine
import Sync
import XCTest

final class PortalM10Tests: XCTestCase {
    func testShellQuotePathMatchesRexOutput() {
        XCTAssertEqual(BlockDrop.shellQuotePath("./dunes.jpg"), "./dunes.jpg")
        XCTAssertEqual(BlockDrop.shellQuotePath("/Users/alice/demo/files/a.png"), "/Users/alice/demo/files/a.png")
        XCTAssertEqual(BlockDrop.shellQuotePath("/tmp/my photo.jpg"), "'/tmp/my photo.jpg'")
        XCTAssertEqual(BlockDrop.shellQuotePath("it's.txt"), "'it'\\''s.txt'")
        XCTAssertEqual(BlockDrop.shellQuotePath(""), "''")
    }

    func testComputeDropZonePositions() {
        XCTAssertEqual(BlockDrop.computeDropZone(normalizedX: 0.1, normalizedY: 0.5), .left)
        XCTAssertEqual(BlockDrop.computeDropZone(normalizedX: 0.9, normalizedY: 0.5), .right)
        XCTAssertEqual(BlockDrop.computeDropZone(normalizedX: 0.5, normalizedY: 0.1), .top)
        XCTAssertEqual(BlockDrop.computeDropZone(normalizedX: 0.5, normalizedY: 0.9), .bottom)
        XCTAssertEqual(BlockDrop.computeDropZone(normalizedX: 0.5, normalizedY: 0.5), .center)
    }

    func testDragAndPanePayloadsRoundTripJSON() throws {
        let drag = PortalDragPayload(
            sourceHostID: "studio",
            sourceSessionID: "sess-1",
            sourceBlockID: "blk-fs",
            cell: DropCell(x: 4, y: 7),
            items: [
                DragDropItem(kind: "file", name: "dunes.jpg", mime: "image/jpeg", size: 65_120, path: "/demo/dunes.jpg", data: nil, ref: "drag:1"),
            ]
        )
        let encodedDrag = try JSONEncoder().encode(drag)
        let decodedDrag = try JSONDecoder().decode(PortalDragPayload.self, from: encodedDrag)
        XCTAssertEqual(decodedDrag, drag)

        let paneDrag = PortalPaneDragPayload(sessionID: "sess-1", windowID: "win-1", paneID: "blk-viewer", title: "julia-ember.jpg")
        let encodedPane = try JSONEncoder().encode(paneDrag)
        let decodedPane = try JSONDecoder().decode(PortalPaneDragPayload.self, from: encodedPane)
        XCTAssertEqual(decodedPane, paneDrag)
    }

    @MainActor
    func testWindowDisplayTitleTracksFocusedBlockAndFallsBackToLabel() {
        let blkA = BlockState(from: ViewBlock(block_id: "a", label: "nu ~/demo", creator_name: PortalProtocol.creatorTerminal, flavor: PortalProtocol.flavorTerminalShell))
        let blkB = BlockState(from: ViewBlock(block_id: "b", label: "julia-ember.jpg", creator_name: PortalProtocol.creatorViewer, flavor: PortalProtocol.flavorViewerFile))
        var tree = SplitTreeState(root: .leaf(paneID: "a"), focusedPaneID: "a")
        tree.split(anchorID: "a", newPaneID: "b", splitID: "s1", direction: .horizontal, side: .after)
        tree.focusedPaneID = "a"

        var win = WindowState(id: "w1", label: "Workspace", splitTree: tree, blocks: ["a": blkA, "b": blkB])
        XCTAssertEqual(win.displayTitle, "nu ~/demo")

        win.splitTree.focusedPaneID = "b"
        XCTAssertEqual(win.displayTitle, "julia-ember.jpg")

        win.blocks["b"]?.title = "   "
        XCTAssertEqual(win.displayTitle, "Workspace")
    }

    @MainActor
    func testPortalStoreMovePaneRearrangesAndSwaps() {
        let store = PortalStore()
        var tree = SplitTreeState(root: .leaf(paneID: "p1"), focusedPaneID: "p1")
        tree.split(anchorID: "p1", newPaneID: "p2", splitID: "s1", direction: .horizontal, side: .after)
        let blocks: [String: BlockState] = [
            "p1": BlockState(from: ViewBlock(block_id: "p1", label: "one", creator_name: PortalProtocol.creatorTerminal, flavor: PortalProtocol.flavorTerminalShell)),
            "p2": BlockState(from: ViewBlock(block_id: "p2", label: "two", creator_name: PortalProtocol.creatorTerminal, flavor: PortalProtocol.flavorTerminalShell)),
        ]
        store.sessions["s"] = SessionState(
            id: "s",
            hostID: "local",
            label: "demo",
            activeWindowID: "w",
            windows: [WindowState(id: "w", label: "tab", splitTree: tree, blocks: blocks)]
        )
        store.activeSessionID = "s"

        // Center swap
        XCTAssertTrue(store.movePane(sourceID: "p1", targetID: "p2", position: .center))
        XCTAssertEqual(store.activeWindow?.splitTree.root?.paneIDs, ["p2", "p1"])
        XCTAssertEqual(store.activeWindow?.splitTree.focusedPaneID, "p1")

        // Move p1 to top of p2 (vertical split, p1 before p2)
        XCTAssertTrue(store.movePane(sourceID: "p1", targetID: "p2", position: .top))
        XCTAssertEqual(store.activeWindow?.splitTree.root?.paneIDs, ["p1", "p2"])
        if case .split(_, let dir, _, let before, let after) = store.activeWindow?.splitTree.root {
            XCTAssertEqual(dir, .vertical)
            XCTAssertEqual(before.paneIDs, ["p1"])
            XCTAssertEqual(after.paneIDs, ["p2"])
        } else {
            XCTFail("Expected vertical split root after moving p1 to top of p2")
        }

        // Self-move returns false
        XCTAssertFalse(store.movePane(sourceID: "p1", targetID: "p1", position: .left))
    }

    @MainActor
    func testTransferFilteringAndCancellationState() {
        let store = PortalStore()
        var upload = FileUploadState(
            id: "xfer-1",
            fileName: "dunes.jpg",
            totalBytes: 65_120,
            direction: .crossHost,
            sourceBlockID: "blk-fs",
            targetBlockID: "blk-term",
            phase: .uploading(bytesSent: 32_560, totalBytes: 65_120)
        )
        store.activeUploads = [upload]

        XCTAssertTrue(store.hasActiveTransfers(forPaneID: "blk-fs"))
        XCTAssertTrue(store.hasActiveTransfers(forPaneID: "blk-term"))
        XCTAssertFalse(store.hasActiveTransfers(forPaneID: "blk-other"))
        XCTAssertEqual(store.activeTransferCount, 1)
        XCTAssertEqual(store.activeUploads[0].progress, 0.5, accuracy: 0.001)

        upload.phase = .cancelled
        store.activeUploads[0] = upload
        XCTAssertFalse(store.hasActiveTransfers(forPaneID: "blk-term"))
        XCTAssertEqual(store.activeTransferCount, 0)
        XCTAssertEqual(store.activeUploads[0].progress, 0.0)
    }
}
