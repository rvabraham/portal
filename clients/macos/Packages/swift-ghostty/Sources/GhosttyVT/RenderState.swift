import Foundation
import CGhosttyVT

public struct VTRenderCell: Equatable, Sendable {
    public let col: Int
    public let text: String
    public let codepoint: UInt32
    public let isWide: Bool
    public let isWideSpacerTail: Bool
    public let foreground: VTColorRGB
    public let background: VTColorRGB
    public let underlineColor: VTColorRGB?
    public let flags: VTStyleFlags
    public let selected: Bool

    public init(
        col: Int,
        text: String,
        codepoint: UInt32,
        isWide: Bool = false,
        isWideSpacerTail: Bool = false,
        foreground: VTColorRGB,
        background: VTColorRGB,
        underlineColor: VTColorRGB? = nil,
        flags: VTStyleFlags = [],
        selected: Bool = false
    ) {
        self.col = col
        self.text = text
        self.codepoint = codepoint
        self.isWide = isWide
        self.isWideSpacerTail = isWideSpacerTail
        self.foreground = foreground
        self.background = background
        self.underlineColor = underlineColor
        self.flags = flags
        self.selected = selected
    }
}

public struct VTRenderRow: Equatable, Sendable {
    public let viewportY: Int
    public let dirty: Bool
    public let cells: [VTRenderCell]

    public init(viewportY: Int, dirty: Bool, cells: [VTRenderCell]) {
        self.viewportY = viewportY
        self.dirty = dirty
        self.cells = cells
    }
}

public struct VTRenderCursor: Equatable, Sendable {
    public let visibleInViewport: Bool
    public let x: Int
    public let y: Int
    public let visible: Bool
    public let blinking: Bool
    public let wideTail: Bool
    public let passwordInput: Bool
    public let style: VTCursorStyle

    public init(
        visibleInViewport: Bool,
        x: Int,
        y: Int,
        visible: Bool,
        blinking: Bool,
        wideTail: Bool = false,
        passwordInput: Bool = false,
        style: VTCursorStyle = .block
    ) {
        self.visibleInViewport = visibleInViewport
        self.x = x
        self.y = y
        self.visible = visible
        self.blinking = blinking
        self.wideTail = wideTail
        self.passwordInput = passwordInput
        self.style = style
    }
}

public struct VTRenderFrame: Equatable, Sendable {
    public let cols: Int
    public let rows: Int
    public let background: VTColorRGB
    public let foreground: VTColorRGB
    public let cursorColor: VTColorRGB
    public let cursor: VTRenderCursor
    public let palette: [VTColorRGB]
    public let rowData: [VTRenderRow]

    public init(
        cols: Int,
        rows: Int,
        background: VTColorRGB,
        foreground: VTColorRGB,
        cursorColor: VTColorRGB,
        cursor: VTRenderCursor,
        palette: [VTColorRGB],
        rowData: [VTRenderRow]
    ) {
        self.cols = cols
        self.rows = rows
        self.background = background
        self.foreground = foreground
        self.cursorColor = cursorColor
        self.cursor = cursor
        self.palette = palette
        self.rowData = rowData
    }
}

public final class RenderState: @unchecked Sendable {
    private let state: GhosttyRenderState
    private let rowIterator: GhosttyRenderStateRowIterator
    private let rowCells: GhosttyRenderStateRowCells

