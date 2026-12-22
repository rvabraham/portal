import CoreGraphics
import Foundation
import ImageIO

// MARK: - Kitty Graphics Protocol Types

/// Decoded premultiplied BGRA8 image payload ready for direct `MTLTexture` upload.
public struct KittyImageAsset: Sendable {
    public let id: UInt32
    public let revision: UInt64
    public let width: Int
    public let height: Int
    public let bgraPixels: Data

    public var cacheKey: UInt64 {
        (UInt64(id) << 32) | (revision & 0xFFFF_FFFF)
    }

    public init(id: UInt32, revision: UInt64, width: Int, height: Int, bgraPixels: Data) {
        self.id = id
        self.revision = revision
        self.width = width
        self.height = height
        self.bgraPixels = bgraPixels
    }
}

/// Describes a placed Kitty image quad in terminal cell coordinates.
public struct KittyImagePlacement: Equatable, Sendable {
    public let imageID: UInt32
    public let placementID: UInt32
    public let imageRevision: UInt64
    public let col: Int
    public let row: Int
    public let columns: Int
    public let rows: Int
    public let pixelWidth: Int
    public let pixelHeight: Int
    public let xOffsetPx: Int
    public let yOffsetPx: Int
    public let zIndex: Int
    public let uvOriginX: Float
    public let uvOriginY: Float
    public let uvEndX: Float
    public let uvEndY: Float

    public init(
        imageID: UInt32,
        placementID: UInt32 = 0,
        imageRevision: UInt64,
        col: Int,
        row: Int,
        columns: Int,
        rows: Int,
        pixelWidth: Int,
        pixelHeight: Int,
        xOffsetPx: Int = 0,
        yOffsetPx: Int = 0,
        zIndex: Int = 0,
        uvOriginX: Float = 0,
        uvOriginY: Float = 0,
        uvEndX: Float = 1,
        uvEndY: Float = 1
    ) {
        self.imageID = imageID
        self.placementID = placementID
        self.imageRevision = imageRevision
        self.col = col
        self.row = row
        self.columns = columns
        self.rows = rows
        self.pixelWidth = pixelWidth
        self.pixelHeight = pixelHeight
        self.xOffsetPx = xOffsetPx
        self.yOffsetPx = yOffsetPx
        self.zIndex = zIndex
        self.uvOriginX = uvOriginX
        self.uvOriginY = uvOriginY
        self.uvEndX = uvEndX
        self.uvEndY = uvEndY
    }
}

/// Immutable snapshot passed from `TerminalSurface` to `MetalTerminalRenderer`.
public struct KittyGraphicsSnapshot: Equatable, Sendable {
    public let placements: [KittyImagePlacement]
    public let assets: [UInt32: KittyImageAsset]
    public let generation: UInt64

    public init(
        placements: [KittyImagePlacement] = [],
        assets: [UInt32: KittyImageAsset] = [:],
        generation: UInt64 = 0
    ) {
        self.placements = placements
        self.assets = assets
        self.generation = generation
    }

    public static let empty = KittyGraphicsSnapshot()

    public static func == (lhs: KittyGraphicsSnapshot, rhs: KittyGraphicsSnapshot) -> Bool {
        lhs.generation == rhs.generation && lhs.placements == rhs.placements
    }
}

// MARK: - Ordered Stream Segment

public enum KittyStreamSegment: Equatable, Sendable {
    case vtBytes(Data)
    case kittyCommand(control: [Character: String], payload: Data)
}

// MARK: - Kitty Graphics Protocol Parser & Image Store

/// Stateful APC parser (`ESC _ G <k=v,...>;<base64> ESC \`) supporting direct
/// transmission (`t=d`), actions `t`/`T`/`p`/`d`, quiet flags `q=1`/`q=2`,
/// formats `f=100` (PNG via ImageIO), `f=32` (RGBA), `f=24` (RGB), and chunked
/// transfers (`m=1` ... `m=0`).
public final class KittyGraphicsParser: @unchecked Sendable {
    public static let maxImagePixels = 16_777_216 // 4096x4096
    public static let maxStoreBytes = 64 * 1024 * 1024
    public static let maxChunkBufferBytes = 32 * 1024 * 1024

