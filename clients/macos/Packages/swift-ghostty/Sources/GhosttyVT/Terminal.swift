import Foundation
import CGhosttyVT

public struct VTColorRGB: Equatable, Hashable, Sendable {
    public var r: UInt8
    public var g: UInt8
    public var b: UInt8

    public init(r: UInt8, g: UInt8, b: UInt8) {
        self.r = r
        self.g = g
        self.b = b
    }

    init(_ c: GhosttyColorRgb) {
        self.r = c.r
        self.g = c.g
        self.b = c.b
    }

    var cValue: GhosttyColorRgb {
        GhosttyColorRgb(r: r, g: g, b: b)
    }

    public var hexString: String {
        String(format: "#%02x%02x%02x", r, g, b)
    }
}

public enum VTCursorStyle: Int32, Equatable, Sendable {
    case bar = 0
    case block = 1
    case underline = 2
    case blockHollow = 3

    init(_ c: GhosttyCursorStyle) {
        self = VTCursorStyle(rawValue: Int32(c.rawValue)) ?? .block
    }
}

public enum VTUnderlineStyle: UInt8, Equatable, Sendable {
    case none = 0
    case single = 1
    case double = 2
    case curly = 3
    case dotted = 4
    case dashed = 5
}

public enum VTScreen: Int32, Equatable, Sendable {
    case primary = 0
    case alternate = 1
}

public enum VTFormatterFormat: Int32, Equatable, Sendable {
    case plain = 0
    case vt = 1
    case html = 2
}

public struct VTStyleFlags: OptionSet, Equatable, Hashable, Sendable {
    public let rawValue: UInt16
    public init(rawValue: UInt16) { self.rawValue = rawValue }

    public static let bold = VTStyleFlags(rawValue: 1 << 0)
    public static let italic = VTStyleFlags(rawValue: 1 << 1)
    public static let faint = VTStyleFlags(rawValue: 1 << 2)
    public static let blink = VTStyleFlags(rawValue: 1 << 3)
    public static let inverse = VTStyleFlags(rawValue: 1 << 4)
    public static let invisible = VTStyleFlags(rawValue: 1 << 5)
    public static let strikethrough = VTStyleFlags(rawValue: 1 << 6)
    public static let overline = VTStyleFlags(rawValue: 1 << 7)

    public var underlineStyle: VTUnderlineStyle {
        let bits = UInt8((rawValue >> 8) & 0x7)
        return VTUnderlineStyle(rawValue: bits) ?? .none
    }
}

public final class Terminal: @unchecked Sendable {
    public static let defaultScrollbackMaxBytes: UInt64 = 64 * 1024 * 1024

    private(set) var handle: GhosttyTerminal

