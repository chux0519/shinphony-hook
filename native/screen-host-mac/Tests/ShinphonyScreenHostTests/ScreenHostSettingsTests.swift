import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenHostSettingsWireTests: XCTestCase {
  func testScreenHostSettingsPauseResumeRoundTrip() throws {
    let messages: [ScreenHostMessage] = [
      .settings(preset: 2, maxBitsPerSecond: 1_000_000, maxFps: 15, maxWidth: 1280, maxHeight: 1280),
      .pause, .resume,
    ]
    let data = messages.reduce(into: Data()) { $0.append($1.encoded()) }
    XCTAssertEqual(try ScreenHostReader().feed(data), messages)
  }

  func testScreenRateFollowsTheClientCap() {
    let rate = ScreenRateController()
    rate.configure(maxBitsPerSecond: 1_000_000, maxFps: 15)
    XCTAssertLessThanOrEqual(rate.bitsPerSecond, 1_000_000)
    var admitted = 0
    for i in 0..<120 where rate.admit(atMicros: UInt64(i) * 16_667, inFlightBytes: 0) { admitted += 1 }
    XCTAssertEqual(admitted, 30, accuracy: 2, "2 s at 15 fps")
    XCTAssertLessThanOrEqual(rate.bitsPerSecond, 1_000_000, "never climbs over the cap")
    rate.configure(maxBitsPerSecond: 12_000_000, maxFps: 30)
    for i in 120..<1200 { _ = rate.admit(atMicros: UInt64(i) * 33_334, inFlightBytes: 0) }
    XCTAssertEqual(rate.bitsPerSecond, 12_000_000, "Best quality climbs to 12 Mbit/s")
  }
}

extension ScreenHostLoopbackTests {
  func testScreenHostAppliesTheClientBitrateCap() {
    connect()
    waitUntil("first stats") { recorder.read { !$0.stats.isEmpty } }
    client.sendSettings(preset: 2, maxBitsPerSecond: 1_000_000, maxFps: 15, maxWidth: 0, maxHeight: 0)
    source.push(r: 9, g: 9, b: 9)
    waitUntil("capped stats") { recorder.read { $0.stats.contains { $0.targetBitsPerSecond <= 1_000_000 } } }
  }

  func testScreenHostRestartsCaptureAtTheNewSize() {
    connect()
    waitUntil("connected") { recorder.read { $0.sizes.count == 1 } }
    client.sendSettings(preset: 2, maxBitsPerSecond: 0, maxFps: 0, maxWidth: 160, maxHeight: 160)
    waitUntil("resized") { recorder.read { $0.sizes.last.map { $0 == (160, 120) } ?? false } }
    source.push(r: 200, g: 10, b: 10)
    waitUntil("frame at the new size") { recorder.read { $0.frames >= 1 } }
    XCTAssertEqual(recorder.read { $0.statuses.filter { $0.0 == "connected" }.count }, 1)
  }

  func testScreenHostPausedSendsNothingAndResumesWithAKeyframe() {
    connect()
    waitUntil("connected") { recorder.read { $0.statuses.contains { $0.0 == "connected" } } }
    source.push(r: 1, g: 1, b: 1)
    waitUntil("frame") { recorder.read { $0.frames >= 1 } }
    RunLoop.current.run(until: Date().addingTimeInterval(0.6))
    client.pause()
    waitUntil("capture stopped") { !source.started }
    let framesBefore = recorder.read { $0.frames }
    RunLoop.current.run(until: Date().addingTimeInterval(1.2))
    XCTAssertEqual(recorder.read { $0.frames }, framesBefore, "paused: nothing")
    client.resume()
    waitUntil("capture again") { source.started }
    source.push(r: 0, g: 200, b: 0)
    waitUntil("frame after resume") { recorder.read { $0.frames } > framesBefore }
  }
}
