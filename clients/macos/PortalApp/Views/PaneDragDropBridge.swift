import AppKit
import ClientCore
import GhosttyRender
import GhosttyTerminal
import SwiftUI
import UniformTypeIdentifiers

extension NSPasteboard.PasteboardType {
    static let portalDragItems = NSPasteboard.PasteboardType(PortalDragPasteboardIdentifiers.dragItems)
    static let portalPaneDrag = NSPasteboard.PasteboardType(PortalDragPasteboardIdentifiers.paneDrag)
}

// MARK: - Drag Preview Images (Rex Demo Visual Parity)

@MainActor
enum PortalDragPreviewRenderer {
    /// Matches Rex's `06-crosshost-drag-drop.png` preview: crisp document icon + dark pill filename label.
    static func makeFilePreview(fileName: String, isDirectory: Bool = false) -> NSImage {
        let font = NSFont.systemFont(ofSize: 12, weight: .medium)
        let attrs: [NSAttributedString.Key: Any] = [
            .font: font,
            .foregroundColor: NSColor.white,
        ]
        let textSize = (fileName as NSString).size(withAttributes: attrs)
        let iconSize: CGFloat = 22
        let spacing: CGFloat = 7
        let pillPadX: CGFloat = 10
        let pillH: CGFloat = 24
        let pillW = ceil(textSize.width) + pillPadX * 2
        let totalW = iconSize + spacing + pillW + 4
        let totalH = max(iconSize, pillH) + 4

        let image = NSImage(size: NSSize(width: totalW, height: totalH), flipped: false) { _ in
            // Folded-corner white document icon (or folder icon for directories)
            let iconRect = NSRect(x: 2, y: (totalH - iconSize) / 2, width: iconSize, height: iconSize)
            if isDirectory {
                let folderColor = NSColor(srgbRed: 0.28, green: 0.56, blue: 0.96, alpha: 1.0)
                let symbolCfg = NSImage.SymbolConfiguration(pointSize: 18, weight: .medium)
                if let sym = NSImage(systemSymbolName: "folder.fill", accessibilityDescription: nil)?
                    .withSymbolConfiguration(symbolCfg) {
                    sym.isTemplate = true
                    folderColor.set()
                    sym.draw(in: iconRect)
                }
            } else {
                let docPath = NSBezierPath(roundedRect: NSRect(x: iconRect.minX + 2, y: iconRect.minY + 1, width: iconRect.width - 4, height: iconRect.height - 2), xRadius: 3, yRadius: 3)
                NSColor(white: 0.93, alpha: 1.0).setFill()
                docPath.fill()
                NSColor(white: 0.65, alpha: 1.0).setStroke()
                docPath.lineWidth = 0.75
                docPath.stroke()

                let lower = fileName.lowercased()
                let glyphName: String
                if lower.hasSuffix(".png") || lower.hasSuffix(".jpg") || lower.hasSuffix(".jpeg") || lower.hasSuffix(".gif") || lower.hasSuffix(".bmp") || lower.hasSuffix(".tiff") {
                    glyphName = "photo"
                } else if lower.hasSuffix(".zip") || lower.hasSuffix(".tar") || lower.hasSuffix(".gz") {
                    glyphName = "doc.zipper"
                } else {
                    glyphName = "doc.text"
                }
                if let inner = NSImage(systemSymbolName: glyphName, accessibilityDescription: nil) {
                    let innerRect = iconRect.insetBy(dx: 5, dy: 5)
                    inner.draw(in: innerRect, from: .zero, operation: .sourceOver, fraction: 0.75)
                }
            }

            // Dark rounded filename pill
            let pillRect = NSRect(x: iconSize + spacing, y: (totalH - pillH) / 2, width: pillW, height: pillH)
            let pillPath = NSBezierPath(roundedRect: pillRect, xRadius: pillH / 2, yRadius: pillH / 2)
            NSColor(srgbRed: 0.09, green: 0.10, blue: 0.14, alpha: 0.94).setFill()
            pillPath.fill()
            NSColor(white: 1.0, alpha: 0.18).setStroke()
            pillPath.lineWidth = 1.0
            pillPath.stroke()

            let textPoint = NSPoint(x: pillRect.minX + pillPadX, y: pillRect.minY + (pillH - textSize.height) / 2)
            (fileName as NSString).draw(at: textPoint, withAttributes: attrs)
            return true
        }
        return image
    }

