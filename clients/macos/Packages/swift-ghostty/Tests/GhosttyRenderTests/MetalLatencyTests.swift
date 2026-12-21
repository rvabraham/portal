import XCTest
import Metal
import CoreGraphics
@testable import GhosttyVT
@testable import GhosttyRender

final class MetalLatencyTests: XCTestCase {
    /// Measures 200 iterations of key-encode -> GhosttyVT write -> RenderState capture ->
    /// MetalTerminalRenderer offscreen encode/commit/wait and asserts p99 < 10 ms.
    func testKeyToFrameMetalRenderLatencyP99Under10ms() throws {
        guard let device = MTLCreateSystemDefaultDevice() else {
            throw XCTSkip("No Metal device available")
        }

        let renderer = try MetalTerminalRenderer(
            device: device,
            theme: .portalObsidian,
            fontFamily: "Menlo",
            fontSize: 13.0,
            scale: 2.0
        )
        let term = try Terminal(cols: 80, rows: 24)
        term.setDefaultColors(
            foreground: PortalTheme.portalObsidian.foreground,
            background: PortalTheme.portalObsidian.background,
            cursor: PortalTheme.portalObsidian.cursor
        )
        let rs = try RenderState()
        let cw = CGFloat(renderer.shaper.cellWidth)
        let ch = CGFloat(renderer.shaper.cellHeight)
        let width = Int(ceil(CGFloat(80) * cw + 24))
        let height = Int(ceil(CGFloat(24) * ch + 20))

        // Reusable offscreen render target so we measure steady-state frame latency,
        // matching live CAMetalDrawable presentation (no per-frame texture alloc).
        let desc = MTLTextureDescriptor.texture2DDescriptor(
            pixelFormat: renderer.pixelFormat,
            width: width,
            height: height,
            mipmapped: false
        )
        desc.usage = [.renderTarget, .shaderRead]
        desc.storageMode = .shared
        guard let targetTex = device.makeTexture(descriptor: desc) else {
            XCTFail("Failed to allocate reusable offscreen MTLTexture")
            return
        }

        let encoder = try KeyEncoder()
        let iterations = 200

        // Warm up glyph atlas and Metal PSOs before timing.
        term.write("Portal M7 latency harness: 0123456789 abcdefghijklmnopqrstuvwxyz\r\n> ")
        for i in 0..<20 {
            _ = try encoder.encode(key: .init(rawValue: 4), mods: [], text: "a")
            term.write(i % 2 == 0 ? "a" : "\u{08}")
            let frame = try rs.captureFrame(from: term)
            try renderer.renderPanes(
                [PaneSurfaceDescriptor(frame: frame, bounds: CGRect(x: 0, y: 0, width: width, height: height), paddingX: 12, paddingY: 10)],
                to: targetTex,
                clearColor: PortalTheme.portalObsidian.background
            )
        }

        let alphabet = Array("abcdefghijklmnopqrstuvwxyz0123456789")
        var samplesMS: [Double] = []
        samplesMS.reserveCapacity(iterations)

        let clock = ContinuousClock()
        for i in 0..<iterations {
            let chStr = String(alphabet[i % alphabet.count])
            let elapsed = try clock.measure {
                _ = try encoder.encode(key: .init(rawValue: 4), mods: [], text: chStr)
                term.write(chStr)
                if i % 60 == 59 {
                    term.write("\r\n> ")
                }
                let frame = try rs.captureFrame(from: term)
                try renderer.renderPanes(
                    [PaneSurfaceDescriptor(frame: frame, bounds: CGRect(x: 0, y: 0, width: width, height: height), paddingX: 12, paddingY: 10)],
                    to: targetTex,
                    clearColor: PortalTheme.portalObsidian.background
                )
            }
            let c = elapsed.components
            let ms = Double(c.seconds) * 1000.0 + Double(c.attoseconds) / 1e15
            samplesMS.append(ms)
        }

        samplesMS.sort()
        let p50 = samplesMS[Int(Double(samplesMS.count - 1) * 0.50)]
        let p95 = samplesMS[Int(Double(samplesMS.count - 1) * 0.95)]
        let p99 = samplesMS[Int(Double(samplesMS.count - 1) * 0.99)]
        let maxMS = samplesMS.last ?? 0

        print(String(format: "[M7 MetalLatency] %d iterations (key->GhosttyVT->Metal): p50=%.3fms p95=%.3fms p99=%.3fms max=%.3fms",
                     iterations, p50, p95, p99, maxMS))

        XCTAssertLessThan(p99, 10.0, String(format: "key-to-frame Metal p99 %.3fms exceeded 10ms gate", p99))
    }
}
