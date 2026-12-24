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
    public static let creatorFS = "com.superlogical.fs"
    public static let flavorFSBrowser = "com.superlogical.fs.browser"
    public static let flavorFS = "com.superlogical.fs.fs"
    public static let creatorViewer = "com.superlogical.viewer"
    public static let flavorViewerFile = "com.superlogical.viewer.file"
    public static let creatorAudio = "com.superlogical.audio"
    public static let creatorTunnel = "com.superlogical.tunnel"
    public static let creatorOnboarding = "com.superlogical.onboarding"

    public static let apiRevision = 69
    public static let apiMinRevision = 0
    public static let clientMinSupportedRevision = 0
    public static let terminalShellDropTypes = ["file", "directory", "text/plain"]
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
        APIRevisionEntry(revision: 58, summary: "Flavor open claims (types, rank, many) on block_creator.list"),
        APIRevisionEntry(revision: 59, summary: "Item-opening dispatch via session.open_items"),
        APIRevisionEntry(revision: 60, summary: "com.superlogical.viewer.file block creator and open method"),
        APIRevisionEntry(revision: 61, summary: "Terminal UI working directory reporting"),
        APIRevisionEntry(revision: 62, summary: "com.superlogical.fs.selected query method"),
        APIRevisionEntry(revision: 63, summary: "Viewer multi-item open support"),
        APIRevisionEntry(revision: 64, summary: "com.superlogical.viewer.drop and parity target rex 1.1.0-preview.2 (117 API methods)"),
        APIRevisionEntry(revision: 65, summary: "21 new com.superlogical.fs.* file browser methods, Confirm before closing, and parity target rex 1.0.2-2514 (138 API methods)"),
        APIRevisionEntry(revision: 66, summary: "server.pairing.admit and guests array on pairing status across server.status, session.bootstrap, and server.pairing.*"),
        APIRevisionEntry(revision: 67, summary: "Local-only HTTP routes GET /api/pairing/guest and GET /api/pairing/guest/dial (rex.bytes.v1)"),
        APIRevisionEntry(revision: 68, summary: "Rename focus_history.reverse to server.focus_history.reverse (legacy name retained as alias)"),
        APIRevisionEntry(revision: 69, summary: "Block default api.keys, api.methods[].action, client.keymap block_type & actions[].keys, +30 com.superlogical.viewer.* actions (84 total), terminal text/plain drop, and parity target Rex-1.0.2-2521"),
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

    public init(code: String, message: String, status: Int = 400) {
        self.code = code
        self.message = message
        self.status = status
    }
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

public struct PairingRequestInfo: Codable, Equatable, Sendable {
    public let device_id: String
    public let name: String?
    public let code: String
    public let requested_at: String

    public init(device_id: String, name: String? = nil, code: String, requested_at: String) {
        self.device_id = device_id
        self.name = name
        self.code = code
        self.requested_at = requested_at
    }
}

public struct PairingDevice: Codable, Equatable, Identifiable, Sendable {
    public let id: String
    public let name: String?
    public let paired_at: String?
    public let connected: Bool?

    public init(id: String, name: String? = nil, paired_at: String? = nil, connected: Bool? = nil) {
        self.id = id
        self.name = name
        self.paired_at = paired_at
        self.connected = connected
    }
}

public struct PairingGuest: Codable, Equatable, Identifiable, Sendable {
    public let id: String
    public let client_id: String
    public let admitted_at: String
    public let connected: Bool?

    public init(id: String, client_id: String, admitted_at: String, connected: Bool? = nil) {
        self.id = id
        self.client_id = client_id
        self.admitted_at = admitted_at
        self.connected = connected
    }
}

public struct PairingStatus: Codable, Equatable, Sendable {
    public let state: String
    public let error: String?
    public let open_until: String?
    public let request: PairingRequestInfo?
    public let devices: [PairingDevice]?
    public let guests: [PairingGuest]?

    public init(
        state: String,
        error: String? = nil,
        open_until: String? = nil,
        request: PairingRequestInfo? = nil,
        devices: [PairingDevice]? = nil,
        guests: [PairingGuest]? = nil
    ) {
        self.state = state
        self.error = error
        self.open_until = open_until
        self.request = request
        self.devices = devices
        self.guests = guests
    }
}

