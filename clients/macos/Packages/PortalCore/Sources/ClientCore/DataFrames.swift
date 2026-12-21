import Foundation

// MARK: - Binary Data Channel Frames (rex.data.terminal.v1 / rex.data.bytes.v1)

public enum DataFrameOpcode: UInt8, Sendable {
    case hello = 0x01   // C -> S: [0x01][16-byte raw ticket]
    case resume = 0x02  // C -> S: [0x02][16-byte resume token][u64 LE applied count]
    case welcome = 0x81 // S -> C: [0x81][16-byte resume token][0,0,0][u32 LE retention][u64 LE nonce]
    case reject = 0x82  // S -> C: [0x82][reason]
}

public enum DataRejectReason: UInt8, Error, Equatable, CustomStringConvertible, Sendable {
    case unknownTicket = 0x01
    case duplicateStream = 0x02
    case offsetOutsideRing = 0x03
    case malformedHandshake = 0x05
    case wrongSubprotocol = 0x07

    public var description: String {
        switch self {
        case .unknownTicket: return "unknown or expired ticket (0x01)"
        case .duplicateStream: return "duplicate stream (0x02)"
        case .offsetOutsideRing: return "resume offset outside retention ring (0x03)"
        case .malformedHandshake: return "malformed handshake (0x05)"
        case .wrongSubprotocol: return "wrong subprotocol (0x07)"
        }
    }
}

public struct DataToken: Equatable, Hashable, Sendable {
    public let raw: Data

    public init(raw: Data) throws {
        guard raw.count == 16 else {
            throw DataFrameError.invalidTokenLength(raw.count)
        }
        self.raw = raw
    }

    public init(base64URL: String) throws {
        var padded = base64URL
            .replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        let rem = padded.count % 4
        if rem != 0 {
            padded += String(repeating: "=", count: 4 - rem)
        }
        guard let decoded = Data(base64Encoded: padded), decoded.count == 16 else {
            throw DataFrameError.invalidTicketEncoding(base64URL)
        }
        self.raw = decoded
    }

    public var base64URL: String {
        raw.base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }
}

public enum DataFrameError: Error, Equatable, Sendable {
    case invalidTokenLength(Int)
    case invalidTicketEncoding(String)
    case malformedFrame(String)
    case rejected(DataRejectReason)
}

public struct DataWelcomeFrame: Equatable, Sendable {
    public let token: DataToken
    public let retentionMS: UInt32
    public let nonce: UInt64

    public init(token: DataToken, retentionMS: UInt32, nonce: UInt64) {
        self.token = token
        self.retentionMS = retentionMS
        self.nonce = nonce
    }
}

public enum DataFrameCodec {
    public static let helloLength = 17
    public static let resumeLength = 25
    public static let welcomeLength = 32
    public static let rejectLength = 2

    public static func encodeHello(ticket: DataToken) -> Data {
        var out = Data(capacity: helloLength)
        out.append(DataFrameOpcode.hello.rawValue)
        out.append(ticket.raw)
        return out
    }

    public static func encodeResume(token: DataToken, appliedCount: UInt64) -> Data {
        var out = Data(capacity: resumeLength)
        out.append(DataFrameOpcode.resume.rawValue)
        out.append(token.raw)
        var le = appliedCount.littleEndian
        withUnsafeBytes(of: &le) { out.append(contentsOf: $0) }
        return out
    }

