import XCTest
import Metal
import CoreGraphics
import ImageIO
import UniformTypeIdentifiers
@testable import GhosttyVT
@testable import GhosttyRender

final class GhosttyRenderTests: XCTestCase {
    private func outputDir() -> URL {
        if let env = ProcessInfo.processInfo.environment["PORTAL_RENDER_OUTPUT_DIR"], !env.isEmpty {
            return URL(fileURLWithPath: env, isDirectory: true)
        }
        return URL(fileURLWithPath: NSTemporaryDirectory(), isDirectory: true)
            .appendingPathComponent("portal-render-golden", isDirectory: true)
    }

    private func pixelStats(_ image: CGImage) -> (distinct: Int, meanLuma: Double, hasBright: Bool) {
        let w = image.width
        let h = image.height
        var buf = [UInt8](repeating: 0, count: w * h * 4)
        let space = CGColorSpaceCreateDeviceRGB()
        let info = CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue
        let ctx = CGContext(data: &buf, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4, space: space, bitmapInfo: info)!
        ctx.draw(image, in: CGRect(x: 0, y: 0, width: w, height: h))

        var colors = Set<UInt32>()
        var sum = 0.0
        var hasBright = false
        let step = max(1, (w * h) / 25000)
        var count = 0
        var i = 0
        while i < w * h {
            let off = i * 4
            let b = buf[off], g = buf[off + 1], r = buf[off + 2]
            let packed = (UInt32(r) << 16) | (UInt32(g) << 8) | UInt32(b)
            colors.insert(packed)
            let luma = 0.2126 * Double(r) + 0.7152 * Double(g) + 0.0722 * Double(b)
            sum += luma
            if luma > 120 { hasBright = true }
            count += 1
            i += step
        }
        return (colors.count, sum / max(1, Double(count)), hasBright)
    }

