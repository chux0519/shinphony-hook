import XCTest
@testable import ShinphonyScreenHost

/// The CLI hands the client's token to the host as a ticket file in the Hook
/// state dir (docs/screen-protocol.md › Handoff); the host acks it there.
final class ScreenHostTicketTests: XCTestCase {
  private let token = String(repeating: "ab", count: 32)
  private let nonce = "0123456789abcdef"
  private var state: URL!
  private var tickets: URL { state.appendingPathComponent("screen-host/tickets") }

  override func setUpWithError() throws {
    state = FileManager.default.temporaryDirectory.appendingPathComponent("hook-state-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: state, withIntermediateDirectories: true)
    addTeardownBlock { [state] in try? FileManager.default.removeItem(at: state!) }
  }

  private func makeTicketsDir(mode: Int = 0o700) throws {
    try FileManager.default.createDirectory(at: tickets, withIntermediateDirectories: true)
    try FileManager.default.setAttributes([.posixPermissions: mode], ofItemAtPath: tickets.path)
  }

  @discardableResult
  private func writeTicket(name: String? = nil, body: String? = nil, mode: Int = 0o600, age: TimeInterval = 0) throws -> URL {
    let url = tickets.appendingPathComponent(name ?? "\(nonce).json")
    let text = body ?? #"{"v":1,"token":"\#(token)","nonce":"\#(nonce)"}"#
    try Data(text.utf8).write(to: url)
    try FileManager.default.setAttributes([.posixPermissions: mode], ofItemAtPath: url.path)
    if age > 0 {
      try FileManager.default.setAttributes([.modificationDate: Date().addingTimeInterval(-age)], ofItemAtPath: url.path)
    }
    return url
  }

  private func watcher(_ answer: ScreenHostTicketAck? = .ok, seen: @escaping (ScreenHostTicket) -> Void = { _ in })
    -> ScreenHostTicketWatcher {
    ScreenHostTicketWatcher(stateDirectory: state) { ticket in seen(ticket); return answer }
  }

  private func ack(_ nonce: String) throws -> [String: Any] {
    let data = try Data(contentsOf: tickets.appendingPathComponent("\(nonce).ack"))
    return try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
  }

  private func mode(_ url: URL) throws -> Int {
    try XCTUnwrap(FileManager.default.attributesOfItem(atPath: url.path)[.posixPermissions] as? Int)
  }

  private func listing() throws -> [String] {
    try FileManager.default.contentsOfDirectory(atPath: tickets.path).sorted()
  }

  func testValidTicketArmsOnceDeletesItAndAcksOk() throws {
    try makeTicketsDir()
    try writeTicket()
    var seen: [ScreenHostTicket] = []
    watcher { seen.append($0) }.scan()
    XCTAssertEqual(seen, [ScreenHostTicket(token: token, nonce: nonce)])
    XCTAssertEqual(try listing(), ["\(nonce).ack"], "ticket gone, no temp file left")
    let body = try ack(nonce)
    XCTAssertEqual(body["v"] as? Int, 1)
    XCTAssertEqual(body["ok"] as? Bool, true)
    XCTAssertNil(body["reason"])
    XCTAssertEqual(try mode(tickets.appendingPathComponent("\(nonce).ack")), 0o600)
  }

  func testRefusalIsAckedWithItsReason() throws {
    try makeTicketsDir()
    try writeTicket()
    watcher(.refused(.permissionMissing)).scan()
    let body = try ack(nonce)
    XCTAssertEqual(body["ok"] as? Bool, false)
    XCTAssertEqual(body["reason"] as? String, "permission-missing")
    XCTAssertEqual(ScreenHostTicketAck.Reason.hostOff.rawValue, "host-off")
    XCTAssertEqual(ScreenHostTicketAck.Reason.locked.rawValue, "locked")
  }

  func testNoAnswerMeansNoAckButTheTicketIsStillUsedUp() throws {
    try makeTicketsDir()
    try writeTicket()
    var calls = 0
    watcher(nil) { _ in calls += 1 }.scan()
    XCTAssertEqual(calls, 1)
    XCTAssertEqual(try listing(), [])
  }

  func testDotfilesAndForeignNamesAreLeftAlone() throws {
    try makeTicketsDir()
    let names = [".\(nonce).tmp", "0123456789ABCDEF.json", "0123456789abcde.json", "notes.txt", "\(nonce).json.bak"]
    for name in names { try writeTicket(name: name) }
    var calls = 0
    watcher { _ in calls += 1 }.scan()
    XCTAssertEqual(calls, 0)
    XCTAssertEqual(try listing(), names.sorted())
  }

  func testMalformedTicketsAreDeletedWithoutArming() throws {
    try makeTicketsDir()
    let other = "fedcba9876543210"
    let bodies = [
      #"{"v":1,"token":"\#(token)","nonce":"\#(other)"}"#,
      #"{"v":2,"token":"\#(token)","nonce":"\#(nonce)"}"#,
      #"{"v":1,"token":"\#(token.uppercased())","nonce":"\#(nonce)"}"#,
      #"{"v":1,"token":"abcd","nonce":"\#(nonce)"}"#,
      #"{"v":1,"nonce":"\#(nonce)"}"#,
      "not json",
      String(repeating: " ", count: 8192) + #"{"v":1,"token":"\#(token)","nonce":"\#(nonce)"}"#,
    ]
    for body in bodies {
      try writeTicket(body: body)
      var calls = 0
      watcher { _ in calls += 1 }.scan()
      XCTAssertEqual(calls, 0, body.prefix(60).description)
      XCTAssertEqual(try listing(), [], body.prefix(60).description)
    }
  }

  func testTicketReadableByOthersIsRefused() throws {
    try makeTicketsDir()
    for mode in [0o640, 0o604, 0o660] {
      try writeTicket(mode: mode)
      var calls = 0
      watcher { _ in calls += 1 }.scan()
      XCTAssertEqual(calls, 0, String(mode, radix: 8))
      XCTAssertEqual(try listing(), [])
    }
  }

  func testSymlinkTicketIsNotFollowed() throws {
    try makeTicketsDir()
    let target = state.appendingPathComponent("elsewhere.json")
    let body = #"{"v":1,"token":"\#(token)","nonce":"\#(nonce)"}"#
    try Data(body.utf8).write(to: target)
    try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: target.path)
    try FileManager.default.createSymbolicLink(at: tickets.appendingPathComponent("\(nonce).json"), withDestinationURL: target)
    var calls = 0
    watcher { _ in calls += 1 }.scan()
    XCTAssertEqual(calls, 0)
    XCTAssertTrue(FileManager.default.fileExists(atPath: target.path), "the link target is untouched")
    XCTAssertEqual(try listing(), [])
  }

