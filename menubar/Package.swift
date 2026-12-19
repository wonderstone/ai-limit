// swift-tools-version: 6.2
import PackageDescription

let package = Package(
    name: "AILimit",
    platforms: [.macOS(.v13)],
    products: [.executable(name: "AILimit", targets: ["AILimit"])],
    targets: [
        .executableTarget(name: "AILimit"),
        .testTarget(name: "AILimitTests", dependencies: ["AILimit"]),
    ]
)