    private enum State {
        case ground
        case esc
        case inAPCStart
        case inKittyAPC
        case inKittyAPCEsc
        case inOtherAPC
        case inOtherAPCEsc
    }

    private let lock = NSLock()
    private var state: State = .ground
    private var apcBuffer: [UInt8] = []
    private var nonKittyPrefix: [UInt8] = []

    // Chunked transfer accumulator
    private var chunkControl: [Character: String] = [:]
    private var chunkBase64: Data = Data()
    private var chunkActive: Bool = false

    // Image store & placements
    private var nextAutoID: UInt32 = 1
    private var nextRevision: UInt64 = 1
    private var generation: UInt64 = 0
    private var images: [UInt32: KittyImageAsset] = [:]
    private var imageOrder: [UInt32] = []
    private var placements: [KittyImagePlacement] = []

    public var onResponse: ((Data) -> Void)?

    public init() {}

    /// Splits incoming raw VT bytes into ordered `.vtBytes` and `.kittyCommand`
    /// segments so cursor positioning emitted before an APC image placement is
    /// applied to the terminal before the placement resolves `(cursorX, cursorY)`.
    public func parseSegments(_ input: Data) -> [KittyStreamSegment] {
        lock.lock()
        defer { lock.unlock() }

        var segments: [KittyStreamSegment] = []
        var pendingVT: [UInt8] = []

        func flushVT() {
            if !pendingVT.isEmpty {
                segments.append(.vtBytes(Data(pendingVT)))
                pendingVT.removeAll(keepingCapacity: true)
            }
        }

        for byte in input {
            switch state {
            case .ground:
                if byte == 0x1B {
                    state = .esc
                } else if byte == 0x9F {
                    // 8-bit APC introducer
                    flushVT()
                    nonKittyPrefix = [0x9F]
                    state = .inAPCStart
                } else {
                    pendingVT.append(byte)
                }

            case .esc:
                if byte == 0x5F { // '_'
                    flushVT()
                    nonKittyPrefix = [0x1B, 0x5F]
                    state = .inAPCStart
                } else if byte == 0x1B {
                    pendingVT.append(0x1B)
                    // remain in .esc
                } else {
                    pendingVT.append(0x1B)
                    pendingVT.append(byte)
                    state = .ground
                }

            case .inAPCStart:
                if byte == 0x47 { // 'G' -> Kitty graphics protocol APC
                    apcBuffer.removeAll(keepingCapacity: true)
                    nonKittyPrefix.removeAll(keepingCapacity: true)
                    state = .inKittyAPC
                } else {
                    // Non-Kitty APC: pass through unchanged.
                    pendingVT.append(contentsOf: nonKittyPrefix)
                    nonKittyPrefix.removeAll(keepingCapacity: true)
                    pendingVT.append(byte)
                    if byte == 0x1B {
                        state = .inOtherAPCEsc
                    } else if byte == 0x9C {
                        state = .ground
                    } else {
                        state = .inOtherAPC
                    }
                }

            case .inKittyAPC:
                if byte == 0x1B {
                    state = .inKittyAPCEsc
                } else if byte == 0x9C { // 8-bit ST
                    if let cmd = Self.decodeAPCPayload(apcBuffer) {
                        segments.append(.kittyCommand(control: cmd.control, payload: cmd.payload))
                    }
                    apcBuffer.removeAll(keepingCapacity: true)
                    state = .ground
                } else if apcBuffer.count < Self.maxChunkBufferBytes {
                    apcBuffer.append(byte)
                }

            case .inKittyAPCEsc:
                if byte == 0x5C { // '\' -> ST
                    if let cmd = Self.decodeAPCPayload(apcBuffer) {
                        segments.append(.kittyCommand(control: cmd.control, payload: cmd.payload))
                    }
                    apcBuffer.removeAll(keepingCapacity: true)
                    state = .ground
                } else if byte == 0x1B {
                    if apcBuffer.count < Self.maxChunkBufferBytes {
                        apcBuffer.append(0x1B)
                    }
                } else {
                    if apcBuffer.count + 2 <= Self.maxChunkBufferBytes {
                        apcBuffer.append(0x1B)
                        apcBuffer.append(byte)
                    }
                    state = .inKittyAPC
                }

            case .inOtherAPC:
                pendingVT.append(byte)
                if byte == 0x1B {
                    state = .inOtherAPCEsc
                } else if byte == 0x9C {
                    state = .ground
                }

            case .inOtherAPCEsc:
                pendingVT.append(byte)
                if byte == 0x5C {
                    state = .ground
                } else if byte != 0x1B {
                    state = .inOtherAPC
                }
            }
        }

        flushVT()
        return segments
    }

