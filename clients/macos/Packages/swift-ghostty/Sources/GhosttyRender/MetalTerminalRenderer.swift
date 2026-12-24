import Foundation
import Metal
import CoreGraphics
import ImageIO
import UniformTypeIdentifiers
import simd
import GhosttyVT

/// Render pipeline flags matching `PortalShaders.metal` and Rex 1.0.2-2521 `Shaders.msl`.
public enum TerminalRenderFlags {
    public static let automaticPadding: UInt32 = 512
    public static let noSelection: UInt32 = 1024
}

public struct ViewportUniforms {
    public var viewportSize: SIMD2<Float>
    public var time: Float
    public var flags: UInt32

    public init(viewportSize: SIMD2<Float>, time: Float = 0, flags: UInt32 = 0) {
        self.viewportSize = viewportSize
        self.time = time
        self.flags = flags
    }
}

public struct ColorRectInstance {
    public var rect: SIMD4<Float>
    public var color: SIMD4<Float>
    public var cornerRadius: Float
    public var style: Float
    public var strokeWidth: Float
    public var extra: Float

    public init(
        x: Float, y: Float, width: Float, height: Float,
        color: SIMD4<Float>,
        cornerRadius: Float = 0,
        style: Float = 0,
        strokeWidth: Float = 1.0
    ) {
        self.rect = SIMD4<Float>(x, y, width, height)
        self.color = color
        self.cornerRadius = cornerRadius
        self.style = style
        self.strokeWidth = strokeWidth
        self.extra = 0
    }
}

public struct GlyphInstance {
    public var rect: SIMD4<Float>
    public var uvRect: SIMD4<Float>
    public var color: SIMD4<Float>
    public var isColor: UInt32
    public var pad0: UInt32 = 0
    public var pad1: UInt32 = 0
    public var pad2: UInt32 = 0
}

public struct CursorTrailUniforms {
    public var startRect: SIMD4<Float>
    public var endRect: SIMD4<Float>
    public var color: SIMD4<Float>
    public var progress: Float
    public var intensity: Float
    public var glowRadius: Float
    public var effectStyle: Float
}

public struct PaneSurfaceDescriptor {
    public let frame: VTRenderFrame
    public let bounds: CGRect // in pixels
    public let paddingX: Float
    public let paddingY: Float
    public let title: String?
    public let isActive: Bool
    public let cursorEffect: CursorEffectState?
    public let preedit: PreeditPlan?
    public let kittyGraphics: KittyGraphicsSnapshot?
    public let automaticPadding: Bool

    public init(
        frame: VTRenderFrame,
        bounds: CGRect,
        paddingX: Float = 16,
        paddingY: Float = 12,
        title: String? = nil,
        isActive: Bool = true,
        cursorEffect: CursorEffectState? = nil,
        preedit: PreeditPlan? = nil,
        kittyGraphics: KittyGraphicsSnapshot? = nil,
        automaticPadding: Bool = false
    ) {
        self.frame = frame
        self.bounds = bounds
        self.paddingX = paddingX
        self.paddingY = paddingY
        self.title = title
        self.isActive = isActive
        self.cursorEffect = cursorEffect
        self.preedit = preedit
        self.kittyGraphics = kittyGraphics
        self.automaticPadding = automaticPadding
    }
}

private struct KittyDrawQuad {
    let texture: MTLTexture
    let rect: SIMD4<Float>
    let uvRect: SIMD4<Float>
    let zIndex: Int
}

public final class MetalTerminalRenderer {
    public let device: MTLDevice
    public let commandQueue: MTLCommandQueue
    public let atlas: GlyphAtlasTextures
    public let shaper: TextShaper
    public var theme: PortalTheme
    public var minimumContrast: Float = 1.0

    private let rectPipeline: MTLRenderPipelineState
    private let textPipeline: MTLRenderPipelineState
    private let cursorEffectPipeline: MTLRenderPipelineState
    private let imagePipeline: MTLRenderPipelineState
    private let sampler: MTLSamplerState
    private let pixelFormat: MTLPixelFormat = .bgra8Unorm
    private var kittyTextureCache: [UInt64: MTLTexture] = [:]
    private var kittyTextureOrder: [UInt64] = []

