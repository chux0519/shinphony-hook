import CoreVideo
import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenRateTests: XCTestCase {
  func testScreenRateCapsAt30Fps() {
    let rate = ScreenRateController()
    var admitted = 0
    for i in 0..<120 where rate.admit(atMicros: UInt64(i) * 16_667, inFlightBytes: 0) { admitted += 1 }
    XCTAssertEqual(admitted, 60, accuracy: 2, "2 s of 60 fps capture")
  }

  func testScreenRateDropsFramesAndBacksOffWhileTheLinkIsBehind() {
    let rate = ScreenRateController()
    XCTAssertEqual(rate.bitsPerSecond, 4_000_000)
    let backlog = rate.bitsPerSecond / 8
    var admitted = 0
    for i in 0..<60 where rate.admit(atMicros: UInt64(i) * 33_334, inFlightBytes: backlog) { admitted += 1 }
    XCTAssertEqual(admitted, 0, "nothing new while a second of video is still queued")
    XCTAssertEqual(rate.bitsPerSecond, 2_000_000, "backs off to the floor")
  }

  func testScreenRateClimbsBackToTheCeilingOnAClearLink() {
    let rate = ScreenRateController()
    for i in 0..<30 { _ = rate.admit(atMicros: UInt64(i) * 33_334, inFlightBytes: 1_000_000) }
    XCTAssertEqual(rate.bitsPerSecond, 2_000_000)
    for i in 30..<600 { _ = rate.admit(atMicros: UInt64(i) * 33_334, inFlightBytes: 0) }
    XCTAssertEqual(rate.bitsPerSecond, 6_000_000)
  }

  func testScreenCaptureSizeIsInPointsAndFitsTheClient() {
    XCTAssertTrue(ScreenCaptureGeometry.size(points: (1512, 982), max: (0, 0)) == (1512, 982))
    XCTAssertTrue(ScreenCaptureGeometry.size(points: (1512, 982), max: (800, 800)) == (800, 518))
    XCTAssertTrue(ScreenCaptureGeometry.size(points: (1512, 982), max: (3000, 3000)) == (1512, 982),
                  "never upscaled to Retina pixels")
  }

  func testScreenHostSendsNoNewFramesWhileTheTransportIsBehind() {
    let source = FakeFrameSource()
    let lock = NSLock()
    var frames = 0
    var pending: [() -> Void] = []
    let reader = ScreenHostReader()
    let host = ScreenHostSession(
      source: source, sink: FakeInputSink(), authorize: { _ in nil },
      rate: ScreenRateController(budgetSeconds: 0.0005),
      send: { data, done in
        lock.lock(); defer { lock.unlock() }
        for case .videoFrame in (try? reader.feed(data)) ?? [] { frames += 1 }
        pending.append(done)
      })
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    func pump(_ seconds: Double) { RunLoop.current.run(until: Date().addingTimeInterval(seconds)) }
    pump(0.2)
    for i in 0..<40 {
      source.push(r: UInt8(i * 6), g: UInt8(255 - i * 6), b: UInt8(i * 3))
      pump(0.035)
    }
    pump(0.3)
    lock.lock(); let stuck = frames; lock.unlock()
    XCTAssertLessThan(stuck, 40, "a stalled link must not queue every frame")
    lock.lock(); let release = pending; pending = []; lock.unlock()
    release.forEach { $0() }
    pump(0.1)
    source.push(r: 1, g: 2, b: 3)
    pump(0.3)
    lock.lock(); let after = frames; lock.unlock()
    XCTAssertGreaterThan(after, stuck, "frames flow again once the link drains")
    host.close()
  }
}
