import Foundation
import CGhosttyVT

public enum GhosttyVTError: Error, Equatable, CustomStringConvertible, Sendable {
    case result(Int32, context: String)
    case invalidSnapshotMagic
    case versionMismatch(linked: String, expected: String)
    case abiMismatch(String)

    public var description: String {
        switch self {
        case .result(let code, let context):
            return "libghostty-vt error \(code) in \(context)"
        case .invalidSnapshotMagic:
            return "snapshot does not begin with GHOSTSNP v1 header"
        case .versionMismatch(let linked, let expected):
            return "libghostty-vt version mismatch: linked \(linked), expected \(expected)"
        case .abiMismatch(let detail):
            return "libghostty-vt ABI mismatch: \(detail)"
        }
    }
}

public struct GhosttyABIManifest: Codable, Equatable, Sendable {
    public struct ABIInfo: Codable, Equatable, Sendable {
        public let target: String
        public let os: String
        public let environment: String
        public let pointer_size: Int
        public let usize_size: Int
        public let max_alignment: Int
        public let endian: String
    }

    public let schema: Int
    public let abi: ABIInfo
    public let library_version: String
    public let types: [String: JSONValue]
}

public enum JSONValue: Codable, Equatable, Sendable {
    case string(String)
    case int(Int)
    case double(Double)
    case bool(Bool)
    case array([JSONValue])
    case object([String: JSONValue])
    case null

    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        if container.decodeNil() {
            self = .null
        } else if let b = try? container.decode(Bool.self) {
            self = .bool(b)
        } else if let i = try? container.decode(Int.self) {
            self = .int(i)
        } else if let d = try? container.decode(Double.self) {
            self = .double(d)
        } else if let s = try? container.decode(String.self) {
            self = .string(s)
        } else if let a = try? container.decode([JSONValue].self) {
            self = .array(a)
        } else if let o = try? container.decode([String: JSONValue].self) {
            self = .object(o)
        } else {
            throw DecodingError.dataCorruptedError(in: container, debugDescription: "Unsupported JSON value")
        }
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .string(let s): try container.encode(s)
        case .int(let i): try container.encode(i)
        case .double(let d): try container.encode(d)
        case .bool(let b): try container.encode(b)
        case .array(let a): try container.encode(a)
        case .object(let o): try container.encode(o)
        case .null: try container.encodeNil()
        }
    }
}

public enum GhosttyABI {
    public static let pinnedVersion = "1.1.0"
    public static let expectedTypeCount = 217
    public static let snapshotMagic = Data("GHOSTSNP".utf8)
    public static let snapshotFormatVersion = Data([0x01, 0x00])

    public static func version() -> String {
        guard let cStr = ghostty_version() else { return "" }
        return String(cString: cStr)
    }

    public static func typeJSON() -> String {
        guard let cStr = ghostty_type_json() else { return "" }
        return String(cString: cStr)
    }

    public static func manifest() throws -> GhosttyABIManifest {
        let json = typeJSON()
        guard let data = json.data(using: .utf8) else {
            throw GhosttyVTError.abiMismatch("type JSON is not valid UTF-8")
        }
        return try JSONDecoder().decode(GhosttyABIManifest.self, from: data)
    }

    public static func verifyParity(against peerJSON: String? = nil) throws {
        let linked = version()
        guard linked == pinnedVersion else {
            throw GhosttyVTError.versionMismatch(linked: linked, expected: pinnedVersion)
        }
        let localManifest = try manifest()
        guard localManifest.library_version == pinnedVersion else {
            throw GhosttyVTError.abiMismatch("manifest library_version \(localManifest.library_version) != \(pinnedVersion)")
        }
        guard localManifest.types.count == expectedTypeCount else {
            throw GhosttyVTError.abiMismatch("expected \(expectedTypeCount) types, got \(localManifest.types.count)")
        }

        if let peerJSON {
            guard let peerData = peerJSON.data(using: .utf8) else {
                throw GhosttyVTError.abiMismatch("peer ABI JSON is not valid UTF-8")
            }
            let peerManifest = try JSONDecoder().decode(GhosttyABIManifest.self, from: peerData)
            guard peerManifest.schema == localManifest.schema else {
                throw GhosttyVTError.abiMismatch("schema \(peerManifest.schema) != \(localManifest.schema)")
            }
            guard peerManifest.library_version == localManifest.library_version else {
                throw GhosttyVTError.abiMismatch("library_version \(peerManifest.library_version) != \(localManifest.library_version)")
            }
            guard peerManifest.types == localManifest.types else {
                let localKeys = Set(localManifest.types.keys)
                let peerKeys = Set(peerManifest.types.keys)
                let missing = localKeys.subtracting(peerKeys).sorted()
                let extra = peerKeys.subtracting(localKeys).sorted()
                let differing = localKeys.intersection(peerKeys).filter {
                    localManifest.types[$0] != peerManifest.types[$0]
                }.sorted()
                throw GhosttyVTError.abiMismatch(
                    "types diverged (missing: \(missing), extra: \(extra), differing: \(differing))"
                )
            }
        }
    }
}
