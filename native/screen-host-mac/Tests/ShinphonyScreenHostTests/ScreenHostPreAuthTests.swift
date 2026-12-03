#if os(macOS)
import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenHostPreAuthTests: XCTestCase {
  private func session(sink: FakeInputSink = FakeInputSink()) -> (ScreenHostSession, () -> [ScreenHostMessage]) {
    let lock = NSLock()
    var out: [ScreenHostMessage] = []
    let reader = ScreenHostReader()
    let s = ScreenHostSession(
      source: FakeFrameSource(), sink: sink, authorize: { $0 == "t" ? nil : .auth },
      send: { data in lock.lock(); out += (try? reader.feed(data)) ?? []; lock.unlock() })
    return (s, { lock.lock(); defer { lock.unlock() }; return out })
  }

  private func wait(_ what: String, _ condition: () -> Bool) {
    let end = Date().addingTimeInterval(5)
    while !condition() {
      if Date() > end { return XCTFail("timed out: \(what)") }
      RunLoop.current.run(until: Date().addingTimeInterval(0.01))
    }
  }

  func testScreenHostRefusesMessagesOver4KiBBeforeHello() {
    let (s, out) = session()
    s.receive(ScreenHostMessage.hello(version: 1, token: String(repeating: "a", count: 5000),
                                      maxWidth: 0, maxHeight: 0).encoded())
    wait("bye") { out().contains { if case .bye = $0 { true } else { false } } }
    XCTAssertTrue(out().contains { if case .bye(.protocolError, _) = $0 { true } else { false } }, "\(out())")
    s.close()
  }

  func testScreenHostRefusesAnOversizedHeaderBeforeItsPayloadArrives() {
    let (s, out) = session()
    s.receive(Data([0x01, 0x00, 0x00, 0x10, 0x01]))
    wait("bye") { out().contains { if case .bye(.protocolError, _) = $0 { true } else { false } } }
    s.close()
  }

  func testScreenHostAcceptsLargeClipboardAfterHello() {
    let sink = FakeInputSink()
    let (s, out) = session(sink: sink)
    s.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    wait("welcome") { out().contains { if case .welcome = $0 { true } else { false } } }
    let text = String(repeating: "x", count: 64 << 10)
    s.receive(ScreenHostMessage.clipboard(text).encoded())
    wait("clipboard") { sink.snapshot.contains("clipboard \(text)") }
    s.close()
  }
}

extension ScreenHostServerTests {
  func testScreenHostServerAllowsAtMostFourUnauthenticatedConnections() {
    let silent = (0..<4).map { _ in WireClient(port: port) }
    RunLoop.current.run(until: Date().addingTimeInterval(1.0))
    let extra = WireClient(port: port)
    waitUntil("busy") { extra.snapshot.contains { if case .bye(.busy, _) = $0 { true } else { false } } }
    silent.forEach { $0.cancel() }
    extra.cancel()
    RunLoop.current.run(until: Date().addingTimeInterval(0.3))
    let ok = WireClient(port: port)
    hello(ok, token: armed())
    waitUntil("welcome after the others left") { welcomed(ok) }
    ok.cancel()
  }
}
#endif
