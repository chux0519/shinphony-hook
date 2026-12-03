#if os(macOS)
import CoreGraphics
import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class FailingSource: ScreenFrameSource {
  func start(maxWidth: Int, maxHeight: Int, onFrame: @escaping (CVPixelBuffer, UInt64) -> Void) throws
    -> (width: Int, height: Int) { throw MacScreenCaptureError.notAllowed }
  func stop() {}
}

/// CGEvent sink with posting replaced: tests never send events to the Mac.
final class MacInputSinkTests: XCTestCase {
  var posted: [CGEvent] = []
  var sink: CGEventInputSink!

  override func setUp() {
    posted = []
    sink = CGEventInputSink(display: CGRect(x: 100, y: 0, width: 1440, height: 900), videoSize: (2880, 1800),
                            post: { [unowned self] in posted.append($0) })
  }

  func testMacInputMapsVideoPixelsToDisplayPoints() {
    sink.pointer(x: 2880 / 2, y: 1800 / 2, buttons: 0)
    XCTAssertEqual(posted.last?.type, .mouseMoved)
    XCTAssertEqual(posted.last?.location, CGPoint(x: 100 + 720, y: 450))
  }

  func testMacInputTurnsButtonMaskChangesIntoDownDragUp() {
    sink.pointer(x: 10, y: 10, buttons: 1)
    sink.pointer(x: 20, y: 10, buttons: 1)
    sink.pointer(x: 20, y: 10, buttons: 0)
    sink.pointer(x: 20, y: 10, buttons: 4)
    sink.pointer(x: 20, y: 10, buttons: 0)
    XCTAssertEqual(posted.map(\.type), [.leftMouseDown, .leftMouseDragged, .leftMouseUp, .rightMouseDown,
                                        .rightMouseUp])
  }

  func testMacInputScrollUsesLinesWithContentUpForPositiveDy() {
    sink.scroll(x: 0, y: 0, dx: 0, dy: 2)
    XCTAssertEqual(posted.last?.type, .scrollWheel)
    XCTAssertEqual(posted.last?.getIntegerValueField(.scrollWheelEventDeltaAxis1), -2)
  }

  func testMacInputKeysCarryHeldModifiers() {
    sink.key(keysym: 0xffed, down: true)
    sink.key(keysym: 0x76, down: true)
    sink.key(keysym: 0x76, down: false)
    sink.key(keysym: 0xffed, down: false)
    let v = posted[1]
    XCTAssertEqual(v.type, .keyDown)
    XCTAssertEqual(v.getIntegerValueField(.keyboardEventKeycode), 9)
    XCTAssertTrue(v.flags.contains(.maskCommand))
    XCTAssertFalse(posted[3].flags.contains(.maskCommand))
  }

  func testMacInputSendsOtherCharactersAsUnicode() {
    sink.key(keysym: 0x10020ac, down: true)
    sink.key(keysym: 0x10020ac, down: false)
    var length = 0
    var chars = [UniChar](repeating: 0, count: 4)
    posted.first?.keyboardGetUnicodeString(maxStringLength: 4, actualStringLength: &length, unicodeString: &chars)
    XCTAssertEqual(String(utf16CodeUnits: chars, count: length), "€")
  }

  func testMacHostWithoutScreenRecordingEndsTheSessionWithPermissionMissing() {
    var sent: [ScreenHostMessage] = []
    let reader = ScreenHostReader()
    let host = ScreenHostSession(source: FailingSource(), sink: FakeInputSink(), authorize: { _ in nil },
                                 send: { data in sent += (try? reader.feed(data)) ?? [] })
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    let end = Date().addingTimeInterval(2)
    while sent.count < 2 && Date() < end { RunLoop.current.run(until: Date().addingTimeInterval(0.01)) }
    XCTAssertEqual(sent, [.accepted, .bye(reason: .permissionMissing, detail: "screen capture unavailable")])
    XCTAssertEqual(ScreenHostClientSession.message(for: .permissionMissing), "Screen Recording is not allowed on the Mac")
  }

  func testMacHostAccessibilityIsPostEventAccessWhichPromptsInTheSandbox() {
    var calls: [String] = []
    var postEvent = false
    let saved = MacScreenHostPermissions.system
    defer { MacScreenHostPermissions.system = saved }
    MacScreenHostPermissions.system = .init(
      screenCapturePreflight: { calls.append("capturePreflight"); return true },
      screenCaptureRequest: { calls.append("captureRequest") },
      postEventPreflight: { calls.append("postPreflight"); return postEvent },
      postEventRequest: { calls.append("postRequest") })
    XCTAssertFalse(MacScreenHostPermissions.accessibility)
    postEvent = true
    XCTAssertTrue(MacScreenHostPermissions.accessibility)
    MacScreenHostPermissions.requestAccessibility()
    MacScreenHostPermissions.requestScreenRecording()
    XCTAssertEqual(calls, ["postPreflight", "postPreflight", "postRequest", "captureRequest"])
  }
}
#endif
