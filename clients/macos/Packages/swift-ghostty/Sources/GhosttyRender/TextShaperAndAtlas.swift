import Foundation
import CoreText
import CoreGraphics
import Metal

public struct GlyphAtlasEntry: Sendable {
    public let uvRect: SIMD4<Float> // u0, v0, u1, v1
    public let bearingX: Float
    public let bearingY: Float
    public let width: Float
    public let height: Float
    public let isColor: Bool
}

public final class GlyphAtlasTextures {
    public let maskTexture: MTLTexture
    public let colorTexture: MTLTexture
    private var maskShelf = ShelfPacker(width: 2048, height: 2048)
    private var colorShelf = ShelfPacker(width: 1024, height: 1024)
    private var cache: [GlyphCacheKey: GlyphAtlasEntry] = [:]

    public struct GlyphCacheKey: Hashable {
        public let text: String
        public let fontSize: Int
        public let scaleMilli: Int
        public let bold: Bool
        public let italic: Bool
        public let isWide: Bool
    }

    public init(device: MTLDevice) throws {
        let maskDesc = MTLTextureDescriptor.texture2DDescriptor(
            pixelFormat: .r8Unorm,
            width: 2048,
            height: 2048,
            mipmapped: false
        )
        maskDesc.usage = [.shaderRead]
        guard let maskTex = device.makeTexture(descriptor: maskDesc) else {
            throw NSError(domain: "PortalRender", code: 1, userInfo: [NSLocalizedDescriptionKey: "Failed to allocate R8 glyph atlas"])
        }

        let colorDesc = MTLTextureDescriptor.texture2DDescriptor(
            pixelFormat: .bgra8Unorm,
            width: 1024,
            height: 1024,
            mipmapped: false
        )
        colorDesc.usage = [.shaderRead]
        guard let colorTex = device.makeTexture(descriptor: colorDesc) else {
            throw NSError(domain: "PortalRender", code: 2, userInfo: [NSLocalizedDescriptionKey: "Failed to allocate BGRA8 color atlas"])
        }

        self.maskTexture = maskTex
        self.colorTexture = colorTex
    }

    public func clear() {
        cache.removeAll(keepingCapacity: true)
        maskShelf.reset()
        colorShelf.reset()
    }

    public func entry(
        for key: GlyphCacheKey,
        rasterize: () -> RasterizedGlyph?
    ) -> GlyphAtlasEntry? {
        if let existing = cache[key] {
            return existing
        }
        guard let glyph = rasterize() else { return nil }
        guard glyph.width > 0, glyph.height > 0 else { return nil }

        let padding = 1
        let allocW = glyph.width + padding * 2
        let allocH = glyph.height + padding * 2

        let tex: MTLTexture
        let texW: Int
        let texH: Int
        let origin: (x: Int, y: Int)

        if glyph.isColor {
            guard let slot = colorShelf.allocate(width: allocW, height: allocH) else {
                colorShelf.reset()
                cache = cache.filter { !$0.value.isColor }
                guard let retry = colorShelf.allocate(width: allocW, height: allocH) else { return nil }
                origin = retry
                tex = colorTexture
                texW = colorTexture.width
                texH = colorTexture.height
                let region = MTLRegionMake2D(origin.x + padding, origin.y + padding, glyph.width, glyph.height)
                glyph.pixels.withUnsafeBytes { ptr in
                    tex.replace(region: region, mipmapLevel: 0, withBytes: ptr.baseAddress!, bytesPerRow: glyph.bytesPerRow)
                }
                let entry = makeEntry(origin: origin, padding: padding, glyph: glyph, texW: texW, texH: texH)
                cache[key] = entry
                return entry
            }
            origin = slot
            tex = colorTexture
            texW = colorTexture.width
            texH = colorTexture.height
        } else {
            guard let slot = maskShelf.allocate(width: allocW, height: allocH) else {
                maskShelf.reset()
                cache = cache.filter { $0.value.isColor }
                guard let retry = maskShelf.allocate(width: allocW, height: allocH) else { return nil }
                origin = retry
                tex = maskTexture
                texW = maskTexture.width
                texH = maskTexture.height
                let region = MTLRegionMake2D(origin.x + padding, origin.y + padding, glyph.width, glyph.height)
                glyph.pixels.withUnsafeBytes { ptr in
                    tex.replace(region: region, mipmapLevel: 0, withBytes: ptr.baseAddress!, bytesPerRow: glyph.bytesPerRow)
                }
                let entry = makeEntry(origin: origin, padding: padding, glyph: glyph, texW: texW, texH: texH)
                cache[key] = entry
                return entry
            }
            origin = slot
            tex = maskTexture
            texW = maskTexture.width
            texH = maskTexture.height
        }

        let region = MTLRegionMake2D(origin.x + padding, origin.y + padding, glyph.width, glyph.height)
        glyph.pixels.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else { return }
            tex.replace(region: region, mipmapLevel: 0, withBytes: base, bytesPerRow: glyph.bytesPerRow)
        }

