import Foundation

/// Audio data subprotocols negotiated for `com.superlogical.audio` blocks (API rev 40+).
public enum AudioSubprotocol: String, CaseIterable, Codable, Sendable {
    case microphonePCM16k = "rex.data.audio.microphone.pcm16k.v1"
    case speakerPCM24k = "rex.data.audio.speaker.pcm24k.v1"
    case speakerPCM48kStereo = "rex.data.audio.speaker.pcm48k.stereo.v1"

    public var sampleRate: Int {
        switch self {
        case .microphonePCM16k: return 16_000
        case .speakerPCM24k: return 24_000
        case .speakerPCM48kStereo: return 48_000
        }
    }

    public var channels: Int {
        switch self {
        case .microphonePCM16k, .speakerPCM24k: return 1
        case .speakerPCM48kStereo: return 2
        }
    }

    public var bytesPerSample: Int { 2 } // signed 16-bit little-endian PCM

    public var frameStrideBytes: Int { channels * bytesPerSample }

    public var displayName: String {
        switch self {
        case .microphonePCM16k: return "Mic 16 kHz Mono"
        case .speakerPCM24k: return "Speaker 24 kHz Mono"
        case .speakerPCM48kStereo: return "Speaker 48 kHz Stereo"
        }
    }

    public var isInput: Bool { self == .microphonePCM16k }
}

public struct AudioStatus: Codable, Equatable, Sendable {
    public var microphoneEnabled: Bool
    public var speakerEnabled: Bool
    public var microphoneMuted: Bool
    public var speakerMuted: Bool
    public var activeSubprotocol: AudioSubprotocol
    public var inputLevel: Double   // 0.0 ... 1.0 RMS
    public var outputLevel: Double  // 0.0 ... 1.0 RMS
    public var connectedDeviceName: String?
    public var driverInstalled: Bool

    public init(
        microphoneEnabled: Bool = false,
        speakerEnabled: Bool = false,
        microphoneMuted: Bool = false,
        speakerMuted: Bool = false,
        activeSubprotocol: AudioSubprotocol = .microphonePCM16k,
        inputLevel: Double = 0,
        outputLevel: Double = 0,
        connectedDeviceName: String? = nil,
        driverInstalled: Bool = false
    ) {
        self.microphoneEnabled = microphoneEnabled
        self.speakerEnabled = speakerEnabled
        self.microphoneMuted = microphoneMuted
        self.speakerMuted = speakerMuted
        self.activeSubprotocol = activeSubprotocol
        self.inputLevel = inputLevel
        self.outputLevel = outputLevel
        self.connectedDeviceName = connectedDeviceName
        self.driverInstalled = driverInstalled
    }
}

public enum PCMFrameError: Error, Equatable, Sendable {
    case misalignedByteCount(actual: Int, stride: Int)
}

/// Pure-Swift PCM16LE framing, validation, and RMS level metering for `rex.data.audio.*`.
public enum PCMFrameCodec {
    public static func encodeSamples(_ samples: [Int16]) -> Data {
        var data = Data(capacity: samples.count * 2)
        for s in samples {
            var le = s.littleEndian
            withUnsafeBytes(of: &le) { data.append(contentsOf: $0) }
        }
        return data
    }

    public static func decodeSamples(_ data: Data, subprotocol: AudioSubprotocol) throws -> [Int16] {
        guard data.count % subprotocol.frameStrideBytes == 0 else {
            throw PCMFrameError.misalignedByteCount(actual: data.count, stride: subprotocol.frameStrideBytes)
        }
        let sampleCount = data.count / 2
        var samples: [Int16] = []
        samples.reserveCapacity(sampleCount)
        data.withUnsafeBytes { raw in
            for i in 0..<sampleCount {
                let le = raw.loadUnaligned(fromByteOffset: i * 2, as: Int16.self)
                samples.append(Int16(littleEndian: le))
            }
        }
        return samples
    }

    /// Returns normalized RMS level in 0.0...1.0.
    public static func rmsLevel(_ samples: [Int16]) -> Double {
        guard !samples.isEmpty else { return 0.0 }
        var sumSquares: Double = 0
        for s in samples {
            let norm = Double(s) / Double(Int16.max)
            sumSquares += norm * norm
        }
        return min(1.0, sqrt(sumSquares / Double(samples.count)))
    }

    public static func durationMs(byteCount: Int, subprotocol: AudioSubprotocol) -> Double {
        let frames = Double(byteCount) / Double(max(1, subprotocol.frameStrideBytes))
        return (frames / Double(max(1, subprotocol.sampleRate))) * 1000.0
    }
}
