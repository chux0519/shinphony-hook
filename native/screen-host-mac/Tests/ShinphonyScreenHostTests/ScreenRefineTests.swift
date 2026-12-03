import CoreVideo
import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenRefineTests: XCTestCase {
  private final class Wire {
    let lock = NSLock()
    let reader = ScreenHostReader()
    var frames: [Bool] = []
    func feed(_ data: Data) {
      lock.lock(); defer { lock.unlock() }
      for case let .videoFrame(_, key, _) in (try? reader.feed(data)) ?? [] { frames.append(key) }
    }
    var snapshot: [Bool] { lock.lock(); defer { lock.unlock() }; return frames }
  }

  private func pump(_ seconds: Double) { RunLoop.current.run(until: Date().addingTimeInterval(seconds)) }

  private func start() -> (ScreenHostSession, FakeFrameSource, Wire) {
    let source = FakeFrameSource()
    let wire = Wire()
    let host = ScreenHostSession(source: source, sink: FakeInputSink(), authorize: { _ in nil },
                                 send: { wire.feed($0) })
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    pump(0.2)
    return (host, source, wire)
  }

  func testScreenHostSendsOneRefineKeyframeOnceThePictureIsStill() {
    let (host, source, wire) = start()
    source.push(r: 10, g: 20, b: 30)
    pump(0.1)
    source.push(r: 40, g: 50, b: 60)
    pump(0.15)
    let moving = wire.snapshot
    XCTAssertEqual(moving, [true, false], "first keyframe, then a delta while it moves")
    pump(0.6)
    XCTAssertEqual(wire.snapshot, [true, false, true], "one refine keyframe after 300 ms still")
    pump(1.0)
    XCTAssertEqual(wire.snapshot.count, 3, "a still screen costs nothing more")
    host.close()
  }

  func testScreenHostSendsNoRefineWhileThePictureKeepsChanging() {
    let (host, source, wire) = start()
    for i in 0..<12 {
      source.push(r: UInt8(i * 20), g: 0, b: UInt8(255 - i * 20))
      pump(0.1)
    }
    XCTAssertEqual(wire.snapshot.filter { $0 }.count, 1, "only the first frame is a keyframe")
    pump(0.6)
    XCTAssertEqual(wire.snapshot.filter { $0 }.count, 2, "the refine follows once it stops")
    host.close()
  }

  func testScreenRefineKeyframeSpendsMoreBitsOnTheSamePicture() throws {
    let w = 640, h = 400
    var buffer: CVPixelBuffer?
    CVPixelBufferCreate(nil, w, h, kCVPixelFormatType_32BGRA,
                        [kCVPixelBufferIOSurfacePropertiesKey: [:]] as CFDictionary, &buffer)
    let picture = try XCTUnwrap(buffer)
    CVPixelBufferLockBaseAddress(picture, [])
    let base = CVPixelBufferGetBaseAddress(picture)!.assumingMemoryBound(to: UInt8.self)
    let stride = CVPixelBufferGetBytesPerRow(picture)
    var seed: UInt32 = 7
    for y in 0..<h {
      for x in 0..<w {
        seed = seed &* 1_664_525 &+ 1_013_904_223
        let ink: UInt8 = (y % 12 < 9 && (seed >> 24) % 3 == 0) ? 20 : 235
        let p = base + y * stride + x * 4
        p[0] = ink; p[1] = ink; p[2] = ink; p[3] = 255
      }
    }
    CVPixelBufferUnlockBaseAddress(picture, [])
    let lock = NSLock()
    var sizes: [Int] = []
    let encoder = try ScreenVideoEncoder(width: w, height: h) { out in
      lock.lock(); if out.keyframe { sizes.append(out.data.count) }; lock.unlock()
    }
    encoder.setBitrate(1_000_000)
    func keyframes() -> Int { lock.lock(); defer { lock.unlock() }; return sizes.count }
    encoder.encode(picture, captureMicros: 1)
    eventually { keyframes() >= 1 }
    encoder.requestKeyframe()
    encoder.encode(picture, captureMicros: 1_200_000)
    eventually { keyframes() >= 2 }
    encoder.encode(picture, captureMicros: 2_400_000, refine: true)
    eventually { keyframes() >= 3 }
    encoder.close()
    lock.lock(); let got = sizes; lock.unlock()
    XCTAssertEqual(got.count, 3)
    if #available(macOS 14.0, *), got.count == 3 {
      XCTAssertGreaterThan(got[2], got[1], "refine keyframe \(got)")
    }
    print("refine sizes \(got)")
  }
}

final class ScreenIdenticalFrameTests: XCTestCase {
  /// ScreenCaptureKit reports a frame when anything on the display changed,
  /// even outside a zoom region: identical pictures must cost nothing.
  func testScreenHostSkipsIdenticalPicturesAndRefinesOnlyOnce() {
    let source = FakeFrameSource()
    let lock = NSLock()
    var frames: [Bool] = []
    let reader = ScreenHostReader()
    let host = ScreenHostSession(source: source, sink: FakeInputSink(), authorize: { _ in nil },
                                 send: { data in
                                   lock.lock()
                                   for case let .videoFrame(_, key, _) in (try? reader.feed(data)) ?? [] { frames.append(key) }
                                   lock.unlock()
                                 })
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    RunLoop.current.run(until: Date().addingTimeInterval(0.2))
    for _ in 0..<4 {
      source.push(r: 30, g: 60, b: 90)
      RunLoop.current.run(until: Date().addingTimeInterval(0.6))
    }
    lock.lock(); let got = frames; lock.unlock()
    XCTAssertEqual(got, [true, true], "the first picture and one refine; the same picture again costs nothing")
    host.close()
  }
}