    public init(
        device: MTLDevice? = nil,
        theme: PortalTheme = .portalObsidian,
        fontFamily: String = "Menlo",
        fontSize: CGFloat = 13.0,
        scale: CGFloat = 2.0
    ) throws {
        guard let dev = device ?? MTLCreateSystemDefaultDevice() else {
            throw NSError(domain: "PortalRender", code: 10, userInfo: [NSLocalizedDescriptionKey: "No Metal device available"])
        }
        guard let queue = dev.makeCommandQueue() else {
            throw NSError(domain: "PortalRender", code: 11, userInfo: [NSLocalizedDescriptionKey: "Failed to create Metal command queue"])
        }

        self.device = dev
        self.commandQueue = queue
        self.theme = theme
        self.shaper = TextShaper(familyName: fontFamily, fontSize: fontSize, scale: scale)
        self.atlas = try GlyphAtlasTextures(device: dev)

        let library: MTLLibrary
        if let compiled = try? dev.makeDefaultLibrary(bundle: Bundle.module) {
            // Xcode compiles PortalShaders.metal into default.metallib in the resource bundle.
            library = compiled
        } else if let shaderURL = Bundle.module.url(forResource: "PortalShaders", withExtension: "metal") {
            let source = try String(contentsOf: shaderURL, encoding: .utf8)
            library = try dev.makeLibrary(source: source, options: nil)
        } else {
            throw NSError(domain: "PortalRender", code: 12, userInfo: [NSLocalizedDescriptionKey: "Missing bundled Metal library or PortalShaders.metal"])
        }

        func makeAlphaPipeline(vertex: String, fragment: String) throws -> MTLRenderPipelineState {
            let desc = MTLRenderPipelineDescriptor()
            desc.vertexFunction = library.makeFunction(name: vertex)
            desc.fragmentFunction = library.makeFunction(name: fragment)
            desc.colorAttachments[0].pixelFormat = .bgra8Unorm
            desc.colorAttachments[0].isBlendingEnabled = true
            desc.colorAttachments[0].rgbBlendOperation = .add
            desc.colorAttachments[0].alphaBlendOperation = .add
            desc.colorAttachments[0].sourceRGBBlendFactor = .one
            desc.colorAttachments[0].destinationRGBBlendFactor = .oneMinusSourceAlpha
            desc.colorAttachments[0].sourceAlphaBlendFactor = .one
            desc.colorAttachments[0].destinationAlphaBlendFactor = .oneMinusSourceAlpha
            return try dev.makeRenderPipelineState(descriptor: desc)
        }

        self.rectPipeline = try makeAlphaPipeline(vertex: "portal_rect_vertex", fragment: "portal_rect_fragment")
        self.textPipeline = try makeAlphaPipeline(vertex: "portal_text_vertex", fragment: "portal_text_fragment")
        self.cursorEffectPipeline = try makeAlphaPipeline(vertex: "portal_cursor_effect_vertex", fragment: "portal_cursor_effect_fragment")
        self.imagePipeline = try makeAlphaPipeline(vertex: "portal_image_vertex", fragment: "portal_image_fragment")

        let sampDesc = MTLSamplerDescriptor()
        sampDesc.minFilter = .linear
        sampDesc.magFilter = .linear
        sampDesc.sAddressMode = .clampToEdge
        sampDesc.tAddressMode = .clampToEdge
        guard let s = dev.makeSamplerState(descriptor: sampDesc) else {
            throw NSError(domain: "PortalRender", code: 13, userInfo: [NSLocalizedDescriptionKey: "Failed to create Metal sampler"])
        }
        self.sampler = s
    }

    public func render(
        frame: VTRenderFrame,
        to texture: MTLTexture,
        paddingX: Float = 16,
        paddingY: Float = 12,
        cursorEffect: CursorEffectState? = nil,
        preedit: PreeditPlan? = nil,
        paneTitle: String? = nil,
        isActive: Bool = true,
        clearColor: VTColorRGB? = nil,
        kittyGraphics: KittyGraphicsSnapshot? = nil
    ) throws {
        let desc = PaneSurfaceDescriptor(
            frame: frame,
            bounds: CGRect(x: 0, y: 0, width: texture.width, height: texture.height),
            paddingX: paddingX,
            paddingY: paddingY,
            title: paneTitle,
            isActive: isActive,
            cursorEffect: cursorEffect,
            preedit: preedit,
            kittyGraphics: kittyGraphics
        )
        try renderPanes([desc], to: texture, clearColor: clearColor ?? theme.background)
    }

