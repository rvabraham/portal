import Actions
import AppIntents
import Features
import Foundation

public struct PortalSessionEntity: AppEntity, Identifiable, Sendable {
    public static let typeDisplayRepresentation = TypeDisplayRepresentation(name: "Portal Session")
    public static let defaultQuery = PortalSessionQuery()

    public let id: String
    public let name: String
    public let hostName: String

    public var displayRepresentation: DisplayRepresentation {
        DisplayRepresentation(title: "\(name)", subtitle: "\(hostName)")
    }

    public init(id: String, name: String, hostName: String) {
        self.id = id
        self.name = name
        self.hostName = hostName
    }
}

public struct PortalSessionQuery: EntityQuery {
    public init() {}

    public func entities(for identifiers: [String]) async throws -> [PortalSessionEntity] {
        let all = await MainActor.run {
            PortalAutomationRegistry.bridge?.listSessions() ?? []
        }
        let wanted = Set(identifiers)
        return all.filter { wanted.contains($0.id) }.map {
            PortalSessionEntity(id: $0.id, name: $0.name, hostName: $0.hostName)
        }
    }

    public func suggestedEntities() async throws -> [PortalSessionEntity] {
        let all = await MainActor.run {
            PortalAutomationRegistry.bridge?.listSessions() ?? []
        }
        return all.map { PortalSessionEntity(id: $0.id, name: $0.name, hostName: $0.hostName) }
    }
}

public struct PortalHostEntity: AppEntity, Identifiable, Sendable {
    public static let typeDisplayRepresentation = TypeDisplayRepresentation(name: "Portal Host")
    public static let defaultQuery = PortalHostQuery()

    public let id: String
    public let name: String
    public let isConnected: Bool

    public var displayRepresentation: DisplayRepresentation {
        DisplayRepresentation(title: "\(name)", subtitle: isConnected ? "Connected" : "Disconnected")
    }

    public init(id: String, name: String, isConnected: Bool) {
        self.id = id
        self.name = name
        self.isConnected = isConnected
    }
}

public struct PortalHostQuery: EntityQuery {
    public init() {}

    public func entities(for identifiers: [String]) async throws -> [PortalHostEntity] {
        let all = await MainActor.run {
            PortalAutomationRegistry.bridge?.listHosts() ?? []
        }
        let wanted = Set(identifiers)
        return all.filter { wanted.contains($0.id) }.map {
            PortalHostEntity(id: $0.id, name: $0.name, isConnected: $0.isConnected)
        }
    }

    public func suggestedEntities() async throws -> [PortalHostEntity] {
        let all = await MainActor.run {
            PortalAutomationRegistry.bridge?.listHosts() ?? []
        }
        return all.map { PortalHostEntity(id: $0.id, name: $0.name, isConnected: $0.isConnected) }
    }
}

public struct PortalActionEntity: AppEntity, Identifiable, Sendable {
    public static let typeDisplayRepresentation = TypeDisplayRepresentation(name: "Portal Action")
    public static let defaultQuery = PortalActionQuery()

    public let id: String
    public let title: String
    public let group: String

    public var displayRepresentation: DisplayRepresentation {
        DisplayRepresentation(title: "\(title)", subtitle: "\(group) · \(id)")
    }

    public init(definition: ActionDefinition) {
        self.id = definition.id
        self.title = definition.title
        self.group = definition.group
    }
}

public struct PortalActionQuery: EntityQuery {
    public init() {}

    public func entities(for identifiers: [String]) async throws -> [PortalActionEntity] {
        identifiers.compactMap { ActionCatalog.definition(for: $0).map(PortalActionEntity.init(definition:)) }
    }

    public func suggestedEntities() async throws -> [PortalActionEntity] {
        ActionCatalog.all.prefix(25).map(PortalActionEntity.init(definition:))
    }
}

// MARK: - 6 Portal App Intents (matching oracle inventory)

