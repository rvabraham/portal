import XCTest
import Metal
import CoreGraphics
import CoreText
@testable import GhosttyVT
@testable import GhosttyRender

final class ThemeAndM6RenderTests: XCTestCase {
    private func outputDir() -> URL {
        if let env = ProcessInfo.processInfo.environment["PORTAL_RENDER_OUTPUT_DIR"], !env.isEmpty {
            return URL(fileURLWithPath: env, isDirectory: true)
        }
        return URL(fileURLWithPath: NSTemporaryDirectory(), isDirectory: true)
            .appendingPathComponent("portal-render-golden", isDirectory: true)
    }

    func testAll41ThemesMatchOracle8KeySchema() throws {
        let lib = try ThemeLibrary.loadBundled()
        XCTAssertEqual(lib.builtInThemes.count, 41, "Expected exactly 41 Portal-original themes")
        XCTAssertEqual(lib.themes(appearance: "dark").count, 27)
        XCTAssertEqual(lib.themes(appearance: "light").count, 14)

        let ids = Set(lib.builtInThemes.map(\.id))
        XCTAssertEqual(ids.count, 41, "Theme IDs must be unique")

        // Verify exact 8-key JSON schema via raw dictionary check
        let url = try XCTUnwrap(Bundle.module.url(forResource: "themes", withExtension: "json"))
        let data = try Data(contentsOf: url)
        let raw = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [[String: Any]])
        let expectedKeys: Set<String> = ["id", "name", "appearance", "source", "palette", "semantic", "cssVariables", "displayP3Variables"]
        for entry in raw {
            XCTAssertEqual(Set(entry.keys), expectedKeys)
        }

