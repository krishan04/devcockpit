// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "devcockpit-helper-macos",
    platforms: [
        .macOS(.v13)
    ],
    products: [
        .executable(name: "devcockpit-helper-macos", targets: ["devcockpit-helper-macos"])
    ],
    targets: [
        .executableTarget(
            name: "devcockpit-helper-macos",
            path: "Sources"
        )
    ]
)
