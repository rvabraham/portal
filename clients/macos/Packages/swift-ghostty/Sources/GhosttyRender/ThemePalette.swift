import Foundation
import simd
import GhosttyVT

public struct PortalTheme: Sendable {
    public let id: String
    public let name: String
    public let background: VTColorRGB
    public let foreground: VTColorRGB
    public let cursor: VTColorRGB
    public let selectionBackground: VTColorRGB
    public let paneBorder: VTColorRGB
    public let paneBorderActive: VTColorRGB
    public let paneHeaderBackground: VTColorRGB
    public let paneHeaderText: VTColorRGB
    public let ansi: [VTColorRGB]

    public init(
        id: String,
        name: String,
        background: VTColorRGB,
        foreground: VTColorRGB,
        cursor: VTColorRGB,
        selectionBackground: VTColorRGB,
        paneBorder: VTColorRGB,
        paneBorderActive: VTColorRGB,
        paneHeaderBackground: VTColorRGB,
        paneHeaderText: VTColorRGB,
        ansi: [VTColorRGB]
    ) {
        self.id = id
        self.name = name
        self.background = background
        self.foreground = foreground
        self.cursor = cursor
        self.selectionBackground = selectionBackground
        self.paneBorder = paneBorder
        self.paneBorderActive = paneBorderActive
        self.paneHeaderBackground = paneHeaderBackground
        self.paneHeaderText = paneHeaderText
        self.ansi = ansi
    }

    /// Clean-room Portal Obsidian default dark theme.
    public static let portalObsidian = PortalTheme(
        id: "portal-obsidian",
        name: "Portal Obsidian",
        background: VTColorRGB(r: 13, g: 16, b: 23),
        foreground: VTColorRGB(r: 226, g: 232, b: 242),
        cursor: VTColorRGB(r: 103, g: 212, b: 255),
        selectionBackground: VTColorRGB(r: 44, g: 76, b: 124),
        paneBorder: VTColorRGB(r: 36, g: 43, b: 56),
        paneBorderActive: VTColorRGB(r: 84, g: 170, b: 255),
        paneHeaderBackground: VTColorRGB(r: 19, g: 23, b: 32),
        paneHeaderText: VTColorRGB(r: 156, g: 168, b: 190),
        ansi: [
            VTColorRGB(r: 24, g: 28, b: 38),    // black
            VTColorRGB(r: 255, g: 107, b: 122), // red
            VTColorRGB(r: 108, g: 227, b: 160), // green
            VTColorRGB(r: 255, g: 205, b: 107), // yellow
            VTColorRGB(r: 102, g: 179, b: 255), // blue
            VTColorRGB(r: 196, g: 144, b: 255), // magenta
            VTColorRGB(r: 86, g: 216, b: 230),  // cyan
            VTColorRGB(r: 206, g: 214, b: 228), // white
            VTColorRGB(r: 88, g: 98, b: 118),   // bright black
            VTColorRGB(r: 255, g: 138, b: 150), // bright red
            VTColorRGB(r: 142, g: 242, b: 186), // bright green
            VTColorRGB(r: 255, g: 223, b: 140), // bright yellow
            VTColorRGB(r: 140, g: 204, b: 255), // bright blue
            VTColorRGB(r: 216, g: 174, b: 255), // bright magenta
            VTColorRGB(r: 132, g: 235, b: 245), // bright cyan
            VTColorRGB(r: 242, g: 246, b: 252), // bright white
        ]
    )

    public static func linearRGBA(_ c: VTColorRGB, alpha: Float = 1.0) -> SIMD4<Float> {
        func srgbToLinear(_ v: UInt8) -> Float {
            let x = Float(v) / 255.0
            return x <= 0.04045 ? (x / 12.92) : pow((x + 0.055) / 1.055, 2.4)
        }
        return SIMD4<Float>(srgbToLinear(c.r), srgbToLinear(c.g), srgbToLinear(c.b), alpha)
    }

    public static func rgba(_ c: VTColorRGB, alpha: Float = 1.0) -> SIMD4<Float> {
        SIMD4<Float>(Float(c.r) / 255.0, Float(c.g) / 255.0, Float(c.b) / 255.0, alpha)
    }

    public static func relativeLuminance(_ c: VTColorRGB) -> Float {
        let lin = linearRGBA(c)
        return 0.2126 * lin.x + 0.7152 * lin.y + 0.0722 * lin.z
    }

    public static func contrastRatio(_ a: VTColorRGB, _ b: VTColorRGB) -> Float {
        let la = relativeLuminance(a)
        let lb = relativeLuminance(b)
        let hi = max(la, lb)
        let lo = min(la, lb)
        return (hi + 0.05) / (lo + 0.05)
    }

    /// Adjusts foreground color gently when contrast ratio falls below minRatio.
    public static func ensureMinimumContrast(fg: VTColorRGB, bg: VTColorRGB, minRatio: Float) -> VTColorRGB {
        guard minRatio > 1.0, contrastRatio(fg, bg) < minRatio else { return fg }
        let bgLum = relativeLuminance(bg)
        let target: Float = bgLum < 0.5 ? 255.0 : 0.0
        for step in 1...10 {
            let t = Float(step) / 10.0
            let cand = VTColorRGB(
                r: UInt8(clamping: Int(Float(fg.r) * (1 - t) + target * t)),
                g: UInt8(clamping: Int(Float(fg.g) * (1 - t) + target * t)),
                b: UInt8(clamping: Int(Float(fg.b) * (1 - t) + target * t))
            )
            if contrastRatio(cand, bg) >= minRatio {
                return cand
            }
        }
        return bgLum < 0.5 ? VTColorRGB(r: 255, g: 255, b: 255) : VTColorRGB(r: 0, g: 0, b: 0)
    }
}