public struct ServerPairingAdmitRequest: Codable, Equatable, Sendable {
    public let device_id: String
    public let session_id: String?
    public let block_id: String?

    public init(device_id: String, session_id: String? = nil, block_id: String? = nil) {
        self.device_id = device_id
        self.session_id = session_id
        self.block_id = block_id
    }
}

public struct ServerPairingAdmitResponse: Codable, Equatable, Sendable {
    public let address: String

    public init(address: String) {
        self.address = address
    }
}

public struct FocusHistoryReverseRequest: Codable, Equatable, Sendable {
    public let session_id: String?
    public let not_session_id: String?
    public let window_id: String?
    public let not_window_id: String?
    public let cursor: Int?

    public init(
        session_id: String? = nil,
        not_session_id: String? = nil,
        window_id: String? = nil,
        not_window_id: String? = nil,
        cursor: Int? = nil
    ) {
        self.session_id = session_id
        self.not_session_id = not_session_id
        self.window_id = window_id
        self.not_window_id = not_window_id
        self.cursor = cursor
    }
}

public struct FocusHistoryReverseResponse: Codable, Equatable, Sendable {
    public let reversed: Bool
    public let cursor: Int?
    public let session_id: String?
    public let window_id: String?
    public let block_id: String?

    public init(
        reversed: Bool,
        cursor: Int? = nil,
        session_id: String? = nil,
        window_id: String? = nil,
        block_id: String? = nil
    ) {
        self.reversed = reversed
        self.cursor = cursor
        self.session_id = session_id
        self.window_id = window_id
        self.block_id = block_id
    }
}

public struct ServerStatusResponse: Codable, Equatable, Sendable {
    public let api_revision: Int?
    public let api_min_revision: Int?
    public let server_impl: String?
    public let host_id: String?
    public let pairing: PairingStatus?

    public init(
        api_revision: Int? = nil,
        api_min_revision: Int? = nil,
        server_impl: String? = nil,
        host_id: String? = nil,
        pairing: PairingStatus? = nil
    ) {
        self.api_revision = api_revision
        self.api_min_revision = api_min_revision
        self.server_impl = server_impl
        self.host_id = host_id
        self.pairing = pairing
    }
}

// MARK: - API Rev 69: JSONValue, Block Keys, Method Action Metadata & Keymap

public enum JSONValue: Codable, Equatable, Sendable {
    case string(String)
    case number(Double)
    case bool(Bool)
    case object([String: JSONValue])
    case array([JSONValue])
    case null

    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        if container.decodeNil() {
            self = .null
        } else if let b = try? container.decode(Bool.self) {
            self = .bool(b)
        } else if let n = try? container.decode(Double.self) {
            self = .number(n)
        } else if let s = try? container.decode(String.self) {
            self = .string(s)
        } else if let arr = try? container.decode([JSONValue].self) {
            self = .array(arr)
        } else if let obj = try? container.decode([String: JSONValue].self) {
            self = .object(obj)
        } else {
            throw DecodingError.typeMismatch(
                JSONValue.self,
                DecodingError.Context(codingPath: decoder.codingPath, debugDescription: "Unsupported JSON value")
            )
        }
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .string(let s): try container.encode(s)
        case .number(let n): try container.encode(n)
        case .bool(let b): try container.encode(b)
        case .object(let o): try container.encode(o)
        case .array(let a): try container.encode(a)
        case .null: try container.encodeNil()
        }
    }
}

public struct BlockActionMetadata: Codable, Equatable, Sendable {
    public let title: String
    public let description: String?
    public let category: String?
    public let keywords: String?
    public let repeats: Bool?

    public init(
        title: String,
        description: String? = nil,
        category: String? = nil,
        keywords: String? = nil,
        repeats: Bool? = nil
    ) {
        self.title = title
        self.description = description
        self.category = category
        self.keywords = keywords
        self.repeats = repeats
    }
}

public struct BlockKeyBinding: Codable, Equatable, Sendable {
    public let key: String
    public let action: String
    public let args: [String: JSONValue]?
    public let title: String

    public init(key: String, action: String, args: [String: JSONValue]? = nil, title: String) {
        self.key = key
        self.action = action
        self.args = args
        self.title = title
    }
}

public struct BlockMethodAPIInfo: Codable, Equatable, Sendable {
    public let description: String?
    public let action: BlockActionMetadata?

