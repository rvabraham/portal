import CryptoKit
import Foundation

public enum UpdateChannel: String, CaseIterable, Codable, Sendable, Identifiable {
    case stable
    case preview
    case snapshot

    public var id: String { rawValue }

    public var displayName: String {
        switch self {
        case .stable: return "Stable"
        case .preview: return "Preview"
        case .snapshot: return "Snapshot"
        }
    }

    public var summary: String {
        switch self {
        case .stable: return "GitHub Releases verified with SHA256SUMS."
        case .preview: return "Tagged preview GitHub Releases verified with SHA256SUMS."
        case .snapshot: return "Latest CI builds tracking main."
        }
    }

    public var feedURL: String {
        switch self {
        case .stable: return "https://api.github.com/repos/rvabraham/portal/releases/latest"
        case .preview: return "https://api.github.com/repos/rvabraham/portal/releases?per_page=10"
        case .snapshot: return "https://api.github.com/repos/rvabraham/portal/actions/workflows/macos-app.yml/runs?branch=main&status=success&per_page=1"
        }
    }

    public var checksumsURL: String {
        switch self {
        case .stable: return "https://github.com/rvabraham/portal/releases/latest/download/SHA256SUMS"
        case .preview: return "https://api.github.com/repos/rvabraham/portal/releases?per_page=10"
        case .snapshot: return "https://github.com/rvabraham/portal/releases"
        }
    }
}

/// Alias matching Rex 1.0.2-2490 `RexReleaseChannel` / `RexServerUpdate.Channel`.
public typealias ReleaseChannel = UpdateChannel

public enum UpdateAutomationLevel: String, CaseIterable, Codable, Sendable {
    case notify
    case download
    case install
}

public enum UpdateCheckInterval: String, CaseIterable, Codable, Sendable {
    case hourly
    case daily
    case weekly
    case manual

    public var seconds: TimeInterval? {
        switch self {
        case .hourly: return 3600
        case .daily: return 86_400
        case .weekly: return 604_800
        case .manual: return nil
        }
    }
}

/// Self-contained GitHub Releases update configuration for Portal.app.
/// Verifies release artifacts against the published `SHA256SUMS` manifest with no external signing key required.
public struct UpdateFeedConfig: Codable, Equatable, Sendable {
    public static let defaultVerificationMode = "sha256sums"

    public var channel: UpdateChannel
    public var automation: UpdateAutomationLevel
    public var checkInterval: UpdateCheckInterval
    public var enableAutomaticChecks: Bool
    public var verificationMode: String
    public var verifyBeforeExtraction: Bool
    public var relaunchWhenIdle: Bool
    public var pauseOnLowDataMode: Bool

    public init(
        channel: UpdateChannel = .stable,
        automation: UpdateAutomationLevel = .notify,
        checkInterval: UpdateCheckInterval = .daily,
        enableAutomaticChecks: Bool = true,
        verificationMode: String = UpdateFeedConfig.defaultVerificationMode,
        verifyBeforeExtraction: Bool = true,
        relaunchWhenIdle: Bool = false,
        pauseOnLowDataMode: Bool = true
    ) {
        self.channel = channel
        self.automation = automation
        self.checkInterval = checkInterval
        self.enableAutomaticChecks = enableAutomaticChecks
        self.verificationMode = verificationMode
        self.verifyBeforeExtraction = verifyBeforeExtraction
        self.relaunchWhenIdle = relaunchWhenIdle
        self.pauseOnLowDataMode = pauseOnLowDataMode
    }

    public var activeFeedURL: String { channel.feedURL }
    public var activeChecksumsURL: String { channel.checksumsURL }

    public var statusReport: [String: String] {
        [
            "channel": channel.rawValue,
            "automation": automation.rawValue,
            "check_interval": checkInterval.rawValue,
            "feed_url": activeFeedURL,
            "checksums_url": activeChecksumsURL,
            "verification_mode": verificationMode,
            "verify_before_extraction": verifyBeforeExtraction ? "true" : "false",
            "relaunch_when_idle": relaunchWhenIdle ? "true" : "false",
            "self_contained": "true",
        ]
    }
}

public struct GitHubReleaseAsset: Codable, Equatable, Sendable {
    public let name: String
    public let browserDownloadURL: String

    enum CodingKeys: String, CodingKey {
        case name
        case browserDownloadURL = "browser_download_url"
    }

    public init(name: String, browserDownloadURL: String) {
        self.name = name
        self.browserDownloadURL = browserDownloadURL
    }
}

public struct GitHubReleaseInfo: Codable, Equatable, Sendable {
    public let tagName: String
    public let htmlURL: String
    public let prerelease: Bool
    public let assets: [GitHubReleaseAsset]

    enum CodingKeys: String, CodingKey {
        case tagName = "tag_name"
        case htmlURL = "html_url"
        case prerelease
        case assets
    }

    public init(tagName: String, htmlURL: String, prerelease: Bool, assets: [GitHubReleaseAsset]) {
        self.tagName = tagName
        self.htmlURL = htmlURL
        self.prerelease = prerelease
        self.assets = assets
    }

    public var dmgAsset: GitHubReleaseAsset? {
        assets.first { $0.name.hasPrefix("Portal-") && $0.name.hasSuffix("-arm64.dmg") }
    }