    func testOffscreenGoldenFixtures() throws {
        guard let device = MTLCreateSystemDefaultDevice() else {
            throw XCTSkip("No Metal device available")
        }
        let renderer = try MetalTerminalRenderer(device: device, theme: .portalObsidian, fontFamily: "Menlo", fontSize: 13.0, scale: 2.0)
        let rs = try RenderState()
        let outDir = outputDir()

        // Fixture 1: ANSI 16 colors, styles, truecolor gradient, and cursor comet trail effect.
        do {
            let term = try Terminal(cols: 76, rows: 22)
            term.setDefaultColors(foreground: PortalTheme.portalObsidian.foreground, background: PortalTheme.portalObsidian.background, cursor: PortalTheme.portalObsidian.cursor)
            term.write("\u{1B}[1;36m  PORTAL MACOS METAL RENDERER\u{1B}[0m  \u{1B}[2mlibghostty-vt 1.1.0 · CoreText · SwiftNIO\u{1B}[0m\r\n\r\n")
            term.write("  \u{1B}[1mStyles:\u{1B}[0m \u{1B}[1mBold\u{1B}[0m  \u{1B}[3mItalic\u{1B}[0m  \u{1B}[4mUnderline\u{1B}[0m  \u{1B}[4:3;38;2;255;107;122mUndercurl\u{1B}[0m  \u{1B}[9mStrike\u{1B}[0m  \u{1B}[7mInverse\u{1B}[0m\r\n\r\n")
            term.write("  \u{1B}[1mANSI 16:\u{1B}[0m  ")
            for c in 0..<8 { term.write("\u{1B}[48;5;\(c)m   \u{1B}[0m") }
            term.write("\r\n            ")
            for c in 8..<16 { term.write("\u{1B}[48;5;\(c)m   \u{1B}[0m") }
            term.write("\r\n\r\n  \u{1B}[1mTruecolor Gradient:\u{1B}[0m\r\n  ")
            for x in 0..<64 {
                let r = Int(40 + (Double(x) / 63.0) * 215)
                let g = Int(190 - (Double(x) / 63.0) * 110)
                let b = Int(255 - (Double(x) / 63.0) * 70)
                term.write("\u{1B}[48;2;\(r);\(g);\(b)m \u{1B}[0m")
            }
            term.write("\r\n\r\n  \u{1B}[1mUnicode / CJK / Emoji:\u{1B}[0m\r\n")
            term.write("  日本語テキスト · 한국어 · Ελληνικά · → ⇒ ≠ λ\r\n")
            term.write("  🚀 Portal  ⚡ Metal  🦀 Rust  🐹 Go  🎯 120Hz\r\n\r\n")
            term.write("  \u{1B}[38;2;108;227;160m╭────────────────────────────────────────────────────────╮\u{1B}[0m\r\n")
            // 56 inner columns: 2 + 14 + 2 + 17 + 4 + 13 + 4 = 56
            term.write("  \u{1B}[38;2;108;227;160m│\u{1B}[0m  ~/repos/portal  \u{1B}[38;2;102;179;255m(m6-macos-parity)\u{1B}[0m  > \u{1B}[1;37mportal attach\u{1B}[0m    \u{1B}[38;2;108;227;160m│\u{1B}[0m\r\n")
            term.write("  \u{1B}[38;2;108;227;160m╰────────────────────────────────────────────────────────╯\u{1B}[0m\r\n\r\n")
            term.write("  \u{1B}[38;2;156;168;190mCursor trail effect (comet shader) ↓\u{1B}[0m\r\n")
            term.write("  ❯ echo \"hello from Portal Metal\"")

            let frame = try rs.captureFrame(from: term)
            let cw = CGFloat(renderer.shaper.cellWidth)
            let ch = CGFloat(renderer.shaper.cellHeight)
            let startRect = CGRect(x: 24 + 4 * cw, y: 20 + CGFloat(frame.cursor.y) * ch, width: cw, height: ch)
            let endRect = CGRect(x: 24 + CGFloat(frame.cursor.x) * cw, y: 20 + CGFloat(frame.cursor.y) * ch, width: cw, height: ch)
            let fx = CursorEffectState(startRect: startRect, endRect: endRect, progress: 0.25, intensity: 1.0, glowRadius: 18.0, style: .comet)

            let w = Int(ceil(CGFloat(frame.cols) * cw + 48))
            let h = Int(ceil(CGFloat(frame.rows) * ch + 40))
            let img = try renderer.renderOffscreen(
                panes: [PaneSurfaceDescriptor(frame: frame, bounds: CGRect(x: 0, y: 0, width: w, height: h), paddingX: 24, paddingY: 20, cursorEffect: fx)],
                width: w,
                height: h
            )
            try MetalTerminalRenderer.writePNG(img, to: outDir.appendingPathComponent("metal-ansi-unicode-cursor-trail.png"))
            let stats = pixelStats(img)
            XCTAssertGreaterThan(stats.distinct, 80, "Expected rich color diversity in ANSI/gradient/cursor fixture")
            XCTAssertTrue(stats.hasBright, "Expected visible foreground text/gradient pixels")
        }

        // Fixture 2: Split-pane layout with pane headers, active border highlight, and independent content.
        do {
            let leftTerm = try Terminal(cols: 42, rows: 20)
            leftTerm.setDefaultColors(foreground: PortalTheme.portalObsidian.foreground, background: PortalTheme.portalObsidian.background, cursor: PortalTheme.portalObsidian.cursor)
            leftTerm.write("\u{1B}[38;2;108;227;160m● portal server running\u{1B}[0m\r\n")
            leftTerm.write("  socket: ~/.local/state/portal/s.sock\r\n")
            leftTerm.write("  proto:  rex.control.v1 (rev 57)\r\n")
            leftTerm.write("  data:   rex.data.terminal.v1\r\n\r\n")
            leftTerm.write("\u{1B}[1;34m$ swift test --package-path ...\u{1B}[0m\r\n")
            leftTerm.write("  GhosttyVTTests         \u{1B}[32m✓ PASS\u{1B}[0m\r\n")
            leftTerm.write("  KeymapTests (133/133)  \u{1B}[32m✓ PASS\u{1B}[0m\r\n")
            leftTerm.write("  SplitEngineTests       \u{1B}[32m✓ PASS\u{1B}[0m\r\n")
            leftTerm.write("  ClientCoreLiveTests    \u{1B}[32m✓ PASS\u{1B}[0m\r\n")
            leftTerm.write("  MetalGoldenTests       \u{1B}[32m✓ PASS\u{1B}[0m\r\n\r\n")
            leftTerm.write("❯ ")
            let leftFrame = try rs.captureFrame(from: leftTerm)

            let rightTerm = try Terminal(cols: 42, rows: 20)
            rightTerm.setDefaultColors(foreground: PortalTheme.portalObsidian.foreground, background: PortalTheme.portalObsidian.background, cursor: PortalTheme.portalObsidian.cursor)
            rightTerm.write("\u{1B}[1;33m$ git status -sb\u{1B}[0m\r\n")
            rightTerm.write("## m5-macos-core...origin/m1-foundation\r\n")
            rightTerm.write(" A clients/macos/project.yml\r\n")
            rightTerm.write(" A clients/macos/Packages/swift-ghostty\r\n")
            rightTerm.write(" A clients/macos/Packages/PortalCore\r\n")
            rightTerm.write(" A .github/workflows/macos-app.yml\r\n\r\n")
            rightTerm.write("\u{1B}[38;2;156;168;190m─── Zero Go code in Portal.app ───\u{1B}[0m\r\n")
            rightTerm.write("Pure SwiftNIO + libghostty-vt 1.1.0\r\n")
            rightTerm.write("Metal + CoreText + Cursor Effects\r\n")
            let rightFrame = try rs.captureFrame(from: rightTerm)

            let cw = CGFloat(renderer.shaper.cellWidth)
            let ch = CGFloat(renderer.shaper.cellHeight)
            let paneW = ceil(42 * cw + 32)
            let paneH = ceil(20 * ch + ch + 36)
            let gap: CGFloat = 16
            let totalW = Int(paneW * 2 + gap * 3)
            let totalH = Int(paneH + gap * 2)

            let img = try renderer.renderOffscreen(
                panes: [
                    PaneSurfaceDescriptor(
                        frame: leftFrame,
                        bounds: CGRect(x: gap, y: gap, width: paneW, height: paneH),
                        title: "Portal Server · ~/repos/portal",
                        isActive: true
                    ),
                    PaneSurfaceDescriptor(
                        frame: rightFrame,
                        bounds: CGRect(x: gap * 2 + paneW, y: gap, width: paneW, height: paneH),
                        title: "Git Status · m5-macos-core",
                        isActive: false
                    ),
                ],
                width: totalW,
                height: totalH,
                clearColor: VTColorRGB(r: 7, g: 9, b: 14)
            )
            try MetalTerminalRenderer.writePNG(img, to: outDir.appendingPathComponent("metal-split-panes.png"))
            let stats = pixelStats(img)
            XCTAssertGreaterThan(stats.distinct, 40)
            XCTAssertTrue(stats.hasBright)
        }

        // Fixture 3: Cursor styles + IME pre-edit overlay.
        do {
            let term = try Terminal(cols: 58, rows: 12)
            term.setDefaultColors(foreground: PortalTheme.portalObsidian.foreground, background: PortalTheme.portalObsidian.background, cursor: PortalTheme.portalObsidian.cursor)
            term.write("\u{1B}[1;36mIME Pre-edit & Box-Drawing Precision\u{1B}[0m\r\n\r\n")
            term.write("┌──────────────┬──────────────┬──────────────┐\r\n")
            term.write("│ Cell Grid    │ CoreText     │ Metal Atlas  │\r\n")
            term.write("├──────────────┼──────────────┼──────────────┤\r\n")
            term.write("│ R8 Coverage  │ BGRA8 Emoji  │ 120 Hz Ready │\r\n")
            term.write("└──────────────┴──────────────┴──────────────┘\r\n\r\n")
            term.write("❯ ")

            let frame = try rs.captureFrame(from: term)
            let preedit = PreeditPlan(anchorCol: 2, anchorRow: 8, text: "こんにちは", selectedRange: NSRange(location: 0, length: 3))
            let cw = CGFloat(renderer.shaper.cellWidth)
            let ch = CGFloat(renderer.shaper.cellHeight)
            let w = Int(ceil(CGFloat(frame.cols) * cw + 40))
            let h = Int(ceil(CGFloat(frame.rows) * ch + 36))
            let img = try renderer.renderOffscreen(
                panes: [PaneSurfaceDescriptor(frame: frame, bounds: CGRect(x: 0, y: 0, width: w, height: h), paddingX: 20, paddingY: 18, preedit: preedit)],
                width: w,
                height: h
            )
            try MetalTerminalRenderer.writePNG(img, to: outDir.appendingPathComponent("metal-ime-box-drawing.png"))
            let stats = pixelStats(img)
            XCTAssertGreaterThan(stats.distinct, 20)
            XCTAssertTrue(stats.hasBright)
        }
    }