    /// Floating dark grab pill used when dragging a pane header between splits.
    static func makePaneGrabPill(title: String, isNonTerminal: Bool) -> NSImage {
        let font = NSFont.systemFont(ofSize: 12, weight: .semibold)
        let attrs: [NSAttributedString.Key: Any] = [
            .font: font,
            .foregroundColor: NSColor.white,
        ]
        let trimmed = title.count > 36 ? String(title.prefix(35)) + "…" : title
        let textSize = (trimmed as NSString).size(withAttributes: attrs)
        let padX: CGFloat = 12
        let iconW: CGFloat = 14
        let spacing: CGFloat = 6
        let h: CGFloat = 30
        let w = ceil(textSize.width) + padX * 2 + iconW + spacing + 8

        let image = NSImage(size: NSSize(width: w, height: h), flipped: false) { _ in
            let pillRect = NSRect(x: 2, y: 2, width: w - 4, height: h - 4)
            let path = NSBezierPath(roundedRect: pillRect, xRadius: 9, yRadius: 9)
            NSColor(srgbRed: 0.10, green: 0.12, blue: 0.17, alpha: 0.96).setFill()
            path.fill()
            NSColor(srgbRed: 0.37, green: 0.61, blue: 1.0, alpha: 0.65).setStroke()
            path.lineWidth = 1.25
            path.stroke()

            let symName = isNonTerminal ? "dot.square" : "terminal"
            if let sym = NSImage(systemSymbolName: symName, accessibilityDescription: nil) {
                let symRect = NSRect(x: pillRect.minX + padX, y: pillRect.minY + (pillRect.height - 13) / 2, width: 13, height: 13)
                sym.draw(in: symRect, from: .zero, operation: .sourceOver, fraction: 0.85)
            }

            let textPt = NSPoint(
                x: pillRect.minX + padX + iconW + spacing,
                y: pillRect.minY + (pillRect.height - textSize.height) / 2
            )
            (trimmed as NSString).draw(at: textPt, withAttributes: attrs)
            return true
        }
        return image
    }
}

// MARK: - File Promise Delegate (Dragging out of `fs.browser` directly into macOS Finder)

private final class PromiseCallbackBox: @unchecked Sendable {
    let handler: (Error?) -> Void
    init(_ handler: @escaping (Error?) -> Void) { self.handler = handler }
}

final class FSBrowserFilePromiseDelegate: NSObject, NSFilePromiseProviderDelegate, @unchecked Sendable {
    let fileName: String
    let isDirectory: Bool
    let writer: @Sendable (URL) async throws -> Void

    init(fileName: String, isDirectory: Bool, writer: @escaping @Sendable (URL) async throws -> Void) {
        self.fileName = fileName
        self.isDirectory = isDirectory
        self.writer = writer
    }

    func filePromiseProvider(_ filePromiseProvider: NSFilePromiseProvider, fileNameForType fileType: String) -> String {
        fileName
    }

    func filePromiseProvider(
        _ filePromiseProvider: NSFilePromiseProvider,
        writePromiseTo url: URL,
        completionHandler: @escaping (Error?) -> Void
    ) {
        let writerFn = writer
        let box = PromiseCallbackBox(completionHandler)
        Task.detached {
            do {
                try await writerFn(url)
                box.handler(nil)
            } catch {
                box.handler(error)
            }
        }
    }
}

// MARK: - Per-Pane Interactive AppKit Host (`NSDraggingDestination` + `NSDraggingSource`)

@MainActor
final class PaneInteractiveHostNSView: NSView, NSDraggingSource {
    let paneID: String
    let isFSBrowser: Bool
    let surfaceView: TerminalSurfaceView
    weak var controller: AppController?

    private var mouseDownPoint: NSPoint?
    private var dragStarted = false
    private var activePromiseDelegates: [FSBrowserFilePromiseDelegate] = []

