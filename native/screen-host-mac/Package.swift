// swift-tools-version: 5.9
import PackageDescription

let package = Package(
  name: "ShinphonyScreenHost",
  platforms: [.macOS(.v12)],
  products: [
    .library(name: "ShinphonyScreenHost", targets: ["ShinphonyScreenHost"]),
    .library(name: "ShinphonyScreenClient", targets: ["ShinphonyScreenClient"]),
  ],
  targets: [
    .target(name: "ShinphonyScreenHost"),
    .target(name: "ShinphonyScreenClient", dependencies: ["ShinphonyScreenHost"]),
    .testTarget(name: "ShinphonyScreenHostTests", dependencies: ["ShinphonyScreenHost", "ShinphonyScreenClient"]),
  ]
)
