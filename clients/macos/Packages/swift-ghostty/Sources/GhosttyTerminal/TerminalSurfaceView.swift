import AppKit
import Metal
import QuartzCore
import GhosttyVT
import GhosttyRender

@MainActor
public final class TerminalSurfaceView: NSView, @preconcurrency NSTextInputClient {
    public let surface: TerminalSurface
    private var renderer: MetalTerminalRenderer?
    private let metalLayer = CAMetalLayer()
    private var latestFrame: VTRenderFrame?
    private var markedTextStorage = NSMutableAttributedString()
    private var markedRangeStorage = NSRange(location: NSNotFound, length: 0)
    private var selectedRangeStorage = NSRange(location: 0, length: 0)
    private var lastGridSize: (UInt16, UInt16) = (80, 24)

    public var isActivePane: Bool = true {
        didSet { needsDraw() }
    }

    public var panePaddingX: CGFloat = 16 {
        didSet {
            if abs(oldValue - panePaddingX) > 0.1 { needsLayout = true; needsDraw() }
        }
    }

    public var panePaddingY: CGFloat = 12 {
        didSet {
            if abs(oldValue - panePaddingY) > 0.1 { needsLayout = true; needsDraw() }
        }
    }

    public var minimumContrast: Float = 1.0 {
        didSet {
            renderer?.minimumContrast = minimumContrast
            needsDraw()
        }
    }

    public var inactiveContentOpacity: CGFloat = 0.92 {
        didSet {
            alphaValue = isActivePane ? 1.0 : inactiveContentOpacity
        }
    }

    public var currentTheme: PortalTheme {
        didSet {
            renderer?.theme = currentTheme
            surface.setDefaultTheme(currentTheme)
            needsDraw()
        }
    }

    public var onKeyEvent: ((NSEvent) -> Bool)?

