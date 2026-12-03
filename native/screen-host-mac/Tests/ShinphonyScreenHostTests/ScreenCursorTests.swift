import CoreVideo
import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class FakeCursorSource: ScreenCursorSource {
  let lock = NSLock()
  var point: CGPoint? = CGPoint(x: 100, y: 50)
  var current: ScreenCursorShape? = FakeCursorSource.arrow
  var reads = 0
  static let arrow = ScreenCursorShape(id: 1, png: Data([1, 2, 3]), hotX: 1, hotY: 2, width: 16, height: 24)
  static let beam = ScreenCursorShape(id: 2, png: Data([4, 5, 6]), hotX: 4, hotY: 9, width: 9, height: 18)
  func location() -> CGPoint? { lock.lock(); defer { lock.unlock() }; reads += 1; return point }
  func shape() -> ScreenCursorShape? { lock.lock(); defer { lock.unlock() }; return current }
  func set(_ p: CGPoint?) { lock.lock(); point = p; lock.unlock() }
  func set(shape: ScreenCursorShape) { lock.lock(); current = shape; lock.unlock() }
  var readCount: Int { lock.lock(); defer { lock.unlock() }; return reads }
}

/// A display of 640x400 points captured at 320x200 video pixels.
final class HalfScaleSource: ScreenFrameSource {
  func start(maxWidth: Int, maxHeight: Int, onFrame: @escaping (CVPixelBuffer, UInt64) -> Void) throws
    -> (width: Int, height: Int) { (320, 200) }
  func stop() {}
  var displayFrame: CGRect { CGRect(x: 0, y: 0, width: 640, height: 400) }
}

final class ScreenCursorTests: XCTestCase {
  private func session(_ cursor: FakeCursorSource) -> (ScreenHostSession, () -> [ScreenHostMessage]) {
    let lock = NSLock()
    var got: [ScreenHostMessage] = []
    let reader = ScreenHostReader()
    let host = ScreenHostSession(
      source: HalfScaleSource(), sink: FakeInputSink(), authorize: { _ in nil }, cursor: cursor,
      send: { data in
        lock.lock(); got += ((try? reader.feed(data)) ?? []).filter {
          switch $0 { case .cursor, .cursorImage, .cursorShape: true; default: false }
        }; lock.unlock()
      })
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    return (host, { lock.lock(); defer { lock.unlock() }; return got })
  }

  private func pump(_ s: Double) { RunLoop.current.run(until: Date().addingTimeInterval(s)) }

  func testScreenCursorMessagesRoundTrip() throws {
    let messages: [ScreenHostMessage] = [
      .cursor(x: 10, y: 20, visible: true),
      .cursorImage(id: 7, hotX: 1, hotY: 2, width: 16, height: 24, png: Data([9, 9])),
      .cursorShape(id: 7),
    ]
    XCTAssertEqual(try ScreenHostReader().feed(messages.reduce(into: Data()) { $0.append($1.encoded()) }), messages)
  }

  func testScreenHostSendsThePointerInVideoPixelsOnlyWhenItMoves() {
    let cursor = FakeCursorSource()
    let (host, got) = session(cursor)
    pump(0.4)
    let first = got().filter { if case .cursor = $0 { true } else { false } }
    XCTAssertEqual(first, [.cursor(x: 50, y: 25, visible: true)], "half scale, once while still")
    cursor.set(CGPoint(x: 700, y: 10))
    pump(0.2)
    XCTAssertEqual(got().last { if case .cursor = $0 { true } else { false } }, .cursor(x: 0, y: 0, visible: false))
    host.close()
  }

  func testScreenHostSendsAShapeOnceAndThenOnlyItsId() {
    let cursor = FakeCursorSource()
    let (host, got) = session(cursor)
    pump(0.4)
    cursor.set(shape: FakeCursorSource.beam)
    pump(0.4)
    cursor.set(shape: FakeCursorSource.arrow)
    pump(0.4)
    let shapes = got().filter { if case .cursor = $0 { false } else { true } }
    XCTAssertEqual(shapes, [
      .cursorImage(id: 1, hotX: 0, hotY: 1, width: 8, height: 12, png: Data([1, 2, 3])),
      .cursorImage(id: 2, hotX: 2, hotY: 4, width: 4, height: 9, png: Data([4, 5, 6])),
      .cursorShape(id: 1),
    ])
    host.close()
  }

  func testScreenHostDoesNotPollThePointerWhilePaused() {
    let cursor = FakeCursorSource()
    let (host, _) = session(cursor)
    pump(0.3)
    host.receive(ScreenHostMessage.pause.encoded())
    pump(0.1)
    let before = cursor.readCount
    pump(0.5)
    XCTAssertEqual(cursor.readCount, before, "no polling while paused")
    XCTAssertGreaterThan(before, 0)
    host.close()
  }

  func testScreenHostClientReportsThePointerAndReplaysCachedShapes() {
    let recorder = ClientRecorder()
    let client = ScreenHostClientSession(token: "t", helloSent: true)
    client.delegate = recorder
    client.start()
    for m: ScreenHostMessage in [
      .welcome(version: 1, width: 320, height: 200, codec: .hevc),
      .cursorImage(id: 7, hotX: 1, hotY: 2, width: 8, height: 12, png: Data([1])),
      .cursorImage(id: 8, hotX: 2, hotY: 4, width: 4, height: 9, png: Data([2])),
      .cursorShape(id: 7),
      .cursor(x: 50, y: 25, visible: true),
    ] { client.input(m.encoded()) }
    let end = Date().addingTimeInterval(2)
    while recorder.read({ $0.cursors.isEmpty }) && Date() < end { pump(0.01) }
    XCTAssertEqual(recorder.read { $0.cursorImages.map(\.0) }, [Data([1]), Data([2]), Data([1])])
    XCTAssertEqual(recorder.read { $0.cursorImages.last.map { [$0.1, $0.2, $0.3, $0.4] } }, [1, 2, 8, 12])
    XCTAssertTrue(recorder.read { $0.cursors.first.map { $0 == (50, 25, true) } ?? false })
    client.close()
  }
}