        for doc in lib.builtInThemes {
            XCTAssertEqual(doc.source.ansi.count, 16)
            XCTAssertEqual(doc.source.displayP3.ansi.count, 16)
            XCTAssertEqual(doc.palette.count, 256)
            XCTAssertEqual(doc.semantic.count, 73)
            XCTAssertEqual(doc.cssVariables.count, 73)
            XCTAssertEqual(doc.displayP3Variables.count, 73)
            let rt = doc.toPortalTheme()
            XCTAssertEqual(rt.ansi.count, 16)
        }
        XCTAssertEqual(lib.fuzzyMatch("obsidian").first?.id, "portal-obsidian")
    }

    func testGhosttyAndITermThemeImporters() throws {
        let ghosttySample = """
        # Sample Ghostty theme
        background = #10141d
        foreground = #dce4f2
        cursor-color = #58d1ff
        cursor-text = #10141d
        selection-background = #253b59
        selection-foreground = #ffffff
        palette = 0=#181c26
        palette = 1=#ff6b7a
        palette = 2=#6ce3a0
        palette = 4=#66b3ff
        """
        let gDoc = try ThemeImporter.importGhostty(text: ghosttySample, name: "Harbor Dusk")
        XCTAssertEqual(gDoc.appearance, "dark")
        XCTAssertEqual(gDoc.source.background, "#10141d")
        XCTAssertEqual(gDoc.source.ansi[1], "#ff6b7a")
        XCTAssertEqual(gDoc.palette.count, 256)
        XCTAssertEqual(gDoc.semantic.count, 73)

        let itermSample = """
        <?xml version="1.0" encoding="UTF-8"?>
        <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
        <plist version="1.0"><dict>
            <key>Background Color</key><dict>
                <key>Red Component</key><real>0.96</real>
                <key>Green Component</key><real>0.95</real>
                <key>Blue Component</key><real>0.92</real>
            </dict>
            <key>Foreground Color</key><dict>
                <key>Red Component</key><real>0.12</real>
                <key>Green Component</key><real>0.14</real>
                <key>Blue Component</key><real>0.18</real>
            </dict>
            <key>Ansi 4 Color</key><dict>
                <key>Red Component</key><real>0.15</real>
                <key>Green Component</key><real>0.40</real>
                <key>Blue Component</key><real>0.85</real>
            </dict>
        </dict></plist>
        """
        let iDoc = try ThemeImporter.importITermColors(data: Data(itermSample.utf8), name: "Warm Linen")
        XCTAssertEqual(iDoc.appearance, "light")
        XCTAssertEqual(iDoc.palette.count, 256)
        XCTAssertEqual(iDoc.semantic.count, 73)
    }

    func testM6VisualReviewRenders() throws {
        guard let device = MTLCreateSystemDefaultDevice() else {
            throw XCTSkip("No Metal device available")
        }
        let lib = try ThemeLibrary.loadBundled()
        let outDir = outputDir()
        let rs = try RenderState()

        // 1. M6 Themes Showcase (2x2 grid: 2 dark, 2 light Portal-original themes)
        let themeIDs = ["portal-obsidian", "nebula-indigo", "portal-daylight", "mint-atelier"]
        let w = 1280, h = 760
        let cellW = (w - 36) / 2
        let cellH = (h - 72) / 2
        let ctx = CGContext(
            data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4,
            space: CGColorSpaceCreateDeviceRGB(),
            bitmapInfo: CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue
        )!
        fillRect(ctx, CGRect(x: 0, y: 0, width: w, height: h), r: 0.04, g: 0.05, b: 0.07)
        drawText(ctx, "PORTAL · 41 ORIGINAL THEMES SHOWCASE (8-KEY DISPLAY P3 SCHEMA)", x: 20, y: CGFloat(h - 32), size: 15, bold: true, r: 0.88, g: 0.91, b: 0.96)

        for (i, tid) in themeIDs.enumerated() {
            let doc = lib.theme(id: tid) ?? lib.builtInThemes[0]
            let theme = doc.toPortalTheme()
            let renderer = try MetalTerminalRenderer(device: device, theme: theme, fontFamily: "Menlo", fontSize: 12.0, scale: 1.0)
            let term = try Terminal(cols: 58, rows: 15)
            term.setDefaultColors(foreground: theme.foreground, background: theme.background, cursor: theme.cursor)
            term.write("\u{1B}[1;34m● \(doc.name)\u{1B}[0m  \u{1B}[2m(\(doc.appearance))\u{1B}[0m\r\n")
            term.write("  id: \(doc.id)\r\n\r\n")
            term.write("  \u{1B}[35mfunc\u{1B}[0m \u{1B}[34mdispatch\u{1B}[0m(_ action: \u{1B}[33mString\u{1B}[0m) -> \u{1B}[32mBool\u{1B}[0m {\r\n")
            term.write("      \u{1B}[31mguard\u{1B}[0m actions.count == 238 \u{1B}[31melse\u{1B}[0m { \u{1B}[35mreturn\u{1B}[0m false }\r\n")
            term.write("      \u{1B}[35mreturn\u{1B}[0m settings.apply(action)\r\n")
            term.write("  }\r\n\r\n  ")
            for c in 0..<8 { term.write("\u{1B}[48;5;\(c)m    \u{1B}[0m") }
            term.write("\r\n  ")
            for c in 8..<16 { term.write("\u{1B}[48;5;\(c)m    \u{1B}[0m") }
            term.write("\r\n\r\n  ❯ portal do client.theme.change name=\(doc.id)")

            let frame = try rs.captureFrame(from: term)
            let paneImg = try renderer.renderOffscreen(
                panes: [PaneSurfaceDescriptor(frame: frame, bounds: CGRect(x: 0, y: 0, width: cellW, height: cellH), paddingX: 16, paddingY: 14, title: "\(doc.name) · \(doc.appearance.capitalized)", isActive: i == 0)],
                width: cellW, height: cellH
            )
            let col = i % 2
            let row = i / 2
            let dx = 12 + col * (cellW + 12)
            let dy = (row == 0) ? (cellH + 24) : 12
            ctx.draw(paneImg, in: CGRect(x: dx, y: dy, width: cellW, height: cellH))
        }
        try MetalTerminalRenderer.writePNG(ctx.makeImage()!, to: outDir.appendingPathComponent("m6-themes-showcase.png"))

        // 2. M6 Workspace with Activity Capsules & Command Palette overlay
        let wsW = 1280, wsH = 760
        let ws = CGContext(
            data: nil, width: wsW, height: wsH, bitsPerComponent: 8, bytesPerRow: wsW * 4,
            space: CGColorSpaceCreateDeviceRGB(),
            bitmapInfo: CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue
        )!
        fillRect(ws, CGRect(x: 0, y: 0, width: wsW, height: wsH), r: 0.043, g: 0.051, b: 0.071)
        // Sidebar
        fillRect(ws, CGRect(x: 0, y: 0, width: 256, height: wsH), r: 0.067, g: 0.082, b: 0.114)
        fillRect(ws, CGRect(x: 256, y: 0, width: 1, height: wsH), r: 0.12, g: 0.15, b: 0.20)
        drawText(ws, "PORTAL", x: 18, y: CGFloat(wsH - 34), size: 12, bold: true, r: 0.62, g: 0.68, b: 0.78)
        drawText(ws, "ACTIVITY", x: 18, y: CGFloat(wsH - 72), size: 10, bold: true, r: 0.50, g: 0.56, b: 0.66)
        // Activity capsules
        drawRoundedRect(ws, CGRect(x: 12, y: wsH - 110, width: 232, height: 28), radius: 14, r: 0.95, g: 0.60, b: 0.15, a: 0.18)
        drawText(ws, "● claude · blocked (permission)", x: 24, y: CGFloat(wsH - 101), size: 11, bold: true, r: 1.0, g: 0.72, b: 0.30)
        drawRoundedRect(ws, CGRect(x: 12, y: wsH - 146, width: 232, height: 28), radius: 14, r: 0.30, g: 0.85, b: 0.55, a: 0.18)
        drawText(ws, "● swift test · done", x: 24, y: CGFloat(wsH - 137), size: 11, bold: false, r: 0.45, g: 0.92, b: 0.65)
        drawRoundedRect(ws, CGRect(x: 12, y: wsH - 182, width: 232, height: 28), radius: 14, r: 0.35, g: 0.62, b: 1.0, a: 0.18)
        drawText(ws, "● xcodebuild · working", x: 24, y: CGFloat(wsH - 173), size: 11, bold: false, r: 0.52, g: 0.76, b: 1.0)
        // Sessions
        drawText(ws, "SESSIONS", x: 18, y: CGFloat(wsH - 224), size: 10, bold: true, r: 0.50, g: 0.56, b: 0.66)
        drawRoundedRect(ws, CGRect(x: 10, y: wsH - 262, width: 236, height: 30), radius: 6, r: 0.36, g: 0.61, b: 1.0, a: 0.20)
        drawText(ws, "portal-macos-m6", x: 22, y: CGFloat(wsH - 252), size: 12, bold: true, r: 0.92, g: 0.95, b: 1.0)
        drawText(ws, "server-interop", x: 22, y: CGFloat(wsH - 284), size: 12, bold: false, r: 0.70, g: 0.75, b: 0.84)
        drawText(ws, "ssh://prod-edge", x: 22, y: CGFloat(wsH - 314), size: 12, bold: false, r: 0.70, g: 0.75, b: 0.84)

        // Top bar
        fillRect(ws, CGRect(x: 257, y: wsH - 42, width: wsW - 257, height: 42), r: 0.06, g: 0.075, b: 0.105)
        drawText(ws, "portal-macos-m6  ·  2 panes  ·  rex.data.terminal.v1", x: 274, y: CGFloat(wsH - 27), size: 12, bold: true, r: 0.88, g: 0.91, b: 0.96)
        drawRoundedRect(ws, CGRect(x: wsW - 250, y: wsH - 34, width: 96, height: 24), radius: 12, r: 0.95, g: 0.60, b: 0.15, a: 0.95)
        drawText(ws, "2 Attention", x: CGFloat(wsW - 237), y: CGFloat(wsH - 26), size: 11, bold: true, r: 0.05, g: 0.05, b: 0.07)

        // Render real Metal terminal content inside workspace
        let wsRenderer = try MetalTerminalRenderer(device: device, theme: .portalObsidian, fontFamily: "Menlo", fontSize: 13.0, scale: 1.0)
        let termL = try Terminal(cols: 58, rows: 30)
        termL.setDefaultColors(foreground: PortalTheme.portalObsidian.foreground, background: PortalTheme.portalObsidian.background, cursor: PortalTheme.portalObsidian.cursor)
        termL.write("\u{1B}[32m✓\u{1B}[0m ActionCatalog: 238 actions loaded\r\n")
        termL.write("\u{1B}[32m✓\u{1B}[0m SettingsCatalog: 150 settings persisted\r\n")
        termL.write("\u{1B}[32m✓\u{1B}[0m ThemeLibrary: 41 Portal-original themes\r\n")
        termL.write("\u{1B}[32m✓\u{1B}[0m PortalDockTile.docktileplugin embedded\r\n")
        termL.write("\u{1B}[32m✓\u{1B}[0m Portal.sdef & App Intents registered\r\n")
        let frameL = try rs.captureFrame(from: termL)
        let paneImgL = try wsRenderer.renderOffscreen(
            panes: [PaneSurfaceDescriptor(frame: frameL, bounds: CGRect(x: 0, y: 0, width: wsW - 280, height: wsH - 66), paddingX: 18, paddingY: 16, title: "zsh · ~/repos/portal (m6-macos-parity)", isActive: true)],
            width: wsW - 280, height: wsH - 66
        )
        ws.draw(paneImgL, in: CGRect(x: 268, y: 12, width: wsW - 280, height: wsH - 66))

        // Command Palette modal overlay
        let modalRect = CGRect(x: 420, y: 190, width: 520, height: 360)
        drawRoundedRect(ws, modalRect, radius: 12, r: 0.08, g: 0.10, b: 0.14, a: 0.96)
        drawText(ws, "Command Palette  (238 actions)", x: modalRect.minX + 20, y: modalRect.maxY - 34, size: 15, bold: true, r: 0.95, g: 0.97, b: 1.0)
        drawRoundedRect(ws, CGRect(x: modalRect.minX + 18, y: modalRect.maxY - 76, width: modalRect.width - 36, height: 32), radius: 6, r: 0.04, g: 0.05, b: 0.08, a: 1.0)
        drawText(ws, "split", x: modalRect.minX + 30, y: modalRect.maxY - 64, size: 13, bold: false, r: 0.88, g: 0.92, b: 1.0)
        let rows = [
            ("Split Pane Right", "pane.split.right", "cmd+d"),
            ("Split Pane Down", "pane.split.down", "shift+cmd+d"),
            ("Split Pane Best Fit", "pane.split.auto", "cmd+enter"),
            ("Balance Splits", "pane.balance", ""),
            ("Autobalance Splits", "client.setting.interface.splits_focus.autobalance", ""),
            ("Forward Port…", "client.host.forward_port", ""),
        ]
        for (i, row) in rows.enumerated() {
            let ry = modalRect.maxY - 114 - CGFloat(i * 38)
            if i == 0 {
                drawRoundedRect(ws, CGRect(x: modalRect.minX + 14, y: ry - 8, width: modalRect.width - 28, height: 32), radius: 6, r: 0.36, g: 0.61, b: 1.0, a: 0.25)
            }
            drawText(ws, row.0, x: modalRect.minX + 26, y: ry + 4, size: 12, bold: i == 0, r: 0.94, g: 0.96, b: 1.0)
            drawText(ws, row.1, x: modalRect.minX + 26, y: ry - 8, size: 9, bold: false, r: 0.56, g: 0.64, b: 0.76)
            if !row.2.isEmpty {
                drawText(ws, row.2, x: modalRect.maxX - 96, y: ry, size: 10, bold: true, r: 0.75, g: 0.83, b: 0.96)
            }
        }
        try MetalTerminalRenderer.writePNG(ws.makeImage()!, to: outDir.appendingPathComponent("m6-workspace-palette-capsules.png"))

        // 3. M6 Copy Mode & Find Bar
        let cmW = 1040, cmH = 440
        let cm = CGContext(
            data: nil, width: cmW, height: cmH, bitsPerComponent: 8, bytesPerRow: cmW * 4,
            space: CGColorSpaceCreateDeviceRGB(),
            bitmapInfo: CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue
        )!
        fillRect(cm, CGRect(x: 0, y: 0, width: cmW, height: cmH), r: 0.043, g: 0.051, b: 0.071)
        // Find Bar
        fillRect(cm, CGRect(x: 0, y: cmH - 40, width: cmW, height: 40), r: 0.08, g: 0.10, b: 0.14)
        drawText(cm, "Find: error|PASS     [Aa]  [.*]     2/5     ▲  ▼  ✕", x: 18, y: CGFloat(cmH - 25), size: 12, bold: true, r: 0.90, g: 0.94, b: 1.0)
        // Copy Mode Banner
        fillRect(cm, CGRect(x: 0, y: cmH - 72, width: cmW, height: 32), r: 0.06, g: 0.08, b: 0.12)
        drawRoundedRect(cm, CGRect(x: 16, y: cmH - 67, width: 102, height: 22), radius: 4, r: 0.98, g: 0.82, b: 0.25, a: 1.0)
        drawText(cm, "COPY [LINE]", x: 26, y: CGFloat(cmH - 60), size: 11, bold: true, r: 0.06, g: 0.07, b: 0.09)
        drawText(cm, "hjkl move · v/V/^v select · y yank · / search · q exit", x: 132, y: CGFloat(cmH - 60), size: 11, bold: false, r: 0.65, g: 0.72, b: 0.82)

        let cmTerm = try Terminal(cols: 96, rows: 14)
        cmTerm.setDefaultColors(foreground: PortalTheme.portalObsidian.foreground, background: PortalTheme.portalObsidian.background, cursor: PortalTheme.portalObsidian.cursor)
        cmTerm.write("Test Suite 'PortalM6Tests' started.\r\n")
        cmTerm.write("  testCatalogCountsMatchOracle         \u{1B}[32mPASS\u{1B}[0m  (238 actions / 150 settings / 30 block)\r\n")
        cmTerm.write("\u{1B}[48;2;44;76;124m  testCopyModeSelectionAndSearch       \u{1B}[32mPASS\u{1B}[0m  (char/line/block + swap + yank)         \u{1B}[0m\r\n")
        cmTerm.write("\u{1B}[48;2;44;76;124m  testFindBarRegexAndWrap              \u{1B}[32mPASS\u{1B}[0m  (2/5 highlighted, case-insensitive)     \u{1B}[0m\r\n")
        cmTerm.write("  testPortalMigrateReservedBlacklist   \u{1B}[32mPASS\u{1B}[0m  (cmd+q/h/m/tab/space/shift+3..5 blocked)\r\n")
        cmTerm.write("  testBytesV1EmptyMarkerUpload         \u{1B}[32mPASS\u{1B}[0m  (empty frame required for completion)\r\n")
        cmTerm.write("  testAudioPCMFramingAndMetering       \u{1B}[32mPASS\u{1B}[0m  (16k/24k/48k stereo RMS)\r\n")
        cmTerm.write("  testURLSchemeRouter                  \u{1B}[32mPASS\u{1B}[0m  (portal://connect/session/pair/action)\r\n")
        cmTerm.write("\r\nExecuted 14 tests, with 0 failures.")
        let cmFrame = try rs.captureFrame(from: cmTerm)
        let cmImg = try wsRenderer.renderOffscreen(
            panes: [PaneSurfaceDescriptor(frame: cmFrame, bounds: CGRect(x: 0, y: 0, width: cmW - 24, height: cmH - 88), paddingX: 18, paddingY: 16, title: "Copy Mode & Find Bar · Scrollback", isActive: true)],
            width: cmW - 24, height: cmH - 88
        )
        cm.draw(cmImg, in: CGRect(x: 12, y: 12, width: cmW - 24, height: cmH - 88))
        try MetalTerminalRenderer.writePNG(cm.makeImage()!, to: outDir.appendingPathComponent("m6-copy-mode-find-bar.png"))
    }

    private func fillRect(_ ctx: CGContext, _ rect: CGRect, r: CGFloat, g: CGFloat, b: CGFloat, a: CGFloat = 1.0) {
        ctx.setFillColor(red: r, green: g, blue: b, alpha: a)
        ctx.fill(rect)
    }

    private func drawRoundedRect(_ ctx: CGContext, _ rect: CGRect, radius: CGFloat, r: CGFloat, g: CGFloat, b: CGFloat, a: CGFloat) {
        let path = CGPath(roundedRect: rect, cornerWidth: radius, cornerHeight: radius, transform: nil)
        ctx.addPath(path)
        ctx.setFillColor(red: r, green: g, blue: b, alpha: a)
        ctx.fillPath()
    }

    private func drawText(_ ctx: CGContext, _ text: String, x: CGFloat, y: CGFloat, size: CGFloat, bold: Bool, r: CGFloat, g: CGFloat, b: CGFloat) {
        let font = CTFontCreateWithName((bold ? "Menlo-Bold" : "Menlo-Regular") as CFString, size, nil)
        let attrs: [NSAttributedString.Key: Any] = [
            .font: font,
            .foregroundColor: CGColor(red: r, green: g, blue: b, alpha: 1.0),
        ]
        let line = CTLineCreateWithAttributedString(NSAttributedString(string: text, attributes: attrs))
        ctx.textPosition = CGPoint(x: x, y: y)
        CTLineDraw(line, ctx)
    }
}