    public init(surface: TerminalSurface, theme: PortalTheme = .portalObsidian) {
        self.surface = surface
        self.currentTheme = theme
        super.init(frame: .zero)

        wantsLayer = true
        setAccessibilityElement(true)
        setAccessibilityRole(.group)
        setAccessibilityIdentifier("portal.terminal.surface.\(surface.blockID)")
        metalLayer.device = MTLCreateSystemDefaultDevice()
        metalLayer.pixelFormat = .bgra8Unorm
        metalLayer.framebufferOnly = false
        metalLayer.isOpaque = true
        metalLayer.contentsScale = NSScreen.main?.backingScaleFactor ?? 2.0
        layer = metalLayer

        self.renderer = try? MetalTerminalRenderer(
            device: metalLayer.device,
            theme: theme,
            scale: metalLayer.contentsScale
        )
        if let renderer {
            surface.setDefaultTheme(renderer.theme)
        }

        surface.onFrameReady = { [weak self] frame in
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.latestFrame = frame
                self.needsDraw()
            }
        }
        self.latestFrame = surface.snapshotFrame()
    }

    public func updateTypography(fontFamily: String, fontSize: CGFloat, theme: PortalTheme) {
        currentTheme = theme
        guard let dev = metalLayer.device else { return }
        if let updated = try? MetalTerminalRenderer(
            device: dev,
            theme: theme,
            fontFamily: fontFamily,
            fontSize: fontSize,
            scale: metalLayer.contentsScale
        ) {
            updated.minimumContrast = minimumContrast
            self.renderer = updated
            needsLayout = true
            needsDraw()
        }
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) is not supported")
    }

    public override var acceptsFirstResponder: Bool { true }

    public override func layout() {
        super.layout()
        let scale = window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
        metalLayer.contentsScale = scale
        let drawableSize = CGSize(width: max(1, bounds.width * scale), height: max(1, bounds.height * scale))
        metalLayer.drawableSize = drawableSize

        if let renderer {
            let padX: CGFloat = panePaddingX
            let padY: CGFloat = panePaddingY
            let cellW = max(1, CGFloat(renderer.shaper.cellWidth))
            let cellH = max(1, CGFloat(renderer.shaper.cellHeight))
            let cols = UInt16(max(4, min(500, Int((drawableSize.width - padX * 2) / cellW))))
            let rows = UInt16(max(2, min(300, Int((drawableSize.height - padY * 2) / cellH))))
            if (cols, rows) != lastGridSize {
                lastGridSize = (cols, rows)
                surface.resize(cols: cols, rows: rows, cellWidthPx: UInt32(cellW), cellHeightPx: UInt32(cellH))
            }
        }
        needsDraw()
    }

    public func needsDraw() {
        alphaValue = isActivePane ? 1.0 : inactiveContentOpacity
        guard let renderer,
              let frame = latestFrame ?? surface.snapshotFrame(),
              let drawable = metalLayer.nextDrawable() else {
            return
        }
        let cw = CGFloat(renderer.shaper.cellWidth)
        let ch = CGFloat(renderer.shaper.cellHeight)
        let curRect = CGRect(
            x: panePaddingX + CGFloat(frame.cursor.x) * cw,
            y: panePaddingY + CGFloat(frame.cursor.y) * ch,
            width: cw,
            height: ch
        )
        let fx = surface.cursorTimeline.update(cursorRect: curRect, at: CACurrentMediaTime())
        try? renderer.render(
            frame: frame,
            to: drawable.texture,
            paddingX: Float(panePaddingX),
            paddingY: Float(panePaddingY),
            cursorEffect: fx,
            preedit: surface.preedit,
            isActive: isActivePane,
            kittyGraphics: surface.currentKittySnapshot()
        )
        drawable.present()
    }

    public override func keyDown(with event: NSEvent) {
        if let onKeyEvent, onKeyEvent(event) {
            return
        }
        interpretKeyEvents([event])
    }

    public override func scrollWheel(with event: NSEvent) {
        let delta = Int64((event.scrollingDeltaY * (event.hasPreciseScrollingDeltas ? 0.25 : 1.0)).rounded())
        if delta != 0 {
            surface.scrollDelta(-delta)
        }
    }

    // MARK: - NSTextInputClient

    public func insertText(_ string: Any, replacementRange: NSRange) {
        let text: String
        if let attr = string as? NSAttributedString {
            text = attr.string
        } else if let str = string as? String {
            text = str
        } else {
            return
        }
        unmarkText()
        if !text.isEmpty {
            surface.sendText(text)
        }
    }

    public func setMarkedText(_ string: Any, selectedRange: NSRange, replacementRange: NSRange) {
        let text: String
        if let attr = string as? NSAttributedString {
            text = attr.string
            markedTextStorage = NSMutableAttributedString(attributedString: attr)
        } else if let str = string as? String {
            text = str
            markedTextStorage = NSMutableAttributedString(string: str)
        } else {
            return
        }
        markedRangeStorage = NSRange(location: 0, length: (text as NSString).length)
        selectedRangeStorage = selectedRange
        surface.updatePreedit(text, selectedRange: selectedRange)
    }

    public func unmarkText() {
        markedTextStorage = NSMutableAttributedString()
        markedRangeStorage = NSRange(location: NSNotFound, length: 0)
        surface.updatePreedit(nil)
    }

    public func selectedRange() -> NSRange { selectedRangeStorage }
    public func markedRange() -> NSRange { markedRangeStorage }
    public func hasMarkedText() -> Bool { markedRangeStorage.location != NSNotFound }

    public func attributedSubstring(forProposedRange range: NSRange, actualRange: NSRangePointer?) -> NSAttributedString? {
        nil
    }

    public func validAttributesForMarkedText() -> [NSAttributedString.Key] {
        [.underlineStyle, .backgroundColor, .foregroundColor]
    }

    public func firstRect(forCharacterRange range: NSRange, actualRange: NSRangePointer?) -> NSRect {
        guard let window, let renderer, let frame = latestFrame else { return .zero }
        let scale = metalLayer.contentsScale
        let x = (16.0 + CGFloat(frame.cursor.x) * CGFloat(renderer.shaper.cellWidth)) / scale
        let y = bounds.height - (12.0 + CGFloat(frame.cursor.y + 1) * CGFloat(renderer.shaper.cellHeight)) / scale
        let localRect = NSRect(x: x, y: y, width: CGFloat(renderer.shaper.cellWidth) / scale, height: CGFloat(renderer.shaper.cellHeight) / scale)
        return window.convertToScreen(convert(localRect, to: nil))
    }

    public func characterIndex(for point: NSPoint) -> Int { 0 }

    public override func doCommand(by selector: Selector) {
        switch selector {
        case #selector(insertNewline(_:)):
            surface.sendText("\r")
        case #selector(deleteBackward(_:)):
            surface.sendText("\u{7F}")
        case #selector(insertTab(_:)):
            surface.sendText("\t")
        case #selector(cancelOperation(_:)):
            surface.sendText("\u{1B}")
        case #selector(moveUp(_:)):
            surface.sendText("\u{1B}[A")
        case #selector(moveDown(_:)):
            surface.sendText("\u{1B}[B")
        case #selector(moveRight(_:)):
            surface.sendText("\u{1B}[C")
        case #selector(moveLeft(_:)):
            surface.sendText("\u{1B}[D")
        default:
            break
        }
    }
}