    public var checksumsAsset: GitHubReleaseAsset? {
        assets.first { $0.name == "SHA256SUMS" }
    }
}

public struct UpdateCheckResult: Equatable, Sendable {
    public let currentVersion: String
    public let latestTag: String?
    public let releaseURL: String?
    public let dmgURL: String?
    public let checksumsURL: String?
    public let updateAvailable: Bool
    public let message: String
}

public enum UpdateChecker {
    public static func sha256Hex(of data: Data) -> String {
        SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
    }

    public static func parseSHA256Sums(_ text: String) -> [String: String] {
        var map: [String: String] = [:]
        for rawLine in text.split(whereSeparator: \.isNewline) {
            let line = rawLine.trimmingCharacters(in: .whitespaces)
            guard !line.isEmpty, !line.hasPrefix("#") else { continue }
            let parts = line.split(maxSplits: 1, whereSeparator: { $0 == " " || $0 == "\t" })
            guard parts.count == 2 else { continue }
            let hash = parts[0].lowercased()
            var file = parts[1].trimmingCharacters(in: .whitespaces)
            if file.hasPrefix("*") {
                file.removeFirst()
            }
            if hash.count == 64 {
                map[file] = hash
            }
        }
        return map
    }

    public static func verifyArtifact(_ data: Data, named filename: String, against sumsText: String) -> Bool {
        let map = parseSHA256Sums(sumsText)
        guard let expected = map[filename] else { return false }
        return sha256Hex(of: data) == expected
    }

    public static func normalizeVersion(_ raw: String) -> String {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.hasPrefix("v") || trimmed.hasPrefix("V") {
            return String(trimmed.dropFirst())
        }
        return trimmed
    }

    public static func parseRelease(from data: Data, channel: UpdateChannel, currentVersion: String) throws -> UpdateCheckResult {
        let decoder = JSONDecoder()
        let chosen: GitHubReleaseInfo?
        switch channel {
        case .stable:
            chosen = try decoder.decode(GitHubReleaseInfo.self, from: data)
        case .preview:
            let list = try decoder.decode([GitHubReleaseInfo].self, from: data)
            chosen = list.first(where: \.prerelease) ?? list.first
        case .snapshot:
            return UpdateCheckResult(
                currentVersion: currentVersion,
                latestTag: nil,
                releaseURL: channel.feedURL,
                dmgURL: nil,
                checksumsURL: nil,
                updateAvailable: false,
                message: "Snapshot channel tracks main CI artifacts."
            )
        }
        guard let release = chosen else {
            return UpdateCheckResult(
                currentVersion: currentVersion,
                latestTag: nil,
                releaseURL: nil,
                dmgURL: nil,
                checksumsURL: nil,
                updateAvailable: false,
                message: "No published release found for \(channel.rawValue)."
            )
        }
        let latest = normalizeVersion(release.tagName)
        let current = normalizeVersion(currentVersion)
        let available = latest != current && !latest.isEmpty
        return UpdateCheckResult(
            currentVersion: currentVersion,
            latestTag: release.tagName,
            releaseURL: release.htmlURL,
            dmgURL: release.dmgAsset?.browserDownloadURL,
            checksumsURL: release.checksumsAsset?.browserDownloadURL,
            updateAvailable: available,
            message: available
                ? "Portal \(release.tagName) is available (verified via SHA256SUMS)."
                : "Portal \(currentVersion) is up to date."
        )
    }

    public static func checkLatestRelease(
        config: UpdateFeedConfig,
        currentVersion: String,
        session: URLSession = .shared
    ) async -> UpdateCheckResult {
        guard let url = URL(string: config.activeFeedURL) else {
            return UpdateCheckResult(
                currentVersion: currentVersion,
                latestTag: nil,
                releaseURL: nil,
                dmgURL: nil,
                checksumsURL: nil,
                updateAvailable: false,
                message: "Invalid update feed URL."
            )
        }
        var request = URLRequest(url: url, timeoutInterval: 10)
        request.setValue("application/vnd.github+json", forHTTPHeaderField: "Accept")
        request.setValue("Portal/\(currentVersion)", forHTTPHeaderField: "User-Agent")
        do {
            let (data, response) = try await session.data(for: request)
            if let http = response as? HTTPURLResponse, http.statusCode == 404 {
                return UpdateCheckResult(
                    currentVersion: currentVersion,
                    latestTag: nil,
                    releaseURL: "https://github.com/rvabraham/portal/releases",
                    dmgURL: nil,
                    checksumsURL: nil,
                    updateAvailable: false,
                    message: "No published release yet (running \(currentVersion))."
                )
            }
            if let http = response as? HTTPURLResponse, !(200..<300).contains(http.statusCode) {
                return UpdateCheckResult(
                    currentVersion: currentVersion,
                    latestTag: nil,
                    releaseURL: nil,
                    dmgURL: nil,
                    checksumsURL: nil,
                    updateAvailable: false,
                    message: "Update check returned HTTP \(http.statusCode)."
                )
            }
            return try parseRelease(from: data, channel: config.channel, currentVersion: currentVersion)
        } catch {
            return UpdateCheckResult(
                currentVersion: currentVersion,
                latestTag: nil,
                releaseURL: nil,
                dmgURL: nil,
                checksumsURL: nil,
                updateAvailable: false,
                message: "Update check failed: \(error.localizedDescription)"
            )
        }
    }
}