    init(paneID: String, isFSBrowser: Bool, surfaceView: TerminalSurfaceView, controller: AppController?) {
        self.paneID = paneID
        self.isFSBrowser = isFSBrowser
        self.surfaceView = surfaceView
        self.controller = controller
        super.init(frame: .zero)

        surfaceView.translatesAutoresizingMaskIntoConstraints = false
        addSubview(surfaceView)
        NSLayoutConstraint.activate([
            surfaceView.leadingAnchor.constraint(equalTo: leadingAnchor),
            surfaceView.trailingAnchor.constraint(equalTo: trailingAnchor),
            surfaceView.topAnchor.constraint(equalTo: topAnchor),
            surfaceView.bottomAnchor.constraint(equalTo: bottomAnchor),
        ])

        registerForDraggedTypes([.fileURL, .string, .portalDragItems, .portalPaneDrag])
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) is not supported")
    }

    private func cellPoint(from draggingInfo: NSDraggingInfo) -> DropCell {
        let pt = convert(draggingInfo.draggingLocation, from: nil)
        let topDownY = max(0, bounds.height - pt.y)
        let scale = window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
        let approxCellW = max(6.0, 15.6 / scale)
        let approxCellH = max(12.0, 32.0 / scale)
        let col = max(0, Int((pt.x - surfaceView.panePaddingX) / approxCellW))
        let row = max(0, Int((topDownY - surfaceView.panePaddingY) / approxCellH))
        return DropCell(x: col, y: row)
    }

    private func dropZonePosition(from draggingInfo: NSDraggingInfo) -> DropZonePosition {
        let pt = convert(draggingInfo.draggingLocation, from: nil)
        let nx = Double(pt.x / max(1, bounds.width))
        let topDownY = bounds.height - pt.y
        let ny = Double(topDownY / max(1, bounds.height))
        return BlockDrop.computeDropZone(normalizedX: nx, normalizedY: ny)
    }

    private func decodeDragPayload(from pasteboard: NSPasteboard) -> PortalDragPayload? {
        guard let data = pasteboard.data(forType: .portalDragItems) else { return nil }
        return try? JSONDecoder().decode(PortalDragPayload.self, from: data)
    }

    private func decodePaneDragPayload(from pasteboard: NSPasteboard) -> PortalPaneDragPayload? {
        guard let data = pasteboard.data(forType: .portalPaneDrag) else { return nil }
        return try? JSONDecoder().decode(PortalPaneDragPayload.self, from: data)
    }

    // MARK: NSDraggingDestination

    override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
        let pb = sender.draggingPasteboard
        if let panePayload = decodePaneDragPayload(from: pb) {
            if panePayload.paneID != paneID {
                let pos = dropZonePosition(from: sender)
                controller?.store.activePaneDragID = panePayload.paneID
                controller?.store.activePaneDragTitle = panePayload.title
                controller?.store.activePaneDragZone = PaneDropZone(targetPaneID: paneID, position: pos)
                return .move
            }
            return []
        }

        if let dragPayload = decodeDragPayload(from: pb) {
            controller?.store.activeDropTargetPaneID = paneID
            let sameHost = dragPayload.sourceHostID != nil && dragPayload.sourceHostID == controller?.store.activeHostID
            return sameHost ? .copy : .copy // Always displays green '+' copy badge on cross-host drops
        }

        if pb.canReadObject(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) {
            controller?.store.activeDropTargetPaneID = paneID
            return .copy
        }
        if pb.canReadObject(forClasses: [NSString.self], options: nil) {
            controller?.store.activeDropTargetPaneID = paneID
            return .copy
        }
        return []
    }

    override func draggingUpdated(_ sender: NSDraggingInfo) -> NSDragOperation {
        let pb = sender.draggingPasteboard
        if let panePayload = decodePaneDragPayload(from: pb), panePayload.paneID != paneID {
            let pos = dropZonePosition(from: sender)
            controller?.store.activePaneDragZone = PaneDropZone(targetPaneID: paneID, position: pos)
            return .move
        }
        if pb.types?.contains(.portalDragItems) == true {
            controller?.store.activeDropTargetPaneID = paneID
            return .copy
        }
        if pb.canReadObject(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) {
            controller?.store.activeDropTargetPaneID = paneID
            return .copy
        }
        if pb.canReadObject(forClasses: [NSString.self], options: nil) {
            controller?.store.activeDropTargetPaneID = paneID
            return .copy
        }
        return []
    }

    override func draggingExited(_ sender: NSDraggingInfo?) {
        if controller?.store.activeDropTargetPaneID == paneID {
            controller?.store.activeDropTargetPaneID = nil
        }
        if controller?.store.activePaneDragZone?.targetPaneID == paneID {
            controller?.store.activePaneDragZone = nil
        }
    }

    override func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
        let pb = sender.draggingPasteboard
        let cell = cellPoint(from: sender)
        defer {
            controller?.store.activeDropTargetPaneID = nil
            controller?.store.activePaneDragZone = nil
            controller?.store.activePaneDragID = nil
            controller?.store.activePaneDragTitle = nil
        }

        if let panePayload = decodePaneDragPayload(from: pb), panePayload.paneID != paneID {
            let pos = dropZonePosition(from: sender)
            return controller?.store.movePane(sourceID: panePayload.paneID, targetID: paneID, position: pos) ?? false
        }

        if let dragPayload = decodeDragPayload(from: pb) {
            controller?.handlePortalBlockDrop(dragPayload, onto: paneID, at: cell)
            return true
        }

        if let urls = pb.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL],
           !urls.isEmpty {
            controller?.handleDroppedFiles(urls, onto: paneID, at: cell)
            return true
        }

        if let text = pb.string(forType: .string), !text.isEmpty {
            controller?.handleDroppedText(DroppedText(text: text), onto: paneID, at: cell)
            return true
        }

        return false
    }

    // MARK: NSDraggingSource (for `fs.browser` blocks)

    override func mouseDown(with event: NSEvent) {
        if isFSBrowser {
            mouseDownPoint = convert(event.locationInWindow, from: nil)
            dragStarted = false
        }
        super.mouseDown(with: event)
    }

    override func mouseDragged(with event: NSEvent) {
        guard isFSBrowser, !dragStarted, let start = mouseDownPoint else {
            super.mouseDragged(with: event)
            return
        }
        let current = convert(event.locationInWindow, from: nil)
        let dx = current.x - start.x
        let dy = current.y - start.y
        guard hypot(dx, dy) >= 5.0 else {
            super.mouseDragged(with: event)
            return
        }
        dragStarted = true
        let topDownY = max(0, bounds.height - start.y)
        let scale = window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
        let cell = DropCell(
            x: max(0, Int((start.x - surfaceView.panePaddingX) / max(6.0, 15.6 / scale))),
            y: max(0, Int((topDownY - surfaceView.panePaddingY) / max(12.0, 32.0 / scale)))
        )
        Task { @MainActor [weak self] in
            guard let self, let controller = self.controller else { return }
            guard let payload = await controller.prepareFSBrowserDrag(blockID: self.paneID, at: cell),
                  let first = payload.items.first else {
                return
            }
            let fileName = first.name ?? first.path.map { ($0 as NSString).lastPathComponent } ?? "item"
            let isDir = (first.kind == "directory" || first.mime == "inode/directory")
            let utType = UTType(filenameExtension: (fileName as NSString).pathExtension) ?? (isDir ? .folder : .data)

            let promiseDelegate = FSBrowserFilePromiseDelegate(fileName: fileName, isDirectory: isDir) { destURL in
                try await controller.writePromisedFile(from: payload, itemIndex: 0, to: destURL)
            }
            self.activePromiseDelegates = [promiseDelegate]

            let promiseProvider = NSFilePromiseProvider(fileType: utType.identifier, delegate: promiseDelegate)
            let pbItem = NSPasteboardItem()
            if let encoded = try? JSONEncoder().encode(payload) {
                pbItem.setData(encoded, forType: .portalDragItems)
            }

            let preview = PortalDragPreviewRenderer.makeFilePreview(fileName: fileName, isDirectory: isDir)
            let frame = NSRect(origin: NSPoint(x: current.x - 16, y: current.y - preview.size.height / 2), size: preview.size)

            let dragItem = NSDraggingItem(pasteboardWriter: promiseProvider)
            dragItem.setDraggingFrame(frame, contents: preview)

            let metaItem = NSDraggingItem(pasteboardWriter: pbItem)
            metaItem.setDraggingFrame(frame, contents: preview)

            let session = self.beginDraggingSession(with: [metaItem, dragItem], event: event, source: self)
            session.animatesToStartingPositionsOnCancelOrFail = true
        }
    }

    override func mouseUp(with event: NSEvent) {
        mouseDownPoint = nil
        dragStarted = false
        super.mouseUp(with: event)
    }

    func draggingSession(_ session: NSDraggingSession, sourceOperationMaskFor context: NSDraggingContext) -> NSDragOperation {
        context == .outsideApplication ? .copy : [.copy, .move]
    }

    func draggingSession(_ session: NSDraggingSession, endedAt screenPoint: NSPoint, operation: NSDragOperation) {
        activePromiseDelegates.removeAll()
        controller?.store.activeDropTargetPaneID = nil
    }
}

