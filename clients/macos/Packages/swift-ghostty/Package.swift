// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "swift-ghostty",
    platforms: [
        .macOS(.v15),
    ],
    products: [
        .library(name: "GhosttyVT", targets: ["GhosttyVT"]),
        .library(name: "GhosttyRender", targets: ["GhosttyRender"]),
        .library(name: "GhosttyTerminal", targets: ["GhosttyTerminal"]),
    ],
    targets: [
        .binaryTarget(
            name: "CGhosttyVT",
            path: "Vendor/libghostty-vt.xcframework"
        ),
        .target(
            name: "GhosttyVT",
            dependencies: ["CGhosttyVT"],
            linkerSettings: [
                .linkedLibrary("c++"),
                .linkedLibrary("iconv"),
            ]
        ),
        .target(
            name: "GhosttyRender",
            dependencies: ["GhosttyVT"],
            resources: [
                .process("Resources"),
            ],
            linkerSettings: [
                .linkedFramework("Metal"),
                .linkedFramework("CoreText"),
                .linkedFramework("CoreGraphics"),
                .linkedFramework("AppKit"),
                .linkedFramework("ImageIO"),
                .linkedFramework("UniformTypeIdentifiers"),
            ]
        ),
        .target(
            name: "GhosttyTerminal",
            dependencies: ["GhosttyVT", "GhosttyRender"],
            linkerSettings: [
                .linkedFramework("AppKit"),
                .linkedFramework("Metal"),
                .linkedFramework("QuartzCore"),
            ]
        ),
        .testTarget(
            name: "GhosttyVTTests",
            dependencies: ["GhosttyVT"]
        ),
        .testTarget(
            name: "GhosttyRenderTests",
            dependencies: ["GhosttyVT", "GhosttyRender"]
        ),
    ],
    swiftLanguageModes: [.v6]
)
