import CoreVideo
import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

/// Solid-colour BGRA frames instead of ScreenCaptureKit.
final class FakeFrameSource: ScreenFrameSource {
  let display: (Int, Int)
  private(set) var width: Int, height: Int
  private(set) var started = false
  private(set) var starts = 0
  private var onFrame: ((CVPixelBuffer, UInt64) -> Void)?

  init(width: Int = 320, height: Int = 240) {
    display = (width, height); self.width = width; self.height = height
  }

  func start(maxWidth: Int, maxHeight: Int, onFrame: @escaping (CVPixelBuffer, UInt64) -> Void) throws
    -> (width: Int, height: Int) {
    started = true
    starts += 1
    self.onFrame = onFrame
    (width, height) = ScreenCaptureGeometry.size(points: display, max: (maxWidth, maxHeight))
    return (width, height)
  }

  func stop() { onFrame = nil; started = false }

  /// Like a Retina display: twice the pixels of the full picture.
  var nativeWidth: Int { display.0 * 2 }
  private(set) var regions: [(CGRect?, Int, Int)] = []
  func updateRegion(_ unit: CGRect?, width: Int, height: Int) throws {
    regions.append((unit, width, height))
    self.width = width
    self.height = height
  }

  /// A picture of colour (r, g, b) with [rows] painted (pr, pg, pb).
  func push(r: UInt8, g: UInt8, b: UInt8, rows: Range<Int>, pr: UInt8, pg: UInt8, pb: UInt8) {
    var buffer: CVPixelBuffer?
    let attrs = [kCVPixelBufferIOSurfacePropertiesKey: [:]] as CFDictionary
    CVPixelBufferCreate(nil, width, height, kCVPixelFormatType_32BGRA, attrs, &buffer)
    guard let buffer else { return }
    CVPixelBufferLockBaseAddress(buffer, [])
    let base = CVPixelBufferGetBaseAddress(buffer)!.assumingMemoryBound(to: UInt8.self)
    let stride = CVPixelBufferGetBytesPerRow(buffer)
    for y in 0..<height {
      let (cr, cg, cb) = rows.contains(y) ? (pr, pg, pb) : (r, g, b)
      for x in 0..<width {
        let p = base + y * stride + x * 4
        p[0] = cb; p[1] = cg; p[2] = cr; p[3] = 255
      }
    }
    CVPixelBufferUnlockBaseAddress(buffer, [])
    onFrame?(buffer, UInt64(DispatchTime.now().uptimeNanoseconds / 1000))
  }

  func push(r: UInt8, g: UInt8, b: UInt8) {
    var buffer: CVPixelBuffer?
    let attrs = [kCVPixelBufferIOSurfacePropertiesKey: [:]] as CFDictionary
    CVPixelBufferCreate(nil, width, height, kCVPixelFormatType_32BGRA, attrs, &buffer)
    guard let buffer else { return }
    CVPixelBufferLockBaseAddress(buffer, [])
    let base = CVPixelBufferGetBaseAddress(buffer)!.assumingMemoryBound(to: UInt8.self)
    let stride = CVPixelBufferGetBytesPerRow(buffer)
    for y in 0..<height {
      for x in 0..<width {
        let p = base + y * stride + x * 4
        p[0] = b; p[1] = g; p[2] = r; p[3] = 255
      }
    }
    CVPixelBufferUnlockBaseAddress(buffer, [])
    onFrame?(buffer, UInt64(DispatchTime.now().uptimeNanoseconds / 1000))
  }
}

final class FakeInputSink: ScreenInputSink {
  let lock = NSLock()
  var events: [String] = []
  func record(_ e: String) { lock.lock(); events.append(e); lock.unlock() }
  func pointer(x: Int, y: Int, buttons: Int) { record("pointer \(x) \(y) \(buttons)") }
  func scroll(x: Int, y: Int, dx: Int, dy: Int) { record("scroll \(x) \(y) \(dx) \(dy)") }
  func key(keysym: UInt32, down: Bool) { record("key \(String(keysym, radix: 16)) \(down)") }
  func clipboard(_ text: String) { record("clipboard \(text)") }
  func text(_ text: String) { record("text \(text)") }
  var snapshot: [String] { lock.lock(); defer { lock.unlock() }; return events }
}