// MARK: - Pane Header Drag Handle (Floating Dark Grab Pill + Closed-Hand Cursor)

struct PaneHeaderDragHandle: NSViewRepresentable {
    let paneID: String
    let title: String
    let isNonTerminal: Bool
    let controller: AppController

    func makeNSView(context: Context) -> PaneHeaderDragSourceNSView {
        let view = PaneHeaderDragSourceNSView()
        view.paneID = paneID
        view.title = title
        view.isNonTerminal = isNonTerminal
        view.controller = controller
        return view
    }

    func updateNSView(_ nsView: PaneHeaderDragSourceNSView, context: Context) {
        nsView.paneID = paneID
        nsView.title = title
        nsView.isNonTerminal = isNonTerminal
        nsView.controller = controller
    }
}

@MainActor
final class PaneHeaderDragSourceNSView: NSView, NSDraggingSource {
    var paneID: String = ""
    var title: String = ""
    var isNonTerminal: Bool = false
    weak var controller: AppController?

    private var mouseDownPoint: NSPoint?
    private var dragging = false

    override func resetCursorRects() {
        addCursorRect(bounds, cursor: dragging ? .closedHand : .openHand)
    }

    override func mouseDown(with event: NSEvent) {
        mouseDownPoint = convert(event.locationInWindow, from: nil)
        dragging = false
        Task { [weak self] in
            guard let self, let controller = self.controller else { return }
            await controller.focusPane(blockID: self.paneID)
        }
    }

