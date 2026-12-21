import Foundation

// MARK: - Parity-Preserved Protocol Constants

public enum PortalProtocol {
    public static let subprotocolControl = "rex.control.v1"
    public static let subprotocolTerminal = "rex.data.terminal.v1"
    public static let subprotocolBytes = "rex.data.bytes.v1"
    public static let subprotocolAudioMic = "rex.data.audio.microphone.pcm16k.v1"
    public static let subprotocolAudioSpeaker24k = "rex.data.audio.speaker.pcm24k.v1"
    public static let subprotocolAudioSpeaker48k = "rex.data.audio.speaker.pcm48k.stereo.v1"
    public static let subprotocolTailnetTCP = "rex.tailnet.tcp.v1"

    public static let controlPath = "/api/control"
    public static let dataPath = "/api/data"

    public static let creatorTerminal = "com.superlogical.terminal"
    public static let flavorTerminalShell = "com.superlogical.terminal.shell"

    public static let apiRevision = 57
    public static let apiMinRevision = 0
    public static let clientMinSupportedRevision = 0
    public static let maxMessageBytes = 1 << 20
    public static let retentionMS: UInt32 = 60_000
    public static let ticketLifetimeMS = 60_000

    public static let appBundleID = "dev.portal.app"
    public static let appName = "Portal"
    public static let urlScheme = "portal"
    public static let clientVersion = "0.1.0-preview.1"

    public static let snapshotMagic = Data("GHOSTSNP".utf8)
    public static let snapshotVersion = Data([0x01, 0x00])
}

// MARK: - API Revision Log (Compatibility Oracle)

public struct APIRevisionEntry: Codable, Equatable, Sendable {
    public let revision: Int
    public let summary: String

    public init(revision: Int, summary: String) {
        self.revision = revision
        self.summary = summary
    }
}

public enum APIRevisionLog {
    public static let currentRevision = PortalProtocol.apiRevision
    public static let minRevision = PortalProtocol.apiMinRevision

    public static let milestones: [APIRevisionEntry] = [
        APIRevisionEntry(revision: 0, summary: "Initial frozen control and data protocol revision"),
        APIRevisionEntry(revision: 1, summary: "session.new_split renames anchor_block_id to anchor_id"),
        APIRevisionEntry(revision: 2, summary: "server.status reports api_revision and api_min_revision"),
        APIRevisionEntry(revision: 3, summary: "com.superlogical.terminal.modes reports screen and DEC/ANSI modes"),
        APIRevisionEntry(revision: 4, summary: "server.stop supports if_idle"),
        APIRevisionEntry(revision: 5, summary: "server.apple.privacy_status reports macOS TCC permissions"),
        APIRevisionEntry(revision: 30, summary: "Pairing methods server.pairing.{open,confirm,reject,close,remove}"),
        APIRevisionEntry(revision: 32, summary: "Tailnet outbound TCP dial via rex.tailnet.tcp.v1"),
        APIRevisionEntry(revision: 39, summary: "Device policy feature flag advertised in welcome"),
        APIRevisionEntry(revision: 40, summary: "Audio blocks com.superlogical.audio and PCM data subprotocols"),
        APIRevisionEntry(revision: 57, summary: "Parity target rex 1.1.0-preview.1 (113 API methods)"),
    ]

    public static func isCompatible(serverMin: Int, serverMax: Int) -> Bool {
        !(serverMin > currentRevision || serverMax < minRevision)
    }

    public static func compatibilityError(serverMin: Int, serverMax: Int) -> String? {
        guard !isCompatible(serverMin: serverMin, serverMax: serverMax) else { return nil }
        return "no common API revision: server speaks \(serverMin) to \(serverMax), client needs \(minRevision) to \(currentRevision); update the server"
    }
}

// MARK: - Control Channel Envelopes (rex.control.v1)

public struct ClientHelloInfo: Codable, Equatable, Sendable {
    public let kind: String
    public let platform: String
    public let name: String
    public let version: String
    public let label: String?

    public init(
        kind: String = "app",
        platform: String = "macos",
        name: String = PortalProtocol.appName,
        version: String = PortalProtocol.clientVersion,
        label: String? = nil
    ) {
        self.kind = kind
        self.platform = platform
        self.name = name
        self.version = version
        self.label = label
    }
}

public struct HelloMessage: Codable, Sendable {
    public let type: String
    public let client: ClientHelloInfo
    public let api_revision: Int?
    public let api_min_revision: Int?
    public let reconnect_token: String?
    public let features: [String]?

    public init(
        client: ClientHelloInfo = ClientHelloInfo(),
        apiRevision: Int? = PortalProtocol.apiRevision,
        apiMinRevision: Int? = PortalProtocol.apiMinRevision,
        reconnectToken: String? = nil,
        features: [String] = ["ghostsnp:1", "kitty_graphics"]
    ) {
        self.type = "hello"
        self.client = client
        self.api_revision = apiRevision
        self.api_min_revision = apiMinRevision
        self.reconnect_token = reconnectToken
        self.features = features
    }
}

