import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenRegionWireTests: XCTestCase {
  func testScreenRegionMessagesRoundTrip() throws {
    let messages: [ScreenHostMessage] = [
      .regionRequest(x: 10, y: 20, width: 160, height: 120),
      .region(x: 10, y: 20, width: 160, height: 120),
    ]
    XCTAssertEqual(try ScreenHostReader().feed(messages.reduce(into: Data()) { $0.append($1.encoded()) }), messages)
  }
}

extension ScreenHostLoopbackTests {
  func testScreenHostSendsTheZoomedRegionAtNativeResolution() throws {
    connect()
    waitUntil("connected") { recorder.read { $0.sizes.count == 1 } }
    source.push(r: 10, g: 10, b: 10)
    waitUntil("full frame") { recorder.read { $0.frames >= 1 } }
    client.requestRegion(x: 80, y: 60, width: 160, height: 120)
    waitUntil("region capture") { !source.regions.isEmpty }
    let (unit, w, h) = try XCTUnwrap(source.regions.first)
    XCTAssertEqual(unit, CGRect(x: 0.25, y: 0.25, width: 0.5, height: 0.5))
    XCTAssertEqual(w, 320, "native: 2x the full picture's pixels")
    XCTAssertEqual(h, 240)
    source.push(r: 200, g: 10, b: 10)
    waitUntil("region told") { recorder.read { $0.regions.last.map { $0 == (80, 60, 160, 120) } ?? false } }
    waitUntil("region frame") { client.copyPixelBuffer().map { CVPixelBufferGetWidth($0) == 320 } ?? false }
    XCTAssertEqual(recorder.read { $0.sizes.count }, 1, "no new Welcome: input stays in full-picture pixels")
    XCTAssertNotNil(client.copyBackdropBuffer(), "the last whole picture stays behind the region")
    client.requestRegion(x: 0, y: 0, width: 0, height: 0)
    waitUntil("whole again") { source.regions.count == 2 }
    XCTAssertEqual(source.regions.count, 2)
    if source.regions.count == 2 { XCTAssertNil(source.regions[1].0, "the whole display again") }
    source.push(r: 0, g: 0, b: 200)
    waitUntil("region cleared") { recorder.read { $0.regions.last.map { $0 == (0, 0, 0, 0) } ?? false } }
  }

  func testScreenHostForgetsTheRegionWhenCaptureRestarts() {
    connect()
    waitUntil("connected") { recorder.read { $0.sizes.count == 1 } }
    source.push(r: 10, g: 10, b: 10)
    waitUntil("full frame") { recorder.read { $0.frames >= 1 } }
    client.requestRegion(x: 80, y: 60, width: 160, height: 120)
    waitUntil("region capture") { !source.regions.isEmpty }
    source.push(r: 1, g: 2, b: 3)
    waitUntil("region told") { recorder.read { $0.regions.count == 1 } }
    client.pause()
    client.resume()
    source.push(r: 4, g: 5, b: 6)
    waitUntil("region cleared after restart") { recorder.read { $0.regions.last.map { $0 == (0, 0, 0, 0) } ?? false } }
  }
}