    override func mouseDragged(with event: NSEvent) {
        guard !dragging, let start = mouseDownPoint, let controller else { return }
        let cur = convert(event.locationInWindow, from: nil)
        guard hypot(cur.x - start.x, cur.y - start.y) >= 4.0 else { return }
        guard let sid = controller.store.activeSessionID,
              let wid = controller.store.activeWindow?.id else { return }

        dragging = true
        NSCursor.closedHand.set()
        controller.store.activePaneDragID = paneID
        controller.store.activePaneDragTitle = title

        let payload = PortalPaneDragPayload(sessionID: sid, windowID: wid, paneID: paneID, title: title)
        let pbItem = NSPasteboardItem()
        if let data = try? JSONEncoder().encode(payload) {
            pbItem.setData(data, forType: .portalPaneDrag)
        }
        let preview = PortalDragPreviewRenderer.makePaneGrabPill(title: title, isNonTerminal: isNonTerminal)
        let dragItem = NSDraggingItem(pasteboardWriter: pbItem)
        dragItem.setDraggingFrame(
            NSRect(x: cur.x - preview.size.width / 2, y: cur.y - preview.size.height / 2, width: preview.size.width, height: preview.size.height),
            contents: preview
        )
        let session = beginDraggingSession(with: [dragItem], event: event, source: self)
        session.animatesToStartingPositionsOnCancelOrFail = true
    }

    override func mouseUp(with event: NSEvent) {
        mouseDownPoint = nil
        dragging = false
        NSCursor.arrow.set()
    }

    func draggingSession(_ session: NSDraggingSession, sourceOperationMaskFor context: NSDraggingContext) -> NSDragOperation {
        context == .withinApplication ? .move : []
    }

    func draggingSession(_ session: NSDraggingSession, endedAt screenPoint: NSPoint, operation: NSDragOperation) {
        dragging = false
        NSCursor.arrow.set()
        controller?.store.activePaneDragID = nil
        controller?.store.activePaneDragTitle = nil
        controller?.store.activePaneDragZone = nil
    }
}
