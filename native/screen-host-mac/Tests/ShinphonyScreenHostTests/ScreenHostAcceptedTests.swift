import CoreVideo
import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

/// A capture source that takes [delay] to start, like ScreenCaptureKit.
final class SlowFrameSource: ScreenFrameSource {
  let delay: TimeInterval
  init(delay: TimeInterval) { self.delay = delay }
  func start(maxWidth: Int, maxHeight: Int, onFrame: @escaping (CVPixelBuffer, UInt64) -> Void) throws
    -> (width: Int, height: Int) {
    Thread.sleep(forTimeInterval: delay)
    return (320, 240)
  }
  func stop() {}
}

final class ScreenHostAcceptedTests: XCTestCase {
  func testScreenHostAnswersAcceptedBeforeCaptureStarts() {
    let lock = NSLock()
    var got: [(ScreenHostMessage, Date)] = []
    let reader = ScreenHostReader()
    let host = ScreenHostSession(
      source: SlowFrameSource(delay: 1.0), sink: FakeInputSink(), authorize: { _ in nil },
      send: { data in lock.lock(); for m in (try? reader.feed(data)) ?? [] { got.append((m, Date())) }; lock.unlock() })
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    func welcomed() -> Date? {
      lock.lock(); defer { lock.unlock() }
      return got.first { if case .welcome = $0.0 { true } else { false } }?.1
    }
    XCTAssertTrue(eventually { welcomed() != nil }, "Welcome once capture started")
    lock.lock(); let messages = got; lock.unlock()
    XCTAssertEqual(messages.first?.0, .accepted, "\(messages.map(\.0))")
    if let accepted = messages.first?.1, let welcome = welcomed() {
      XCTAssertGreaterThan(welcome.timeIntervalSince(accepted), 0.5, "Accepted went out before the slow capture start")
    }
    host.close()
  }

  func testScreenHostAcceptedRoundTrips() throws {
    XCTAssertEqual(try ScreenHostReader().feed(ScreenHostMessage.accepted.encoded()), [.accepted])
  }

  func testScreenHostGivesUpWhenCaptureDoesNotStartAndStaysResponsive() {
    let lock = NSLock()
    var got: [ScreenHostMessage] = []
    var closed = false
    let reader = ScreenHostReader()
    let host = ScreenHostSession(
      source: SlowFrameSource(delay: 3), sink: FakeInputSink(), authorize: { _ in nil },
      send: { data in lock.lock(); got += (try? reader.feed(data)) ?? []; lock.unlock() })
    host.captureStartTimeout = 0.5
    host.onClose = { lock.lock(); closed = true; lock.unlock() }
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    host.receive(ScreenHostMessage.ping(42).encoded())
    let ponged = eventually(2) { lock.lock(); defer { lock.unlock() }; return got.contains(.pong(42)) }
    XCTAssertTrue(ponged, "the session queue is not blocked by the 3 s capture start")
    eventually { lock.lock(); defer { lock.unlock() }; return closed }
    lock.lock(); let late = got; let ended = closed; lock.unlock()
    XCTAssertTrue(late.contains(.bye(reason: .permissionMissing, detail: "screen capture did not start")), "\(late)")
    XCTAssertTrue(ended, "the session is freed for the next client")
  }

  func testScreenHostClientAsksToConfirmScreenRecordingWhenCaptureDidNotStart() {
    XCTAssertEqual(ScreenHostClientSession.message(for: .permissionMissing, detail: "screen capture did not start"),
                   "Confirm screen recording on the Mac, then connect again")
    XCTAssertEqual(ScreenHostClientSession.message(for: .permissionMissing, detail: "screen capture unavailable"),
                   "Screen Recording is not allowed on the Mac")
  }
}
