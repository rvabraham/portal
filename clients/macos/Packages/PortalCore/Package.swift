// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "PortalCore",
    platforms: [
        .macOS(.v15),
    ],
    products: [
        .library(name: "ClientCore", targets: ["ClientCore"]),
        .library(name: "SplitEngine", targets: ["SplitEngine"]),
        .library(name: "Sync", targets: ["Sync"]),
        .library(name: "Keymap", targets: ["Keymap"]),
        .library(name: "Actions", targets: ["Actions"]),
        .library(name: "Settings", targets: ["Settings"]),
        .library(name: "Features", targets: ["Features"]),
        .library(name: "PortalMigrate", targets: ["PortalMigrate"]),
    ],
    dependencies: [
        .package(url: "https://github.com/apple/swift-nio.git", from: "2.77.0"),
        .package(url: "https://github.com/apple/swift-nio-ssh.git", from: "0.11.0"),
        .package(url: "https://github.com/apple/swift-nio-transport-services.git", from: "1.23.0"),
        .package(url: "https://github.com/apple/swift-crypto.git", from: "3.10.0"),
    ],
    targets: [
        .target(
            name: "ClientCore",
            dependencies: [
                .product(name: "NIOCore", package: "swift-nio"),
                .product(name: "NIOPosix", package: "swift-nio"),
                .product(name: "NIOHTTP1", package: "swift-nio"),
                .product(name: "NIOWebSocket", package: "swift-nio"),
                .product(name: "NIOTLS", package: "swift-nio"),
                .product(name: "NIOSSH", package: "swift-nio-ssh"),
                .product(name: "NIOTransportServices", package: "swift-nio-transport-services"),
            ]
        ),
        .target(
            name: "SplitEngine",
            dependencies: []
        ),
        .target(
            name: "Keymap",
            dependencies: []
        ),
        .target(
            name: "Actions",
            dependencies: []
        ),
        .target(
            name: "Settings",
            dependencies: ["Actions"]
        ),
        .target(
            name: "Features",
            dependencies: ["Actions", "ClientCore"]
        ),
        .target(
            name: "PortalMigrate",
            dependencies: ["Keymap"]
        ),
        .target(
            name: "Sync",
            dependencies: ["Actions", "ClientCore", "SplitEngine", "Features", "Settings"]
        ),
        .testTarget(
            name: "SplitEngineTests",
            dependencies: ["SplitEngine"]
        ),
        .testTarget(
            name: "KeymapTests",
            dependencies: ["Keymap"]
        ),
        .testTarget(
            name: "ClientCoreTests",
            dependencies: [
                "ClientCore",
                .product(name: "Crypto", package: "swift-crypto"),
            ]
        ),
        .testTarget(
            name: "PortalM6Tests",
            dependencies: ["Actions", "Settings", "Features", "PortalMigrate", "ClientCore", "Keymap", "Sync", "SplitEngine"]
        ),
    ],
    swiftLanguageModes: [.v6]
)
