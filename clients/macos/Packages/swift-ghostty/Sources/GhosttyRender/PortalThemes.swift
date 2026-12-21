import Foundation
import GhosttyVT

// MARK: - 8-Key Oracle-Compatible Theme Schema

public struct DisplayP3Color: Codable, Equatable, Sendable {
    public let colorSpace: String
    public let red: Double
    public let green: Double
    public let blue: Double
    public let alpha: Double

    public init(colorSpace: String = "display-p3", red: Double, green: Double, blue: Double, alpha: Double = 1.0) {
        self.colorSpace = colorSpace
        self.red = red
        self.green = green
        self.blue = blue
        self.alpha = alpha
    }

    public var rgb: VTColorRGB {
        VTColorRGB(
            r: UInt8(clamping: Int((red * 255.0).rounded())),
            g: UInt8(clamping: Int((green * 255.0).rounded())),
            b: UInt8(clamping: Int((blue * 255.0).rounded()))
        )
    }
}

public struct ThemeSourceDisplayP3: Codable, Equatable, Sendable {
    public let background: String
    public let foreground: String
    public let cursor: String
    public let cursorText: String
    public let selectionBackground: String
    public let selectionForeground: String
    public let ansi: [String: String]
}

public struct ThemeSource: Codable, Equatable, Sendable {
    public let background: String
    public let foreground: String
    public let cursor: String
    public let cursorText: String
    public let selectionBackground: String
    public let selectionForeground: String
    public let ansi: [String]
    public let paletteGenerate: Bool
    public let paletteHarmonious: Bool
    public let paletteBase: [String: String]
    public let paletteOverrides: [String: String]
    public let displayP3: ThemeSourceDisplayP3
}

public struct PortalThemeDocument: Codable, Equatable, Identifiable, Sendable {
    public let id: String
    public let name: String
    public let appearance: String // "dark" | "light"
    public let source: ThemeSource
    public let palette: [DisplayP3Color]
    public let semantic: [String: DisplayP3Color]
    public let cssVariables: [String: String]
    public let displayP3Variables: [String: String]

    public var isDark: Bool { appearance.lowercased() == "dark" }

    public func toPortalTheme() -> PortalTheme {
        let bg = Self.parseHex(source.background) ?? PortalTheme.portalObsidian.background
        let fg = Self.parseHex(source.foreground) ?? PortalTheme.portalObsidian.foreground
        let cur = Self.parseHex(source.cursor) ?? fg
        let sel = Self.parseHex(source.selectionBackground) ?? bg
        let ansiColors = (0..<16).map { idx -> VTColorRGB in
            if idx < source.ansi.count, let c = Self.parseHex(source.ansi[idx]) { return c }
            return PortalTheme.portalObsidian.ansi[idx]
        }
        let border = semantic["stroke"]?.rgb ?? ansiColors[8]
        let accent = semantic["accent"]?.rgb ?? ansiColors[4]
        let headerBg = semantic["surface"]?.rgb ?? bg
        let headerText = semantic["contentSecondary"]?.rgb ?? fg
        return PortalTheme(
            id: id,
            name: name,
            background: bg,
            foreground: fg,
            cursor: cur,
            selectionBackground: sel,
            paneBorder: border,
            paneBorderActive: accent,
            paneHeaderBackground: headerBg,
            paneHeaderText: headerText,
            ansi: ansiColors
        )
    }

    public static func parseHex(_ raw: String) -> VTColorRGB? {
        var s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if s.hasPrefix("#") { s.removeFirst() }
        guard s.count == 6, let val = UInt32(s, radix: 16) else { return nil }
        return VTColorRGB(
            r: UInt8((val >> 16) & 0xFF),
            g: UInt8((val >> 8) & 0xFF),
            b: UInt8(val & 0xFF)
        )
    }

    public static func hexString(_ c: VTColorRGB) -> String {
        String(format: "#%02x%02x%02x", c.r, c.g, c.b)
    }
}

// MARK: - Built-in & Custom Theme Library

public enum ThemeLibraryError: Error, LocalizedError, Sendable {
    case missingResource
    case invalidFormat(String)

    public var errorDescription: String? {
        switch self {
        case .missingResource:
            return "Built-in themes.json resource was not found."
        case .invalidFormat(let msg):
            return "Invalid theme format: \(msg)"
        }
    }
}

public final class ThemeLibrary: Sendable {
    public let builtInThemes: [PortalThemeDocument]

    public static let shared: ThemeLibrary = {
        (try? ThemeLibrary.loadBundled()) ?? ThemeLibrary(builtInThemes: [])
    }()