public struct WelcomeMessage: Codable, Equatable, Sendable {
    public struct Limits: Codable, Equatable, Sendable {
        public let max_message_bytes: Int
    }

    public struct Client: Codable, Equatable, Sendable {
        public let id: String
        public let reconnect_token: String
        public let resumed: Bool?
    }

    public let type: String
    public let `protocol`: String
    public let limits: Limits
    public let client: Client
    public let features: [String]
    public let api_revision: Int?
    public let api_server_revision: Int
}

public struct ControlResponseError: Codable, Error, Equatable, Sendable {
    public let code: String
    public let message: String
    public let status: Int
}

public struct ControlRequestEnvelope<Payload: Encodable>: Encodable {
    public let type: String = "request"
    public let id: String
    public let method: String
    public let payload: Payload

    public init(id: String, method: String, payload: Payload) {
        self.id = id
        self.method = method
        self.payload = payload
    }
}

public struct EmptyObject: Codable, Equatable, Sendable {
    public init() {}
}

public struct RawControlEnvelope: Decodable, Sendable {
    public let type: String
    public let id: String?
    public let seq: UInt64?
    public let error: ControlResponseError?
}

public struct AckMessage: Encodable, Sendable {
    public let type: String = "ack"
    public let seq: UInt64

    public init(seq: UInt64) {
        self.seq = seq
    }
}

// MARK: - View / Session Wire Models

public struct SessionEntry: Codable, Equatable, Identifiable, Sendable {
    public let session_id: String
    public let label: String
    public var id: String { session_id }

    public init(session_id: String, label: String) {
        self.session_id = session_id
        self.label = label
    }
}

public struct SessionListResponse: Codable, Equatable, Sendable {
    public let sessions: [SessionEntry]
}

public struct ViewBlock: Codable, Equatable, Identifiable, Sendable {
    public let block_id: String
    public let label: String
    public let creator_name: String
    public let flavor: String
    public let host_id: String?
    public let owner: String?
    public let ui: [String]?
    public let drop: [String]?

    public var id: String { block_id }

    public init(
        block_id: String,
        label: String,
        creator_name: String,
        flavor: String,
        host_id: String? = nil,
        owner: String? = nil,
        ui: [String]? = nil,
        drop: [String]? = nil
    ) {
        self.block_id = block_id
        self.label = label
        self.creator_name = creator_name
        self.flavor = flavor
        self.host_id = host_id
        self.owner = owner
        self.ui = ui
        self.drop = drop
    }
}

public struct ViewSplit: Codable, Equatable, Sendable {
    public let split_id: String?
    public let direction: String
    public let ratio: Double
    public let before: ViewNode?
    public let after: ViewNode?
}

public final class ViewNode: Codable, Equatable, @unchecked Sendable {
    public let rect: [Double]?
    public let block_id: String?
    public let split: ViewSplit?

    public init(rect: [Double]? = nil, block_id: String? = nil, split: ViewSplit? = nil) {
        self.rect = rect
        self.block_id = block_id
        self.split = split
    }

    public static func == (lhs: ViewNode, rhs: ViewNode) -> Bool {
        lhs.rect == rhs.rect && lhs.block_id == rhs.block_id && lhs.split == rhs.split
    }
}

public struct ViewLayer: Codable, Equatable, Identifiable, Sendable {
    public let layer_id: String
    public let kind: String
    public let bounds: [Double]
    public let layout: ViewNode?
    public let blocks: [ViewBlock]

    public var id: String { layer_id }
}

public struct ViewWindow: Codable, Equatable, Identifiable, Sendable {
    public let window_id: String
    public let label: String
    public let focused_block_id: String?
    public let zoomed_block_id: String?
    public let tiled_zoomed_block_id: String?
    public let layers: [ViewLayer]

    public var id: String { window_id }
}

public struct ViewResponse: Codable, Equatable, Sendable {
    public let revision: UInt64
    public let session_id: String
    public let label: String
    public let active_window_id: String?
    public let windows: [ViewWindow]
}

public struct SessionAttachResponse: Codable, Equatable, Sendable {
    public let client_id: String
    public let view: ViewResponse
}

public struct DataConnectResponse: Codable, Equatable, Sendable {
    public let ticket: String
    public let expires_in_ms: Int
    public let subprotocol: String?
}

public struct SessionCreateResponse: Codable, Equatable, Sendable {
    public let session_id: String
}

public struct NewSplitResponse: Codable, Equatable, Sendable {
    public let split_id: String?
    public let anchor_id: String?
    public let block_ids: [String]?
    public let revision: UInt64?
}

public struct ServerStatusResponse: Codable, Equatable, Sendable {
    public let api_revision: Int?
    public let api_min_revision: Int?
    public let server_impl: String?
    public let host_id: String?
}

// MARK: - Ordered JSON Encoding Helper

public enum OrderedJSON {
    public static func encode<T: Encodable>(_ value: T) throws -> String {
        let enc = JSONEncoder()
        enc.outputFormatting = [.withoutEscapingSlashes]
        let data = try enc.encode(value)
        return String(decoding: data, as: UTF8.self)
    }

    public static func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        try JSONDecoder().decode(type, from: data)
    }
}
