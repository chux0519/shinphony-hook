import CoreVideo
import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class FakeCaretSource: ScreenCaretSource {
  let lock = NSLock()
  var rect: CGRect?
  var reads = 0
  init(_ rect: CGRect?) { self.rect = rect }
  func caretRect() -> CGRect? { lock.lock(); defer { lock.unlock() }; reads += 1; return rect }
  var readCount: Int { lock.lock(); defer { lock.unlock() }; return reads }
}

final class ScreenCaretTests: XCTestCase {
  private func session(_ caret: FakeCaretSource?) -> (ScreenHostSession, () -> [ScreenHostMessage]) {
    let lock = NSLock()
    var got: [ScreenHostMessage] = []
    let reader = ScreenHostReader()
    let host = ScreenHostSession(
      source: HalfScaleSource(), sink: FakeInputSink(), authorize: { _ in nil }, caret: caret,
      send: { data, done in
        lock.lock(); got += ((try? reader.feed(data)) ?? []).filter { if case .caret = $0 { true } else { false } }
        lock.unlock(); done()
      })
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    return (host, { lock.lock(); defer { lock.unlock() }; return got })
  }

  private func pump(_ s: Double) { RunLoop.current.run(until: Date().addingTimeInterval(s)) }

  func testScreenCaretMessagesRoundTrip() throws {
    let messages: [ScreenHostMessage] = [.caretWatch(true), .caret(x: 1, y: 2, width: 3, height: 4, source: 1)]
    XCTAssertEqual(try ScreenHostReader().feed(messages.reduce(into: Data()) { $0.append($1.encoded()) }), messages)
  }

  func testScreenHostReportsTheCaretInVideoPixelsWhileWatched() {
    let caret = FakeCaretSource(CGRect(x: 100, y: 60, width: 2, height: 20))
    let (host, got) = session(caret)
    pump(0.3)
    XCTAssertTrue(got().isEmpty, "not watched: nothing")
    XCTAssertEqual(caret.readCount, 0, "not watched: no Accessibility queries")
    host.receive(ScreenHostMessage.caretWatch(true).encoded())
    pump(0.4)
    XCTAssertEqual(got(), [.caret(x: 50, y: 30, width: 1, height: 10, source: 1)], "half scale, once while still")
    caret.lock.lock(); caret.rect = CGRect(x: 120, y: 60, width: 2, height: 20); caret.lock.unlock()
    pump(0.3)
    XCTAssertEqual(got().last, .caret(x: 60, y: 30, width: 1, height: 10, source: 1))
    host.receive(ScreenHostMessage.caretWatch(false).encoded())
    pump(0.1)
    let reads = caret.readCount
    pump(0.4)
    XCTAssertEqual(caret.readCount, reads, "watch off: polling stops")
    host.close()
  }

  func testScreenHostFallsBackToTheLastClickWithoutAccessibility() {
    let (host, got) = session(FakeCaretSource(nil))
    host.receive(ScreenHostMessage.caretWatch(true).encoded())
    host.receive(ScreenHostMessage.pointer(x: 150, y: 80, buttons: 1).encoded())
    host.receive(ScreenHostMessage.pointer(x: 150, y: 80, buttons: 0).encoded())
    pump(0.4)
    XCTAssertEqual(got().last, .caret(x: 149, y: 72, width: 2, height: 16, source: 2))
    host.close()
  }

}

extension ScreenHostLoopbackTests {
  func testScreenHostClientWatchesTheCaretEndToEnd() {
    connect()
    waitUntil("connected") { recorder.read { $0.statuses.contains { $0.0 == "connected" } } }
    client.setCaretWatch(true)
    host.receive(ScreenHostMessage.pointer(x: 100, y: 50, buttons: 1).encoded())
    host.receive(ScreenHostMessage.pointer(x: 100, y: 50, buttons: 0).encoded())
    waitUntil("caret") { recorder.read { $0.carets.last.map { $0 == (99, 42, 2, 16, 2) } ?? false } }
  }
}