final class ClientRecorder: ScreenHostClientDelegate {
  let lock = NSLock()
  var statuses: [(String, String?)] = []
  var sizes: [(Int, Int)] = []
  var frames = 0
  var probes: [UInt32] = []
  var clipboards: [String] = []
  var stages: [String] = []
  var stats: [ScreenHostStats] = []
  var cursors: [(Int, Int, Bool)] = []
  var timings: [(Int, Int, Int, Bool)] = []
  var regions: [(Int, Int, Int, Int)] = []
  var carets: [(Int, Int, Int, Int, Int)] = []
  var cursorImages: [(Data, Int, Int, Int, Int)] = []
  var output: (Data) -> Void = { _ in }
  func screenHostClient(_ c: ScreenHostClientSession, output data: Data) { output(data) }
  func screenHostClient(_ c: ScreenHostClientSession, status: String, message: String?) {
    lock.lock(); statuses.append((status, message)); lock.unlock()
  }
  func screenHostClient(_ c: ScreenHostClientSession, resizedTo width: Int, height: Int) {
    lock.lock(); sizes.append((width, height)); lock.unlock()
  }
  func screenHostClient(_ c: ScreenHostClientSession, frameAtMicros: Int64) { lock.lock(); frames += 1; lock.unlock() }
  func screenHostClient(_ c: ScreenHostClientSession, probe argb: UInt32, atMicros: Int64) {
    lock.lock(); probes.append(argb); lock.unlock()
  }
  func screenHostClient(_ c: ScreenHostClientSession, clipboard text: String) {
    lock.lock(); clipboards.append(text); lock.unlock()
  }
  func screenHostClient(_ c: ScreenHostClientSession, stage: String) {
    lock.lock(); stages.append(stage); lock.unlock()
  }
  func screenHostClient(_ c: ScreenHostClientSession, stats: ScreenHostStats) {
    lock.lock(); self.stats.append(stats); lock.unlock()
  }
  func screenHostClient(_ c: ScreenHostClientSession, cursorX x: Int, y: Int, visible: Bool) {
    lock.lock(); cursors.append((x, y, visible)); lock.unlock()
  }
  func screenHostClient(_ c: ScreenHostClientSession, cursorImage png: Data, hotX: Int, hotY: Int,
                        width: Int, height: Int) {
    lock.lock(); cursorImages.append((png, hotX, hotY, width, height)); lock.unlock()
  }
  func screenHostClient(_ c: ScreenHostClientSession, timing: ScreenHostTiming) {
    lock.lock()
    timings.append((timing.captureToEncodedMicros, timing.encodedToSentMicros, timing.rttMillis, timing.lowLatency))
    lock.unlock()
  }
  func screenHostClient(_ c: ScreenHostClientSession, regionX x: Int, y: Int, width: Int, height: Int) {
    lock.lock(); regions.append((x, y, width, height)); lock.unlock()
  }
  func screenHostClient(_ c: ScreenHostClientSession, caretX x: Int, y: Int, width: Int, height: Int,
                        source: Int) {
    lock.lock(); carets.append((x, y, width, height, source)); lock.unlock()
  }
  func read<T>(_ body: (ClientRecorder) -> T) -> T { lock.lock(); defer { lock.unlock() }; return body(self) }
}

final class ScreenHostLoopbackTests: XCTestCase {
  var source: FakeFrameSource!
  var sink: FakeInputSink!
  var host: ScreenHostSession!
  var client: ScreenHostClientSession!
  var recorder: ClientRecorder!

  func waitUntil(_ what: String, timeout: TimeInterval = 10, _ condition: () -> Bool) {
    let end = Date().addingTimeInterval(timeout)
    while !condition() {
      if Date() > end { XCTFail("timed out: \(what)"); return }
      RunLoop.current.run(until: Date().addingTimeInterval(0.01))
    }
  }

