import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenHostAutostartTests: XCTestCase {
  private func defaults() throws -> UserDefaults {
    let suite = "shinphony.autostart.\(UUID().uuidString)"
    let d = try XCTUnwrap(UserDefaults(suiteName: suite))
    addTeardownBlock { d.removePersistentDomain(forName: suite) }
    return d
  }

  private func restores(_ d: UserDefaults, allowed: Bool) -> Bool {
    var started = false
    ScreenHostAutostart(defaults: d, screenRecordingAllowed: { allowed }).restore { started = true }
    return started
  }

  func testScreenHostSwitchedOnComesBackAtLaunchWhenScreenRecordingIsAllowed() throws {
    let d = try defaults()
    ScreenHostAutostart(defaults: d, screenRecordingAllowed: { true }).remember(on: true)
    XCTAssertTrue(restores(d, allowed: true))
  }

  func testScreenHostStaysOffAtLaunchWithoutScreenRecording() throws {
    let d = try defaults()
    ScreenHostAutostart(defaults: d, screenRecordingAllowed: { false }).remember(on: true)
    XCTAssertFalse(restores(d, allowed: false), "no prompt and no host at launch without the grant")
    XCTAssertTrue(restores(d, allowed: true), "the choice is kept for a later launch")
  }

  func testScreenHostSwitchedOffOrNeverOnStaysOff() throws {
    let d = try defaults()
    XCTAssertFalse(restores(d, allowed: true))
    let auto = ScreenHostAutostart(defaults: d, screenRecordingAllowed: { true })
    auto.remember(on: true)
    auto.remember(on: false)
    XCTAssertFalse(restores(d, allowed: true))
  }
}