    public init(cols: UInt16 = 80, rows: UInt16 = 24, maxScrollbackBytes: UInt64 = defaultScrollbackMaxBytes) throws {
        var t: GhosttyTerminal?
        let res = ghostty_terminal_new(nil, &t, cols, rows)
        guard res == GHOSTTY_SUCCESS, let handle = t else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_terminal_new")
        }
        self.handle = handle
        var maxBytes = maxScrollbackBytes
        _ = ghostty_terminal_set(handle, GHOSTTY_TERMINAL_OPT_SCROLLBACK_MAX_BYTES, &maxBytes)
    }

    private init(handle: GhosttyTerminal) {
        self.handle = handle
    }

    deinit {
        ghostty_terminal_free(handle)
    }

    public var cols: UInt16 {
        var out: UInt16 = 0
        _ = ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_COLS, &out)
        return out
    }

    public var rows: UInt16 {
        var out: UInt16 = 0
        _ = ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_ROWS, &out)
        return out
    }

    public var cursorX: UInt16 {
        var out: UInt16 = 0
        _ = ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_CURSOR_X, &out)
        return out
    }

    public var cursorY: UInt16 {
        var out: UInt16 = 0
        _ = ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_CURSOR_Y, &out)
        return out
    }

    public var cursorVisible: Bool {
        var out = false
        _ = ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_CURSOR_VISIBLE, &out)
        return out
    }

    public var activeScreen: VTScreen {
        var out = GHOSTTY_TERMINAL_SCREEN_PRIMARY
        _ = ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_ACTIVE_SCREEN, &out)
        return VTScreen(rawValue: Int32(out.rawValue)) ?? .primary
    }

    public var title: String {
        var s = GhosttyString(ptr: nil, len: 0)
        guard ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_TITLE, &s) == GHOSTTY_SUCCESS,
              let ptr = s.ptr, s.len > 0 else { return "" }
        return String(decoding: UnsafeBufferPointer(start: ptr, count: s.len), as: UTF8.self)
    }

    public var pwd: String {
        var s = GhosttyString(ptr: nil, len: 0)
        guard ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_PWD, &s) == GHOSTTY_SUCCESS,
              let ptr = s.ptr, s.len > 0 else { return "" }
        return String(decoding: UnsafeBufferPointer(start: ptr, count: s.len), as: UTF8.self)
    }

    public var scrollbackRows: UInt64 {
        var out: UInt64 = 0
        _ = ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_SCROLLBACK_ROWS, &out)
        return out
    }

    public var totalRows: UInt64 {
        var out: UInt64 = 0
        _ = ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_TOTAL_ROWS, &out)
        return out
    }

    public var kittyKeyboardFlags: UInt8 {
        var out: GhosttyKittyKeyFlags = 0
        _ = ghostty_terminal_get(handle, GHOSTTY_TERMINAL_DATA_KITTY_KEYBOARD_FLAGS, &out)
        return out
    }

    public func write(_ data: Data) {
        data.withUnsafeBytes { raw in
            guard let base = raw.bindMemory(to: UInt8.self).baseAddress, !data.isEmpty else { return }
            ghostty_terminal_vt_write(handle, base, data.count)
        }
    }

    public func write(_ text: String) {
        write(Data(text.utf8))
    }

    public func reset() {
        ghostty_terminal_reset(handle)
    }

    public func resize(cols: UInt16, rows: UInt16, cellWidthPx: UInt32 = 8, cellHeightPx: UInt32 = 16) throws {
        let res = ghostty_terminal_resize(handle, cols, rows, cellWidthPx, cellHeightPx)
        guard res == GHOSTTY_SUCCESS else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_terminal_resize")
        }
    }

    public func setDefaultColors(foreground: VTColorRGB, background: VTColorRGB, cursor: VTColorRGB) {
        var fg = foreground.cValue
        var bg = background.cValue
        var cur = cursor.cValue
        _ = ghostty_terminal_set(handle, GHOSTTY_TERMINAL_OPT_COLOR_FOREGROUND, &fg)
        _ = ghostty_terminal_set(handle, GHOSTTY_TERMINAL_OPT_COLOR_BACKGROUND, &bg)
        _ = ghostty_terminal_set(handle, GHOSTTY_TERMINAL_OPT_COLOR_CURSOR, &cur)
    }

    public func scrollViewportTop() {
        var behavior = GhosttyTerminalScrollViewport()
        behavior.tag = GHOSTTY_TERMINAL_SCROLL_VIEWPORT_TOP
        _ = ghostty_terminal_scroll_viewport(handle, behavior)
    }

    public func scrollViewportBottom() {
        var behavior = GhosttyTerminalScrollViewport()
        behavior.tag = GHOSTTY_TERMINAL_SCROLL_VIEWPORT_BOTTOM
        _ = ghostty_terminal_scroll_viewport(handle, behavior)
    }

    public func scrollViewportDelta(_ rows: Int64) {
        var behavior = GhosttyTerminalScrollViewport()
        behavior.tag = GHOSTTY_TERMINAL_SCROLL_VIEWPORT_DELTA
        behavior.value.delta = Int(rows)
        _ = ghostty_terminal_scroll_viewport(handle, behavior)
    }

    public func format(as format: VTFormatterFormat = .plain, unwrap: Bool = false, trim: Bool = true) throws -> Data {
        var fmt: GhosttyFormatter?
        var res = ghostty_formatter_terminal_new(nil, &fmt, handle)
        guard res == GHOSTTY_SUCCESS, let formatter = fmt else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_formatter_terminal_new")
        }
        defer { ghostty_formatter_free(formatter) }

        var emit = GhosttyFormatterFormat(UInt32(format.rawValue))
        var u = unwrap
        var t = trim
        _ = ghostty_formatter_set(formatter, GHOSTTY_FORMATTER_OPT_EMIT, &emit)
        _ = ghostty_formatter_set(formatter, GHOSTTY_FORMATTER_OPT_UNWRAP, &u)
        _ = ghostty_formatter_set(formatter, GHOSTTY_FORMATTER_OPT_TRIM, &t)

        var ptr: UnsafeMutablePointer<UInt8>?
        var len: Int = 0
        res = ghostty_formatter_format_alloc(formatter, nil, &ptr, &len)
        guard res == GHOSTTY_SUCCESS else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_formatter_format_alloc")
        }
        defer { ghostty_free(nil, ptr, len) }
        guard let ptr, len > 0 else { return Data() }
        return Data(bytes: ptr, count: len)
    }

    public func plainText(unwrap: Bool = false, trim: Bool = true) throws -> String {
        let data = try format(as: .plain, unwrap: unwrap, trim: trim)
        return String(decoding: data, as: UTF8.self)
    }

    public func encodeSnapshot() throws -> Data {
        var ptr: UnsafeMutablePointer<UInt8>?
        var len: Int = 0
        let res = ghostty_snapshot_encode_alloc(handle, nil, &ptr, &len)
        guard res == GHOSTTY_SUCCESS else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_snapshot_encode_alloc")
        }
        defer { ghostty_free(nil, ptr, len) }
        guard let ptr, len > 0 else { return Data() }
        return Data(bytes: ptr, count: len)
    }

    public static func isValidSnapshotHeader(_ data: Data) -> Bool {
        let prefixLen = GhosttyABI.snapshotMagic.count + GhosttyABI.snapshotFormatVersion.count
        guard data.count >= prefixLen else { return false }
        let start = data.startIndex
        return data[start..<(start + 8)] == GhosttyABI.snapshotMagic
            && data[(start + 8)..<(start + 10)] == GhosttyABI.snapshotFormatVersion
    }

    public static func decodeSnapshot(_ data: Data) throws -> Terminal {
        guard isValidSnapshotHeader(data) else {
            throw GhosttyVTError.invalidSnapshotMagic
        }
        var decoder: GhosttySnapshotDecoder?
        var decodedTerminal: GhosttyTerminal?
        let res: GhosttyResult = data.withUnsafeBytes { raw in
            guard let base = raw.bindMemory(to: UInt8.self).baseAddress else {
                return GHOSTTY_INVALID_VALUE
            }
            let newRes = ghostty_snapshot_decoder_new_buf(nil, &decoder, base, data.count)
            guard newRes == GHOSTTY_SUCCESS, let dec = decoder else {
                return newRes
            }
            defer { ghostty_snapshot_decoder_free(dec) }
            return ghostty_snapshot_decoder_decode(dec, &decodedTerminal)
        }
        guard res == GHOSTTY_SUCCESS, let handle = decodedTerminal else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_snapshot_decoder_decode")
        }
        return Terminal(handle: handle)
    }
}
