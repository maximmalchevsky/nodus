// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Nodus",
    defaultLocalization: "en",
    platforms: [.macOS(.v14)],
    targets: [
        .executableTarget(name: "Nodus", resources: [.process("Resources")]),
        .testTarget(name: "NodusTests", dependencies: ["Nodus"])
    ]
)
