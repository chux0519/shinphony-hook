import XCTest
@testable import ShinphonyScreenHost

/// The user's switch lives in `<state>/screen-host/switch.json`, so two app
/// instances on different state dirs do not share it. The old app-wide
/// default moves into the default state dir once.
final class ScreenHostAutostartTests: XCTestCase {
  private var home: URL!
  private var legacy: UserDefaults!

  override func setUpWithError() throws {
    home = FileManager.default.temporaryDirectory.appendingPathComponent("hook-home-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: home, withIntermediateDirectories: true)
    let suite = "shinphony.autostart.\(UUID().uuidString)"
    legacy = try XCTUnwrap(UserDefaults(suiteName: suite))
    addTeardownBlock { [home, legacy] in
      try? FileManager.default.removeItem(at: home!)
      legacy?.removePersistentDomain(forName: suite)
    }
  }

  private func state(_ name: String) throws -> URL {
    let dir = home.appendingPathComponent(name)
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    return dir
  }

  private func autostart(_ dir: URL, allowed: Bool = true) -> ScreenHostAutostart {
    ScreenHostAutostart(stateDirectory: dir, legacyDefaults: legacy, home: home,
                        screenRecordingAllowed: { allowed })
  }

  private func restores(_ a: ScreenHostAutostart) -> Bool {
    var started = false
    a.restore { started = true }
    return started
  }

  private func switchFile(_ dir: URL) -> URL { dir.appendingPathComponent("screen-host/switch.json") }

  func testTheSwitchIsKeptInTheStateDirOwnerOnly() throws {
    let dir = try state("a")
    autostart(dir).remember(on: true)
    let file = switchFile(dir)
    XCTAssertEqual(try String(contentsOf: file, encoding: .utf8), #"{"v":1,"enabled":true}"#)
    XCTAssertEqual(try FileManager.default.attributesOfItem(atPath: file.path)[.posixPermissions] as? Int, 0o600)
    XCTAssertTrue(autostart(dir).enabled)
    XCTAssertTrue(restores(autostart(dir)))
    XCTAssertFalse(restores(autostart(dir, allowed: false)), "no host at launch without the grant")
    autostart(dir).remember(on: false)
    XCTAssertFalse(autostart(dir).enabled)
    XCTAssertNil(legacy.object(forKey: ScreenHostAutostart.legacyKey), "nothing app-wide is written")
  }

  func testTwoStateDirsHaveTheirOwnSwitch() throws {
    let a = try state("a"), b = try state("b")
    autostart(a).remember(on: true)
    XCTAssertFalse(autostart(b).enabled)
    XCTAssertFalse(restores(autostart(b)))
  }

  func testTheOldDefaultMovesIntoTheDefaultStateDirOnce() throws {
    legacy.set(true, forKey: ScreenHostAutostart.legacyKey)
    let other = try state("other")
    XCTAssertFalse(autostart(other).enabled, "another state dir never takes the old default")
    XCTAssertEqual(legacy.object(forKey: ScreenHostAutostart.legacyKey) as? Bool, true)

    let main = try state(".shinphony-agent")
    XCTAssertTrue(autostart(main).enabled)
    XCTAssertEqual(try String(contentsOf: switchFile(main), encoding: .utf8), #"{"v":1,"enabled":true}"#)
    XCTAssertNil(legacy.object(forKey: ScreenHostAutostart.legacyKey), "migrated once")
    autostart(main).remember(on: false)
    legacy.set(true, forKey: ScreenHostAutostart.legacyKey)
    XCTAssertFalse(autostart(main).enabled, "an existing switch file wins over a stray old default")
  }

  func testAnUnsafeSwitchFileCountsAsOff() throws {
    let dir = try state("a")
    autostart(dir).remember(on: true)
    try FileManager.default.setAttributes([.posixPermissions: 0o644], ofItemAtPath: switchFile(dir).path)
    XCTAssertFalse(autostart(dir).enabled, "readable by others")

    let target = home.appendingPathComponent("elsewhere.json")
    try Data(#"{"v":1,"enabled":true}"#.utf8).write(to: target)
    try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: target.path)
    try FileManager.default.removeItem(at: switchFile(dir))
    try FileManager.default.createSymbolicLink(at: switchFile(dir), withDestinationURL: target)
    XCTAssertFalse(autostart(dir).enabled, "a link is not followed")
  }
}
