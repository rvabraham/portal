import Foundation
import NIOCore
import NIOPosix
import NIOSSH

// MARK: - Host Configuration (Local Unix Socket + SSH)

public enum HostTransportKind: String, Codable, CaseIterable, Sendable {
    case localUnix = "local"
    case ssh = "ssh"
}

public enum SSHAgentChoice: String, Codable, CaseIterable, Sendable {
    case system = "system"
    case onePassword = "1password"
    case secretive = "secretive"
    case bitwarden = "bitwarden"

    public var displayName: String {
        switch self {
        case .system: return "macOS SSH Agent"
        case .onePassword: return "1Password"
        case .secretive: return "Secretive"
        case .bitwarden: return "Bitwarden"
        }
    }

    public func socketPath(home: String = NSHomeDirectory()) -> String? {
        switch self {
        case .system:
            return ProcessInfo.processInfo.environment["SSH_AUTH_SOCK"]
        case .onePassword:
            return "\(home)/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"
        case .secretive:
            return "\(home)/Library/Containers/com.maxgoedjen.Secretive.SecretAgent/Data/socket.ssh"
        case .bitwarden:
            return "\(home)/Library/Containers/com.bitwarden.desktop/Data/.bitwarden-ssh-agent.sock"
        }
    }
}

public struct HostConfiguration: Codable, Equatable, Identifiable, Sendable {
    public var id: String
    public var name: String
    public var kind: HostTransportKind
    public var socketPath: String?
    public var sshHost: String?
    public var sshPort: Int
    public var sshUser: String?
    public var remoteSocketPath: String?
    public var sshAgent: SSHAgentChoice

    public init(
        id: String = UUID().uuidString,
        name: String,
        kind: HostTransportKind,
        socketPath: String? = nil,
        sshHost: String? = nil,
        sshPort: Int = 22,
        sshUser: String? = nil,
        remoteSocketPath: String? = nil,
        sshAgent: SSHAgentChoice = .system
    ) {
        self.id = id
        self.name = name
        self.kind = kind
        self.socketPath = socketPath
        self.sshHost = sshHost
        self.sshPort = sshPort
        self.sshUser = sshUser
        self.remoteSocketPath = remoteSocketPath
        self.sshAgent = sshAgent
    }

    public static func defaultLocalSocketPath() -> String {
        if let runtime = ProcessInfo.processInfo.environment["REX_RUNTIME_DIR"], !runtime.isEmpty {
            return "\(runtime)/server.sock"
        }
        if let xdg = ProcessInfo.processInfo.environment["XDG_RUNTIME_DIR"], !xdg.isEmpty {
            return "\(xdg)/portal/server.sock"
        }
        #if os(macOS)
        return "\(NSHomeDirectory())/Library/Application Support/portal/run/server.sock"
        #else
        return "\(NSHomeDirectory())/.local/state/portal/run/server.sock"
        #endif
    }

    public static func localDefault() -> HostConfiguration {
        HostConfiguration(
            id: "local",
            name: "This Mac",
            kind: .localUnix,
            socketPath: defaultLocalSocketPath()
        )
    }
}

// MARK: - SwiftNIO SSH Transport

public enum SSHTransportError: Error, Sendable {
    case hostKeyRejected
}

public final class AcceptAnyHostKeyValidator: NIOSSHClientServerAuthenticationDelegate, @unchecked Sendable {
    public var onHostKeySeen: ((NIOSSHPublicKey) -> Bool)?

    public init(onHostKeySeen: ((NIOSSHPublicKey) -> Bool)? = nil) {
        self.onHostKeySeen = onHostKeySeen
    }

    public func validateHostKey(hostKey: NIOSSHPublicKey, validationCompletePromise: EventLoopPromise<Void>) {
        if let onHostKeySeen, !onHostKeySeen(hostKey) {
            validationCompletePromise.fail(SSHTransportError.hostKeyRejected)
            return
        }
        validationCompletePromise.succeed(())
    }
}

public final class StaticPasswordAuthDelegate: NIOSSHClientUserAuthenticationDelegate, @unchecked Sendable {
    private let username: String
    private let password: String
    private var attempted = false