    /// Executes a parsed Kitty graphics command against the image store and placement list.
    /// Returns the number of columns the cursor should advance (0 if `C=1` or non-displaying).
    @discardableResult
    public func applyCommand(
        control: [Character: String],
        payload: Data,
        cursorCol: Int,
        cursorRow: Int,
        gridCols: Int,
        gridRows: Int,
        cellWidthPx: Int,
        cellHeightPx: Int
    ) -> (imageID: UInt32?, response: Data?) {
        lock.lock()
        var effectiveControl = control
        var rawPayload = payload
        let more = control["m"] == "1"

        if chunkActive {
            if chunkBase64.count + payload.count <= Self.maxChunkBufferBytes {
                chunkBase64.append(payload)
            }
            if more {
                lock.unlock()
                return (nil, nil)
            }
            // Merge initial control keys (first chunk carries metadata).
            for (k, v) in chunkControl where effectiveControl[k] == nil {
                effectiveControl[k] = v
            }
            rawPayload = chunkBase64
            chunkBase64 = Data()
            chunkControl = [:]
            chunkActive = false
        } else if more {
            chunkControl = control
            chunkBase64 = payload
            chunkActive = true
            lock.unlock()
            return (nil, nil)
        }

        let action = effectiveControl["a"]?.first ?? "T"
        let quiet = Int(effectiveControl["q"] ?? "0") ?? 0
        let transmission = effectiveControl["t"]?.first ?? "d"
        let requestedID = effectiveControl["i"].flatMap { UInt32($0) }
        let placementID = effectiveControl["p"].flatMap { UInt32($0) } ?? 0

        var response: Data?
        var outID: UInt32?

        switch action {
        case "t", "T":
            guard transmission == "d" else {
                response = Self.makeResponse(id: requestedID, quiet: quiet, error: "EINVAL:unsupported transmission medium")
                break
            }
            let decodedData = Data(base64Encoded: rawPayload, options: .ignoreUnknownCharacters) ?? Data()
            let format = Int(effectiveControl["f"] ?? "32") ?? 32
            let srcWidth = Int(effectiveControl["s"] ?? "0") ?? 0
            let srcHeight = Int(effectiveControl["v"] ?? "0") ?? 0

            guard let pixelBuffer = Self.decodePixels(data: decodedData, format: format, width: srcWidth, height: srcHeight) else {
                response = Self.makeResponse(id: requestedID, quiet: quiet, error: "ENOENT:failed to decode image data")
                break
            }

            let imageID: UInt32
            if let requestedID, requestedID > 0 {
                imageID = requestedID
            } else {
                imageID = nextAutoID
                nextAutoID &+= 1
                if nextAutoID == 0 { nextAutoID = 1 }
            }

            let rev = nextRevision
            nextRevision &+= 1
            let asset = KittyImageAsset(
                id: imageID,
                revision: rev,
                width: pixelBuffer.width,
                height: pixelBuffer.height,
                bgraPixels: pixelBuffer.bgra
            )
            storeAssetLocked(asset)
            outID = imageID

            if action == "T" {
                let placement = Self.buildPlacement(
                    asset: asset,
                    placementID: placementID,
                    control: effectiveControl,
                    cursorCol: cursorCol,
                    cursorRow: cursorRow,
                    gridCols: gridCols,
                    gridRows: gridRows,
                    cellWidthPx: cellWidthPx,
                    cellHeightPx: cellHeightPx
                )
                insertOrReplacePlacementLocked(placement)
            }
            generation &+= 1
            response = Self.makeResponse(id: imageID, quiet: quiet, error: nil)

        case "p":
            guard let imageID = requestedID, let asset = images[imageID] else {
                response = Self.makeResponse(id: requestedID, quiet: quiet, error: "ENOENT:image not found")
                break
            }
            let placement = Self.buildPlacement(
                asset: asset,
                placementID: placementID,
                control: effectiveControl,
                cursorCol: cursorCol,
                cursorRow: cursorRow,
                gridCols: gridCols,
                gridRows: gridRows,
                cellWidthPx: cellWidthPx,
                cellHeightPx: cellHeightPx
            )
            insertOrReplacePlacementLocked(placement)
            generation &+= 1
            outID = imageID
            response = Self.makeResponse(id: imageID, quiet: quiet, error: nil)

        case "d":
            let deleteMode = effectiveControl["d"]?.first ?? "a"
            switch deleteMode {
            case "a", "A":
                placements.removeAll()
                if deleteMode == "A" {
                    images.removeAll()
                    imageOrder.removeAll()
                }
            case "i", "I":
                if let imageID = requestedID {
                    if placementID > 0 {
                        placements.removeAll { $0.imageID == imageID && $0.placementID == placementID }
                    } else {
                        placements.removeAll { $0.imageID == imageID }
                    }
                    if deleteMode == "I" && !placements.contains(where: { $0.imageID == imageID }) {
                        images.removeValue(forKey: imageID)
                        imageOrder.removeAll { $0 == imageID }
                    }
                }
            case "c", "C":
                let removedIDs = placements.filter { p in
                    cursorCol >= p.col && cursorCol < p.col + p.columns &&
                        cursorRow >= p.row && cursorRow < p.row + p.rows
                }.map(\.imageID)
                placements.removeAll { p in
                    cursorCol >= p.col && cursorCol < p.col + p.columns &&
                        cursorRow >= p.row && cursorRow < p.row + p.rows
                }
                if deleteMode == "C" {
                    for id in removedIDs where !placements.contains(where: { $0.imageID == id }) {
                        images.removeValue(forKey: id)
                        imageOrder.removeAll { $0 == id }
                    }
                }
            default:
                break
            }
            generation &+= 1

        default:
            break
        }

        let callback = onResponse
        lock.unlock()
        if let response {
            callback?(response)
        }
        return (outID, response)
    }

