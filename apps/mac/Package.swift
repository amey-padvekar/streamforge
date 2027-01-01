// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "StreamForge",
    platforms: [.macOS(.v14)],
    targets: [
        .target(name: "ShareRequest"),
        .executableTarget(name: "StreamForge", dependencies: ["ShareRequest"]),
        .testTarget(name: "ShareRequestTests", dependencies: ["ShareRequest"]),
    ]
)
