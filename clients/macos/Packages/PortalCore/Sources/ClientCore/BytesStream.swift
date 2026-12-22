import Foundation

/// Protocol identifier and empty-marker framing for `rex.data.bytes.v1`.
/// Per protocol spec, both client and server signal end-of-stream with an
/// explicit zero-length binary message (`Data()`). Closing without the empty
/// frame does not complete an upload.
public enum BytesStreamProtocol {
    public static let subprotocol = "rex.data.bytes.v1"
    public static let legacySubprotocol = "rex.bytes.v1"
    public static let defaultChunkSize = 64 * 1024
    public static let endOfStreamMarker = Data()
}

public struct BytesStreamChunk: Equatable, Sendable {
    public let payload: Data
    public let isEndOfStream: Bool

    public init(payload: Data) {
        self.payload = payload
        self.isEndOfStream = payload.isEmpty
    }

    public static let endOfStream = BytesStreamChunk(payload: Data())
}

public enum BytesStreamCodec {
    /// Splits arbitrary bytes into bounded binary frames followed by the required
    /// empty end-of-stream marker (`Data()`).
    public static func encodeUploadFrames(
        data: Data,
        chunkSize: Int = BytesStreamProtocol.defaultChunkSize
    ) -> [Data] {
        let size = max(1, chunkSize)
        var frames: [Data] = []
        var offset = data.startIndex
        while offset < data.endIndex {
            let end = data.index(offset, offsetBy: size, limitedBy: data.endIndex) ?? data.endIndex
            frames.append(Data(data[offset..<end]))
            offset = end
        }
        frames.append(BytesStreamProtocol.endOfStreamMarker)
        return frames
    }

    /// Reassembles received `rex.data.bytes.v1` frames and reports whether the
    /// explicit empty end-of-stream marker was observed.
    public static func decodeStreamFrames(_ frames: [Data]) -> (data: Data, completed: Bool) {
        var result = Data()
        for frame in frames {
            if frame.isEmpty {
                return (result, true)
            }
            result.append(frame)
        }
        return (result, false)
    }
}

public struct TerminalUploadBeginArgs: Codable, Equatable, Sendable {
    public let ref: String
    public let name: String
    public let size: Int
    public let batch: String?
    public let index: Int?
    public let count: Int?

    public init(
        ref: String = "upload:\(UUID().uuidString.lowercased())",
        name: String,
        size: Int,
        batch: String? = nil,
        index: Int? = nil,
        count: Int? = nil
    ) {
        self.ref = ref
        self.name = name
        self.size = size
        self.batch = batch
        self.index = index
        self.count = count
    }
}

public struct TerminalDownloadBeginArgs: Codable, Equatable, Sendable {
    public let ref: String
    public let path: String
    public let if_none_match: String?

    public init(
        ref: String = "download:\(UUID().uuidString.lowercased())",
        path: String,
        ifNoneMatch: String? = nil
    ) {
        self.ref = ref
        self.path = path
        self.if_none_match = ifNoneMatch
    }
}

public struct DroppedFileItem: Identifiable, Equatable, Sendable {
    public let id: String
    public let fileURL: URL
    public let fileName: String
    public let byteCount: Int

    public init(id: String = UUID().uuidString, fileURL: URL, byteCount: Int) {
        self.id = id
        self.fileURL = fileURL
        self.fileName = fileURL.lastPathComponent
        self.byteCount = byteCount
    }
}

/// Manages drag-and-drop file transfer queueing, progress, and cancellation state over `rex.data.bytes.v1`.
public struct FileUploadState: Identifiable, Equatable, Sendable {
    public enum Direction: String, Equatable, Sendable {
        case upload
        case download
        case crossHost
    }

    public enum Phase: Equatable, Sendable {
        case queued
        case uploading(bytesSent: Int, totalBytes: Int)
        case completed(remotePath: String?)
        case failed(String)
        case cancelled
    }

    public let id: String
    public let fileName: String
    public let totalBytes: Int
    public let batchID: String?
    public let index: Int
    public let count: Int
    public let direction: Direction
    public let sourceBlockID: String?
    public let targetBlockID: String?
    public var phase: Phase

    public init(
        id: String = "upload:\(UUID().uuidString.lowercased())",
        fileName: String,
        totalBytes: Int,
        batchID: String? = nil,
        index: Int = 0,
        count: Int = 1,
        direction: Direction = .upload,
        sourceBlockID: String? = nil,
        targetBlockID: String? = nil,
        phase: Phase = .queued
    ) {
        self.id = id
        self.fileName = fileName
        self.totalBytes = totalBytes
        self.batchID = batchID
        self.index = index
        self.count = count
        self.direction = direction
        self.sourceBlockID = sourceBlockID
        self.targetBlockID = targetBlockID
        self.phase = phase
    }

    public var isActive: Bool {
        switch phase {
        case .queued, .uploading: return true
        case .completed, .failed, .cancelled: return false
        }
    }

    public var progress: Double {
        guard totalBytes > 0 else { return 1.0 }
        switch phase {
        case .queued: return 0.0
        case .uploading(let sent, let total): return min(1.0, Double(sent) / Double(max(1, total)))
        case .completed: return 1.0
        case .failed, .cancelled: return 0.0
        }
    }
}