    public func snapshot() -> KittyGraphicsSnapshot {
        lock.lock()
        defer { lock.unlock() }
        if placements.isEmpty && images.isEmpty {
            return .empty
        }
        return KittyGraphicsSnapshot(placements: placements, assets: images, generation: generation)
    }

    public func reset() {
        lock.lock()
        state = .ground
        apcBuffer.removeAll()
        nonKittyPrefix.removeAll()
        chunkActive = false
        chunkControl.removeAll()
        chunkBase64.removeAll()
        images.removeAll()
        imageOrder.removeAll()
        placements.removeAll()
        generation &+= 1
        lock.unlock()
    }

    // MARK: - Helpers

    private func storeAssetLocked(_ asset: KittyImageAsset) {
        images[asset.id] = asset
        imageOrder.removeAll { $0 == asset.id }
        imageOrder.append(asset.id)

        var totalBytes = images.values.reduce(0) { $0 + $1.bgraPixels.count }
        while totalBytes > Self.maxStoreBytes && imageOrder.count > 1 {
            let evictID = imageOrder.removeFirst()
            if let evicted = images.removeValue(forKey: evictID) {
                totalBytes -= evicted.bgraPixels.count
                placements.removeAll { $0.imageID == evictID }
            }
        }
    }

    private func insertOrReplacePlacementLocked(_ placement: KittyImagePlacement) {
        if placement.placementID > 0 {
            placements.removeAll { $0.imageID == placement.imageID && $0.placementID == placement.placementID }
        }
        placements.append(placement)
    }

