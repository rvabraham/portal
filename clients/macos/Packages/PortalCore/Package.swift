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
    ],
    dependencies: [
        .package(url: "https://github.com/apple/swift-nio.git", from: "2.77.0"),
        .package(url: "https://github.com/apple/swift-nio-ssh.git", from: "0.11.0"),
        .package(url: "https://github.com/apple/swift-nio-transport-services.git", from: "1.23.0"),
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
            name: "Sync",
            dependencies: ["ClientCore", "SplitEngine"]
        ),
        .target(
            name: "Keymap",
            dependencies: []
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
            dependencies: ["ClientCore"]
        ),
    ],
    swiftLanguageModes: [.v6]
)