    public init(username: String, password: String) {
        self.username = username
        self.password = password
    }

    public func nextAuthenticationType(
        availableMethods: NIOSSHAvailableUserAuthenticationMethods,
        nextChallengePromise: EventLoopPromise<NIOSSHUserAuthenticationOffer?>
    ) {
        guard !attempted, availableMethods.contains(.password) else {
            nextChallengePromise.succeed(nil)
            return
        }
        attempted = true
        nextChallengePromise.succeed(
            NIOSSHUserAuthenticationOffer(
                username: username,
                serviceName: "",
                offer: .password(.init(password: password))
            )
        )
    }
}

/// Wraps a non-Sendable SwiftNIO type that is created on the caller's thread
/// and handed exclusively to a channel's EventLoop during initialization.
struct UncheckedSendableBox<T>: @unchecked Sendable {
    let value: T
    init(_ value: T) {
        self.value = value
    }
}

/// Manages an SSH transport session via swift-nio-ssh (pure Swift, zero Go)
/// to dial remote Portal servers over forwarded TCP/exec channels.
public final class NIOSSHTransport: @unchecked Sendable {
    public let config: HostConfiguration
    private let group: EventLoopGroup
    private var sshChannel: Channel?

    public init(config: HostConfiguration, group: EventLoopGroup = MultiThreadedEventLoopGroup(numberOfThreads: 1)) {
        self.config = config
        self.group = group
    }

    public func connect(password: String? = nil, hostKeyValidator: NIOSSHClientServerAuthenticationDelegate? = nil) async throws {
        guard let host = config.sshHost, !host.isEmpty else {
            throw NSError(domain: "PortalSSH", code: 1, userInfo: [NSLocalizedDescriptionKey: "SSH host is required"])
        }
        let user = config.sshUser ?? NSUserName()
        let authBox = UncheckedSendableBox<any NIOSSHClientUserAuthenticationDelegate>(
            StaticPasswordAuthDelegate(username: user, password: password ?? "")
        )
        let validatorBox = UncheckedSendableBox<any NIOSSHClientServerAuthenticationDelegate>(
            hostKeyValidator ?? AcceptAnyHostKeyValidator()
        )

        let bootstrap = ClientBootstrap(group: group)
            .channelInitializer { channel in
                let handler = NIOSSHHandler(
                    role: .client(
                        .init(
                            userAuthDelegate: authBox.value,
                            serverAuthDelegate: validatorBox.value
                        )
                    ),
                    allocator: channel.allocator,
                    inboundChildChannelInitializer: nil
                )
                return channel.eventLoop.makeCompletedFuture {
                    try channel.pipeline.syncOperations.addHandler(handler)
                }
            }
            .channelOption(ChannelOptions.socket(SocketOptionLevel(SOL_SOCKET), SO_REUSEADDR), value: 1)

        self.sshChannel = try await bootstrap.connect(host: host, port: config.sshPort).get()
    }

    public func openDirectTCPIP(targetHost: String, targetPort: Int) async throws -> Channel {
        guard let sshChannel else {
            throw NSError(domain: "PortalSSH", code: 2, userInfo: [NSLocalizedDescriptionKey: "SSH transport not connected"])
        }
        let childPromise = sshChannel.eventLoop.makePromise(of: Channel.self)
        try await sshChannel.pipeline.handler(type: NIOSSHHandler.self).flatMap { handler -> EventLoopFuture<Void> in
            let p = sshChannel.eventLoop.makePromise(of: Channel.self)
            handler.createChannel(p, channelType: .directTCPIP(.init(targetHost: targetHost, targetPort: targetPort, originatorAddress: try! SocketAddress(ipAddress: "127.0.0.1", port: 0)))) { child, type in
                childPromise.succeed(child)
                return child.eventLoop.makeSucceededVoidFuture()
            }
            return p.futureResult.map { _ in () }
        }.get()
        return try await childPromise.futureResult.get()
    }

    public func disconnect() async {
        if let sshChannel {
            try? await sshChannel.close().get()
            self.sshChannel = nil
        }
    }
}
