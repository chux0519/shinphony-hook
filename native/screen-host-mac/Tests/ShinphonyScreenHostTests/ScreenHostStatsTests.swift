import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenHostStatsTests: XCTestCase {
  func testScreenHostStatsRoundTrip() throws {
    let st = ScreenHostStats(targetBitsPerSecond: 4_000_000, width: 1512, height: 982, refineMaxQP: 24,
                             frames: 300, refines: 2, bytes: 1 << 33)
    XCTAssertEqual(try ScreenHostReader().feed(ScreenHostMessage.stats(st).encoded()), [.stats(st)])
  }
}

extension ScreenHostLoopbackTests {
  func testScreenHostReportsStatsAfterWelcomeAndOnlyWhenTheyChange() throws {
    connect()
    waitUntil("first stats") { recorder.read { !$0.stats.isEmpty } }
    let first = try XCTUnwrap(recorder.read { $0.stats.first })
    XCTAssertEqual(first.width, 320)
    XCTAssertEqual(first.height, 240)
    XCTAssertEqual(first.targetBitsPerSecond, 4_000_000)
    XCTAssertEqual(first.refineMaxQP, 24)
    RunLoop.current.run(until: Date().addingTimeInterval(1.5))
    XCTAssertEqual(recorder.read { $0.stats.count }, 1, "an idle host sends no stats")
    source.push(r: 1, g: 2, b: 3)
    waitUntil("stats after a frame") { recorder.read { $0.stats.contains { $0.frames >= 1 } } }
    waitUntil("stats after the refine") { recorder.read { $0.stats.contains { $0.refines >= 1 } } }
  }
}
