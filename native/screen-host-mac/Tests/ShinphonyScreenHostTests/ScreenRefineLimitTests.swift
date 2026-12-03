import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenRefineLimitTests: XCTestCase {
  private final class Wire {
    let lock = NSLock()
    let reader = ScreenHostReader()
    var frames: [(Bool, Date)] = []
    func feed(_ data: Data) {
      lock.lock(); defer { lock.unlock() }
      for case let .videoFrame(_, key, _) in (try? reader.feed(data)) ?? [] { frames.append((key, Date())) }
    }
    var keys: [Bool] { lock.lock(); defer { lock.unlock() }; return frames.map(\.0) }
    var snapshot: [(Bool, Date)] { lock.lock(); defer { lock.unlock() }; return frames }
  }

  private func pump(_ s: Double) { RunLoop.current.run(until: Date().addingTimeInterval(s)) }

  private func start(preset: UInt8? = nil) -> (ScreenHostSession, FakeFrameSource, Wire) {
    let source = FakeFrameSource(width: 320, height: 200)
    let wire = Wire()
    let host = ScreenHostSession(source: source, sink: FakeInputSink(), authorize: { _ in nil },
                                 send: { wire.feed($0) })
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    pump(0.2)
    if let preset {
      host.receive(ScreenHostMessage.settings(preset: preset, maxBitsPerSecond: 0, maxFps: 0, maxWidth: 0,
                                              maxHeight: 0).encoded())
      pump(0.1)
    }
    return (host, source, wire)
  }

  func testScreenHostNeverRefinesInDataSaver() {
    let (host, source, wire) = start(preset: 2)
    source.push(r: 10, g: 20, b: 30)
    pump(0.8)
    XCTAssertEqual(wire.keys, [true], "Data saver: no refine keyframe")
    host.close()
  }

  func testScreenHostSkipsTheRefineAfterASmallChange() {
    let (host, source, wire) = start()
    source.push(r: 10, g: 20, b: 30)
    pump(0.6)
    XCTAssertEqual(wire.keys, [true, true], "first picture + its refine")
    source.push(r: 10, g: 20, b: 30, rows: 50..<53, pr: 250, pg: 250, pb: 250)
    pump(2.6)
    XCTAssertEqual(wire.keys, [true, true, false], "3 of 200 rows (1.5 %) changed: no refine")
    host.close()
  }

  func testScreenHostRefinesAtMostOnceEvery2Seconds() {
    let (host, source, wire) = start()
    source.push(r: 10, g: 20, b: 30)
    pump(0.6)
    source.push(r: 200, g: 20, b: 30)
    pump(0.8)
    let early = wire.snapshot
    XCTAssertEqual(early.map(\.0), [true, true, false], "second change: no refine within 2 s of the first")
    pump(1.5)
    let late = wire.snapshot
    XCTAssertEqual(late.map(\.0), [true, true, false, true], "the second refine follows once 2 s have passed")
    if late.count == 4 {
      XCTAssertGreaterThanOrEqual(late[3].1.timeIntervalSince(late[1].1), 1.95)
    }
    host.close()
  }
}
