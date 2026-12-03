import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenTextTests: XCTestCase {
  func testScreenTextMessageRoundTrips() throws {
    let m = ScreenHostMessage.text("你好, world 👋")
    XCTAssertEqual(try ScreenHostReader().feed(m.encoded()), [m])
  }

  func testScreenTextTypesInRunsOfAtMost20UnitsAndReturnForLineBreaks() {
    let long = String(repeating: "中", count: 25)
    XCTAssertEqual(ScreenTextTyping.pieces("ni hao\nok"), [.unicode("ni hao"), .returnKey, .unicode("ok")])
    XCTAssertEqual(ScreenTextTyping.pieces(long), [.unicode(String(repeating: "中", count: 20)),
                                                    .unicode(String(repeating: "中", count: 5))])
    let emoji = String(repeating: "a", count: 19) + "👋b"
    XCTAssertEqual(ScreenTextTyping.pieces(emoji), [.unicode(String(repeating: "a", count: 19)), .unicode("👋b")],
                   "a surrogate pair is never split")
  }
}

extension ScreenHostLoopbackTests {
  func testScreenHostTypesCommittedTextFromTheClient() {
    connect()
    waitUntil("connected") { recorder.read { $0.statuses.contains { $0.0 == "connected" } } }
    client.sendText("你好")
    waitUntil("typed") { sink.snapshot.contains("text 你好") }
  }
}
