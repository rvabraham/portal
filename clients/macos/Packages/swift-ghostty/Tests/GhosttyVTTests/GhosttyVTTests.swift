import XCTest
@testable import GhosttyVT

final class GhosttyVTTests: XCTestCase {
    func testVersionAndABIParity() throws {
        XCTAssertEqual(GhosttyABI.version(), "1.1.0")
        let manifest = try GhosttyABI.manifest()
        XCTAssertEqual(manifest.library_version, "1.1.0")
        XCTAssertEqual(manifest.types.count, 217)

        // When CI supplies the compiled Go portal server's ABI JSON, verify exact parity.
        let envPath = ProcessInfo.processInfo.environment["PORTAL_SERVER_ABI_JSON"]
        var peerJSON: String?
        if let envPath, !envPath.isEmpty {
            peerJSON = try String(contentsOfFile: envPath, encoding: .utf8)
        }
        try GhosttyABI.verifyParity(against: peerJSON)
    }

    func testSnapshotRoundTrip() throws {
        let term = try Terminal(cols: 80, rows: 24)
        term.write("\u{1B}]2;Portal Test\u{07}")
        term.write("\u{1B}[1;32mhello\u{1B}[0m \u{1B}[38;2;100;180;255mportal\u{1B}[0m\r\n")
        term.write("line 2 with unicode: 日本語 🚀")

        let snap = try term.encodeSnapshot()
        XCTAssertTrue(Terminal.isValidSnapshotHeader(snap))

        let restored = try Terminal.decodeSnapshot(snap)
        XCTAssertEqual(restored.cols, 80)
        XCTAssertEqual(restored.rows, 24)
        XCTAssertEqual(restored.title, "Portal Test")

        let text = try restored.plainText()
        XCTAssertTrue(text.contains("hello portal"))
        XCTAssertTrue(text.contains("日本語"))
    }

    func testRenderStateExtraction() throws {
        let term = try Terminal(cols: 40, rows: 10)
        term.write("\u{1B}[31mRED\u{1B}[0m \u{1B}[1;4mBOLD\u{1B}[0m")

        let rs = try RenderState()
        let frame = try rs.captureFrame(from: term)
        XCTAssertEqual(frame.cols, 40)
        XCTAssertEqual(frame.rows, 10)
        XCTAssertFalse(frame.rowData.isEmpty)
        let firstRow = frame.rowData[0]
        XCTAssertEqual(firstRow.cells[0].text, "R")
        XCTAssertEqual(firstRow.cells[4].text, "B")
        XCTAssertTrue(firstRow.cells[4].flags.contains(.bold))
        XCTAssertEqual(firstRow.cells[4].flags.underlineStyle, .single)
    }

    func testSearchFindMatches() throws {
        let term = try Terminal(cols: 60, rows: 10)
        term.write("alpha beta alpha gamma alpha\r\n")
        let search = try TerminalSearch(terminal: term, needle: "alpha")
        try search.run()
        XCTAssertEqual(search.totalMatches, 3)
    }

    func testKeyEncoderArrowAndCtrlC() throws {
        let enc = try KeyEncoder()
        let term = try Terminal(cols: 80, rows: 24)
        enc.sync(from: term)
        let encoded = try enc.encode(key: .init(rawValue: 78), text: nil) // GHOSTTY_KEY_ARROW_UP
        XCTAssertFalse(encoded.isEmpty)
    }
}
