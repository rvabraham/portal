import ClientCore
import Foundation

/// Manages locating, installing, and launching the bundled Go `portal` server
/// helper bundle placed directly in `Contents/Helpers/PortalServer.app` so
/// macOS `codesign --verify --deep --strict` validates cleanly.
public actor BundledServerManager {
    public static let helperDirectoryRelativePath =
        "Contents/Helpers/PortalServer.app/Contents/MacOS"
    public static let helperRelativePath =
        "Contents/Helpers/PortalServer.app/Contents/MacOS/portal"
    public static let bundledHelperNames = [
        "portal",
        "portaldev",
        "portal-net-tailscale",
        "portal-net-pair",
    ]

    private var serverProcess: Process?
    public private(set) var activeSocketPath: String

    public init(socketPath: String = HostConfiguration.defaultLocalSocketPath()) {
        self.activeSocketPath = socketPath
    }

    public static func locateBundledBinary(bundleURL: URL = Bundle.main.bundleURL) -> URL? {
        let candidate = bundleURL.appendingPathComponent(helperRelativePath)
        if FileManager.default.isExecutableFile(atPath: candidate.path) {
            return candidate
        }
        return nil
    }

    public static func locateInstalledBinary() -> URL? {
        guard let appSupport = FileManager.default.urls(
            for: .applicationSupportDirectory,
            in: .userDomainMask
        ).first else {
            return nil
        }
        let installed = appSupport
            .appendingPathComponent("dev.portal.app/PortalServer/Versions/Current/PortalServer.app/Contents/MacOS/portal")
        if FileManager.default.isExecutableFile(atPath: installed.path) {
            return installed
        }
        return nil
    }

    public static func resolveServerExecutable() -> URL? {
        if let bundled = locateBundledBinary() {
            return bundled
        }
        if let installed = locateInstalledBinary() {
            return installed
        }
        let pathValue = ProcessInfo.processInfo.environment["PATH"] ?? "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin"
        for dir in pathValue.split(separator: ":") {
            let candidate = URL(fileURLWithPath: String(dir)).appendingPathComponent("portal")
            if FileManager.default.isExecutableFile(atPath: candidate.path) {
                return candidate
            }
        }
        return nil
    }

    public func ensureRunning() async throws -> String {
        if FileManager.default.fileExists(atPath: activeSocketPath) {
            return activeSocketPath
        }
        guard let binary = Self.resolveServerExecutable() else {
            throw NSError(
                domain: "dev.portal.server",
                code: 1,
                userInfo: [NSLocalizedDescriptionKey: "Bundled portal server helper not found in Portal.app"]
            )
        }

        let sockDir = URL(fileURLWithPath: activeSocketPath).deletingLastPathComponent()
        try FileManager.default.createDirectory(at: sockDir, withIntermediateDirectories: true)

        let proc = Process()
        proc.executableURL = binary
        var env = ProcessInfo.processInfo.environment
        env["REX_BIN_DIR"] = binary.deletingLastPathComponent().path
        proc.environment = env
        proc.arguments = ["server", "run", "--socket", activeSocketPath, "--exit-empty"]
        proc.standardOutput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        try proc.run()
        self.serverProcess = proc

        for _ in 0..<80 {
            if FileManager.default.fileExists(atPath: activeSocketPath) {
                return activeSocketPath
            }
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        return activeSocketPath
    }

    public func stopIfManaged() {
        if let proc = serverProcess, proc.isRunning {
            proc.terminate()
        }
        serverProcess = nil
    }
}