    private static func decodeAPCPayload(_ bytes: [UInt8]) -> (control: [Character: String], payload: Data)? {
        guard !bytes.isEmpty else { return nil }
        let controlSlice: ArraySlice<UInt8>
        let payloadSlice: ArraySlice<UInt8>
        if let semiIdx = bytes.firstIndex(of: 0x3B) { // ';'
            controlSlice = bytes[bytes.startIndex..<semiIdx]
            payloadSlice = bytes[bytes.index(after: semiIdx)..<bytes.endIndex]
        } else {
            controlSlice = bytes[...]
            payloadSlice = []
        }

        var control: [Character: String] = [:]
        if let header = String(bytes: controlSlice, encoding: .utf8), !header.isEmpty {
            for pair in header.split(separator: ",") {
                guard let eq = pair.firstIndex(of: "=") else { continue }
                let keyStr = pair[pair.startIndex..<eq]
                let valStr = pair[pair.index(after: eq)..<pair.endIndex]
                if let key = keyStr.first, keyStr.count == 1 {
                    control[key] = String(valStr)
                }
            }
        }
        return (control, Data(payloadSlice))
    }

    private static func makeResponse(id: UInt32?, quiet: Int, error: String?) -> Data? {
        if quiet >= 2 { return nil }
        if quiet == 1 && error == nil { return nil }
        guard let id, id > 0 else { return nil }
        let status = error ?? "OK"
        return Data("\u{1B}_Gi=\(id);\(status)\u{1B}\\".utf8)
    }

    private static func buildPlacement(
        asset: KittyImageAsset,
        placementID: UInt32,
        control: [Character: String],
        cursorCol: Int,
        cursorRow: Int,
        gridCols: Int,
        gridRows: Int,
        cellWidthPx: Int,
        cellHeightPx: Int
    ) -> KittyImagePlacement {
        let cw = max(1, cellWidthPx)
        let ch = max(1, cellHeightPx)
        let reqCols = Int(control["c"] ?? "0") ?? 0
        let reqRows = Int(control["r"] ?? "0") ?? 0
        let xOff = Int(control["X"] ?? "0") ?? 0
        let yOff = Int(control["Y"] ?? "0") ?? 0
        let zIdx = Int(control["z"] ?? "0") ?? 0

        let srcX = max(0, min(asset.width, Int(control["x"] ?? "0") ?? 0))
        let srcY = max(0, min(asset.height, Int(control["y"] ?? "0") ?? 0))
        let rawSrcW = Int(control["w"] ?? "0") ?? 0
        let rawSrcH = Int(control["h"] ?? "0") ?? 0
        let srcW = rawSrcW > 0 ? min(asset.width - srcX, rawSrcW) : max(1, asset.width - srcX)
        let srcH = rawSrcH > 0 ? min(asset.height - srcY, rawSrcH) : max(1, asset.height - srcY)

        let aspect = Double(srcW) / Double(max(1, srcH))
        let cellAspect = Double(cw) / Double(ch)
        let availCols = max(1, gridCols - max(0, cursorCol))
        let availRows = max(1, gridRows - max(0, cursorRow))

        let finalCols: Int
        let finalRows: Int
        if reqCols > 0 && reqRows > 0 {
            finalCols = reqCols
            finalRows = reqRows
        } else if reqCols > 0 {
            finalCols = reqCols
            finalRows = max(1, Int((Double(reqCols) * cellAspect / aspect).rounded(.up)))
        } else if reqRows > 0 {
            finalRows = reqRows
            finalCols = max(1, Int((Double(reqRows) * aspect / cellAspect).rounded(.up)))
        } else {
            let natCols = max(1, Int((Double(srcW) / Double(cw)).rounded(.up)))
            let natRows = max(1, Int((Double(srcH) / Double(ch)).rounded(.up)))
            if natCols <= availCols && natRows <= availRows {
                finalCols = natCols
                finalRows = natRows
            } else {
                let scaleW = Double(availCols * cw) / Double(max(1, srcW))
                let scaleH = Double(availRows * ch) / Double(max(1, srcH))
                let fit = min(scaleW, scaleH)
                finalCols = max(1, Int((Double(srcW) * fit / Double(cw)).rounded()))
                finalRows = max(1, Int((Double(srcH) * fit / Double(ch)).rounded()))
            }
        }

        let u0 = Float(srcX) / Float(max(1, asset.width))
        let v0 = Float(srcY) / Float(max(1, asset.height))
        let u1 = Float(srcX + srcW) / Float(max(1, asset.width))
        let v1 = Float(srcY + srcH) / Float(max(1, asset.height))

        return KittyImagePlacement(
            imageID: asset.id,
            placementID: placementID,
            imageRevision: asset.revision,
            col: max(0, cursorCol),
            row: max(0, cursorRow),
            columns: finalCols,
            rows: finalRows,
            pixelWidth: srcW,
            pixelHeight: srcH,
            xOffsetPx: xOff,
            yOffsetPx: yOff,
            zIndex: zIdx,
            uvOriginX: u0,
            uvOriginY: v0,
            uvEndX: u1,
            uvEndY: v1
        )
    }

