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
        case .stable: return "Releases verified for everyday use."
        case .preview: return "Tagged preview builds for early testing."
        case .snapshot: return "Latest CI builds tracking main."
        }
    }

    public var feedURL: String {
        switch self {
        case .stable: return "https://updates.portal.dev/macos/stable/appcast.xml"
        case .preview: return "https://updates.portal.dev/macos/preview/appcast.xml"
        case .snapshot: return "https://updates.portal.dev/macos/snapshot/appcast.xml"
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

/// Sparkle appcast/feed configuration scaffolding for Portal.app.
public struct UpdateFeedConfig: Codable, Equatable, Sendable {
    public static let placeholderEDKey = "PORTAL_SPARKLE_ED25519_PUBLIC_KEY_PLACEHOLDER"

    public var channel: UpdateChannel
    public var automation: UpdateAutomationLevel
    public var checkInterval: UpdateCheckInterval
    public var enableAutomaticChecks: Bool
    public var requireSignedFeed: Bool
    public var verifyBeforeExtraction: Bool
    public var publicEDKey: String
    public var relaunchWhenIdle: Bool
    public var pauseOnLowDataMode: Bool

    public init(
        channel: UpdateChannel = .stable,
        automation: UpdateAutomationLevel = .notify,
        checkInterval: UpdateCheckInterval = .daily,
        enableAutomaticChecks: Bool = true,
        requireSignedFeed: Bool = true,
        verifyBeforeExtraction: Bool = true,
        publicEDKey: String = UpdateFeedConfig.placeholderEDKey,
        relaunchWhenIdle: Bool = false,
        pauseOnLowDataMode: Bool = true
    ) {
        self.channel = channel
        self.automation = automation
        self.checkInterval = checkInterval
        self.enableAutomaticChecks = enableAutomaticChecks
        self.requireSignedFeed = requireSignedFeed
        self.verifyBeforeExtraction = verifyBeforeExtraction
        self.publicEDKey = publicEDKey
        self.relaunchWhenIdle = relaunchWhenIdle
        self.pauseOnLowDataMode = pauseOnLowDataMode
    }

    public var activeFeedURL: String { channel.feedURL }

    public var statusReport: [String: String] {
        [
            "channel": channel.rawValue,
            "automation": automation.rawValue,
            "check_interval": checkInterval.rawValue,
            "feed_url": activeFeedURL,
            "signed_feed_required": requireSignedFeed ? "true" : "false",
            "relaunch_when_idle": relaunchWhenIdle ? "true" : "false",
            "signing_configured": publicEDKey != Self.placeholderEDKey ? "true" : "false",
        ]
    }
}
