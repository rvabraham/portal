import Foundation

/// Handoff activity payload using the exact interop activity type `rex.handoff.pane`.
public struct PaneHandoffPayload: Codable, Equatable, Sendable {
    public static let activityType = "rex.handoff.pane"

    public let hostID: String
    public let sessionID: String
    public let windowID: String?
    public let blockID: String
    public let title: String

    public init(
        hostID: String,
        sessionID: String,
        windowID: String? = nil,
        blockID: String,
        title: String
    ) {
        self.hostID = hostID
        self.sessionID = sessionID
        self.windowID = windowID
        self.blockID = blockID
        self.title = title
    }

    public func toUserInfo() -> [AnyHashable: Any] {
        var dict: [AnyHashable: Any] = [
            "hostID": hostID,
            "sessionID": sessionID,
            "blockID": blockID,
            "title": title,
        ]
        if let windowID { dict["windowID"] = windowID }
        return dict
    }

    public static func from(userInfo: [AnyHashable: Any]) -> PaneHandoffPayload? {
        guard let hostID = userInfo["hostID"] as? String,
              let sessionID = userInfo["sessionID"] as? String,
              let blockID = userInfo["blockID"] as? String else {
            return nil
        }
        let title = (userInfo["title"] as? String) ?? "Portal Pane"
        let windowID = userInfo["windowID"] as? String
        return PaneHandoffPayload(
            hostID: hostID,
            sessionID: sessionID,
            windowID: windowID,
            blockID: blockID,
            title: title
        )
    }

    public var deepLinkURL: URL? {
        var comps = URLComponents()
        comps.scheme = "portal"
        comps.host = "session"
        comps.path = "/\(sessionID)/block/\(blockID)"
        comps.queryItems = [URLQueryItem(name: "host", value: hostID)]
        return comps.url
    }
}

/// Shared DTOs bridging PortalApp's AppleScript suite and App Intents framework.
public struct PortalSessionDTO: Identifiable, Equatable, Codable, Sendable {
    public let id: String
    public let name: String
    public let hostID: String
    public let hostName: String
    public let isRemote: Bool

    public init(id: String, name: String, hostID: String, hostName: String, isRemote: Bool) {
        self.id = id
        self.name = name
        self.hostID = hostID
        self.hostName = hostName
        self.isRemote = isRemote
    }
}

public struct PortalHostDTO: Identifiable, Equatable, Codable, Sendable {
    public let id: String
    public let name: String
    public let isConnected: Bool

    public init(id: String, name: String, isConnected: Bool) {
        self.id = id
        self.name = name
        self.isConnected = isConnected
    }
}