    public init(description: String? = nil, action: BlockActionMetadata? = nil) {
        self.description = description
        self.action = action
    }
}

public struct BlockCreatorAPIInfo: Codable, Equatable, Sendable {
    public let methods: [String: BlockMethodAPIInfo]?
    public let keys: [BlockKeyBinding]?

    public init(methods: [String: BlockMethodAPIInfo]? = nil, keys: [BlockKeyBinding]? = nil) {
        self.methods = methods
        self.keys = keys
    }
}

public struct DescribeBlockResponse: Codable, Equatable, Sendable {
    public let block_id: String?
    public let creator_name: String?
    public let flavor: String?
    public let api: BlockCreatorAPIInfo?

    public init(
        block_id: String? = nil,
        creator_name: String? = nil,
        flavor: String? = nil,
        api: BlockCreatorAPIInfo? = nil
    ) {
        self.block_id = block_id
        self.creator_name = creator_name
        self.flavor = flavor
        self.api = api
    }
}

public struct KeymapActionKey: Codable, Equatable, Sendable {
    public let key: String
    public let args: [String: JSONValue]?
    public let title: String?

    public init(key: String, args: [String: JSONValue]? = nil, title: String? = nil) {
        self.key = key
        self.args = args
        self.title = title
    }
}

public struct KeymapActionEntry: Codable, Equatable, Sendable {
    public let name: String
    public let kind: String?
    public let title: String?
    public let description: String?
    public let category: String?
    public let keywords: String?
    public let repeats: Bool?
    public let source: String?
    public let keys: [KeymapActionKey]?

    public init(
        name: String,
        kind: String? = nil,
        title: String? = nil,
        description: String? = nil,
        category: String? = nil,
        keywords: String? = nil,
        repeats: Bool? = nil,
        source: String? = nil,
        keys: [KeymapActionKey]? = nil
    ) {
        self.name = name
        self.kind = kind
        self.title = title
        self.description = description
        self.category = category
        self.keywords = keywords
        self.repeats = repeats
        self.source = source
        self.keys = keys
    }
}

public struct KeymapBindingEntry: Codable, Equatable, Sendable {
    public let keys: [String]
    public let action: String
    public let args: [String: JSONValue]?
    public let source: String?
    public let mode: String?
    public let block_type: String?

    public init(
        keys: [String],
        action: String,
        args: [String: JSONValue]? = nil,
        source: String? = nil,
        mode: String? = nil,
        block_type: String? = nil
    ) {
        self.keys = keys
        self.action = action
        self.args = args
        self.source = source
        self.mode = mode
        self.block_type = block_type
    }
}

public struct KeymapConfigInfo: Codable, Equatable, Sendable {
    public let path: String?
    public let exists: Bool?
    public let generation: Int?
    public let instance_id: String?
    public let hash: String?

    public init(
        path: String? = nil,
        exists: Bool? = nil,
        generation: Int? = nil,
        instance_id: String? = nil,
        hash: String? = nil
    ) {
        self.path = path
        self.exists = exists
        self.generation = generation
        self.instance_id = instance_id
        self.hash = hash
    }
}

public struct ClientKeymapResponse: Codable, Equatable, Sendable {
    public let bindings: [KeymapBindingEntry]
    public let actions: [KeymapActionEntry]?
    public let config: KeymapConfigInfo?

    public init(
        bindings: [KeymapBindingEntry],
        actions: [KeymapActionEntry]? = nil,
        config: KeymapConfigInfo? = nil
    ) {
        self.bindings = bindings
        self.actions = actions
        self.config = config
    }
}

public struct ClientInspectResponse: Codable, Equatable, Sendable {
    public let actions: [KeymapActionEntry]?

    public init(actions: [KeymapActionEntry]? = nil) {
        self.actions = actions
    }
}

// MARK: - API Rev 64: Block Creators, Open Claims, Open Items, Viewer & Drag-Drop

public struct FlavorOpenClaim: Codable, Equatable, Sendable {
    public let types: [String]?
    public let rank: String?
    public let many: Bool?

    public init(types: [String]? = nil, rank: String? = nil, many: Bool? = nil) {
        self.types = types
        self.rank = rank
        self.many = many
    }

    public var effectiveRank: String {
        switch rank?.lowercased() {
        case "fallback": return "fallback"
        default: return "default"
        }
    }

