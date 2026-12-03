import XCTest
@testable import ShinphonyScreenHost

/// 0x8E DesktopState: while the Mac is locked or switched to another user the
/// host sends no frames and drops input; back to active it sends a keyframe.
final class ScreenDesktopStateTests: XCTestCase {
  private let lock = NSLock()
  private var got: [ScreenHostMessage] = []
  private let reader = ScreenHostReader()
  private let source = FakeFrameSource()
  private let sink = FakeInputSink()
  private var host: ScreenHostSession!

  override func setUp() {
    host = ScreenHostSession(source: source, sink: sink, authorize: { _ in nil }) { [unowned self] data in
      lock.lock(); got += (try? reader.feed(data)) ?? []; lock.unlock()
    }
    addTeardownBlock { [host] in host?.close() }
  }

  private var messages: [ScreenHostMessage] { lock.lock(); defer { lock.unlock() }; return got }
  private func count(_ match: (ScreenHostMessage) -> Bool) -> Int { messages.filter(match).count }
  private func isFrame(_ m: ScreenHostMessage) -> Bool { if case .videoFrame = m { true } else { false } }
  private func isKeyframe(_ m: ScreenHostMessage) -> Bool {
    if case .videoFrame(_, true, _) = m { true } else { false }
  }
  private func isWelcome(_ m: ScreenHostMessage) -> Bool { if case .welcome = m { true } else { false } }
  private func isTiming(_ m: ScreenHostMessage) -> Bool { if case .timing = m { true } else { false } }

  private func hello() {
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
  }

  private func connectedWithAFrame() {
    hello()
    XCTAssertTrue(eventually { source.started })
    source.push(r: 10, g: 20, b: 30)
    XCTAssertTrue(eventually { count(isFrame) >= 1 })
  }

  func testDesktopStateRoundTrips() throws {
    for state in [ScreenHostDesktopState.active, .locked, .secure] {
      let data = ScreenHostMessage.desktopState(state).encoded()
      XCTAssertEqual(data.first, 0x8E)
      XCTAssertEqual(Array(data), [0x8E, 0, 0, 0, 1, state.rawValue])
      XCTAssertEqual(try ScreenHostReader().feed(data), [.desktopState(state)])
    }
  }

  func testLockedDesktopSendsNoFramesAndDropsInput() {
    connectedWithAFrame()
    host.setDesktop(.locked)
    XCTAssertTrue(eventually { messages.contains(.desktopState(.locked)) })
    XCTAssertTrue(eventually { !source.started }, "capture stops while locked")
    let frames = count(isFrame)
    source.push(r: 200, g: 0, b: 0)
    host.receive(ScreenHostMessage.pointer(x: 5, y: 5, buttons: 1).encoded())
    host.receive(ScreenHostMessage.key(keysym: 0x61, down: true).encoded())
    host.receive(ScreenHostMessage.text("secret").encoded())
    host.receive(ScreenHostMessage.scroll(x: 1, y: 1, dx: 0, dy: 1).encoded())
    host.receive(ScreenHostMessage.clipboard("x").encoded())
    host.receive(ScreenHostMessage.ping(7).encoded())
    XCTAssertTrue(eventually { messages.contains(.pong(7)) }, "the session still answers")
    XCTAssertEqual(count(isFrame), frames)
    XCTAssertEqual(sink.snapshot, [], "no input reaches a locked Mac")
    let timings = count(isTiming)
    XCTAssertTrue(eventually(6) { count(isTiming) > timings }, "the heartbeat continues")
  }

  func testBackToActiveSendsStateThenAKeyframe() {
    connectedWithAFrame()
    host.setDesktop(.locked)
    XCTAssertTrue(eventually { !source.started })
    host.setDesktop(.active)
    XCTAssertTrue(eventually { source.started }, "capture again")
    source.push(r: 0, g: 200, b: 0)
    XCTAssertTrue(eventually { count(isKeyframe) >= 2 })
    let m = messages
    let unlocked = m.lastIndex(of: .desktopState(.active))
    let key = m.lastIndex(where: isKeyframe)
    XCTAssertNotNil(unlocked)
    if let unlocked, let key { XCTAssertLessThan(unlocked, key, "DesktopState 0 before the keyframe") }
    host.receive(ScreenHostMessage.key(keysym: 0x61, down: true).encoded())
    XCTAssertTrue(eventually { sink.snapshot == ["key 61 true"] })
  }

