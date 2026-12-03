import XCTest
@testable import ShinphonyScreenHost

/// The Hook App's method channel calls, without Flutter.
final class ScreenHostMethodsTests: XCTestCase {
  private final class Server: ScreenHostServing {
    var listeningPort = 0
    var onStateChange: ((String) -> Void)?
    var running = false
    func start() { running = true; listeningPort = 47312 }
    func stop() { running = false; listeningPort = 0 }
    func arm(token: String, nonce: String) -> Bool { true }
  }

  private var state: URL!
  private var defaults: UserDefaults!
  private let server = Server()
  private var asked: [String] = []

  override func setUpWithError() throws {
    state = FileManager.default.temporaryDirectory.appendingPathComponent("hook-state-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: state, withIntermediateDirectories: true)
    let suite = "shinphony.methods.\(UUID().uuidString)"
    defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
    addTeardownBlock { [state, defaults] in
      try? FileManager.default.removeItem(at: state!)
      defaults?.removePersistentDomain(forName: suite)
    }
  }

  private func methods() -> (ScreenHostMethods, ScreenHostController) {
    let c = ScreenHostController(
      stateDirectory: state, defaults: defaults,
      environment: ScreenHostEnvironment(screenRecording: { true }, accessibility: { false }, locked: { false },
                                         makeServer: { [server] in server }))
    c.start()
    addTeardownBlock { c.shutdown() }
    let m = ScreenHostMethods(controller: c,
                              requestScreenRecording: { [unowned self] in asked.append("screen") },
                              requestAccessibility: { [unowned self] in asked.append("input") })
    return (m, c)
  }

  func testSetEnabledSwitchesTheHost() {
    let (m, c) = methods()
    XCTAssertEqual(m.call("setEnabled", arguments: NSNumber(value: true)), .ok)
    XCTAssertTrue(c.enabled)
    XCTAssertTrue(server.running)
    XCTAssertEqual(m.call("setEnabled", arguments: NSNumber(value: false)), .ok)
    XCTAssertFalse(c.enabled)
    XCTAssertFalse(server.running)
  }

  func testSetEnabledNeedsABool() {
    let (m, c) = methods()
    XCTAssertEqual(m.call("setEnabled", arguments: nil), .badArguments)
    XCTAssertEqual(m.call("setEnabled", arguments: "yes"), .badArguments)
    XCTAssertEqual(m.call("setEnabled", arguments: ["on": true]), .badArguments, "one form: a plain bool")
    XCTAssertEqual(m.call("setEnabled", arguments: NSNumber(value: 1)), .badArguments)
    XCTAssertFalse(c.enabled)
  }

  func testRefreshRewritesTheStatus() throws {
    let (m, _) = methods()
    let status = state.appendingPathComponent("screen-host/status.json")
    try FileManager.default.removeItem(at: status)
    XCTAssertEqual(m.call("refresh", arguments: nil), .ok)
    XCTAssertTrue(FileManager.default.fileExists(atPath: status.path))
  }

  func testPermissionRequestsOnlyOnTheirOwnCall() {
    let (m, _) = methods()
    _ = m.call("setEnabled", arguments: NSNumber(value: true))
    _ = m.call("refresh", arguments: nil)
    XCTAssertEqual(asked, [], "switching on never prompts")
    XCTAssertEqual(m.call("requestScreenRecording", arguments: nil), .ok)
    XCTAssertEqual(m.call("requestAccessibility", arguments: nil), .ok)
    XCTAssertEqual(asked, ["screen", "input"])
  }

  func testUnknownMethod() {
    let (m, _) = methods()
    XCTAssertEqual(m.call("arm", arguments: ["token": "x"]), .notImplemented)
  }

  func testStateDirectoryIsTheCLIDefaultUnlessOverridden() {
    let home = URL(fileURLWithPath: "/Users/example")
    XCTAssertEqual(ScreenHostMethods.stateDirectory(environment: [:], home: home).path,
                   "/Users/example/.shinphony-agent")
    XCTAssertEqual(ScreenHostMethods.stateDirectory(environment: ["SHINPHONY_HOOK_STATE_DIR": "/tmp/hook-state"],
                                                    home: home).path, "/tmp/hook-state")
    XCTAssertEqual(ScreenHostMethods.stateDirectory(environment: ["SHINPHONY_HOOK_STATE_DIR": "relative"],
                                                    home: home).path,
                   "/Users/example/.shinphony-agent", "only an absolute override counts")
  }
}