    /// Decodes `f=100` (PNG/ImageIO), `f=32` (RGBA), or `f=24` (RGB) into premultiplied BGRA8.
    public static func decodePixels(data: Data, format: Int, width: Int, height: Int) -> (width: Int, height: Int, bgra: Data)? {
        guard !data.isEmpty else { return nil }
        switch format {
        case 100:
            guard let source = CGImageSourceCreateWithData(data as CFData, nil),
                  let cgImage = CGImageSourceCreateImageAtIndex(source, 0, nil) else {
                return nil
            }
            let w = cgImage.width
            let h = cgImage.height
            guard w > 0, h > 0, w * h <= maxImagePixels else { return nil }
            let bytesPerRow = w * 4
            var bgra = Data(count: bytesPerRow * h)
            let space = CGColorSpaceCreateDeviceRGB()
            let bitmapInfo = CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue
            let rendered = bgra.withUnsafeMutableBytes { ptr -> Bool in
                guard let base = ptr.baseAddress,
                      let ctx = CGContext(
                          data: base,
                          width: w,
                          height: h,
                          bitsPerComponent: 8,
                          bytesPerRow: bytesPerRow,
                          space: space,
                          bitmapInfo: bitmapInfo
                      ) else {
                    return false
                }
                ctx.interpolationQuality = .high
                ctx.draw(cgImage, in: CGRect(x: 0, y: 0, width: w, height: h))
                return true
            }
            return rendered ? (w, h, bgra) : nil

        case 32:
            guard width > 0, height > 0, width <= 16_384, height <= 16_384, width * height <= maxImagePixels else { return nil }
            let expected = width * height * 4
            guard data.count >= expected else { return nil }
            var bgra = Data(count: expected)
            data.withUnsafeBytes { srcRaw in
                bgra.withUnsafeMutableBytes { dstRaw in
                    let src = srcRaw.bindMemory(to: UInt8.self)
                    let dst = dstRaw.bindMemory(to: UInt8.self)
                    var i = 0
                    while i < expected {
                        let r = UInt16(src[i])
                        let g = UInt16(src[i + 1])
                        let b = UInt16(src[i + 2])
                        let a = UInt16(src[i + 3])
                        dst[i] = UInt8((b * a + 127) / 255)
                        dst[i + 1] = UInt8((g * a + 127) / 255)
                        dst[i + 2] = UInt8((r * a + 127) / 255)
                        dst[i + 3] = UInt8(a)
                        i += 4
                    }
                }
            }
            return (width, height, bgra)

        case 24:
            guard width > 0, height > 0, width <= 16_384, height <= 16_384, width * height <= maxImagePixels else { return nil }
            let expected = width * height * 3
            guard data.count >= expected else { return nil }
            var bgra = Data(count: width * height * 4)
            data.withUnsafeBytes { srcRaw in
                bgra.withUnsafeMutableBytes { dstRaw in
                    let src = srcRaw.bindMemory(to: UInt8.self)
                    let dst = dstRaw.bindMemory(to: UInt8.self)
                    let pixels = width * height
                    for p in 0..<pixels {
                        let si = p * 3
                        let di = p * 4
                        dst[di] = src[si + 2]     // B
                        dst[di + 1] = src[si + 1] // G
                        dst[di + 2] = src[si]     // R
                        dst[di + 3] = 255         // A
                    }
                }
            }
            return (width, height, bgra)

        default:
            return nil
        }
    }
}