    public var acceptsMany: Bool { many ?? false }
}

public struct BlockCreatorFlavorInfo: Codable, Equatable, Sendable {
    public let name: String
    public let flavor: String
    public let title: String?
    public let description: String?
    public let ui: [String]?
    public let drag: Bool?
    public let drop: [String]?
    public let open: [FlavorOpenClaim]?

    public init(
        name: String,
        flavor: String,
        title: String? = nil,
        description: String? = nil,
        ui: [String]? = nil,
        drag: Bool? = nil,
        drop: [String]? = nil,
        open: [FlavorOpenClaim]? = nil
    ) {
        self.name = name
        self.flavor = flavor
        self.title = title
        self.description = description
        self.ui = ui
        self.drag = drag
        self.drop = drop
        self.open = open
    }

    public var supportsTerminalUI: Bool {
        ui?.contains("terminal") ?? false
    }

    public var supportsDrag: Bool {
        drag ?? false
    }

    public var dropTypes: [String] {
        drop ?? []
    }
}

public struct BlockCreatorInfo: Codable, Equatable, Sendable {
    public let name: String
    public let title: String?
    public let description: String?
    public let host_id: String?
    public let flavors: [BlockCreatorFlavorInfo]
    public let api: BlockCreatorAPIInfo?

    public init(
        name: String,
        title: String? = nil,
        description: String? = nil,
        host_id: String? = nil,
        flavors: [BlockCreatorFlavorInfo],
        api: BlockCreatorAPIInfo? = nil
    ) {
        self.name = name
        self.title = title
        self.description = description
        self.host_id = host_id
        self.flavors = flavors
        self.api = api
    }
}

public struct BlockCreatorListResponse: Codable, Equatable, Sendable {
    public let creators: [BlockCreatorInfo]

    public init(creators: [BlockCreatorInfo]) {
        self.creators = creators
    }
}

public struct OpenItemInput: Codable, Equatable, Sendable {
    public let kind: String
    public let name: String?
    public let mime: String?
    public let size: Int64?
    public let path: String?
    public let host_id: String?

    public init(
        kind: String,
        name: String? = nil,
        mime: String? = nil,
        size: Int64? = nil,
        path: String? = nil,
        host_id: String? = nil
    ) {
        self.kind = kind
        self.name = name
        self.mime = mime
        self.size = size
        self.path = path
        self.host_id = host_id
    }
}

public struct SessionOpenItemsRequest: Codable, Equatable, Sendable {
    public let session_id: String
    public let items: [OpenItemInput]
    public let index: Int?
    public let opener: String?
    public let with: String?
    public let direction: String?
    public let idempotency_key: String?

    public init(
        session_id: String,
        items: [OpenItemInput],
        index: Int? = 0,
        opener: String? = nil,
        with: String? = nil,
        direction: String? = nil,
        idempotency_key: String? = nil
    ) {
        self.session_id = session_id
        self.items = items
        self.index = index
        self.opener = opener
        self.with = with
        self.direction = direction
        self.idempotency_key = idempotency_key
    }
}

public struct SessionOpenItemsResponse: Codable, Equatable, Sendable {
    public let block_id: String?
    public let flavor: String
    public let mime: String
    public let revision: UInt64

    public init(block_id: String?, flavor: String, mime: String, revision: UInt64) {
        self.block_id = block_id
        self.flavor = flavor
        self.mime = mime
        self.revision = revision
    }
}

public struct FSSelectedItem: Codable, Equatable, Sendable {
    public let kind: String
    public let name: String
    public let path: String
    public let mime: String?
    public let size: Int64?
    public let modified_at: String?

    public init(
        kind: String,
        name: String,
        path: String,
        mime: String? = nil,
        size: Int64? = nil,
        modified_at: String? = nil
    ) {
        self.kind = kind
        self.name = name
        self.path = path
        self.mime = mime
        self.size = size
        self.modified_at = modified_at
    }

    public func toOpenItemInput(hostID: String? = nil) -> OpenItemInput {
        let openKind = (kind == "directory") ? "directory" : "file"
        return OpenItemInput(
            kind: openKind,
            name: name,
            mime: mime,
            size: size,
            path: path,
            host_id: hostID
        )
    }
}