    public static func decodeServerHandshake(_ data: Data) throws -> Result<DataWelcomeFrame, DataRejectReason> {
        guard let first = data.first else {
            throw DataFrameError.malformedFrame("empty handshake frame")
        }
        if first == DataFrameOpcode.reject.rawValue {
            guard data.count == rejectLength else {
                throw DataFrameError.malformedFrame("invalid REJECT length \(data.count)")
            }
            let rawReason = data[data.index(after: data.startIndex)]
            let reason = DataRejectReason(rawValue: rawReason) ?? .malformedHandshake
            return .failure(reason)
        }
        guard first == DataFrameOpcode.welcome.rawValue, data.count == welcomeLength else {
            throw DataFrameError.malformedFrame("expected WELCOME (32 bytes), got opcode 0x\(String(first, radix: 16)) len \(data.count)")
        }
        let s = data.startIndex
        let token = try DataToken(raw: Data(data[(s + 1)..<(s + 17)]))
        guard data[s + 17] == 0, data[s + 18] == 0, data[s + 19] == 0 else {
            throw DataFrameError.malformedFrame("non-zero reserved bytes in WELCOME")
        }
        let retention = data[(s + 20)..<(s + 24)].withUnsafeBytes { raw -> UInt32 in
            UInt32(littleEndian: raw.loadUnaligned(as: UInt32.self))
        }
        let nonce = data[(s + 24)..<(s + 32)].withUnsafeBytes { raw -> UInt64 in
            UInt64(littleEndian: raw.loadUnaligned(as: UInt64.self))
        }
        guard nonce != 0 else {
            throw DataFrameError.malformedFrame("WELCOME nonce must be non-zero")
        }
        return .success(DataWelcomeFrame(token: token, retentionMS: retention, nonce: nonce))
    }
}

// MARK: - rex1 APC In-Band Control Frame Parser

public struct Rex1ResizePayload: Codable, Equatable, Sendable {
    public let type: String
    public let cols: Int
    public let rows: Int
    public let cell_width_px: Int
    public let cell_height_px: Int
    public let owner: String?
}

public struct Rex1ThemePayload: Codable, Equatable, Sendable {
    public let type: String
    public let foreground: String
    public let background: String
    public let cursor: String?
    public let palette: [String]?
    public let scheme: String?
}

public struct Rex1ChildExitedPayload: Codable, Equatable, Sendable {
    public let type: String
    public let exit_code: Int
}

public struct Rex1Frame: Equatable, Sendable {
    public let nonce: UInt64
    public let type: String
    public let body: Data

    public init(nonce: UInt64, type: String, body: Data) {
        self.nonce = nonce
        self.type = type
        self.body = body
    }
}

public enum Rex1Codec {
    private static let prefix = Data("\u{1B}_rex1;".utf8)
    private static let terminator = Data("\u{1B}\\".utf8)

    public static func encode<T: Encodable>(nonce: UInt64, payload: T) throws -> Data {
        let json = try OrderedJSON.encode(payload)
        var out = Data()
        out.append(prefix)
        out.append(Data("\(nonce);".utf8))
        out.append(Data(json.utf8))
        out.append(terminator)
        return out
    }

    /// Parses a leading rex1 APC frame from data, returning the parsed frame and remaining bytes.
    public static func decodeLeading(_ data: Data) -> (frame: Rex1Frame, remainder: Data)? {
        guard data.count >= prefix.count + terminator.count,
              data.prefix(prefix.count) == prefix else {
            return nil
        }
        let searchStart = data.index(data.startIndex, offsetBy: prefix.count)
        guard let endRange = data.range(of: terminator, in: searchStart..<data.endIndex) else {
            return nil
        }
        let inner = data[searchStart..<endRange.lowerBound]
        guard let semi = inner.firstIndex(of: UInt8(ascii: ";")) else {
            return nil
        }
        let nonceStr = String(decoding: inner[..<semi], as: UTF8.self)
        guard let nonce = UInt64(nonceStr) else {
            return nil
        }
        let body = Data(inner[inner.index(after: semi)...])
        struct Probe: Decodable { let type: String }
        let msgType = (try? JSONDecoder().decode(Probe.self, from: body))?.type ?? ""
        let remainder = Data(data[endRange.upperBound...])
        return (Rex1Frame(nonce: nonce, type: msgType, body: body), remainder)
    }

    /// Splits a single binary WebSocket message into optional rex1 control frames
    /// and raw terminal PTY bytes (which count toward exact RESUME applied_count).
    public static func splitFrame(_ data: Data) -> (controls: [Rex1Frame], rawBytes: Data) {
        var controls: [Rex1Frame] = []
        var cursor = data
        while let parsed = decodeLeading(cursor) {
            controls.append(parsed.frame)
            cursor = parsed.remainder
        }
        return (controls, cursor)
    }
}
