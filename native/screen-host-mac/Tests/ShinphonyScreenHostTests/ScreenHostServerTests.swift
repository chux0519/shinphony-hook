#if os(macOS)
import Network
import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

/// A raw TCP client speaking the engine C protocol.
final class WireClient {
  let connection: NWConnection
  let reader = ScreenHostReader()
  let lock = NSLock()
  var messages: [ScreenHostMessage] = []
  var closed = false

  init(port: Int) {
    connection = NWConnection(host: "127.0.0.1", port: NWEndpoint.Port(rawValue: UInt16(port))!, using: .tcp)
    connection.start(queue: .global())
    receive()
  }

  func receive() {
    connection.receive(minimumIncompleteLength: 1, maximumLength: 1 << 20) { [weak self] data, _, done, error in
      guard let self else { return }
      if let data, let parsed = try? self.reader.feed(data) {
        self.lock.lock(); self.messages += parsed; self.lock.unlock()
      }
      if done || error != nil { self.lock.lock(); self.closed = true; self.lock.unlock(); return }
      self.receive()
    }
  }

  func send(_ m: ScreenHostMessage) { connection.send(content: m.encoded(), completion: .idempotent) }
  var snapshot: [ScreenHostMessage] { lock.lock(); defer { lock.unlock() }; return messages }
  var isClosed: Bool { lock.lock(); defer { lock.unlock() }; return closed }
  func cancel() { connection.cancel() }
}

final class ScreenHostServerTests: XCTestCase {
  var server: ScreenHostServer!
  var ports: ClosedRange<UInt16>!
  var nonce = 0

  func waitUntil(_ what: String, timeout: TimeInterval = 10, _ condition: () -> Bool) {
    let end = Date().addingTimeInterval(timeout)
    while !condition() {
      if Date() > end { XCTFail("timed out: \(what)"); return }
      RunLoop.current.run(until: Date().addingTimeInterval(0.01))
    }
  }

  override func setUp() {
    let base = UInt16.random(in: 47_400...59_000)
    ports = base...(base + 9)
    server = ScreenHostServer(makeSource: { FakeFrameSource() }, sink: FakeInputSink(), ports: ports)
    server.start()
    waitUntil("listening") { server.listeningPort != 0 }
  }

  override func tearDown() { server.stop() }

  var port: Int { server.listeningPort }

  /// Arms a fresh token, as a ticket handoff would.
  func armed() -> String {
    let token = ScreenHostToken.make()
    nonce += 1
    XCTAssertTrue(server.arm(token: token, nonce: String(format: "%016x", nonce)))
    return token
  }

  func hello(_ c: WireClient, token: String) { c.send(.hello(version: 1, token: token, maxWidth: 0, maxHeight: 0)) }

  func welcomed(_ c: WireClient) -> Bool { c.snapshot.contains { if case .welcome = $0 { true } else { false } } }

  func testScreenHostServerListensOnLoopbackOnlyInItsRange() {
    XCTAssertTrue(ports.contains(UInt16(port)))
    XCTAssertEqual(server.boundHost, "127.0.0.1")
  }

  func testScreenHostServerAcceptsTheArmedTokenOnce() {
    let token = armed()
    let a = WireClient(port: port)
    hello(a, token: token)
    waitUntil("welcome") { welcomed(a) }
    a.cancel()
    waitUntil("session ended") { !server.hasSession }
    let b = WireClient(port: port)
    hello(b, token: token)
    waitUntil("used token refused") { b.snapshot.contains(.bye(reason: .auth, detail: "bad token")) }
    b.cancel()
  }

  func testScreenHostServerRefusesASecondSession() {
    let a = WireClient(port: port)
    hello(a, token: armed())
    waitUntil("welcome") { welcomed(a) }
    let b = WireClient(port: port)
    hello(b, token: armed())
    waitUntil("busy") { b.snapshot.contains { if case .bye(.busy, _) = $0 { true } else { false } } }
    a.cancel(); b.cancel()
  }

  func testScreenHostServerClosesSilentClientsAfterTheHelloTimeout() {
    server.helloTimeout = 0.3
    let c = WireClient(port: port)
    waitUntil("closed") { c.isClosed }
    c.cancel()
  }

  func testScreenHostServerStopClosesThePortAndDropsTheArmedToken() {
    _ = armed()
    server.stop()
    XCTAssertEqual(server.listeningPort, 0)
  }

  func testScreenHostKeysymsMapToMacKeyCodes() {
    XCTAssertEqual(MacKeyMap.keyCode(0xff0d), 36) 
    XCTAssertEqual(MacKeyMap.keyCode(0xff1b), 53) 
    XCTAssertEqual(MacKeyMap.keyCode(0xff08), 51) 
    XCTAssertEqual(MacKeyMap.keyCode(0xff51), 123)
    XCTAssertEqual(MacKeyMap.keyCode(0xffed), 55) 
    XCTAssertEqual(MacKeyMap.keyCode(0xffe3), 59) 
    XCTAssertEqual(MacKeyMap.keyCode(0x61), 0)    
    XCTAssertEqual(MacKeyMap.keyCode(0x41), 0)    
    XCTAssertEqual(MacKeyMap.keyCode(0x31), 18)   
    XCTAssertNil(MacKeyMap.keyCode(0x10020ac))    
    XCTAssertEqual(MacKeyMap.character(0x10020ac), "€")
    XCTAssertEqual(MacKeyMap.character(0xe9), "é")
  }
}
#endif