    public init(builtInThemes: [PortalThemeDocument]) {
        self.builtInThemes = builtInThemes
    }

    public static func loadBundled() throws -> ThemeLibrary {
        guard let url = Bundle.module.url(forResource: "themes", withExtension: "json") else {
            throw ThemeLibraryError.missingResource
        }
        return try load(from: url)
    }

    public static func load(from url: URL) throws -> ThemeLibrary {
        let data = try Data(contentsOf: url)
        let themes = try JSONDecoder().decode([PortalThemeDocument].self, from: data)
        return ThemeLibrary(builtInThemes: themes)
    }

    public func theme(id: String) -> PortalThemeDocument? {
        builtInThemes.first { $0.id.caseInsensitiveCompare(id) == .orderedSame }
    }

    public func fuzzyMatch(_ query: String, custom: [PortalThemeDocument] = []) -> [PortalThemeDocument] {
        let all = custom + builtInThemes
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !q.isEmpty else { return all }
        return all.compactMap { doc -> (PortalThemeDocument, Int)? in
            let idL = doc.id.lowercased()
            let nameL = doc.name.lowercased()
            if idL == q || nameL == q { return (doc, 1000) }
            if idL.hasPrefix(q) || nameL.hasPrefix(q) { return (doc, 500) }
            if idL.contains(q) || nameL.contains(q) { return (doc, 250) }
            return nil
        }
        .sorted { $0.1 == $1.1 ? $0.0.name < $1.0.name : $0.1 > $1.1 }
        .map(\.0)
    }

    public func themes(appearance: String) -> [PortalThemeDocument] {
        builtInThemes.filter { $0.appearance.caseInsensitiveCompare(appearance) == .orderedSame }
    }
}

// MARK: - Ghostty & iTerm2 (.itermcolors) Importers

public enum ThemeImporter {
    /// Imports a Ghostty theme file (`key = value` lines with `palette = N=#RRGGBB`).
    public static func importGhostty(text: String, name: String) throws -> PortalThemeDocument {
        var bg: VTColorRGB?
        var fg: VTColorRGB?
        var cursor: VTColorRGB?
        var cursorText: VTColorRGB?
        var selBg: VTColorRGB?
        var selFg: VTColorRGB?
        var ansi: [Int: VTColorRGB] = [:]

        for rawLine in text.split(whereSeparator: \.isNewline) {
            let line = rawLine.trimmingCharacters(in: .whitespaces)
            if line.isEmpty || line.hasPrefix("#") { continue }
            guard let eqIdx = line.firstIndex(of: "=") else { continue }
            let key = line[..<eqIdx].trimmingCharacters(in: .whitespaces).lowercased()
            let value = line[line.index(after: eqIdx)...].trimmingCharacters(in: .whitespaces)

            switch key {
            case "background":
                bg = PortalThemeDocument.parseHex(value)
            case "foreground":
                fg = PortalThemeDocument.parseHex(value)
            case "cursor-color":
                cursor = PortalThemeDocument.parseHex(value)
            case "cursor-text":
                cursorText = PortalThemeDocument.parseHex(value)
            case "selection-background":
                selBg = PortalThemeDocument.parseHex(value)
            case "selection-foreground":
                selFg = PortalThemeDocument.parseHex(value)
            case "palette":
                let parts = value.split(separator: "=", maxSplits: 1)
                guard parts.count == 2,
                      let idx = Int(parts[0].trimmingCharacters(in: .whitespaces)),
                      (0..<16).contains(idx),
                      let col = PortalThemeDocument.parseHex(String(parts[1])) else { continue }
                ansi[idx] = col
            default:
                continue
            }
        }

        guard let background = bg, let foreground = fg else {
            throw ThemeLibraryError.invalidFormat("Ghostty theme requires background and foreground colors.")
        }

        let resolvedANSI = (0..<16).map { ansi[$0] ?? PortalTheme.portalObsidian.ansi[$0] }
        return buildDocument(
            name: name,
            background: background,
            foreground: foreground,
            cursor: cursor ?? foreground,
            cursorText: cursorText ?? background,
            selectionBackground: selBg ?? resolvedANSI[8],
            selectionForeground: selFg ?? foreground,
            ansi: resolvedANSI
        )
    }