    private func makeQuadrantPNGData(width: Int = 64, height: Int = 48) throws -> Data {
        let space = CGColorSpaceCreateDeviceRGB()
        let info = CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue
        guard let ctx = CGContext(
            data: nil,
            width: width,
            height: height,
            bitsPerComponent: 8,
            bytesPerRow: width * 4,
            space: space,
            bitmapInfo: info
        ) else {
            throw NSError(domain: "KittyTest", code: 1)
        }
        // Quartz origin is bottom-left:
        // Top-left = Red, Top-right = Green, Bottom-left = Blue, Bottom-right = Yellow.
        let hw = CGFloat(width) / 2
        let hh = CGFloat(height) / 2
        ctx.setFillColor(red: 1.0, green: 0.1, blue: 0.1, alpha: 1.0)
        ctx.fill(CGRect(x: 0, y: hh, width: hw, height: hh))
        ctx.setFillColor(red: 0.1, green: 0.95, blue: 0.2, alpha: 1.0)
        ctx.fill(CGRect(x: hw, y: hh, width: hw, height: hh))
        ctx.setFillColor(red: 0.1, green: 0.35, blue: 1.0, alpha: 1.0)
        ctx.fill(CGRect(x: 0, y: 0, width: hw, height: hh))
        ctx.setFillColor(red: 1.0, green: 0.9, blue: 0.1, alpha: 1.0)
        ctx.fill(CGRect(x: hw, y: 0, width: hw, height: hh))

        guard let img = ctx.makeImage() else {
            throw NSError(domain: "KittyTest", code: 2)
        }
        let mutable = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(mutable, UTType.png.identifier as CFString, 1, nil) else {
            throw NSError(domain: "KittyTest", code: 3)
        }
        CGImageDestinationAddImage(dest, img, nil)
        guard CGImageDestinationFinalize(dest) else {
            throw NSError(domain: "KittyTest", code: 4)
        }
        return mutable as Data
    }

