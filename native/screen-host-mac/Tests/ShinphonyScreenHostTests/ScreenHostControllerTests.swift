import XCTest
@testable import ShinphonyScreenHost

/// The Hook App's screen host: the user's switch, the ticket answers and the
/// status file the CLI reads (docs/screen-protocol.md › Handoff).
final class ScreenHostControllerTests: XCTestCase {
  private final class FakeServer: ScreenHostServing {
    var hasSession = false
    var started = 0, stopped = 0
    var armed: [(String, String)] = []
    var nonces: Set<String> = []
    var listeningPort = 0
    var onStateChange: ((String) -> Void)?
    func start() { started += 1; listeningPort = 47311; onStateChange?("listening") }
    func stop() { stopped += 1; listeningPort = 0; onStateChange?("stopped") }
    func arm(token: String, nonce: String) -> Bool {
      guard nonces.insert(nonce).inserted else { return false }
      armed.append((token, nonce))
      return true
    }
  }

  private let token = String(repeating: "cd", count: 32)
  private var state: URL!
  private var defaults: UserDefaults!
  private var server: FakeServer!
  private var screen = true, input = false, locked = false

  override func setUpWithError() throws {
    state = FileManager.default.temporaryDirectory.appendingPathComponent("hook-state-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: state, withIntermediateDirectories: true)
    let suite = "shinphony.controller.\(UUID().uuidString)"
    defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
    server = FakeServer()
    addTeardownBlock { [state, defaults] in
      try? FileManager.default.removeItem(at: state!)
      defaults?.removePersistentDomain(forName: suite)
    }
  }

  private func controller() -> ScreenHostController {
    ScreenHostController(
      stateDirectory: state, defaults: defaults,
      environment: ScreenHostEnvironment(
        screenRecording: { [unowned self] in screen }, accessibility: { [unowned self] in input },
        locked: { [unowned self] in locked }, makeServer: { [unowned self] in server }))
  }

  private func status() throws -> [String: Any] {
    let url = state.appendingPathComponent("screen-host/status.json")
    let attrs = try FileManager.default.attributesOfItem(atPath: url.path)
    XCTAssertEqual(attrs[.posixPermissions] as? Int, 0o600)
    return try XCTUnwrap(JSONSerialization.jsonObject(with: Data(contentsOf: url)) as? [String: Any])
  }

  private func answer(_ c: ScreenHostController, nonce: String = "00000000000000aa") -> ScreenHostTicketAck? {
    c.handle(ScreenHostTicket(token: token, nonce: nonce))
  }

  func testOffHostAnswersHostOffAndArmsNothing() {
    let c = controller()
    c.start()
    defer { c.shutdown() }
    XCTAssertEqual(answer(c), .refused(.hostOff))
    XCTAssertEqual(server.started, 0)
    XCTAssertTrue(server.armed.isEmpty)
  }

  func testMissingScreenRecordingAnswersPermissionMissing() {
    screen = false
    let c = controller()
    c.start()
    defer { c.shutdown() }
    c.setEnabled(true)
    XCTAssertEqual(answer(c), .refused(.permissionMissing))
    XCTAssertTrue(server.armed.isEmpty)
  }

  func testLockedDesktopAnswersLocked() {
    locked = true
    let c = controller()
    c.start()
    defer { c.shutdown() }
    c.setEnabled(true)
    XCTAssertEqual(answer(c), .refused(.locked))
    XCTAssertTrue(server.armed.isEmpty)
  }

  func testEnabledHostArmsTheTokenOnceAndRefusesAReplay() {
    let c = controller()
    c.start()
    defer { c.shutdown() }
    c.setEnabled(true)
    XCTAssertEqual(answer(c), .ok)
    XCTAssertEqual(server.armed.map(\.0), [token])
    XCTAssertNil(answer(c), "a replayed nonce gets no ack")
    XCTAssertEqual(server.armed.count, 1)
  }

  func testSwitchIsRememberedAndRestoredOnlyWithScreenRecording() {
    var c = controller()
    c.start()
    c.setEnabled(true)
    c.shutdown()
    XCTAssertEqual(server.stopped, 1)

    screen = false
    server = FakeServer()
    c = controller()
    c.start()
    XCTAssertEqual(server.started, 0, "no capture and no prompt at launch without the grant")
    c.shutdown()

    screen = true
    server = FakeServer()
    c = controller()
    c.start()
    defer { c.shutdown() }
    XCTAssertEqual(server.started, 1)
    XCTAssertEqual(answer(c), .ok)
  }

  func testStatusFileFollowsTheHost() throws {
    let c = controller()
    c.start()
    var s = try status()
    XCTAssertEqual(s["v"] as? Int, 1)
    XCTAssertEqual(s["pid"] as? Int, Int(getpid()))
    XCTAssertEqual(s["enabled"] as? Bool, false)
    XCTAssertEqual(s["listening"] as? Bool, false)
    XCTAssertEqual(s["desktop"] as? String, "active")
    let permissions = try XCTUnwrap(s["permissions"] as? [String: Bool])
    XCTAssertEqual(permissions, ["screen": true, "input": false])
    let startedAt = try XCTUnwrap(s["startedAt"] as? Int64)
    let now = Int64(Date().timeIntervalSince1970 * 1000)
    XCTAssertLessThanOrEqual(startedAt, now)
    XCTAssertGreaterThan(startedAt, now - 3_600_000, "the process start time, in unix ms")

    c.setEnabled(true)
    s = try status()
    XCTAssertEqual(s["enabled"] as? Bool, true)
    XCTAssertEqual(s["listening"] as? Bool, true)
    XCTAssertEqual(s["port"] as? Int, 47311)

    locked = true
    input = true
    c.refresh()
    s = try status()
    XCTAssertEqual(s["desktop"] as? String, "locked")
    XCTAssertEqual(s["permissions"] as? [String: Bool], ["screen": true, "input": true])

    c.setEnabled(false)
    s = try status()
    XCTAssertEqual(s["enabled"] as? Bool, false)
    XCTAssertEqual(s["listening"] as? Bool, false)

    c.shutdown()
    XCTAssertFalse(FileManager.default.fileExists(atPath: state.appendingPathComponent("screen-host/status.json").path),
                   "a quit host leaves no status behind")
    let leftovers = try FileManager.default.contentsOfDirectory(atPath: state.appendingPathComponent("screen-host").path)
    XCTAssertEqual(leftovers.sorted(), ["switch.json", "tickets"], "the user's switch stays; no temp files")
  }

  func testStatusSaysWhileAClientSessionIsOpen() throws {
    let c = controller()
    c.start()
    defer { c.shutdown() }
    c.setEnabled(true)
    XCTAssertEqual(try status()["session"] as? Bool, false)
    server.hasSession = true
    server.onStateChange?("session")
    XCTAssertTrue(eventually { (try? self.status()["session"] as? Bool) == true }, "rewritten when a session starts")
    server.hasSession = false
    server.onStateChange?("idle")
    XCTAssertTrue(eventually { (try? self.status()["session"] as? Bool) == false }, "and when it ends")
    c.setEnabled(false)
    XCTAssertEqual(try status()["session"] as? Bool, false)
  }

  func testProcessStartTimeComesFromTheKernel() throws {
    let started = try XCTUnwrap(ScreenHostStatusFile.processStartMillis(pid: getpid()))
    let viaUptime = Int64((Date().timeIntervalSince1970 - ProcessInfo.processInfo.systemUptime) * 1000)
    XCTAssertGreaterThan(started, viaUptime, "after boot")
    XCTAssertNil(ScreenHostStatusFile.processStartMillis(pid: -1))
  }
}