    public func renderPanes(
        _ panes: [PaneSurfaceDescriptor],
        to texture: MTLTexture,
        clearColor: VTColorRGB = VTColorRGB(r: 9, g: 11, b: 16)
    ) throws {
        let width = Float(texture.width)
        let height = Float(texture.height)

        var bgRects: [ColorRectInstance] = []
        var glyphs: [GlyphInstance] = []
        var overlayRects: [ColorRectInstance] = []
        var trails: [CursorTrailUniforms] = []
        var kittyBackQuads: [KittyDrawQuad] = []
        var kittyFrontQuads: [KittyDrawQuad] = []
        var anySelected = false
        var anyAutoPadding = false

        for pane in panes {
            if pane.automaticPadding {
                anyAutoPadding = true
            }
            let px = Float(pane.bounds.origin.x)
            let py = Float(pane.bounds.origin.y)
            let pw = Float(pane.bounds.size.width)
            let ph = Float(pane.bounds.size.height)
            let isMultiPane = panes.count > 1 || pane.title != nil
            let headerH: Float = pane.title != nil ? (shaper.cellHeight + 12.0) : 0.0

            // Pane card background + rounded border.
            let cardRadius: Float = isMultiPane ? 12.0 : 0.0
            bgRects.append(ColorRectInstance(
                x: px, y: py, width: pw, height: ph,
                color: PortalTheme.rgba(pane.frame.background),
                cornerRadius: cardRadius
            ))

            if headerH > 0 {
                bgRects.append(ColorRectInstance(
                    x: px, y: py, width: pw, height: headerH,
                    color: PortalTheme.rgba(theme.paneHeaderBackground),
                    cornerRadius: 0
                ))
                bgRects.append(ColorRectInstance(
                    x: px, y: py + headerH - 1.0, width: pw, height: 1.0,
                    color: PortalTheme.rgba(theme.paneBorder)
                ))
                if let title = pane.title {
                    emitString(
                        title,
                        originX: px + 14.0,
                        originY: py + 6.0,
                        color: PortalTheme.rgba(pane.isActive ? theme.foreground : theme.paneHeaderText),
                        bold: pane.isActive,
                        into: &glyphs
                    )
                }
            }

            let originX = px + pane.paddingX
            let originY = py + headerH + pane.paddingY
            let cw = shaper.cellWidth
            let ch = shaper.cellHeight
            let rowList = pane.frame.rowData

            // Cell backgrounds, glyphs, box drawing, and decorations.
            for (rowIdx, row) in rowList.enumerated() {
                let ry = originY + Float(row.viewportY) * ch

                if pane.automaticPadding, pane.paddingX > 0 {
                    if let leftColor = Self.resolveAutomaticPaddingColor(rowIndex: rowIdx, isLeftEdge: true, rows: rowList),
                       leftColor != pane.frame.background {
                        bgRects.append(ColorRectInstance(
                            x: px, y: ry, width: pane.paddingX, height: ch,
                            color: PortalTheme.rgba(leftColor)
                        ))
                    }
                    if let rightColor = Self.resolveAutomaticPaddingColor(rowIndex: rowIdx, isLeftEdge: false, rows: rowList),
                       rightColor != pane.frame.background {
                        let rx = originX + Float(pane.frame.cols) * cw
                        let rw = max(0, (px + pw) - rx)
                        if rw > 0 {
                            bgRects.append(ColorRectInstance(
                                x: rx, y: ry, width: rw, height: ch,
                                color: PortalTheme.rgba(rightColor)
                            ))
                        }
                    }
                }

                for cell in row.cells {
                    if cell.isWideSpacerTail { continue }
                    let cx = originX + Float(cell.col) * cw
                    let spanW = cw * (cell.isWide ? 2.0 : 1.0)

                    if cell.selected {
                        anySelected = true
                        bgRects.append(ColorRectInstance(
                            x: cx, y: ry, width: spanW, height: ch,
                            color: PortalTheme.rgba(theme.selectionBackground, alpha: 0.90)
                        ))
                    } else if cell.background != pane.frame.background {
                        bgRects.append(ColorRectInstance(
                            x: cx, y: ry, width: spanW, height: ch,
                            color: PortalTheme.rgba(cell.background)
                        ))
                    }

                    let fgColor = minimumContrast > 1.0
                        ? PortalTheme.ensureMinimumContrast(fg: cell.foreground, bg: cell.background, minRatio: minimumContrast)
                        : cell.foreground
                    let alpha: Float = cell.flags.contains(.faint) ? 0.60 : 1.0
                    let fgRGBA = PortalTheme.rgba(fgColor, alpha: alpha)

                    if !cell.flags.contains(.invisible) {
                        if !emitGeometricGlyph(codepoint: cell.codepoint, x: cx, y: ry, w: spanW, h: ch, color: fgRGBA, into: &bgRects) {
                            if !cell.text.isEmpty && cell.text != " " {
                                emitCellGlyph(
                                    text: cell.text,
                                    x: cx, y: ry,
                                    bold: cell.flags.contains(.bold),
                                    italic: cell.flags.contains(.italic),
                                    isWide: cell.isWide,
                                    color: fgRGBA,
                                    into: &glyphs
                                )
                            }
                        }
                    }

                    let decoColor = cell.underlineColor.map { PortalTheme.rgba($0, alpha: alpha) } ?? fgRGBA
                    let underline = cell.flags.underlineStyle
                    if underline != .none {
                        let thickness = max(1.0, Float(shaper.scale) * 0.85)
                        let uy = ry + ch - thickness - 1.0
                        switch underline {
                        case .single:
                            overlayRects.append(ColorRectInstance(x: cx, y: uy, width: spanW, height: thickness, color: decoColor))
                        case .double:
                            overlayRects.append(ColorRectInstance(x: cx, y: uy - 2.0, width: spanW, height: thickness, color: decoColor))
                            overlayRects.append(ColorRectInstance(x: cx, y: uy + 1.0, width: spanW, height: thickness, color: decoColor))
                        case .curly:
                            overlayRects.append(ColorRectInstance(x: cx, y: uy - 2.0, width: spanW, height: 5.0, color: decoColor, style: 1.0, strokeWidth: thickness))
                        case .dotted:
                            overlayRects.append(ColorRectInstance(x: cx, y: uy, width: spanW, height: thickness, color: decoColor, style: 2.0))
                        case .dashed:
                            overlayRects.append(ColorRectInstance(x: cx, y: uy, width: spanW, height: thickness, color: decoColor, style: 3.0))
                        case .none:
                            break
                        }
                    }
                    if cell.flags.contains(.strikethrough) {
                        let thickness = max(1.0, Float(shaper.scale) * 0.75)
                        overlayRects.append(ColorRectInstance(x: cx, y: ry + ch * 0.5, width: spanW, height: thickness, color: fgRGBA))
                    }
                    if cell.flags.contains(.overline) {
                        let thickness = max(1.0, Float(shaper.scale) * 0.75)
                        overlayRects.append(ColorRectInstance(x: cx, y: ry + 1.0, width: spanW, height: thickness, color: fgRGBA))
                    }
                }
            }

            // IME pre-edit overlay at cursor.
            if let preedit = pane.preedit {
                let pyAnchor = originY + Float(preedit.anchorRow) * ch
                for seg in preedit.segments {
                    let sx = originX + Float(preedit.anchorCol + seg.colOffset) * cw
                    let sw = Float(max(1, seg.widthCells)) * cw
                    bgRects.append(ColorRectInstance(
                        x: sx, y: pyAnchor, width: sw, height: ch,
                        color: PortalTheme.rgba(theme.selectionBackground, alpha: seg.isSelected ? 0.95 : 0.70),
                        cornerRadius: 2.0
                    ))
                    overlayRects.append(ColorRectInstance(
                        x: sx, y: pyAnchor + ch - 2.0, width: sw, height: 2.0,
                        color: PortalTheme.rgba(theme.paneBorderActive)
                    ))
                    emitString(seg.text, originX: sx, originY: pyAnchor, color: PortalTheme.rgba(theme.foreground), bold: seg.isSelected, into: &glyphs)
                }
            }

            // Cursor + optional trail effect (suppressed under active IME pre-edit).
            if pane.preedit == nil && pane.frame.cursor.visible && pane.frame.cursor.visibleInViewport {
                let curX = originX + Float(pane.frame.cursor.x) * cw
                let curY = originY + Float(pane.frame.cursor.y) * ch
                let curColor = PortalTheme.rgba(pane.frame.cursorColor, alpha: pane.isActive ? 0.92 : 0.45)

                if let fx = pane.cursorEffect, fx.style != .none {
                    trails.append(CursorTrailUniforms(
                        startRect: SIMD4<Float>(Float(fx.startRect.origin.x), Float(fx.startRect.origin.y), Float(fx.startRect.width), Float(fx.startRect.height)),
                        endRect: SIMD4<Float>(Float(fx.endRect.origin.x), Float(fx.endRect.origin.y), Float(fx.endRect.width), Float(fx.endRect.height)),
                        color: PortalTheme.rgba(pane.frame.cursorColor, alpha: 0.95),
                        progress: fx.progress,
                        intensity: fx.intensity,
                        glowRadius: fx.glowRadius,
                        effectStyle: fx.style.rawValue
                    ))
                }

                switch pane.frame.cursor.style {
                case .block:
                    overlayRects.append(ColorRectInstance(x: curX, y: curY, width: cw, height: ch, color: curColor, cornerRadius: 2.0))
                case .bar:
                    overlayRects.append(ColorRectInstance(x: curX, y: curY, width: max(2.0, Float(shaper.scale) * 1.2), height: ch, color: curColor, cornerRadius: 1.0))
                case .underline:
                    overlayRects.append(ColorRectInstance(x: curX, y: curY + ch - max(2.0, Float(shaper.scale) * 1.2), width: cw, height: max(2.0, Float(shaper.scale) * 1.2), color: curColor, cornerRadius: 1.0))
                case .blockHollow:
                    overlayRects.append(ColorRectInstance(x: curX, y: curY, width: cw, height: ch, color: curColor, cornerRadius: 2.0, style: 4.0, strokeWidth: 2.0))
                }
            }

            if isMultiPane {
                let borderColor = pane.isActive ? theme.paneBorderActive : theme.paneBorder
                let borderWidth: Float = pane.isActive ? 2.0 : 1.0
                overlayRects.append(ColorRectInstance(
                    x: px, y: py, width: pw, height: ph,
                    color: PortalTheme.rgba(borderColor, alpha: pane.isActive ? 0.85 : 1.0),
                    cornerRadius: cardRadius,
                    style: 4.0,
                    strokeWidth: borderWidth
                ))
            }

            if let kitty = pane.kittyGraphics, !kitty.placements.isEmpty {
                for placement in kitty.placements {
                    guard let asset = kitty.assets[placement.imageID],
                          let tex = kittyTexture(for: asset) else {
                        continue
                    }
                    let qx = originX + Float(placement.col) * cw + Float(placement.xOffsetPx)
                    let qy = originY + Float(placement.row) * ch + Float(placement.yOffsetPx)
                    let qw = max(1.0, Float(placement.columns) * cw)
                    let qh = max(1.0, Float(placement.rows) * ch)
                    let quad = KittyDrawQuad(
                        texture: tex,
                        rect: SIMD4<Float>(qx, qy, qw, qh),
                        uvRect: SIMD4<Float>(placement.uvOriginX, placement.uvOriginY, placement.uvEndX, placement.uvEndY),
                        zIndex: placement.zIndex
                    )
                    if placement.zIndex < 0 {
                        kittyBackQuads.append(quad)
                    } else {
                        kittyFrontQuads.append(quad)
                    }
                }
            }
        }

        kittyBackQuads.sort { $0.zIndex < $1.zIndex }
        kittyFrontQuads.sort { $0.zIndex < $1.zIndex }

        let rpd = MTLRenderPassDescriptor()
        rpd.colorAttachments[0].texture = texture
        rpd.colorAttachments[0].loadAction = .clear
        rpd.colorAttachments[0].storeAction = .store
        rpd.colorAttachments[0].clearColor = MTLClearColor(
            red: Double(clearColor.r) / 255.0,
            green: Double(clearColor.g) / 255.0,
            blue: Double(clearColor.b) / 255.0,
            alpha: 1.0
        )

        guard let cmd = commandQueue.makeCommandBuffer(),
              let enc = cmd.makeRenderCommandEncoder(descriptor: rpd) else {
            throw NSError(domain: "PortalRender", code: 20, userInfo: [NSLocalizedDescriptionKey: "Failed to create Metal command encoder"])
        }

        var renderFlags: UInt32 = 0
        if anyAutoPadding {
            renderFlags |= TerminalRenderFlags.automaticPadding
        }
        if !anySelected {
            renderFlags |= TerminalRenderFlags.noSelection
        }
        var uniforms = ViewportUniforms(viewportSize: SIMD2<Float>(width, height), time: 0, flags: renderFlags)
        enc.setVertexBytes(&uniforms, length: MemoryLayout<ViewportUniforms>.stride, index: 0)

        if !bgRects.isEmpty {
            enc.setRenderPipelineState(rectPipeline)
            if let buf = device.makeBuffer(bytes: bgRects, length: MemoryLayout<ColorRectInstance>.stride * bgRects.count, options: .storageModeShared) {
                enc.setVertexBuffer(buf, offset: 0, index: 1)
                enc.drawPrimitives(type: .triangle, vertexStart: 0, vertexCount: 6, instanceCount: bgRects.count)
            }
        }

        if !kittyBackQuads.isEmpty {
            encodeKittyQuads(kittyBackQuads, encoder: enc)
        }

        if !trails.isEmpty {
            enc.setRenderPipelineState(cursorEffectPipeline)
            for var trail in trails {
                enc.setFragmentBytes(&trail, length: MemoryLayout<CursorTrailUniforms>.stride, index: 0)
                enc.drawPrimitives(type: .triangle, vertexStart: 0, vertexCount: 6)
            }
        }

        if !glyphs.isEmpty {
            enc.setRenderPipelineState(textPipeline)
            enc.setFragmentTexture(atlas.maskTexture, index: 0)
            enc.setFragmentTexture(atlas.colorTexture, index: 1)
            enc.setFragmentSamplerState(sampler, index: 0)
            if let buf = device.makeBuffer(bytes: glyphs, length: MemoryLayout<GlyphInstance>.stride * glyphs.count, options: .storageModeShared) {
                enc.setVertexBuffer(buf, offset: 0, index: 1)
                enc.drawPrimitives(type: .triangle, vertexStart: 0, vertexCount: 6, instanceCount: glyphs.count)
            }
        }

        if !kittyFrontQuads.isEmpty {
            encodeKittyQuads(kittyFrontQuads, encoder: enc)
        }

        if !overlayRects.isEmpty {
            enc.setRenderPipelineState(rectPipeline)
            if let buf = device.makeBuffer(bytes: overlayRects, length: MemoryLayout<ColorRectInstance>.stride * overlayRects.count, options: .storageModeShared) {
                enc.setVertexBuffer(buf, offset: 0, index: 1)
                enc.drawPrimitives(type: .triangle, vertexStart: 0, vertexCount: 6, instanceCount: overlayRects.count)
            }
        }

        enc.endEncoding()
        cmd.commit()
        cmd.waitUntilCompleted()
        if let err = cmd.error {
            throw err
        }
    }

