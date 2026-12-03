import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

final class ScreenLatencyTests: XCTestCase {
  func testScreenLatencyMessagesRoundTrip() throws {
    let messages: [ScreenHostMessage] = [
      .network(rttMillis: 12),
      .timing(captureToEncodedMicros: 4000, encodedToSentMicros: 300, rttMillis: 12, lowLatency: true,
              framesSent: 99, pictures: 120),
    ]
    XCTAssertEqual(try ScreenHostReader().feed(messages.reduce(into: Data()) { $0.append($1.encoded()) }), messages)
  }

  func testScreenRateBacklogFollowsTheRoundTrip() {
    let rate = ScreenRateController()
    XCTAssertEqual(rate.budgetBytes, 125_000, "4 Mbit/s x 0.25 s before any RTT is known")
    rate.setRoundTrip(millis: 5)
    XCTAssertEqual(rate.budgetBytes, 25_000, "LAN: floor of 50 ms")
    rate.setRoundTrip(millis: 60)
    XCTAssertEqual(rate.budgetBytes, 60_000, "2 x RTT")
    rate.setRoundTrip(millis: 400)
    XCTAssertEqual(rate.budgetBytes, 125_000, "ceiling of 250 ms")
  }

  func testScreenRateAllows60FpsWhenAsked() {
    let rate = ScreenRateController()
    rate.configure(maxBitsPerSecond: 0, maxFps: 60)
    var admitted = 0
    for i in 0..<120 where rate.admit(atMicros: UInt64(i) * 16_667, inFlightBytes: 0) { admitted += 1 }
    XCTAssertEqual(admitted, 120, accuracy: 2)
  }

  func testScreenHostClientMeasuresTheRoundTripAndReportsIt() {
    let recorder = ClientRecorder()
    let lock = NSLock()
    var written: [ScreenHostMessage] = []
    let reader = ScreenHostReader()
    recorder.output = { data in lock.lock(); written += (try? reader.feed(data)) ?? []; lock.unlock() }
    let client = ScreenHostClientSession(token: "t", helloSent: true)
    client.pingInterval = 0.1
    client.delegate = recorder
    client.start()
    client.input(ScreenHostMessage.welcome(version: 1, width: 320, height: 200, codec: .hevc).encoded())
    var ping: UInt64?
    let end = Date().addingTimeInterval(2)
    while ping == nil && Date() < end {
      RunLoop.current.run(until: Date().addingTimeInterval(0.01))
      lock.lock(); for case let .ping(v) in written { ping = v }; lock.unlock()
    }
    XCTAssertNotNil(ping, "the client pings once connected")
    RunLoop.current.run(until: Date().addingTimeInterval(0.03))
    if let ping { client.input(ScreenHostMessage.pong(ping).encoded()) }
    var rtt: UInt16?
    let end2 = Date().addingTimeInterval(2)
    while rtt == nil && Date() < end2 {
      RunLoop.current.run(until: Date().addingTimeInterval(0.01))
      lock.lock(); for case let .network(v) in written { rtt = v }; lock.unlock()
    }
    XCTAssertNotNil(rtt)
    if let rtt { XCTAssertGreaterThanOrEqual(rtt, 25) }
    client.close()
  }
}

extension ScreenHostLoopbackTests {
  func testScreenHostReportsTimingAndUsesTheClientRoundTrip() {
    connect(pingInterval: 3600)
    waitUntil("connected") { recorder.read { $0.statuses.contains { $0.0 == "connected" } } }
    host.receive(ScreenHostMessage.network(rttMillis: 40).encoded())
    for i in 0..<10 {
      source.push(r: UInt8(i * 20), g: 0, b: 0)
      RunLoop.current.run(until: Date().addingTimeInterval(0.05))
    }
    waitUntil("timing") { recorder.read { $0.timings.contains { $0.2 == 40 && $0.0 > 0 } } }
  }
}

final class ScreenPausedPingTests: XCTestCase {
  func testScreenHostClientDoesNotPingWhilePaused() {
    let recorder = ClientRecorder()
    let lock = NSLock()
    var pings = 0
    let reader = ScreenHostReader()
    recorder.output = { data in
      lock.lock(); for case .ping in (try? reader.feed(data)) ?? [] { pings += 1 }; lock.unlock()
    }
    let client = ScreenHostClientSession(token: "t", helloSent: true)
    client.pingInterval = 0.1
    client.delegate = recorder
    client.start()
    client.input(ScreenHostMessage.welcome(version: 1, width: 320, height: 200, codec: .hevc).encoded())
    RunLoop.current.run(until: Date().addingTimeInterval(0.35))
    client.pause()
    RunLoop.current.run(until: Date().addingTimeInterval(0.15))
    lock.lock(); let atPause = pings; lock.unlock()
    XCTAssertGreaterThan(atPause, 0)
    RunLoop.current.run(until: Date().addingTimeInterval(0.5))
    lock.lock(); let paused = pings; lock.unlock()
    XCTAssertEqual(paused, atPause, "paused: no pings, so the link is silent")
    client.resume()
    RunLoop.current.run(until: Date().addingTimeInterval(0.35))
    lock.lock(); let resumed = pings; lock.unlock()
    XCTAssertGreaterThan(resumed, paused)
    client.close()
  }
}

final class ScreenIdleHeartbeatTests: XCTestCase {
  func testScreenHostSendsAHeartbeatWhileStillAndNothingWhilePaused() {
    let source = FakeFrameSource()
    let lock = NSLock()
    var timings: [(UInt32, Date)] = []
    let reader = ScreenHostReader()
    let host = ScreenHostSession(
      source: source, sink: FakeInputSink(), authorize: { _ in nil },
      send: { data in
        lock.lock()
        for case let .timing(_, _, _, _, frames, _) in (try? reader.feed(data)) ?? [] { timings.append((frames, Date())) }
        lock.unlock()
      })
    host.receive(ScreenHostMessage.hello(version: 1, token: "t", maxWidth: 0, maxHeight: 0).encoded())
    RunLoop.current.run(until: Date().addingTimeInterval(0.3))
    source.push(r: 9, g: 9, b: 9)
    RunLoop.current.run(until: Date().addingTimeInterval(5))
    lock.lock(); let still = timings; lock.unlock()
    XCTAssertGreaterThanOrEqual(still.count, 3, "after the frame, a heartbeat about every 2 s: \(still.map(\.0))")
    XCTAssertEqual(Set(still.dropFirst().map(\.0)).count, 1, "same total while nothing changes")
    host.receive(ScreenHostMessage.pause.encoded())
    RunLoop.current.run(until: Date().addingTimeInterval(0.2))
    lock.lock(); let atPause = timings.count; lock.unlock()
    RunLoop.current.run(until: Date().addingTimeInterval(3))
    lock.lock(); let paused = timings.count; lock.unlock()
    XCTAssertEqual(paused, atPause, "paused: no heartbeat")
    host.close()
  }
}
