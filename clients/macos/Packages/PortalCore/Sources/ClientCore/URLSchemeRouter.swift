import Foundation

public enum PortalURLRoute: Equatable, Sendable {
    case connectHost(host: String, port: Int?, user: String?, socketPath: String?)
    case attachSession(sessionID: String, hostID: String?, blockID: String?)
    case pair(endpoint: String, token: String?, label: String?)
    case performAction(actionID: String, args: [String: String])
    case openFolder(path: String)
    case quickTerminal
    case settings(pane: String?)
}

/// Parses and builds `portal://` URLs for deep-linking hosts, sessions, blocks, pairing, and actions.
public enum URLSchemeRouter {
    public static let scheme = "portal"

    public static func parse(_ url: URL) -> PortalURLRoute? {
        guard url.scheme?.lowercased() == scheme,
              let components = URLComponents(url: url, resolvingAgainstBaseURL: false) else {
            return nil
        }
        let host = (components.host ?? "").lowercased()
        let pathSegments = url.pathComponents.filter { $0 != "/" && !$0.isEmpty }
        var query: [String: String] = [:]
        for item in components.queryItems ?? [] {
            query[item.name] = item.value ?? ""
        }

        switch host {
        case "connect":
            guard let target = pathSegments.first ?? query["host"], !target.isEmpty else { return nil }
            let port = query["port"].flatMap(Int.init)
            let user = query["user"].flatMap { $0.isEmpty ? nil : $0 }
            let sock = query["socket"].flatMap { $0.isEmpty ? nil : $0 }
            return .connectHost(host: target, port: port, user: user, socketPath: sock)

        case "session":
            guard let sid = pathSegments.first ?? query["id"], !sid.isEmpty else { return nil }
            var blockID = query["block"].flatMap { $0.isEmpty ? nil : $0 }
            if blockID == nil, pathSegments.count >= 3, pathSegments[1].lowercased() == "block" {
                blockID = pathSegments[2]
            }
            let hostID = query["host"].flatMap { $0.isEmpty ? nil : $0 }
            return .attachSession(sessionID: sid, hostID: hostID, blockID: blockID)

        case "pair":
            guard let endpoint = query["url"] ?? query["endpoint"], !endpoint.isEmpty else { return nil }
            let token = query["token"].flatMap { $0.isEmpty ? nil : $0 }
            let label = query["label"].flatMap { $0.isEmpty ? nil : $0 }
            return .pair(endpoint: endpoint, token: token, label: label)

        case "action":
            guard let actionID = pathSegments.first ?? query["name"], !actionID.isEmpty else { return nil }
            var args = query
            args.removeValue(forKey: "name")
            return .performAction(actionID: actionID, args: args)

        case "open":
            let path = query["path"] ?? ("/" + pathSegments.joined(separator: "/"))
            guard !path.isEmpty && path != "/" else { return nil }
            return .openFolder(path: path)

        case "quick-terminal", "quick_terminal":
            return .quickTerminal

        case "settings":
            return .settings(pane: pathSegments.first ?? query["pane"])

        default:
            return nil
        }
    }

    public static func makeSessionURL(sessionID: String, hostID: String? = nil, blockID: String? = nil) -> URL? {
        var comps = URLComponents()
        comps.scheme = scheme
        comps.host = "session"
        if let blockID, !blockID.isEmpty {
            comps.path = "/\(sessionID)/block/\(blockID)"
        } else {
            comps.path = "/\(sessionID)"
        }
        if let hostID, !hostID.isEmpty {
            comps.queryItems = [URLQueryItem(name: "host", value: hostID)]
        }
        return comps.url
    }

    public static func makePairURL(endpoint: String, token: String, label: String? = nil) -> URL? {
        var comps = URLComponents()
        comps.scheme = scheme
        comps.host = "pair"
        var items = [
            URLQueryItem(name: "url", value: endpoint),
            URLQueryItem(name: "token", value: token),
        ]
        if let label, !label.isEmpty {
            items.append(URLQueryItem(name: "label", value: label))
        }
        comps.queryItems = items
        return comps.url
    }
}
