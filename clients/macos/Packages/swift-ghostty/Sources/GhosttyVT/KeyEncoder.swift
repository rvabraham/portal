import Foundation
import CGhosttyVT

public struct VTKeyModifiers: OptionSet, Sendable {
    public let rawValue: UInt16
    public init(rawValue: UInt16) { self.rawValue = rawValue }

    public static let shift = VTKeyModifiers(rawValue: 1 << 0)
    public static let ctrl = VTKeyModifiers(rawValue: 1 << 1)
    public static let alt = VTKeyModifiers(rawValue: 1 << 2)
    public static let command = VTKeyModifiers(rawValue: 1 << 3)
    public static let capsLock = VTKeyModifiers(rawValue: 1 << 4)
}

public final class KeyEncoder: @unchecked Sendable {
    private let encoder: GhosttyKeyEncoder

    public init() throws {
        var enc: GhosttyKeyEncoder?
        let res = ghostty_key_encoder_new(nil, &enc)
        guard res == GHOSTTY_SUCCESS, let encoder = enc else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_key_encoder_new")
        }
        self.encoder = encoder
    }

    deinit {
        ghostty_key_encoder_free(encoder)
    }

    public func sync(from terminal: Terminal) {
        _ = ghostty_key_encoder_set_from_terminal(encoder, terminal.handle)
    }

    public func encode(
        key: GhosttyKey,
        action: GhosttyKeyAction = GHOSTTY_KEY_ACTION_PRESS,
        mods: VTKeyModifiers = [],
        text: String? = nil,
        unshiftedCodepoint: UInt32 = 0
    ) throws -> Data {
        var ev: GhosttyKeyEvent?
        let newRes = ghostty_key_event_new(nil, &ev)
        guard newRes == GHOSTTY_SUCCESS, let event = ev else {
            throw GhosttyVTError.result(Int32(newRes.rawValue), context: "ghostty_key_event_new")
        }
        defer { ghostty_key_event_free(event) }

        _ = ghostty_key_event_set_action(event, action)
        _ = ghostty_key_event_set_key(event, key)
        _ = ghostty_key_event_set_mods(event, mods.rawValue)
        _ = ghostty_key_event_set_unshifted_codepoint(event, unshiftedCodepoint)

        let bufCap = 128
        var buf = [UInt8](repeating: 0, count: bufCap)
        var written = 0

        let encodeCall: () -> GhosttyResult = {
            buf.withUnsafeMutableBufferPointer { dst in
                ghostty_key_encoder_encode(self.encoder, event, dst.baseAddress, dst.count, &written)
            }
        }

        let res: GhosttyResult
        if let text, !text.isEmpty {
            res = text.utf8CString.withUnsafeBytes { raw in
                let ptr = raw.bindMemory(to: UInt8.self).baseAddress
                let len = max(0, raw.count - 1)
                _ = ghostty_key_event_set_utf8(event, GhosttyString(ptr: ptr, len: len))
                return encodeCall()
            }
        } else {
            res = encodeCall()
        }

        guard res == GHOSTTY_SUCCESS else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_key_encoder_encode")
        }
        return Data(buf.prefix(written))
    }
}
