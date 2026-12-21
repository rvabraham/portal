import XCTest
import Metal
import CoreGraphics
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
            // 56 inner columns: 2 + 14 + 2 + 16 + 2 + 1 + 1 + 13 + 5 = 56
            term.write("  \u{1B}[38;2;108;227;160m│\u{1B}[0m  ~/repos/portal  \u{1B}[38;2;102;179;255m(m6-macos-parity)\u{1B}[0m  > \u{1B}[1;37mportal attach\u{1B}[0m     \u{1B}[38;2;108;227;160m│\u{1B}[0m\r\n")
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
}