    public init() throws {
        var s: GhosttyRenderState?
        var res = ghostty_render_state_new(nil, &s)
        guard res == GHOSTTY_SUCCESS, let state = s else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_render_state_new")
        }
        var ri: GhosttyRenderStateRowIterator?
        res = ghostty_render_state_row_iterator_new(nil, &ri)
        guard res == GHOSTTY_SUCCESS, let rowIterator = ri else {
            ghostty_render_state_free(state)
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_render_state_row_iterator_new")
        }
        var rc: GhosttyRenderStateRowCells?
        res = ghostty_render_state_row_cells_new(nil, &rc)
        guard res == GHOSTTY_SUCCESS, let rowCells = rc else {
            ghostty_render_state_row_iterator_free(rowIterator)
            ghostty_render_state_free(state)
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_render_state_row_cells_new")
        }
        self.state = state
        self.rowIterator = rowIterator
        self.rowCells = rowCells
    }

    deinit {
        ghostty_render_state_row_cells_free(rowCells)
        ghostty_render_state_row_iterator_free(rowIterator)
        ghostty_render_state_free(state)
    }

    public func captureFrame(from terminal: Terminal) throws -> VTRenderFrame {
        let updateRes = ghostty_render_state_update(state, terminal.handle)
        guard updateRes == GHOSTTY_SUCCESS else {
            throw GhosttyVTError.result(Int32(updateRes.rawValue), context: "ghostty_render_state_update")
        }

        var cols: UInt16 = 0
        var rows: UInt16 = 0
        _ = ghostty_render_state_get(state, GHOSTTY_RENDER_STATE_DATA_COLS, &cols)
        _ = ghostty_render_state_get(state, GHOSTTY_RENDER_STATE_DATA_ROWS, &rows)

        var colors = GhosttyRenderStateColors()
        ghostty_sized_init(&colors, MemoryLayout<GhosttyRenderStateColors>.size)
        _ = ghostty_render_state_get(state, GHOSTTY_RENDER_STATE_DATA_COLORS, &colors)

        let bg = VTColorRGB(colors.background)
        let fg = VTColorRGB(colors.foreground)
        let curColor = colors.cursor_has_value ? VTColorRGB(colors.cursor) : fg

        var palette: [VTColorRGB] = []
        palette.reserveCapacity(256)
        withUnsafeBytes(of: colors.palette) { raw in
            let buf = raw.bindMemory(to: GhosttyColorRgb.self)
            for i in 0..<min(256, buf.count) {
                palette.append(VTColorRGB(buf[i]))
            }
        }

        var cursorStruct = GhosttyRenderStateCursor()
        ghostty_sized_init(&cursorStruct, MemoryLayout<GhosttyRenderStateCursor>.size)
        _ = ghostty_render_state_get(state, GHOSTTY_RENDER_STATE_DATA_CURSOR, &cursorStruct)
        let cursor = VTRenderCursor(
            visibleInViewport: cursorStruct.viewport_has_value,
            x: Int(cursorStruct.viewport_x),
            y: Int(cursorStruct.viewport_y),
            visible: cursorStruct.visible,
            blinking: cursorStruct.blinking,
            wideTail: cursorStruct.wide_tail,
            passwordInput: cursorStruct.password_input,
            style: VTCursorStyle(cursorStruct.visual_style)
        )

        var ri = rowIterator
        _ = ghostty_render_state_get(state, GHOSTTY_RENDER_STATE_DATA_ROW_ITERATOR, &ri)

        var capturedRows: [VTRenderRow] = []
        capturedRows.reserveCapacity(Int(rows))

        while ghostty_render_state_row_iterator_next(ri) {
            var y: Int32 = 0
            var dirty = false
            _ = ghostty_render_state_row_get(ri, GHOSTTY_RENDER_STATE_ROW_DATA_VIEWPORT_Y, &y)
            _ = ghostty_render_state_row_get(ri, GHOSTTY_RENDER_STATE_ROW_DATA_DIRTY, &dirty)

            var rc = rowCells
            guard ghostty_render_state_row_get(ri, GHOSTTY_RENDER_STATE_ROW_DATA_CELLS, &rc) == GHOSTTY_SUCCESS else {
                continue
            }

            var cells: [VTRenderCell] = []
            cells.reserveCapacity(Int(cols))
            var col = 0
            while ghostty_render_state_row_cells_next(rc) {
                var rawCell: GhosttyCell = 0
                _ = ghostty_render_state_row_cells_get(rc, GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_RAW, &rawCell)

                var style = GhosttyStyle()
                _ = ghostty_render_state_row_cells_get(rc, GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_STYLE, &style)

                var cellFG = colors.foreground
                var cellBG = colors.background
                let hasFG = ghostty_render_state_row_cells_get(rc, GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_FG_COLOR, &cellFG) == GHOSTTY_SUCCESS
                let hasBG = ghostty_render_state_row_cells_get(rc, GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_BG_COLOR, &cellBG) == GHOSTTY_SUCCESS

                var selected = false
                _ = ghostty_render_state_row_cells_get(rc, GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_SELECTED, &selected)

                var wideRaw = GHOSTTY_CELL_WIDE_NARROW
                _ = ghostty_cell_get(rawCell, GHOSTTY_CELL_DATA_WIDE, &wideRaw)
                let isWide = wideRaw == GHOSTTY_CELL_WIDE_WIDE
                let isSpacerTail = wideRaw == GHOSTTY_CELL_WIDE_SPACER_TAIL

                var codepoint: UInt32 = 0
                _ = ghostty_cell_get(rawCell, GHOSTTY_CELL_DATA_CODEPOINT, &codepoint)

                var text = ""
                var utf8Buf = GhosttyBuffer(ptr: nil, cap: 0, len: 0)
                if ghostty_render_state_row_cells_get(rc, GHOSTTY_RENDER_STATE_ROW_CELLS_DATA_GRAPHEMES_UTF8, &utf8Buf) == GHOSTTY_SUCCESS,
                   let ptr = utf8Buf.ptr, utf8Buf.len > 0 {
                    text = String(decoding: UnsafeBufferPointer(start: ptr, count: utf8Buf.len), as: UTF8.self)
                } else if codepoint != 0, let scalar = Unicode.Scalar(codepoint) {
                    text = String(scalar)
                }

                var resolvedFG = hasFG ? VTColorRGB(cellFG) : fg
                var resolvedBG = hasBG ? VTColorRGB(cellBG) : bg
                let flags = VTStyleFlags(rawValue: style.flags)
                if flags.contains(.inverse) {
                    swap(&resolvedFG, &resolvedBG)
                }

                var underlineColor: VTColorRGB?
                if style.underline_color.tag == UInt8(GHOSTTY_STYLE_COLOR_RGB.rawValue) {
                    underlineColor = VTColorRGB(style.underline_color.value.rgb)
                } else if style.underline_color.tag == UInt8(GHOSTTY_STYLE_COLOR_PALETTE.rawValue) {
                    let idx = Int(style.underline_color.value.palette)
                    if idx < palette.count {
                        underlineColor = palette[idx]
                    }
                }

                cells.append(VTRenderCell(
                    col: col,
                    text: text,
                    codepoint: codepoint,
                    isWide: isWide,
                    isWideSpacerTail: isSpacerTail,
                    foreground: resolvedFG,
                    background: resolvedBG,
                    underlineColor: underlineColor,
                    flags: flags,
                    selected: selected
                ))
                col += 1
            }

            capturedRows.append(VTRenderRow(viewportY: Int(y), dirty: dirty, cells: cells))
        }

        _ = ghostty_render_state_clean(state)

        return VTRenderFrame(
            cols: Int(cols),
            rows: Int(rows),
            background: bg,
            foreground: fg,
            cursorColor: curColor,
            cursor: cursor,
            palette: palette,
            rowData: capturedRows
        )
    }
}
