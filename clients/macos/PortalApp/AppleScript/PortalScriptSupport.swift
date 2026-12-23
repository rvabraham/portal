import Actions
import AppKit
import Features
import Foundation

@MainActor
public protocol PortalAutomationBridge: AnyObject {
    func listSessions() -> [PortalSessionDTO]
    func listHosts() -> [PortalHostDTO]
    func currentSession() -> PortalSessionDTO?
    func showSession(id: String)
    func createSession(name: String?, host: String?, folder: String?, command: String?) -> PortalSessionDTO?
    func runCommand(_ command: String, sessionID: String?, folder: String?) -> PortalSessionDTO?
    func performAction(idOrTitle: String) -> ActionResult
}

@MainActor
public enum PortalAutomationRegistry {
    public static weak var bridge: PortalAutomationBridge?
}

@objc(PortalScriptSession)
public final class PortalScriptSession: NSObject, Sendable {
    @objc public let uniqueID: String
    @objc public let name: String
    @objc public let hostName: String
    @objc public let isRemote: Bool

    public init(dto: PortalSessionDTO) {
        self.uniqueID = dto.id
        self.name = dto.name
        self.hostName = dto.hostName
        self.isRemote = dto.isRemote
        super.init()
    }

    @objc(handleShowScriptCommand:)
    public func handleShow(_ command: NSScriptCommand) {
        let sid = uniqueID
        Task { @MainActor in PortalAutomationRegistry.bridge?.showSession(id: sid) }
    }
}

@objc(PortalScriptHost)
public final class PortalScriptHost: NSObject, Sendable {
    @objc public let uniqueID: String
    @objc public let name: String
    @objc public let isConnected: Bool

    public init(dto: PortalHostDTO) {
        self.uniqueID = dto.id
        self.name = dto.name
        self.isConnected = dto.isConnected
        super.init()
    }
}

@objc(PortalScriptAction)
public final class PortalScriptAction: NSObject, Sendable {
    @objc public let uniqueID: String
    @objc public let name: String
    @objc public let category: String
    @objc public let summary: String

    public init(definition: ActionDefinition) {
        self.uniqueID = definition.id
        self.name = definition.title
        self.category = definition.group
        self.summary = definition.summary
        super.init()
    }

    @objc(handlePerformScriptCommand:)
    public func handlePerform(_ command: NSScriptCommand) {
        let aid = uniqueID
        Task { @MainActor in _ = PortalAutomationRegistry.bridge?.performAction(idOrTitle: aid) }
    }
}

@objc(PortalRunCommandScriptCommand)
public final class PortalRunCommandScriptCommand: NSScriptCommand {
    public override func performDefaultImplementation() -> Any? {
        guard let cmd = directParameter as? String else { return nil }
        let session = (evaluatedArguments?["session"] as? PortalScriptSession)?.uniqueID
            ?? (evaluatedArguments?["session"] as? String)
        let folder = (evaluatedArguments?["folder"] as? URL)?.path
            ?? (evaluatedArguments?["folder"] as? String)
        let result: PortalScriptSession? = MainActor.assumeIsolated {
            PortalAutomationRegistry.bridge?.runCommand(cmd, sessionID: session, folder: folder).map(PortalScriptSession.init(dto:))
        }
        return result
    }
}

@objc(PortalNewSessionScriptCommand)
public final class PortalNewSessionScriptCommand: NSScriptCommand {
    public override func performDefaultImplementation() -> Any? {
        let name = evaluatedArguments?["name"] as? String
        let host = (evaluatedArguments?["host"] as? PortalScriptHost)?.uniqueID
            ?? (evaluatedArguments?["host"] as? String)
        let folder = (evaluatedArguments?["folder"] as? URL)?.path
            ?? (evaluatedArguments?["folder"] as? String)
        let cmd = evaluatedArguments?["command"] as? String
        let result: PortalScriptSession? = MainActor.assumeIsolated {
            PortalAutomationRegistry.bridge?.createSession(name: name, host: host, folder: folder, command: cmd).map(PortalScriptSession.init(dto:))
        }
        return result
    }
}

@objc(PortalShowScriptCommand)
public final class PortalShowScriptCommand: NSScriptCommand {
    public override func performDefaultImplementation() -> Any? {
        let sid = (directParameter as? PortalScriptSession)?.uniqueID ?? (directParameter as? String)
        guard let sid else { return nil }
        MainActor.assumeIsolated {
            PortalAutomationRegistry.bridge?.showSession(id: sid)
        }
        return nil
    }
}

@objc(PortalPerformScriptCommand)
public final class PortalPerformScriptCommand: NSScriptCommand {
    public override func performDefaultImplementation() -> Any? {
        let idOrTitle = (directParameter as? PortalScriptAction)?.uniqueID ?? (directParameter as? String)
        guard let idOrTitle else { return nil }
        let result: String? = MainActor.assumeIsolated {
            PortalAutomationRegistry.bridge?.performAction(idOrTitle: idOrTitle).message
        }
        return result
    }
}

extension NSApplication {
    @objc public var scriptSessions: [PortalScriptSession] {
        MainActor.assumeIsolated {
            PortalAutomationRegistry.bridge?.listSessions().map(PortalScriptSession.init(dto:)) ?? []
        }
    }

    @objc public var scriptHosts: [PortalScriptHost] {
        MainActor.assumeIsolated {
            PortalAutomationRegistry.bridge?.listHosts().map(PortalScriptHost.init(dto:)) ?? []
        }
    }

    @objc public var scriptActions: [PortalScriptAction] {
        ActionCatalog.all.map(PortalScriptAction.init(definition:))
    }

    @objc public var scriptCurrentSession: PortalScriptSession? {
        MainActor.assumeIsolated {
            PortalAutomationRegistry.bridge?.currentSession().map(PortalScriptSession.init(dto:))
        }
    }

    @objc(handleOpenScriptCommand:)
    public func handleOpenScriptCommand(_ command: NSScriptCommand) {
        var folders: [String] = []
        if let url = command.directParameter as? URL {
            folders.append(url.path)
        } else if let urls = command.directParameter as? [URL] {
            folders.append(contentsOf: urls.map(\.path))
        } else if let path = command.directParameter as? String {
            folders.append(path)
        } else if let paths = command.directParameter as? [String] {
            folders.append(contentsOf: paths)
        }
        guard !folders.isEmpty else {
            command.scriptErrorNumber = -1701 // errAEParamMissed
            command.scriptErrorString = "No folder path provided to open command."
            return
        }
        MainActor.assumeIsolated {
            for folder in folders {
                _ = PortalAutomationRegistry.bridge?.createSession(
                    name: URL(fileURLWithPath: folder).lastPathComponent,
                    host: nil,
                    folder: folder,
                    command: nil
                )
            }
        }
    }

    @objc(handleQuitScriptCommand:)
    public func handleQuitScriptCommand(_ command: NSScriptCommand) {
        terminate(nil)
    }
}