public struct GetPortalSessionsIntent: AppIntent {
    public static let title: LocalizedStringResource = "Get Portal Sessions"
    public static let description = IntentDescription("List open Portal sessions across connected hosts.")

    public init() {}

    public func perform() async throws -> some IntentResult & ReturnsValue<[PortalSessionEntity]> {
        let sessions = await MainActor.run {
            PortalAutomationRegistry.bridge?.listSessions() ?? []
        }
        return .result(value: sessions.map { PortalSessionEntity(id: $0.id, name: $0.name, hostName: $0.hostName) })
    }
}

public struct NewPortalSessionIntent: AppIntent {
    public static let title: LocalizedStringResource = "New Portal Session"
    public static let description = IntentDescription("Create a new Portal session.")
    public static let openAppWhenRun = true

    @Parameter(title: "Name")
    public var name: String?

    @Parameter(title: "Host")
    public var host: PortalHostEntity?

    @Parameter(title: "Folder")
    public var folder: String?

    @Parameter(title: "Command")
    public var command: String?

    public init() {}

    public func perform() async throws -> some IntentResult & ReturnsValue<PortalSessionEntity?> {
        let created = await MainActor.run {
            PortalAutomationRegistry.bridge?.createSession(name: name, host: host?.id, folder: folder, command: command)
        }
        let entity = created.map { PortalSessionEntity(id: $0.id, name: $0.name, hostName: $0.hostName) }
        return .result(value: entity)
    }
}

public struct OpenPortalSessionIntent: AppIntent {
    public static let title: LocalizedStringResource = "Open Portal Session"
    public static let description = IntentDescription("Show an existing Portal session.")
    public static let openAppWhenRun = true

    @Parameter(title: "Session")
    public var session: PortalSessionEntity

    public init() {}

    public func perform() async throws -> some IntentResult {
        await MainActor.run {
            PortalAutomationRegistry.bridge?.showSession(id: session.id)
        }
        return .result()
    }
}

public struct OpenFoldersInPortalIntent: AppIntent {
    public static let title: LocalizedStringResource = "Open Folders in Portal"
    public static let description = IntentDescription("Open one or more folders as Portal tabs.")
    public static let openAppWhenRun = true

    @Parameter(title: "Folders")
    public var folders: [String]

    public init() {}

    public func perform() async throws -> some IntentResult {
        await MainActor.run {
            for folder in folders {
                _ = PortalAutomationRegistry.bridge?.createSession(name: nil, host: nil, folder: folder, command: nil)
            }
        }
        return .result()
    }
}

public struct RunPortalActionIntent: AppIntent {
    public static let title: LocalizedStringResource = "Run Portal Action"
    public static let description = IntentDescription("Run any of Portal's 238 actions by ID or title.")
    public static let openAppWhenRun = false

    @Parameter(title: "Action")
    public var action: PortalActionEntity

    public init() {}

    public func perform() async throws -> some IntentResult & ReturnsValue<String> {
        let message = await MainActor.run {
            PortalAutomationRegistry.bridge?.performAction(idOrTitle: action.id).message ?? ""
        }
        return .result(value: message)
    }
}

public struct RunPortalCommandIntent: AppIntent {
    public static let title: LocalizedStringResource = "Run Command in Portal"
    public static let description = IntentDescription("Open a Portal tab and run a shell command.")
    public static let openAppWhenRun = true

    @Parameter(title: "Command")
    public var command: String

    @Parameter(title: "Session")
    public var session: PortalSessionEntity?

    @Parameter(title: "Folder")
    public var folder: String?

    public init() {}

    public func perform() async throws -> some IntentResult & ReturnsValue<PortalSessionEntity?> {
        let res = await MainActor.run {
            PortalAutomationRegistry.bridge?.runCommand(command, sessionID: session?.id, folder: folder)
        }
        return .result(value: res.map { PortalSessionEntity(id: $0.id, name: $0.name, hostName: $0.hostName) })
    }
}