    /// Imports an iTerm2 `.itermcolors` XML/binary plist document.
    public static func importITermColors(data: Data, name: String) throws -> PortalThemeDocument {
        let plist = try PropertyListSerialization.propertyList(from: data, format: nil)
        guard let dict = plist as? [String: Any] else {
            throw ThemeLibraryError.invalidFormat(".itermcolors root must be a dictionary.")
        }

        func color(_ key: String) -> VTColorRGB? {
            guard let entry = dict[key] as? [String: Any] else { return nil }
            func comp(_ k: String) -> Double? {
                if let d = entry[k] as? Double { return d }
                if let n = entry[k] as? NSNumber { return n.doubleValue }
                if let s = entry[k] as? String { return Double(s) }
                return nil
            }
            guard let r = comp("Red Component"),
                  let g = comp("Green Component"),
                  let b = comp("Blue Component") else { return nil }
            return VTColorRGB(
                r: UInt8(clamping: Int((max(0, min(1, r)) * 255.0).rounded())),
                g: UInt8(clamping: Int((max(0, min(1, g)) * 255.0).rounded())),
                b: UInt8(clamping: Int((max(0, min(1, b)) * 255.0).rounded()))
            )
        }

        guard let background = color("Background Color"),
              let foreground = color("Foreground Color") else {
            throw ThemeLibraryError.invalidFormat(".itermcolors requires Background Color and Foreground Color.")
        }

        let resolvedANSI = (0..<16).map { color("Ansi \($0) Color") ?? PortalTheme.portalObsidian.ansi[$0] }
        return buildDocument(
            name: name,
            background: background,
            foreground: foreground,
            cursor: color("Cursor Color") ?? foreground,
            cursorText: color("Cursor Text Color") ?? background,
            selectionBackground: color("Selection Color") ?? resolvedANSI[8],
            selectionForeground: color("Selected Text Color") ?? foreground,
            ansi: resolvedANSI
        )
    }

    public static func importFile(at url: URL) throws -> PortalThemeDocument {
        let baseName = url.deletingPathExtension().lastPathComponent
        if url.pathExtension.lowercased() == "itermcolors" {
            let data = try Data(contentsOf: url)
            return try importITermColors(data: data, name: baseName)
        }
        let text = try String(contentsOf: url, encoding: .utf8)
        return try importGhostty(text: text, name: baseName)
    }