  func testTicketsDirectoryOpenToOthersIsIgnored() throws {
    try makeTicketsDir(mode: 0o755)
    try writeTicket()
    var calls = 0
    watcher { _ in calls += 1 }.scan()
    XCTAssertEqual(calls, 0)
    XCTAssertEqual(try listing(), ["\(nonce).json"], "nothing read or written in a directory others can use")
  }

  func testSymlinkedTicketsDirectoryIsIgnored() throws {
    let real = state.appendingPathComponent("real")
    try FileManager.default.createDirectory(at: real, withIntermediateDirectories: true)
    try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: real.path)
    try FileManager.default.createDirectory(at: tickets.deletingLastPathComponent(), withIntermediateDirectories: true)
    try FileManager.default.createSymbolicLink(at: tickets, withDestinationURL: real)
    try writeTicket()
    var calls = 0
    watcher { _ in calls += 1 }.scan()
    XCTAssertEqual(calls, 0)
  }

  func testStartCreatesAnOwnerOnlyTicketsDirectory() throws {
    let w = watcher()
    w.start()
    defer { w.stop() }
    XCTAssertEqual(try mode(tickets), 0o700)
    XCTAssertEqual(try mode(tickets.deletingLastPathComponent()), 0o700)
  }

  func testStaleTicketsAndAcksAreSwept() throws {
    try makeTicketsDir()
    try writeTicket(age: 61)
    try writeTicket(name: "1111111111111111.ack", body: #"{"v":1,"ok":true}"#, age: 61)
    try writeTicket(name: "2222222222222222.ack", body: #"{"v":1,"ok":true}"#)
    try writeTicket(name: ".3333333333333333.tmp", age: 61)
    var calls = 0
    watcher { _ in calls += 1 }.scan()
    XCTAssertEqual(calls, 0, "a ticket older than the token lifetime is not armed")
    XCTAssertEqual(try listing(), ["2222222222222222.ack"])
  }

  func testRunningWatcherPicksUpANewTicket() throws {
    let seen = expectation(description: "ticket handled")
    let w = ScreenHostTicketWatcher(stateDirectory: state) { _ in seen.fulfill(); return .ok }
    w.start()
    defer { w.stop() }
    let temp = tickets.appendingPathComponent(".\(nonce).tmp")
    try Data(#"{"v":1,"token":"\#(token)","nonce":"\#(nonce)"}"#.utf8).write(to: temp)
    try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: temp.path)
    try FileManager.default.moveItem(at: temp, to: tickets.appendingPathComponent("\(nonce).json"))
    wait(for: [seen], timeout: 3)
  }
}