  func connect(token: String = "tok", pingInterval: TimeInterval = 1) {
    source = FakeFrameSource()
    sink = FakeInputSink()
    recorder = ClientRecorder()
    client = ScreenHostClientSession(token: token)
    client.pingInterval = pingInterval
    host = ScreenHostSession(source: source, sink: sink, authorize: { $0 == "tok" ? nil : .auth },
                             send: { [unowned self] data in client.input(data) })
    client.delegate = recorder
    recorder.output = { [unowned self] data in host.receive(data) }
    client.start()
  }

  override func tearDown() {
    client?.close()
    host?.close()
  }

  static func near(_ argb: UInt32, _ r: Int, _ g: Int, _ b: Int) -> Bool {
    abs(Int(argb >> 16 & 0xff) - r) < 40 && abs(Int(argb >> 8 & 0xff) - g) < 40 && abs(Int(argb & 0xff) - b) < 40
  }

  func testScreenHostStreamsDecodedFramesAndProbeFollowsTheColour() {
    connect()
    waitUntil("connected") { recorder.read { $0.statuses.contains { $0.0 == "connected" } } }
    XCTAssertEqual(recorder.read { $0.sizes.first?.0 }, 320)
    XCTAssertEqual(recorder.read { $0.sizes.first?.1 }, 240)
    client.setProbe(x: 160, y: 120)
    source.push(r: 255, g: 0, b: 255)
    waitUntil("magenta") { recorder.read { $0.probes.contains { Self.near($0, 255, 0, 255) } } }
    source.push(r: 0, g: 255, b: 0)
    waitUntil("green") { recorder.read { $0.probes.contains { Self.near($0, 0, 255, 0) } } }
    XCTAssertGreaterThanOrEqual(recorder.read { $0.frames }, 2)
    XCTAssertNotNil(client.copyPixelBuffer())
    XCTAssertNotNil(client.snapshotPNG())
  }

  func testScreenHostClientReportsConnectStages() {
    connect()
    waitUntil("connected") { recorder.read { $0.statuses.contains { $0.0 == "connected" } } }
    source.push(r: 10, g: 20, b: 30)
    waitUntil("frame") { recorder.read { $0.frames > 0 } }
    XCTAssertEqual(recorder.read { $0.stages }, ["welcome", "firstFrame"])
  }

  func testScreenHostForwardsInputAndClipboardBothWays() {
    connect()
    waitUntil("connected") { recorder.read { $0.statuses.contains { $0.0 == "connected" } } }
    client.pointer(x: 10, y: 20, buttons: 1)
    client.scroll(x: 10, y: 20, dx: 0, dy: -2)
    client.key(0x61, down: true)
    client.sendClipboard("from phone")
    waitUntil("input") { sink.snapshot.count == 4 }
    XCTAssertEqual(sink.snapshot, ["pointer 10 20 1", "scroll 10 20 0 -2", "key 61 true", "clipboard from phone"])
    host.sendClipboard("from mac")
    waitUntil("host clipboard") { recorder.read { $0.clipboards == ["from mac"] } }
  }

  func testScreenHostRefusesAWrongTokenWithoutCapturing() {
    connect(token: "nope")
    waitUntil("refused") { recorder.read { $0.statuses.contains { $0.0 == "disconnected" } } }
    XCTAssertEqual(recorder.read { $0.statuses.last?.1 }, "Sign-in failed")
    XCTAssertFalse(source.started)
    client.key(0x61, down: true)
    RunLoop.current.run(until: Date().addingTimeInterval(0.2))
    XCTAssertTrue(sink.snapshot.isEmpty)
  }

  func testScreenHostIgnoresInputBeforeHello() {
    source = FakeFrameSource(); sink = FakeInputSink()
    var sent: [ScreenHostMessage] = []
    let reader = ScreenHostReader()
    host = ScreenHostSession(source: source, sink: sink, authorize: { _ in nil },
                             send: { data in sent += (try? reader.feed(data)) ?? [] })
    host.receive(ScreenHostMessage.key(keysym: 0x61, down: true).encoded())
    RunLoop.current.run(until: Date().addingTimeInterval(0.2))
    XCTAssertTrue(sink.snapshot.isEmpty)
    XCTAssertEqual(sent.first, .bye(reason: .protocolError, detail: "hello expected"))
  }
}