  func testSameStateIsNotSentAgain() {
    connectedWithAFrame()
    host.setDesktop(.active)
    host.setDesktop(.locked)
    host.setDesktop(.locked)
    host.receive(ScreenHostMessage.ping(1).encoded())
    XCTAssertTrue(eventually { messages.contains(.pong(1)) })
    XCTAssertEqual(count { $0 == .desktopState(.locked) }, 1)
    XCTAssertEqual(count { $0 == .desktopState(.active) }, 0, "active is the default, not announced")
  }

  func testLockedAtHelloIsToldAndWelcomesOnUnlock() {
    host.setDesktop(.locked)
    hello()
    XCTAssertTrue(eventually { messages.contains(.desktopState(.locked)) })
    XCTAssertEqual(messages.first, .accepted)
    host.receive(ScreenHostMessage.ping(3).encoded())
    XCTAssertTrue(eventually { messages.contains(.pong(3)) })
    XCTAssertFalse(source.started, "nothing captured while locked")
    XCTAssertEqual(count(isWelcome), 0)
    host.setDesktop(.active)
    XCTAssertTrue(eventually { count(isWelcome) == 1 })
  }

  func testPausedClientStaysPausedAfterUnlock() {
    connectedWithAFrame()
    host.receive(ScreenHostMessage.pause.encoded())
    host.setDesktop(.locked)
    host.setDesktop(.active)
    host.receive(ScreenHostMessage.ping(4).encoded())
    XCTAssertTrue(eventually { messages.contains(.pong(4)) })
    XCTAssertFalse(source.started, "the client asked for a pause")
    host.receive(ScreenHostMessage.resume.encoded())
    XCTAssertTrue(eventually { source.started })
  }

  func testLongLockEndsTheSession() {
    host.lockedTimeout = 0.3
    var closed = false
    host.onClose = { [unowned self] in lock.lock(); closed = true; lock.unlock() }
    connectedWithAFrame()
    host.setDesktop(.locked)
    XCTAssertTrue(eventually { lock.lock(); defer { lock.unlock() }; return closed })
    XCTAssertEqual(messages.last, .bye(reason: .hostStopped, detail: "locked"))
  }

  func testUnlockInTimeKeepsTheSession() {
    host.lockedTimeout = 0.5
    connectedWithAFrame()
    host.setDesktop(.locked)
    host.setDesktop(.active)
    RunLoop.current.run(until: Date().addingTimeInterval(0.8))
    XCTAssertFalse(messages.contains { if case .bye = $0 { true } else { false } })
  }
}

final class ScreenHostServerDesktopTests: XCTestCase {
  func testControllerPassesTheDesktopToTheServer() throws {
    final class Server: ScreenHostServing {
      var listeningPort = 0
      var onStateChange: ((String) -> Void)?
      var desktops: [ScreenHostDesktopState] = []
      func start() {}
      func stop() {}
      func arm(token: String, nonce: String) -> Bool { true }
      func setDesktop(_ state: ScreenHostDesktopState) { desktops.append(state) }
    }
    let state = FileManager.default.temporaryDirectory.appendingPathComponent("hook-state-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: state, withIntermediateDirectories: true)
    let suite = "shinphony.desktop.\(UUID().uuidString)"
    let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
    defer {
      try? FileManager.default.removeItem(at: state)
      defaults.removePersistentDomain(forName: suite)
    }
    let server = Server()
    var locked = false
    let c = ScreenHostController(
      stateDirectory: state, defaults: defaults,
      environment: ScreenHostEnvironment(screenRecording: { true }, accessibility: { true }, locked: { locked },
                                         makeServer: { server }))
    c.start()
    defer { c.shutdown() }
    c.setEnabled(true)
    locked = true
    c.refresh()
    locked = false
    c.refresh()
    XCTAssertEqual(server.desktops.last, .active)
    XCTAssertTrue(server.desktops.contains(.locked))
  }
}