public struct FSSelectedResponse: Codable, Equatable, Sendable {
    public let items: [FSSelectedItem]?

    public init(items: [FSSelectedItem]? = nil) {
        self.items = items
    }
}

public struct ViewerOpenArgs: Codable, Equatable, Sendable {
    public let items: [OpenItemInput]
    public let index: Int

    public init(items: [OpenItemInput], index: Int = 0) {
        self.items = items
        self.index = index
    }
}

public struct ViewerOpenResponse: Codable, Equatable, Sendable {
    public let declined: Bool?

    public init(declined: Bool? = nil) {
        self.declined = declined
    }
}

public struct DropCell: Codable, Equatable, Sendable {
    public let x: Int
    public let y: Int

    public init(x: Int, y: Int) {
        self.x = x
        self.y = y
    }
}

public struct DragDropItem: Codable, Equatable, Sendable {
    public let kind: String
    public let name: String?
    public let mime: String?
    public let size: Int64?
    public let path: String?
    public let data: String?
    public let ref: String?

    public init(
        kind: String,
        name: String? = nil,
        mime: String? = nil,
        size: Int64? = nil,
        path: String? = nil,
        data: String? = nil,
        ref: String? = nil
    ) {
        self.kind = kind
        self.name = name
        self.mime = mime
        self.size = size
        self.path = path
        self.data = data
        self.ref = ref
    }
}

public struct BlockDragArgs: Codable, Equatable, Sendable {
    public let at: DropCell?

    public init(at: DropCell? = nil) {
        self.at = at
    }
}

public struct BlockDragResponse: Codable, Equatable, Sendable {
    public let items: [DragDropItem]?

    public init(items: [DragDropItem]? = nil) {
        self.items = items
    }
}

public struct BlockDropArgs: Codable, Equatable, Sendable {
    public let at: DropCell?
    public let items: [DragDropItem]?

    public init(at: DropCell? = nil, items: [DragDropItem]? = nil) {
        self.at = at
        self.items = items
    }
}

public struct BlockDropSendEntry: Codable, Equatable, Sendable {
    public let item: Int
    public let ref: String

    public init(item: Int, ref: String) {
        self.item = item
        self.ref = ref
    }
}

public struct BlockDropResponse: Codable, Equatable, Sendable {
    public let send: [BlockDropSendEntry]?

    public init(send: [BlockDropSendEntry]? = nil) {
        self.send = send
    }
}

// MARK: - Plugin Lifecycle Events

public struct BlockCreatorsChangedEvent: Codable, Equatable, Sendable {
    public let creators: [BlockCreatorInfo]?
    public let host_id: String?

    public init(creators: [BlockCreatorInfo]? = nil, host_id: String? = nil) {
        self.creators = creators
        self.host_id = host_id
    }
}

public struct BlockUnavailableEvent: Codable, Equatable, Sendable {
    public let block_id: String
    public let session_id: String?
    public let creator_name: String?
    public let plugin: String?
    public let reason: String?
    public let message: String?

    public init(
        block_id: String,
        session_id: String? = nil,
        creator_name: String? = nil,
        plugin: String? = nil,
        reason: String? = nil,
        message: String? = nil
    ) {
        self.block_id = block_id
        self.session_id = session_id
        self.creator_name = creator_name
        self.plugin = plugin
        self.reason = reason
        self.message = message
    }
}

public struct PluginCrashedEvent: Codable, Equatable, Sendable {
    public let plugin: String
    public let exit_code: Int?
    public let error: String?
    public let attempt: Int?
    public let backoff_seconds: Int?
    public let message: String?

    public init(
        plugin: String,
        exit_code: Int? = nil,
        error: String? = nil,
        attempt: Int? = nil,
        backoff_seconds: Int? = nil,
        message: String? = nil
    ) {
        self.plugin = plugin
        self.exit_code = exit_code
        self.error = error
        self.attempt = attempt
        self.backoff_seconds = backoff_seconds
        self.message = message
    }
}

public struct PluginFailedEvent: Codable, Equatable, Sendable {
    public let plugin: String
    public let attempts: Int?
    public let error: String?
    public let message: String?

    public init(
        plugin: String,
        attempts: Int? = nil,
        error: String? = nil,
        message: String? = nil
    ) {
        self.plugin = plugin
        self.attempts = attempts
        self.error = error
        self.message = message
    }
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