        let entry = makeEntry(origin: origin, padding: padding, glyph: glyph, texW: texW, texH: texH)
        cache[key] = entry
        return entry
    }

    private func makeEntry(origin: (x: Int, y: Int), padding: Int, glyph: RasterizedGlyph, texW: Int, texH: Int) -> GlyphAtlasEntry {
        let u0 = Float(origin.x + padding) / Float(texW)
        let v0 = Float(origin.y + padding) / Float(texH)
        let u1 = Float(origin.x + padding + glyph.width) / Float(texW)
        let v1 = Float(origin.y + padding + glyph.height) / Float(texH)
        return GlyphAtlasEntry(
            uvRect: SIMD4<Float>(u0, v0, u1, v1),
            bearingX: glyph.bearingX,
            bearingY: glyph.bearingY,
            width: Float(glyph.width),
            height: Float(glyph.height),
            isColor: glyph.isColor
        )
    }

    private struct ShelfPacker {
        let width: Int
        let height: Int
        var cursorX: Int = 0
        var cursorY: Int = 0
        var shelfHeight: Int = 0

        mutating func allocate(width w: Int, height h: Int) -> (x: Int, y: Int)? {
            guard w <= width, h <= height else { return nil }
            if cursorX + w > width {
                cursorX = 0
                cursorY += shelfHeight
                shelfHeight = 0
            }
            guard cursorY + h <= height else { return nil }
            let pos = (x: cursorX, y: cursorY)
            cursorX += w
            shelfHeight = max(shelfHeight, h)
            return pos
        }

        mutating func reset() {
            cursorX = 0
            cursorY = 0
            shelfHeight = 0
        }
    }
}

public struct RasterizedGlyph {
    public let pixels: [UInt8]
    public let width: Int
    public let height: Int
    public let bytesPerRow: Int
    public let bearingX: Float
    public let bearingY: Float
    public let isColor: Bool
}

public final class TextShaper {
    public let fontSize: CGFloat
    public let scale: CGFloat
    public let regularFont: CTFont
    public let boldFont: CTFont
    public let italicFont: CTFont
    public let boldItalicFont: CTFont
    public let cellWidth: Float
    public let cellHeight: Float
    public let baselineOffset: Float
    public var ligaturesEnabled: Bool = true

    public init(familyName: String = "Menlo", fontSize: CGFloat = 13.0, scale: CGFloat = 2.0) {
        self.fontSize = fontSize
        self.scale = scale

        let base = CTFontCreateWithName(familyName as CFString, fontSize * scale, nil)
        let bold = CTFontCreateCopyWithSymbolicTraits(base, 0, nil, .boldTrait, .boldTrait) ?? base
        let italic = CTFontCreateCopyWithSymbolicTraits(base, 0, nil, .italicTrait, .italicTrait) ?? base
        let boldItalic = CTFontCreateCopyWithSymbolicTraits(base, 0, nil, [.boldTrait, .italicTrait], [.boldTrait, .italicTrait]) ?? bold

        self.regularFont = base
        self.boldFont = bold
        self.italicFont = italic
        self.boldItalicFont = boldItalic

        var mGlyph: CGGlyph = 0
        var mChar: UniChar = 0x4D // 'M'
        CTFontGetGlyphsForCharacters(base, &mChar, &mGlyph, 1)
        var advance = CGSize.zero
        CTFontGetAdvancesForGlyphs(base, .horizontal, &mGlyph, &advance, 1)

        let ascent = CTFontGetAscent(base)
        let descent = CTFontGetDescent(base)
        let leading = CTFontGetLeading(base)

        self.cellWidth = Float(ceil(max(advance.width, fontSize * scale * 0.55)))
        self.cellHeight = Float(ceil(ascent + descent + max(leading, fontSize * scale * 0.18)))
        self.baselineOffset = Float(ceil(ascent + max(leading, fontSize * scale * 0.18) * 0.5))
    }

    public func font(bold: Bool, italic: Bool) -> CTFont {
        switch (bold, italic) {
        case (true, true): return boldItalicFont
        case (true, false): return boldFont
        case (false, true): return italicFont
        case (false, false): return regularFont
        }
    }

