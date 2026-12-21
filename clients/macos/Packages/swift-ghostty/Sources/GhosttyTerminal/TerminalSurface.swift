import Foundation
import GhosttyVT
import GhosttyRender

public final class TerminalSurface: @unchecked Sendable {
    public let blockID: String
    public var terminal: Terminal
    private let renderState: RenderState
    private let keyEncoder: KeyEncoder
    private let lock = NSLock()
    private let vtQueue: DispatchQueue

    public var cols: UInt16 {
        lock.lock(); defer { lock.unlock() }
        return terminal.cols
    }

    public var rows: UInt16 {
        lock.lock(); defer { lock.unlock() }
        return terminal.rows
    }

    public var title: String {
        lock.lock(); defer { lock.unlock() }
        return terminal.title
    }

    public var preedit: PreeditPlan?
    public var cursorTimeline = CursorEffectTimeline(style: .comet)
    public var onFrameReady: ((VTRenderFrame) -> Void)?
    public var onTitleChanged: ((String) -> Void)?
    public var onInputBytes: ((Data) -> Void)?
    public var onResizeRequest: ((UInt16, UInt16, UInt32, UInt32) -> Void)?

    public init(blockID: String, cols: UInt16 = 80, rows: UInt16 = 24) throws {
        self.blockID = blockID
        self.terminal = try Terminal(cols: cols, rows: rows)
        self.renderState = try RenderState()
        self.keyEncoder = try KeyEncoder()
        self.vtQueue = DispatchQueue(label: "dev.portal.vt.\(blockID)", qos: .userInteractive)
    }

    public func feedRaw(_ data: Data) {
        vtQueue.async { [weak self] in
            guard let self else { return }
            self.lock.lock()
            let prevTitle = self.terminal.title
            self.terminal.write(data)
            let newTitle = self.terminal.title
            let frame = try? self.renderState.captureFrame(from: self.terminal)
            self.lock.unlock()

            if newTitle != prevTitle {
                self.onTitleChanged?(newTitle)
            }
            if let frame {
                self.onFrameReady?(frame)
            }
        }
    }

    public func hydrateSnapshot(_ snapshotData: Data) throws {
        let decoded = try Terminal.decodeSnapshot(snapshotData)
        lock.lock()
        self.terminal = decoded
        let frame = try? self.renderState.captureFrame(from: self.terminal)
        lock.unlock()
        if let frame {
            onFrameReady?(frame)
        }
    }

    public func resize(cols: UInt16, rows: UInt16, cellWidthPx: UInt32, cellHeightPx: UInt32) {
        lock.lock()
        try? terminal.resize(cols: cols, rows: rows, cellWidthPx: cellWidthPx, cellHeightPx: cellHeightPx)
        let frame = try? renderState.captureFrame(from: terminal)
        lock.unlock()
        onResizeRequest?(cols, rows, cellWidthPx, cellHeightPx)
        if let frame {
            onFrameReady?(frame)
        }
    }

    public func snapshotFrame() -> VTRenderFrame? {
        lock.lock()
        defer { lock.unlock() }
        return try? renderState.captureFrame(from: terminal)
    }

    public func setDefaultTheme(_ theme: PortalTheme) {
        lock.lock()
        terminal.setDefaultColors(foreground: theme.foreground, background: theme.background, cursor: theme.cursor)
        lock.unlock()
    }

    public func plainText() -> String {
        lock.lock()
        defer { lock.unlock() }
        return (try? terminal.plainText()) ?? ""
    }

    public func sendText(_ text: String) {
        onInputBytes?(Data(text.utf8))
    }

    public func updatePreedit(_ text: String?, selectedRange: NSRange? = nil) {
        lock.lock()
        if let text, !text.isEmpty {
            let cx = Int(terminal.cursorX)
            let cy = Int(terminal.cursorY)
            preedit = PreeditPlan(anchorCol: cx, anchorRow: cy, text: text, selectedRange: selectedRange)
        } else {
            preedit = nil
        }
        let frame = try? renderState.captureFrame(from: terminal)
        lock.unlock()
        if let frame {
            onFrameReady?(frame)
        }
    }

    public func scrollDelta(_ rows: Int64) {
        lock.lock()
        terminal.scrollViewportDelta(rows)
        let frame = try? renderState.captureFrame(from: terminal)
        lock.unlock()
        if let frame {
            onFrameReady?(frame)
        }
    }
}

public enum LinkValidator {
    public static let allowedSchemes: Set<String> = ["http", "https", "mailto", "portal"]

    public static func isAllowed(_ url: URL) -> Bool {
        guard let scheme = url.scheme?.lowercased() else { return false }
        return allowedSchemes.contains(scheme)
    }
}
