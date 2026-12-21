import Keymap
import XCTest

final class KeymapTests: XCTestCase {
    func testDefaultKeymapHasAll133Bindings() {
        XCTAssertEqual(DefaultKeymap.entries.count, 133)
        let uniqueIDs = Set(DefaultKeymap.entries.map(\.id))
        XCTAssertEqual(uniqueIDs.count, 133)
    }

    func testCanonicalChordFormatting() {
        let parsed = KeyChord.parse("ctrl+alt+shift+cmd+t")
        XCTAssertEqual(parsed?.description, "cmd+shift+alt+ctrl+t")
    }

    func testCmdWContextualFallback() {
        let chord = try! XCTUnwrap(KeyChord.parse("cmd+w"))
        XCTAssertEqual(
            DefaultKeymap.resolve(chord, context: KeymapContext(hasPane: true))?.action,
            "pane.close"
        )
        XCTAssertEqual(
            DefaultKeymap.resolve(chord, context: KeymapContext(hasPane: false))?.action,
            "client.close"
        )
    }

    func testShiftCmdGFindScopeResolution() {
        let chord = try! XCTUnwrap(KeyChord.parse("shift+cmd+g"))
        XCTAssertEqual(
            DefaultKeymap.resolve(chord, context: KeymapContext(findOpen: true))?.action,
            "client.find.previous"
        )
        XCTAssertEqual(
            DefaultKeymap.resolve(chord, context: KeymapContext(findOpen: false))?.action,
            "pane.go_to_directory"
        )
    }

    func testShiftCmdArrowsDoNotCollideWithCopyMode() {
        for dir in ["left", "right", "up", "down"] {
            let chord = try! XCTUnwrap(KeyChord.parse("shift+cmd+\(dir)"))
            XCTAssertEqual(
                DefaultKeymap.resolve(chord, context: KeymapContext(copyMode: false))?.action,
                "pane.split.\(dir)"
            )
            XCTAssertEqual(
                DefaultKeymap.resolve(chord, context: KeymapContext(copyMode: true))?.action,
                "pane.copy_mode.select_\(dir)"
            )
        }
    }
}