    private func encodeKittyQuads(_ quads: [KittyDrawQuad], encoder: MTLRenderCommandEncoder) {
        encoder.setRenderPipelineState(imagePipeline)
        encoder.setFragmentSamplerState(sampler, index: 0)
        for quad in quads {
            var rect = quad.rect
            var uvRect = quad.uvRect
            encoder.setVertexBytes(&rect, length: MemoryLayout<SIMD4<Float>>.stride, index: 1)
            encoder.setVertexBytes(&uvRect, length: MemoryLayout<SIMD4<Float>>.stride, index: 2)
            encoder.setFragmentTexture(quad.texture, index: 0)
            encoder.drawPrimitives(type: .triangle, vertexStart: 0, vertexCount: 6)
        }
    }

    private func kittyTexture(for asset: KittyImageAsset) -> MTLTexture? {
        let key = asset.cacheKey
        if let cached = kittyTextureCache[key] {
            return cached
        }
        let desc = MTLTextureDescriptor.texture2DDescriptor(
            pixelFormat: .bgra8Unorm,
            width: asset.width,
            height: asset.height,
            mipmapped: false
        )
        desc.usage = [.shaderRead]
        desc.storageMode = .shared
        guard let tex = device.makeTexture(descriptor: desc) else { return nil }
        let bytesPerRow = asset.width * 4
        asset.bgraPixels.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else { return }
            tex.replace(
                region: MTLRegionMake2D(0, 0, asset.width, asset.height),
                mipmapLevel: 0,
                withBytes: base,
                bytesPerRow: bytesPerRow
            )
        }
        kittyTextureCache[key] = tex
        kittyTextureOrder.append(key)
        while kittyTextureOrder.count > 64 {
            let evicted = kittyTextureOrder.removeFirst()
            kittyTextureCache.removeValue(forKey: evicted)
        }
        return tex
    }

    public func renderOffscreen(
        panes: [PaneSurfaceDescriptor],
        width: Int,
        height: Int,
        clearColor: VTColorRGB = VTColorRGB(r: 9, g: 11, b: 16)
    ) throws -> CGImage {
        let desc = MTLTextureDescriptor.texture2DDescriptor(
            pixelFormat: pixelFormat,
            width: width,
            height: height,
            mipmapped: false
        )
        desc.usage = [.renderTarget, .shaderRead]
        desc.storageMode = .shared
        guard let tex = device.makeTexture(descriptor: desc) else {
            throw NSError(domain: "PortalRender", code: 30, userInfo: [NSLocalizedDescriptionKey: "Failed to allocate offscreen MTLTexture"])
        }

        try renderPanes(panes, to: tex, clearColor: clearColor)

        let bytesPerRow = width * 4
        var bytes = [UInt8](repeating: 0, count: bytesPerRow * height)
        tex.getBytes(&bytes, bytesPerRow: bytesPerRow, from: MTLRegionMake2D(0, 0, width, height), mipmapLevel: 0)

        let space = CGColorSpaceCreateDeviceRGB()
        let bitmapInfo = CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue
        guard let provider = CGDataProvider(data: Data(bytes) as CFData),
              let image = CGImage(
                  width: width,
                  height: height,
                  bitsPerComponent: 8,
                  bitsPerPixel: 32,
                  bytesPerRow: bytesPerRow,
                  space: space,
                  bitmapInfo: CGBitmapInfo(rawValue: bitmapInfo),
                  provider: provider,
                  decode: nil,
                  shouldInterpolate: false,
                  intent: .defaultIntent
              ) else {
            throw NSError(domain: "PortalRender", code: 31, userInfo: [NSLocalizedDescriptionKey: "Failed to construct CGImage from Metal output"])
        }
        return image
    }

    public static func writePNG(_ image: CGImage, to url: URL) throws {
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        guard let dest = CGImageDestinationCreateWithURL(url as CFURL, UTType.png.identifier as CFString, 1, nil) else {
            throw NSError(domain: "PortalRender", code: 32, userInfo: [NSLocalizedDescriptionKey: "Failed to create PNG destination"])
        }
        CGImageDestinationAddImage(dest, image, nil)
        guard CGImageDestinationFinalize(dest) else {
            throw NSError(domain: "PortalRender", code: 33, userInfo: [NSLocalizedDescriptionKey: "Failed to finalize PNG output"])
        }
    }

    private func emitString(_ text: String, originX: Float, originY: Float, color: SIMD4<Float>, bold: Bool, into glyphs: inout [GlyphInstance]) {
        var x = originX
        for ch in text {
            let s = String(ch)
            let isWide = s.unicodeScalars.first.map { $0.value >= 0x1100 && ($0.value <= 0x115F || $0.value >= 0x2E80) } ?? false
            emitCellGlyph(text: s, x: x, y: originY, bold: bold, italic: false, isWide: isWide, color: color, into: &glyphs)
            x += shaper.cellWidth * (isWide ? 2.0 : 1.0)
        }
    }

    private func emitCellGlyph(
        text: String,
        x: Float,
        y: Float,
        bold: Bool,
        italic: Bool,
        isWide: Bool,
        color: SIMD4<Float>,
        into glyphs: inout [GlyphInstance]
    ) {
        let key = GlyphAtlasTextures.GlyphCacheKey(
            text: text,
            fontSize: Int((shaper.fontSize * 10).rounded()),
            scaleMilli: Int((shaper.scale * 1000).rounded()),
            bold: bold,
            italic: italic,
            isWide: isWide
        )
        guard let entry = atlas.entry(for: key, rasterize: {
            shaper.rasterize(text: text, bold: bold, italic: italic, isWide: isWide)
        }) else {
            return
        }
        glyphs.append(GlyphInstance(
            rect: SIMD4<Float>(x + entry.bearingX, y + entry.bearingY, entry.width, entry.height),
            uvRect: entry.uvRect,
            color: color,
            isColor: entry.isColor ? 1 : 0
        ))
    }

    /// Computes `TerminalRenderFlags` matching Rex 1.0.2-2521 `Shaders.msl`.
    public static func computeRenderFlags(for panes: [PaneSurfaceDescriptor]) -> UInt32 {
        var flags: UInt32 = 0
        if panes.contains(where: \.automaticPadding) {
            flags |= TerminalRenderFlags.automaticPadding
        }
        let anySelected = panes.contains { pane in
            pane.frame.rowData.contains { row in row.cells.contains(where: \.selected) }
        }
        if !anySelected {
            flags |= TerminalRenderFlags.noSelection
        }
        return flags
    }

    /// Prevents single-column edge accents from bleeding into horizontal pane padding
    /// by checking vertical continuation and preferring a continuous interior run
    /// (matching Rex 1.0.2-2521 `Shaders.msl`).
    public static func resolveAutomaticPaddingColor(
        rowIndex: Int,
        isLeftEdge: Bool,
        rows: [VTRenderRow]
    ) -> VTColorRGB? {
        guard rows.indices.contains(rowIndex) else { return nil }
        let cells = rows[rowIndex].cells
        guard !cells.isEmpty else { return nil }
        let edgeIdx = isLeftEdge ? 0 : (cells.count - 1)
        let edgeBG = cells[edgeIdx].background

        if cells.count >= 3 {
            let step = isLeftEdge ? 1 : -1
            let continuesAbove = rowIndex > 0 && rows[rowIndex - 1].cells.indices.contains(edgeIdx)
                && rows[rowIndex - 1].cells[edgeIdx].background == edgeBG
            let continuesBelow = rowIndex + 1 < rows.count && rows[rowIndex + 1].cells.indices.contains(edgeIdx)
                && rows[rowIndex + 1].cells[edgeIdx].background == edgeBG
            if !continuesAbove && !continuesBelow,
               cells[edgeIdx + step].background == cells[edgeIdx + 2 * step].background {
                return cells[edgeIdx + step].background
            }
        }
        return edgeBG
    }

    /// Geometric rendering for Unicode box-drawing and block elements so
    /// borders join seamlessly across adjacent terminal cells.
    private func emitGeometricGlyph(
        codepoint: UInt32,
        x: Float, y: Float, w: Float, h: Float,
        color: SIMD4<Float>,
        into rects: inout [ColorRectInstance]
    ) -> Bool {
        let t = max(1.0, Float(shaper.scale) * 0.9)
        let cx = x + (w - t) * 0.5
        let cy = y + (h - t) * 0.5

        switch codepoint {
        case 0x2500: // ─
            rects.append(ColorRectInstance(x: x, y: cy, width: w, height: t, color: color))
            return true
        case 0x2502: // │
            rects.append(ColorRectInstance(x: cx, y: y, width: t, height: h, color: color))
            return true
        case 0x250C, 0x256D: // ┌ ╭
            rects.append(ColorRectInstance(x: cx, y: cy, width: w - (cx - x), height: t, color: color))
            rects.append(ColorRectInstance(x: cx, y: cy, width: t, height: h - (cy - y), color: color))
            return true
        case 0x2510, 0x256E: // ┐ ╮
            rects.append(ColorRectInstance(x: x, y: cy, width: (cx - x) + t, height: t, color: color))
            rects.append(ColorRectInstance(x: cx, y: cy, width: t, height: h - (cy - y), color: color))
            return true
        case 0x2514, 0x2570: // └ ╰
            rects.append(ColorRectInstance(x: cx, y: cy, width: w - (cx - x), height: t, color: color))
            rects.append(ColorRectInstance(x: cx, y: y, width: t, height: (cy - y) + t, color: color))
            return true
        case 0x2518, 0x256F: // ┘ ╯
            rects.append(ColorRectInstance(x: x, y: cy, width: (cx - x) + t, height: t, color: color))
            rects.append(ColorRectInstance(x: cx, y: y, width: t, height: (cy - y) + t, color: color))
            return true
        case 0x251C: // ├
            rects.append(ColorRectInstance(x: cx, y: y, width: t, height: h, color: color))
            rects.append(ColorRectInstance(x: cx, y: cy, width: w - (cx - x), height: t, color: color))
            return true
        case 0x2524: // ┤
            rects.append(ColorRectInstance(x: cx, y: y, width: t, height: h, color: color))
            rects.append(ColorRectInstance(x: x, y: cy, width: (cx - x) + t, height: t, color: color))
            return true
        case 0x252C: // ┬
            rects.append(ColorRectInstance(x: x, y: cy, width: w, height: t, color: color))
            rects.append(ColorRectInstance(x: cx, y: cy, width: t, height: h - (cy - y), color: color))
            return true
        case 0x2534: // ┴
            rects.append(ColorRectInstance(x: x, y: cy, width: w, height: t, color: color))
            rects.append(ColorRectInstance(x: cx, y: y, width: t, height: (cy - y) + t, color: color))
            return true
        case 0x253C: // ┼
            rects.append(ColorRectInstance(x: x, y: cy, width: w, height: t, color: color))
            rects.append(ColorRectInstance(x: cx, y: y, width: t, height: h, color: color))
            return true
        case 0x2588: // █
            rects.append(ColorRectInstance(x: x, y: y, width: w, height: h, color: color))
            return true
        case 0x2580: // ▀
            rects.append(ColorRectInstance(x: x, y: y, width: w, height: h * 0.5, color: color))
            return true
        case 0x2584: // ▄
            rects.append(ColorRectInstance(x: x, y: y + h * 0.5, width: w, height: h * 0.5, color: color))
            return true
        case 0x2591: // ░
            rects.append(ColorRectInstance(x: x, y: y, width: w, height: h, color: SIMD4<Float>(color.x, color.y, color.z, color.w * 0.25)))
            return true
        case 0x2592: // ▒
            rects.append(ColorRectInstance(x: x, y: y, width: w, height: h, color: SIMD4<Float>(color.x, color.y, color.z, color.w * 0.50)))
            return true
        case 0x2593: // ▓
            rects.append(ColorRectInstance(x: x, y: y, width: w, height: h, color: SIMD4<Float>(color.x, color.y, color.z, color.w * 0.75)))
            return true
        default:
            return false
        }
    }
}