    private func samplePixelRGBA(_ image: CGImage, x: Int, y: Int) -> (r: UInt8, g: UInt8, b: UInt8, a: UInt8) {
        let w = image.width
        let h = image.height
        let cx = max(0, min(w - 1, x))
        let cy = max(0, min(h - 1, y))
        var buf = [UInt8](repeating: 0, count: w * h * 4)
        let space = CGColorSpaceCreateDeviceRGB()
        let info = CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue
        let ctx = CGContext(data: &buf, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4, space: space, bitmapInfo: info)!
        ctx.draw(image, in: CGRect(x: 0, y: 0, width: w, height: h))
        let off = (cy * w + cx) * 4
        return (buf[off + 2], buf[off + 1], buf[off], buf[off + 3])
    }

    func testKittyGraphicsPNGOffscreenRender() throws {
        guard let device = MTLCreateSystemDefaultDevice() else {
            throw XCTSkip("No Metal device available")
        }
        let renderer = try MetalTerminalRenderer(device: device, theme: .portalObsidian, fontFamily: "Menlo", fontSize: 13.0, scale: 2.0)
        let rs = try RenderState()
        let term = try Terminal(cols: 48, rows: 16)
        term.setDefaultColors(foreground: PortalTheme.portalObsidian.foreground, background: PortalTheme.portalObsidian.background, cursor: PortalTheme.portalObsidian.cursor)

        let pngData = try makeQuadrantPNGData(width: 64, height: 48)
        let b64 = pngData.base64EncodedString()
        let splitIdx = b64.index(b64.startIndex, offsetBy: b64.count / 2)
        let chunk1 = String(b64[..<splitIdx])
        let chunk2 = String(b64[splitIdx...])

        // Header text + cursor positioned at row 3, col 4 (1-based: 4;5) + chunked Kitty f=100 PNG transmit & display.
        var stream = "\u{1B}[1;36mjulia-ember.jpg · Kitty Graphics (f=100 PNG)\u{1B}[0m\r\n"
        stream += "  Native MTLTexture quad · 0 WebKit\r\n"
        stream += "\u{1B}[4;5H"
        stream += "\u{1B}_Ga=T,f=100,t=d,i=42,c=20,r=10,q=2,m=1;\(chunk1)\u{1B}\\"
        stream += "\u{1B}_Gm=0;\(chunk2)\u{1B}\\"

        let parser = KittyGraphicsParser()
        let cw = Int(renderer.shaper.cellWidth)
        let ch = Int(renderer.shaper.cellHeight)
        for seg in parser.parseSegments(Data(stream.utf8)) {
            switch seg {
            case .vtBytes(let bytes):
                term.write(bytes)
            case .kittyCommand(let control, let payload):
                _ = parser.applyCommand(
                    control: control,
                    payload: payload,
                    cursorCol: Int(term.cursorX),
                    cursorRow: Int(term.cursorY),
                    gridCols: Int(term.cols),
                    gridRows: Int(term.rows),
                    cellWidthPx: cw,
                    cellHeightPx: ch
                )
            }
        }

        let snap = parser.snapshot()
        XCTAssertEqual(snap.placements.count, 1, "Expected 1 Kitty placement after chunked f=100 PNG")
        XCTAssertEqual(snap.placements[0].imageID, 42)
        XCTAssertEqual(snap.placements[0].col, 4)
        XCTAssertEqual(snap.placements[0].row, 3)

        let frame = try rs.captureFrame(from: term)
        let padX: Float = 20
        let padY: Float = 16
        let imgW = Int(ceil(Float(frame.cols) * renderer.shaper.cellWidth + padX * 2))
        let imgH = Int(ceil(Float(frame.rows) * renderer.shaper.cellHeight + padY * 2))

        let rendered = try renderer.renderOffscreen(
            panes: [PaneSurfaceDescriptor(
                frame: frame,
                bounds: CGRect(x: 0, y: 0, width: imgW, height: imgH),
                paddingX: padX,
                paddingY: padY,
                kittyGraphics: snap
            )],
            width: imgW,
            height: imgH
        )
        try MetalTerminalRenderer.writePNG(rendered, to: outputDir().appendingPathComponent("metal-kitty-graphics.png"))

        // Sample the center of each quadrant of the placed 20x10-cell image.
        let qx0 = Double(padX) + 4.0 * Double(renderer.shaper.cellWidth)
        let qy0 = Double(padY) + 3.0 * Double(renderer.shaper.cellHeight)
        let qw = 20.0 * Double(renderer.shaper.cellWidth)
        let qh = 10.0 * Double(renderer.shaper.cellHeight)

        let topLeft = samplePixelRGBA(rendered, x: Int(qx0 + qw * 0.25), y: Int(qy0 + qh * 0.25))
        let topRight = samplePixelRGBA(rendered, x: Int(qx0 + qw * 0.75), y: Int(qy0 + qh * 0.25))
        let botLeft = samplePixelRGBA(rendered, x: Int(qx0 + qw * 0.25), y: Int(qy0 + qh * 0.75))
        let botRight = samplePixelRGBA(rendered, x: Int(qx0 + qw * 0.75), y: Int(qy0 + qh * 0.75))

        XCTAssertGreaterThan(topLeft.r, 200, "Top-left should be red, got \(topLeft)")
        XCTAssertLessThan(topLeft.g, 80, "Top-left should be red, got \(topLeft)")
        XCTAssertGreaterThan(topRight.g, 200, "Top-right should be green, got \(topRight)")
        XCTAssertLessThan(topRight.r, 80, "Top-right should be green, got \(topRight)")
        XCTAssertGreaterThan(botLeft.b, 200, "Bottom-left should be blue, got \(botLeft)")
        XCTAssertLessThan(botLeft.r, 80, "Bottom-left should be blue, got \(botLeft)")
        XCTAssertGreaterThan(botRight.r, 200, "Bottom-right should be yellow, got \(botRight)")
        XCTAssertGreaterThan(botRight.g, 200, "Bottom-right should be yellow, got \(botRight)")

        // Exercise a=t (transmit only), a=p (put), f=32 RGBA, and a=d (delete by id & all).
        let rgba: [UInt8] = [0, 255, 255, 255, 255, 0, 255, 255, 255, 255, 0, 255, 0, 0, 255, 255]
        let rgbaB64 = Data(rgba).base64EncodedString()
        let extra = "\u{1B}_Ga=t,f=32,s=2,v=2,i=99,q=2;\(rgbaB64)\u{1B}\\\u{1B}_Ga=p,i=99,c=4,r=2,q=2;\u{1B}\\"
        for seg in parser.parseSegments(Data(extra.utf8)) {
            if case .kittyCommand(let control, let payload) = seg {
                _ = parser.applyCommand(control: control, payload: payload, cursorCol: 0, cursorRow: 0, gridCols: 48, gridRows: 16, cellWidthPx: cw, cellHeightPx: ch)
            }
        }
        XCTAssertEqual(parser.snapshot().placements.count, 2)

        for seg in parser.parseSegments(Data("\u{1B}_Ga=d,d=I,i=42,q=2;\u{1B}\\".utf8)) {
            if case .kittyCommand(let control, let payload) = seg {
                _ = parser.applyCommand(control: control, payload: payload, cursorCol: 0, cursorRow: 0, gridCols: 48, gridRows: 16, cellWidthPx: cw, cellHeightPx: ch)
            }
        }
        XCTAssertEqual(parser.snapshot().placements.count, 1)
        XCTAssertEqual(parser.snapshot().placements[0].imageID, 99)

        for seg in parser.parseSegments(Data("\u{1B}_Ga=d,d=A,q=2;\u{1B}\\".utf8)) {
            if case .kittyCommand(let control, let payload) = seg {
                _ = parser.applyCommand(control: control, payload: payload, cursorCol: 0, cursorRow: 0, gridCols: 48, gridRows: 16, cellWidthPx: cw, cellHeightPx: ch)
            }
        }
        XCTAssertTrue(parser.snapshot().placements.isEmpty)
        XCTAssertTrue(parser.snapshot().assets.isEmpty)
    }

