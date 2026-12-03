import XCTest
@testable import ShinphonyScreenHost

/// 0x8C InputBlocked: on the Mac, Secure Input (a password field, a terminal
/// with Secure Keyboard Entry) swallows injected keys; the client is told.
final class ScreenInputBlockedTests: XCTestCase {
  private let lock = NSLock()
  private var got: [ScreenHostMessage] = []
  private let reader = ScreenHostReader()
  private let source = FakeFrameSource()
  private var blocked = false
  private var host: ScreenHostSession!

  override func setUp() {
    host = ScreenHostSession(source: source, sink: FakeInputSink(), authorize: { _ in nil }) { [unowned self] data in
      lock.lock(); got += (try? reader.feed(data)) ?? []; lock.unlock()
    }
    host.inputBlockedInterval = 0.05
    host.inputBlockedProbe = { [unowned self] in lock.lock(); defer { lock.unlock() }; return blocked }
    addTeardownBlock { [host] in host?.close() }
  }

  private var messages: [ScreenHostMessage] { lock.lock(); defer { lock.unlock() }; return got }
  private func setBlocked(_ on: Bool) { lock.lock(); blocked = on; lock.unlock() }
  private func reports() -> [ScreenHostMessage] {
    messages.filter { if case .inputBlocked = $0 { true } else { false } }
  }

  private func connect() {
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    XCTAssertTrue(eventually { messages.contains(.accepted) })
  }

  func testInputBlockedRoundTrips() throws {
    for on in [true, false] {
      let data = ScreenHostMessage.inputBlocked(on).encoded()
      XCTAssertEqual(Array(data), [0x8C, 0, 0, 0, 1, on ? 1 : 0])
      XCTAssertEqual(try ScreenHostReader().feed(data), [.inputBlocked(on)])
    }
  }

  func testSecureInputIsReportedOnChangeOnly() {
    connect()
    RunLoop.current.run(until: Date().addingTimeInterval(0.3))
    XCTAssertEqual(reports(), [], "0 is never sent before a 1")
    setBlocked(true)
    XCTAssertTrue(eventually { reports() == [.inputBlocked(true)] })
    RunLoop.current.run(until: Date().addingTimeInterval(0.3))
    XCTAssertEqual(reports(), [.inputBlocked(true)], "not repeated")
    setBlocked(false)
    XCTAssertTrue(eventually { reports() == [.inputBlocked(true), .inputBlocked(false)] })
  }

  func testNotReportedWhileTheDesktopIsNotActive() {
    connect()
    host.setDesktop(.locked)
    setBlocked(true)
    RunLoop.current.run(until: Date().addingTimeInterval(0.4))
    XCTAssertEqual(reports(), [], "DesktopState covers a locked Mac")
    host.setDesktop(.active)
    XCTAssertTrue(eventually { reports() == [.inputBlocked(true)] }, "told once the desktop is back")
  }

  func testNothingBeforeHello() {
    setBlocked(true)
    RunLoop.current.run(until: Date().addingTimeInterval(0.3))
    XCTAssertEqual(messages, [])
  }
}
