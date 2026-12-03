import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

/// Engine C wire format (docs/screen-protocol.md).
final class ScreenHostProtocolTests: XCTestCase {
  func roundTrip(_ m: ScreenHostMessage) throws -> ScreenHostMessage? {
    let reader = ScreenHostReader()
    return try reader.feed(m.encoded()).first
  }

  func testScreenHostMessagesRoundTrip() throws {
    let messages: [ScreenHostMessage] = [
      .hello(version: 1, token: "ab12", maxWidth: 1280, maxHeight: 0),
      .pointer(x: 10, y: 65535, buttons: 5),
      .scroll(x: 1, y: 2, dx: -3, dy: 4),
      .key(keysym: 0xff0d, down: true),
      .clipboard("é ✓"),
      .keyframeRequest,
      .ping(123_456_789_012),
      .welcome(version: 1, width: 1920, height: 1080, codec: .hevc),
      .pong(42),
      .videoFormat(codec: .hevc, parameterSets: [Data([1, 2]), Data([3]), Data([4, 5, 6])]),
      .videoFrame(captureMicros: 77, keyframe: true, data: Data([0, 0, 0, 1, 9])),
      .hostClipboard("mac"),
      .bye(reason: .auth, detail: "bad token"),
    ]
    for m in messages { XCTAssertEqual(try roundTrip(m), m) }
  }

  func testScreenHostFramingIsTypeLengthPayloadBigEndian() {
    XCTAssertEqual(ScreenHostMessage.key(keysym: 0x61, down: true).encoded(),
                   Data([0x12, 0, 0, 0, 5, 0, 0, 0, 0x61, 1]))
  }

  func testScreenHostReaderHandlesSplitAndJoinedChunksAndSkipsUnknownTypes() throws {
    var bytes = ScreenHostMessage.ping(1).encoded()
    bytes.append(Data([0x7e, 0, 0, 0, 2, 9, 9]))  // unknown type, skipped
    bytes.append(ScreenHostMessage.keyframeRequest.encoded())
    let reader = ScreenHostReader()
    var out: [ScreenHostMessage] = []
    for b in bytes { out += try reader.feed(Data([b])) }
    XCTAssertEqual(out, [.ping(1), .keyframeRequest])
  }

  func testScreenHostReaderRejectsOversizedAndMalformedMessages() {
    XCTAssertThrowsError(try ScreenHostReader().feed(Data([0x83, 0x01, 0, 0, 1])))
    XCTAssertThrowsError(try ScreenHostReader().feed(Data([0x12, 0, 0, 0, 1, 0])))
  }

  func testScreenHostTokenComparisonIsExactAndLengthChecked() {
    XCTAssertTrue(ScreenHostToken.matches("a1b2", "a1b2"))
    XCTAssertFalse(ScreenHostToken.matches("a1b2", "a1b3"))
    XCTAssertFalse(ScreenHostToken.matches("a1b2", "a1b2c"))
    XCTAssertFalse(ScreenHostToken.matches("", ""))
    let t = ScreenHostToken.make()
    XCTAssertEqual(t.count, 64)
    XCTAssertNotEqual(t, ScreenHostToken.make())
  }
}