    func testRex2521RenderFlagsAndAutomaticPaddingHeuristic() {
        XCTAssertEqual(TerminalRenderFlags.automaticPadding, 512)
        XCTAssertEqual(TerminalRenderFlags.noSelection, 1024)

        let baseBG = VTColorRGB(r: 13, g: 16, b: 23)
        let accent = VTColorRGB(r: 255, g: 80, b: 60)
        let panel = VTColorRGB(r: 30, g: 38, b: 52)
        let fg = VTColorRGB(r: 230, g: 235, b: 245)

        let singleAccentRow = VTRenderRow(viewportY: 0, dirty: false, cells: [
            VTRenderCell(col: 0, text: " ", codepoint: 32, foreground: fg, background: accent),
            VTRenderCell(col: 1, text: "a", codepoint: 97, foreground: fg, background: panel),
            VTRenderCell(col: 2, text: "b", codepoint: 98, foreground: fg, background: panel),
        ])
        let plainRow = VTRenderRow(viewportY: 1, dirty: false, cells: [
            VTRenderCell(col: 0, text: " ", codepoint: 32, foreground: fg, background: baseBG),
            VTRenderCell(col: 1, text: "c", codepoint: 99, foreground: fg, background: baseBG),
            VTRenderCell(col: 2, text: "d", codepoint: 100, foreground: fg, background: baseBG),
        ])

        // Non-continuing single-column accent should NOT bleed into left padding.
        XCTAssertEqual(
            MetalTerminalRenderer.resolveAutomaticPaddingColor(rowIndex: 0, isLeftEdge: true, rows: [singleAccentRow, plainRow]),
            panel
        )

        // Vertically continuing edge column SHOULD preserve its color.
        let continuedAccentRow = VTRenderRow(viewportY: 1, dirty: false, cells: [
            VTRenderCell(col: 0, text: " ", codepoint: 32, foreground: fg, background: accent),
            VTRenderCell(col: 1, text: "c", codepoint: 99, foreground: fg, background: panel),
            VTRenderCell(col: 2, text: "d", codepoint: 100, foreground: fg, background: panel),
        ])
        XCTAssertEqual(
            MetalTerminalRenderer.resolveAutomaticPaddingColor(rowIndex: 0, isLeftEdge: true, rows: [singleAccentRow, continuedAccentRow]),
            accent
        )

        let cursor = VTRenderCursor(visibleInViewport: true, x: 0, y: 0, visible: true, blinking: false)
        let noSelFrame = VTRenderFrame(cols: 3, rows: 2, background: baseBG, foreground: fg, cursorColor: fg, cursor: cursor, palette: [], rowData: [plainRow])
        let noSelFlags = MetalTerminalRenderer.computeRenderFlags(for: [
            PaneSurfaceDescriptor(frame: noSelFrame, bounds: CGRect(x: 0, y: 0, width: 100, height: 100), automaticPadding: true)
        ])
        XCTAssertEqual(noSelFlags, TerminalRenderFlags.automaticPadding | TerminalRenderFlags.noSelection)

        let selRow = VTRenderRow(viewportY: 0, dirty: false, cells: [
            VTRenderCell(col: 0, text: "x", codepoint: 120, foreground: fg, background: baseBG, selected: true),
        ])
        let selFrame = VTRenderFrame(cols: 1, rows: 1, background: baseBG, foreground: fg, cursorColor: fg, cursor: cursor, palette: [], rowData: [selRow])
        let selFlags = MetalTerminalRenderer.computeRenderFlags(for: [
            PaneSurfaceDescriptor(frame: selFrame, bounds: CGRect(x: 0, y: 0, width: 100, height: 100), automaticPadding: false)
        ])
        XCTAssertEqual(selFlags, 0)

        let uniforms = ViewportUniforms(viewportSize: SIMD2<Float>(100, 100), time: 0, flags: noSelFlags)
        XCTAssertEqual(MemoryLayout<ViewportUniforms>.stride, 16)
        XCTAssertEqual(uniforms.flags, TerminalRenderFlags.automaticPadding | TerminalRenderFlags.noSelection)
    }
}