    private static func buildDocument(
        name: String,
        background: VTColorRGB,
        foreground: VTColorRGB,
        cursor: VTColorRGB,
        cursorText: VTColorRGB,
        selectionBackground: VTColorRGB,
        selectionForeground: VTColorRGB,
        ansi: [VTColorRGB]
    ) -> PortalThemeDocument {
        let id = "custom-" + name.lowercased()
            .replacingOccurrences(of: "[^a-z0-9]+", with: "-", options: .regularExpression)
            .trimmingCharacters(in: CharacterSet(charactersIn: "-"))
        let isDark = PortalTheme.relativeLuminance(background) < 0.5

        func p3(_ c: VTColorRGB) -> DisplayP3Color {
            DisplayP3Color(red: Double(c.r) / 255.0, green: Double(c.g) / 255.0, blue: Double(c.b) / 255.0)
        }
        func p3CSS(_ c: VTColorRGB) -> String {
            String(format: "color(display-p3 %.6f %.6f %.6f)", Double(c.r) / 255.0, Double(c.g) / 255.0, Double(c.b) / 255.0)
        }
        func rgbCSS(_ c: VTColorRGB) -> String {
            "\(c.r) \(c.g) \(c.b)"
        }
        func mix(_ a: VTColorRGB, _ b: VTColorRGB, _ t: Double) -> VTColorRGB {
            VTColorRGB(
                r: UInt8(clamping: Int((Double(a.r) * (1 - t) + Double(b.r) * t).rounded())),
                g: UInt8(clamping: Int((Double(a.g) * (1 - t) + Double(b.g) * t).rounded())),
                b: UInt8(clamping: Int((Double(a.b) * (1 - t) + Double(b.b) * t).rounded()))
            )
        }

        // Build full 256-color palette (16 ANSI + 6x6x6 cube + 24 grayscale)
        var pal: [DisplayP3Color] = ansi.map(p3)
        let levels: [UInt8] = [0, 95, 135, 175, 215, 255]
        for r in levels {
            for g in levels {
                for b in levels {
                    pal.append(p3(VTColorRGB(r: r, g: g, b: b)))
                }
            }
        }
        for i in 1...24 {
            pal.append(p3(mix(background, foreground, Double(i) / 25.0)))
        }

        let accent = ansi[4]
        let onSolid = isDark ? VTColorRGB(r: 12, g: 14, b: 18) : VTColorRGB(r: 250, g: 251, b: 253)
        var semColors: [String: VTColorRGB] = [
            "canvas": background,
            "surfaceSubtle": mix(background, foreground, 0.06),
            "surfaceRaised": mix(background, foreground, 0.10),
            "surface": mix(background, foreground, 0.04),
            "terminalBackground": background,
            "strokeSubtle": mix(background, foreground, 0.12),
            "stroke": mix(background, foreground, 0.22),
            "scrollbarHover": mix(background, foreground, 0.35),
            "controlHover": mix(background, foreground, 0.14),
            "control": mix(background, foreground, 0.09),
            "controlOnOverlay": mix(background, foreground, 0.12),
            "controlPressed": mix(background, foreground, 0.18),
            "content": foreground,
            "contentSecondary": mix(foreground, background, 0.28),
            "contentTertiary": mix(foreground, background, 0.48),
            "accent": accent,
            "accentSolid": accent,
            "accentOnSolid": onSolid,
            "accentContainer": mix(background, accent, 0.18),
            "accentOnContainer": mix(accent, foreground, 0.35),
            "accentBorder": mix(background, accent, 0.55),
            "accentRgb": accent,
            "accentDim": mix(background, accent, 0.28),
            "accentDimSubtle": mix(background, accent, 0.14),
            "accentLine": mix(background, accent, 0.45),
            "accentRingOuter": mix(background, accent, 0.24),
            "selection": selectionBackground,
            "selectionForeground": selectionForeground,
            "danger": ansi[1],
            "dangerSolid": ansi[1],
            "dangerOnSolid": onSolid,
            "dangerContainer": mix(background, ansi[1], 0.18),
            "dangerOnContainer": mix(ansi[1], foreground, 0.35),
            "dangerBorder": mix(background, ansi[1], 0.55),
            "dangerBg": mix(background, ansi[1], 0.14),
            "success": ansi[2],
            "successSolid": ansi[2],
            "successOnSolid": onSolid,
            "successContainer": mix(background, ansi[2], 0.18),
            "successOnContainer": mix(ansi[2], foreground, 0.35),
            "successBorder": mix(background, ansi[2], 0.55),
            "warning": ansi[3],
            "warningSolid": ansi[3],
            "warningOnSolid": onSolid,
            "warningContainer": mix(background, ansi[3], 0.18),
            "warningOnContainer": mix(ansi[3], foreground, 0.35),
            "warningBorder": mix(background, ansi[3], 0.55),
            "info": ansi[4],
            "infoSolid": ansi[4],
            "infoOnSolid": onSolid,
            "infoContainer": mix(background, ansi[4], 0.18),
            "infoOnContainer": mix(ansi[4], foreground, 0.35),
            "infoBorder": mix(background, ansi[4], 0.55),
            "terminalForeground": foreground,
            "terminalCursor": cursor,
            "terminalSelection": selectionBackground,
            "terminalSelectionForeground": selectionForeground,
        ]
        for i in 0..<16 { semColors["terminalAnsi\(i)"] = ansi[i] }

        let semantic = semColors.mapValues(p3)
        let cssVars = Dictionary(uniqueKeysWithValues: semColors.map { ("--super-\($0.key)", rgbCSS($0.value)) })
        let p3Vars = Dictionary(uniqueKeysWithValues: semColors.map { ("--super-\($0.key)", p3CSS($0.value)) })
        let ansiP3 = Dictionary(uniqueKeysWithValues: (0..<16).map { ("\($0)", p3CSS(ansi[$0])) })

        return PortalThemeDocument(
            id: id.isEmpty ? "custom-theme" : id,
            name: name,
            appearance: isDark ? "dark" : "light",
            source: ThemeSource(
                background: PortalThemeDocument.hexString(background),
                foreground: PortalThemeDocument.hexString(foreground),
                cursor: PortalThemeDocument.hexString(cursor),
                cursorText: PortalThemeDocument.hexString(cursorText),
                selectionBackground: PortalThemeDocument.hexString(selectionBackground),
                selectionForeground: PortalThemeDocument.hexString(selectionForeground),
                ansi: ansi.map(PortalThemeDocument.hexString),
                paletteGenerate: true,
                paletteHarmonious: true,
                paletteBase: [:],
                paletteOverrides: [:],
                displayP3: ThemeSourceDisplayP3(
                    background: p3CSS(background),
                    foreground: p3CSS(foreground),
                    cursor: p3CSS(cursor),
                    cursorText: p3CSS(cursorText),
                    selectionBackground: p3CSS(selectionBackground),
                    selectionForeground: p3CSS(selectionForeground),
                    ansi: ansiP3
                )
            ),
            palette: pal,
            semantic: semantic,
            cssVariables: cssVars,
            displayP3Variables: p3Vars
        )
    }
}