    public func isEmojiCandidate(_ text: String) -> Bool {
        for scalar in text.unicodeScalars {
            let v = scalar.value
            if (0x1F000...0x1FAFF).contains(v) || (0x2600...0x27BF).contains(v) || v == 0xFE0F {
                return true
            }
        }
        return false
    }

    public func rasterize(text: String, bold: Bool, italic: Bool, isWide: Bool) -> RasterizedGlyph? {
        guard !text.isEmpty, text != " " else { return nil }
        let widthPx = max(1, Int(ceil(cellWidth * (isWide ? 2.0 : 1.0))))
        let heightPx = max(1, Int(ceil(cellHeight)))

        let baseFont = font(bold: bold, italic: italic)
        let cfStr = text as CFString
        let range = CFRange(location: 0, length: CFStringGetLength(cfStr))
        var resolvedFont = CTFontCreateForString(baseFont, cfStr, range)
        let resolvedName = CTFontCopyPostScriptName(resolvedFont) as String
        let isColor = resolvedName.contains("Emoji") || text.unicodeScalars.contains { $0.value == 0xFE0F }

        // If the chosen fallback font is drastically larger, keep it within cell bounds.
        if !isColor && CTFontGetSize(resolvedFont) != CTFontGetSize(baseFont) {
            resolvedFont = CTFontCreateCopyWithAttributes(resolvedFont, CTFontGetSize(baseFont), nil, nil)
        }

        let attrs: [NSAttributedString.Key: Any] = [
            NSAttributedString.Key(kCTFontAttributeName as String): resolvedFont,
            NSAttributedString.Key(kCTForegroundColorAttributeName as String): CGColor(gray: 1.0, alpha: 1.0),
            NSAttributedString.Key(kCTLigatureAttributeName as String): ligaturesEnabled ? 1 : 0,
        ]
        let attrStr = NSAttributedString(string: text, attributes: attrs)
        let line = CTLineCreateWithAttributedString(attrStr)

        if isColor {
            let bpr = widthPx * 4
            var pixels = [UInt8](repeating: 0, count: bpr * heightPx)
            let space = CGColorSpaceCreateDeviceRGB()
            let bitmapInfo = CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue
            guard let ctx = CGContext(
                data: &pixels,
                width: widthPx,
                height: heightPx,
                bitsPerComponent: 8,
                bytesPerRow: bpr,
                space: space,
                bitmapInfo: bitmapInfo
            ) else { return nil }

            ctx.setAllowsAntialiasing(true)
            ctx.setShouldAntialias(true)
            ctx.textMatrix = .identity
            let lineBounds = CTLineGetTypographicBounds(line, nil, nil, nil)
            let drawX = max(0, (CGFloat(widthPx) - CGFloat(lineBounds)) * 0.5)
            let drawY = CGFloat(heightPx) - CGFloat(baselineOffset)
            ctx.textPosition = CGPoint(x: drawX, y: drawY)
            CTLineDraw(line, ctx)

            return RasterizedGlyph(
                pixels: pixels,
                width: widthPx,
                height: heightPx,
                bytesPerRow: bpr,
                bearingX: 0,
                bearingY: 0,
                isColor: true
            )
        }

        let bpr = widthPx
        var pixels = [UInt8](repeating: 0, count: bpr * heightPx)
        let graySpace = CGColorSpaceCreateDeviceGray()
        guard let ctx = CGContext(
            data: &pixels,
            width: widthPx,
            height: heightPx,
            bitsPerComponent: 8,
            bytesPerRow: bpr,
            space: graySpace,
            bitmapInfo: CGImageAlphaInfo.none.rawValue
        ) else { return nil }

        ctx.setFillColor(gray: 0.0, alpha: 1.0)
        ctx.fill(CGRect(x: 0, y: 0, width: widthPx, height: heightPx))
        ctx.setAllowsAntialiasing(true)
        ctx.setShouldAntialias(true)
        ctx.setShouldSubpixelPositionFonts(true)
        ctx.setShouldSmoothFonts(false)
        ctx.textMatrix = .identity

        let drawY = CGFloat(heightPx) - CGFloat(baselineOffset)
        ctx.textPosition = CGPoint(x: 0, y: drawY)
        CTLineDraw(line, ctx)

        return RasterizedGlyph(
            pixels: pixels,
            width: widthPx,
            height: heightPx,
            bytesPerRow: bpr,
            bearingX: 0,
            bearingY: 0,
            isColor: false
        )
    }
}
