#if os(macOS)
import Network
import XCTest
@testable import ShinphonyScreenHost
@testable import ShinphonyScreenClient

/// Opt-in idle smoke against the screen host running in this account's
/// Hook App (SHINPHONY_SH_REAL_SECONDS set). Hands a fresh token over as a
/// ticket in the state dir named by SHINPHONY_SH_STATE_DIR (what
/// `shinphony-hook screen arm` does for the phone), then tries the host's port range with Hello. Never
/// prints the token; sends no input.
final class RealScreenHostTests: XCTestCase {
  private final class Attempt {
    let recorder = ClientRecorder()
    let client: ScreenHostClientSession
    let connection: NWConnection
    let sniff = ScreenHostReader()
    let lock = NSLock()
    var bytesIn = 0, codec: ScreenHostCodec?, keyframes = 0, frames = 0, accepted = false
    /// Capture (host clock) to arrival here, µs; same clock on localhost.
    var arrivals: [Int] = []
    var timings: [(Int, Int, Int, Int)] = []

    init(port: Int, token: String, maxW: Int, maxH: Int) {
      client = ScreenHostClientSession(token: token, maxWidth: maxW, maxHeight: maxH)
      connection = NWConnection(host: "127.0.0.1", port: NWEndpoint.Port(rawValue: UInt16(port))!, using: .tcp)
      client.delegate = recorder
      recorder.output = { [connection] data in connection.send(content: data, completion: .contentProcessed { _ in }) }
      connection.stateUpdateHandler = { [weak self] state in
        switch state {
        case .failed, .waiting: self?.client.inputClosed()
        default: break
        }
      }
      connection.start(queue: DispatchQueue(label: "real-host"))
      receive()
      client.start()
    }

    func receive() {
      connection.receive(minimumIncompleteLength: 1, maximumLength: 1 << 20) { [weak self] data, _, done, error in
        guard let self else { return }
        if let data, !data.isEmpty {
          lock.lock()
          bytesIn += data.count
          for m in (try? sniff.feed(data)) ?? [] {
            switch m {
            case .accepted: accepted = true
            case let .welcome(_, _, _, k): codec = k
            case let .videoFrame(captured, key, _):
              frames += 1; if key { keyframes += 1 }
              let now = DispatchTime.now().uptimeNanoseconds / 1000
              if now > captured { arrivals.append(Int(now - captured)) }
            case let .timing(encode, queued, rtt, _, _, _):
              timings.append((Int(encode), Int(queued), Int(rtt), 0))
            default: break
            }
          }
          lock.unlock()
          client.input(data)
        }
        if done || error != nil { client.inputClosed(); return }
        receive()
      }
    }

    var connected: Bool { recorder.read { $0.statuses.contains { $0.0 == "connected" } } }
    var wasAccepted: Bool { lock.lock(); defer { lock.unlock() }; return accepted }
    var ended: Bool { recorder.read { $0.statuses.contains { $0.0 == "disconnected" } } }

    func close() { client.close(); connection.cancel() }
  }

  /// Where the time goes: host capture→encoded and encoded→sent (Timing
  /// averages), capture→arrival here (median, p95), and the rest = SSH/TCP.
  private func breakdown(_ a: Attempt) -> String {
    let arrivals = a.arrivals.sorted()
    let encode = a.timings.isEmpty ? 0 : a.timings.map(\.0).reduce(0, +) / a.timings.count
    let queued = a.timings.isEmpty ? 0 : a.timings.map(\.1).reduce(0, +) / a.timings.count
    guard !arrivals.isEmpty else { return "no frames" }
    let median = arrivals[arrivals.count / 2], p95 = arrivals[min(arrivals.count - 1, arrivals.count * 95 / 100)]
    func ms(_ us: Int) -> String { String(format: "%.1f", Double(us) / 1000) }
    return "capture→encoded \(ms(encode)) ms, encoded→sent \(ms(queued)) ms, capture→arrived median \(ms(median)) " +
      "p95 \(ms(p95)) ms, transport (median − encode − queue) \(ms(max(0, median - encode - queued))) ms, " +
      "\(arrivals.count) frames"
  }

  /// Writes the ticket the way `shinphony-hook screen arm` does and waits for
  /// the host's ack.
  private func handOver(token: String, nonce: String) throws {
    guard let state = ProcessInfo.processInfo.environment["SHINPHONY_SH_STATE_DIR"] else {
      throw XCTSkip("SHINPHONY_SH_STATE_DIR not set")
    }
    let tickets = URL(fileURLWithPath: state).appendingPathComponent("screen-host/tickets")
    let temp = tickets.appendingPathComponent(".\(nonce).tmp")
    let body = #"{"v":1,"token":"\#(token)","nonce":"\#(nonce)"}"#
    XCTAssertTrue(FileManager.default.createFile(atPath: temp.path, contents: Data(body.utf8),
                                                 attributes: [.posixPermissions: 0o600]))
    try FileManager.default.moveItem(at: temp, to: tickets.appendingPathComponent("\(nonce).json"))
    let ack = tickets.appendingPathComponent("\(nonce).ack")
    let deadline = Date().addingTimeInterval(5)
    while !FileManager.default.fileExists(atPath: ack.path) && Date() < deadline {
      RunLoop.current.run(until: Date().addingTimeInterval(0.05))
    }
    let answer = try String(contentsOf: ack, encoding: .utf8)
    try? FileManager.default.removeItem(at: ack)
    XCTAssertEqual(answer, #"{"v":1,"ok":true}"#, "host ack")
  }

  /// Opt-in end to end through the Hook CLI (SHINPHONY_SH_E2E_CLI = a CLI
  /// binary, SHINPHONY_SH_STATE_DIR = the running Hook App's state dir,
  /// SHINPHONY_SH_REAL_SECONDS): `screen arm --json` with the token on stdin,
  /// connect at 1080p, measure, then move the pointer a little and back.
  /// SHINPHONY_SH_E2E_MAX_FPS / _MAX_BPS send Settings first (the protocol
  /// default is 30 fps).
  func testScreenHostRealCLIEndToEnd() throws {
    let env = ProcessInfo.processInfo.environment
    guard let cli = env["SHINPHONY_SH_E2E_CLI"], let state = env["SHINPHONY_SH_STATE_DIR"],
          let seconds = env["SHINPHONY_SH_REAL_SECONDS"].flatMap(Double.init) else {
      throw XCTSkip("CLI end to end not requested")
    }
    func run(_ args: [String], stdin: String?) throws -> String {
      let p = Process()
      p.executableURL = URL(fileURLWithPath: cli)
      p.arguments = ["--state-dir", state] + args
      let input = Pipe(), output = Pipe()
      p.standardInput = input
      p.standardOutput = output
      try p.run()
      if let stdin { input.fileHandleForWriting.write(Data(stdin.utf8)) }
      try input.fileHandleForWriting.close()
      p.waitUntilExit()
      return String(decoding: output.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        .trimmingCharacters(in: .whitespacesAndNewlines)
    }
    func pump(_ s: Double) { RunLoop.current.run(until: Date().addingTimeInterval(s)) }

    let token = ScreenHostToken.make()
    let nonce = String(ScreenHostToken.make().prefix(16))
    let armStart = Date()
    let armed = try run(["screen", "arm", "--json"], stdin: #"{"v":1,"token":"\#(token)","nonce":"\#(nonce)"}"#)
    let armMs = Date().timeIntervalSince(armStart) * 1000
    XCTAssertEqual(armed, #"{"ok":true}"#)
    let status = try run(["screen", "status", "--json"], stdin: nil)
    let ports = ((try? JSONSerialization.jsonObject(with: Data(status.utf8))) as? [String: Any])?["ports"] as? [Int]
    let port = try XCTUnwrap(ports?.first, status)

    let connectStart = Date()
    let a = Attempt(port: port, token: token, maxW: 1920, maxH: 1080)
    var firstFrameMs: Double?
    while firstFrameMs == nil && !a.ended && Date().timeIntervalSince(connectStart) < 15 {
      if a.recorder.read({ $0.frames > 0 }) { firstFrameMs = Date().timeIntervalSince(connectStart) * 1000 }
      pump(0.002)
    }
    XCTAssertNotNil(firstFrameMs, "no frame: \(a.recorder.read { $0.statuses })")
    let maxFps = env["SHINPHONY_SH_E2E_MAX_FPS"].flatMap(Int.init) ?? 0
    let maxBps = env["SHINPHONY_SH_E2E_MAX_BPS"].flatMap(Int.init) ?? 0
    if maxFps > 0 || maxBps > 0 {
      a.client.sendSettings(preset: 0, maxBitsPerSecond: maxBps, maxFps: maxFps, maxWidth: 1920, maxHeight: 1080)
      pump(1.0)
    }

    let framesBefore = a.recorder.read { $0.frames }
    a.lock.lock(); let bytesBefore = a.bytesIn; let wireBefore = a.frames; a.arrivals = []; a.timings = []
    a.lock.unlock()
    let measureStart = Date()
    pump(seconds)
    let elapsed = Date().timeIntervalSince(measureStart)
    let decoded = a.recorder.read { $0.frames } - framesBefore
    a.lock.lock(); let bytes = a.bytesIn - bytesBefore; let wire = a.frames - wireBefore; a.lock.unlock()

    let before = CGEvent(source: nil)?.location ?? .zero
    let cursor = a.recorder.read { $0.cursors.last }
    let size = a.recorder.read { $0.sizes.last } ?? (0, 0)
    var moved = false, back = false
    if let cursor, size.0 > 0 {
      let x = min(cursor.0 + 40, size.0 - 1)
      a.client.pointer(x: x, y: cursor.1, buttons: 0)
      pump(0.5)
      let during = CGEvent(source: nil)?.location ?? .zero
      moved = abs(during.x - before.x) >= 10
      a.client.pointer(x: cursor.0, y: cursor.1, buttons: 0)
      pump(0.5)
      let after = CGEvent(source: nil)?.location ?? .zero
      back = abs(after.x - before.x) < 3 && abs(after.y - before.y) < 3
    }
    a.close()
    let stats = a.recorder.read { $0.stats.last }
    let summary = String(
      format: "e2e: settings fps \(maxFps) bps \(maxBps), arm->ack %.0f ms (CLI process incl.), " +
        "connect->first frame %.0f ms, %dx%d %@, " +
        "%.1f fps decoded (%d on the wire) over %.1f s, %.2f Mbit/s, host target %@ kbit/s, " +
        "pointer moved %@ and back %@; %@",
      armMs, firstFrameMs ?? -1, size.0, size.1, a.codec.map { "\($0)" } ?? "?",
      Double(decoded) / elapsed, wire, elapsed, Double(bytes) * 8 / elapsed / 1_000_000,
      stats.map { "\($0.targetBitsPerSecond / 1000)" } ?? "?", moved ? "yes" : "no", back ? "yes" : "no",
      breakdown(a))
    print(summary)
    XCTAssertTrue(moved && back, summary)
  }

  func testScreenHostRealIdleSmoke() throws {
    let env = ProcessInfo.processInfo.environment
    guard let secondsText = env["SHINPHONY_SH_REAL_SECONDS"], let seconds = Double(secondsText) else {
      throw XCTSkip("real screen host smoke not requested")
    }
    let maxW = Int(env["SHINPHONY_SH_REAL_MAX_W"] ?? "0") ?? 0
    let maxH = Int(env["SHINPHONY_SH_REAL_MAX_H"] ?? "0") ?? 0
    let token = ScreenHostToken.make()
    let nonce = String(ScreenHostToken.make().prefix(16))
    let started = Date()
    try handOver(token: token, nonce: nonce)

    func pump(_ s: Double) { RunLoop.current.run(until: Date().addingTimeInterval(s)) }
    var found: (port: Int, attempt: Attempt)?
    var tried: [String] = []
    let ports = env["SHINPHONY_SH_REAL_VIA_PORT"].flatMap(Int.init).map { [$0] }
      ?? Array(Int(ScreenHostServer.defaultPorts.lowerBound)...Int(ScreenHostServer.defaultPorts.upperBound))
    scan: while Date().timeIntervalSince(started) < 15 {
      for port in ports {
        let a = Attempt(port: port, token: token, maxW: maxW, maxH: maxH)
        var end = Date().addingTimeInterval(1.5)
        var extended = false
        while Date() < end && !a.connected && !a.ended {
          if a.wasAccepted && !extended { end = Date().addingTimeInterval(10); extended = true }
          pump(0.01)
        }
        if a.wasAccepted { tried.append("\(port):accepted") }
        if a.connected { found = (port, a); break scan }
        tried.append("\(port):\(a.recorder.read { $0.statuses.last?.1 ?? "no answer" })")
        a.close()
      }
      pump(0.5)
    }
    let attempt = try XCTUnwrap(found?.attempt, "no host answered; tried \(tried.suffix(10))")
    let handoffMs = Int(Date().timeIntervalSince(started) * 1000)
    let preset = env["SHINPHONY_SH_REAL_PRESET"] ?? ""
    switch preset {
    case "auto": attempt.client.sendSettings(preset: 0, maxBitsPerSecond: 6_000_000, maxFps: 60, maxWidth: maxW, maxHeight: maxH)
    case "best": attempt.client.sendSettings(preset: 1, maxBitsPerSecond: 12_000_000, maxFps: 60, maxWidth: maxW, maxHeight: maxH)
    case "saver": attempt.client.sendSettings(preset: 2, maxBitsPerSecond: 1_000_000, maxFps: 15, maxWidth: 1280, maxHeight: 1280)
    default: break
    }
    if !preset.isEmpty { pump(0.5); attempt.lock.lock(); attempt.arrivals = []; attempt.timings = []; attempt.lock.unlock() }
    var firstFrameMs: Int?
    let measureStart = Date()
    let end = measureStart.addingTimeInterval(seconds)
    while Date() < end && !attempt.ended {
      if firstFrameMs == nil, attempt.recorder.read({ $0.frames > 0 }) {
        firstFrameMs = Int(Date().timeIntervalSince(started) * 1000)
      }
      pump(0.005)
    }
    let elapsed = Date().timeIntervalSince(measureStart)
    attempt.lock.lock(); let idleBytes = attempt.bytesIn; attempt.lock.unlock()
    func bytes() -> Int { attempt.lock.lock(); defer { attempt.lock.unlock() }; return attempt.bytesIn }
    func keys() -> Int { attempt.lock.lock(); defer { attempt.lock.unlock() }; return attempt.keyframes }
    attempt.client.pause()
    pump(1.0)
    let pausedFrom = bytes()
    pump(2.0)
    let pausedBytes = bytes() - pausedFrom
    let keysBefore = keys()
    let resumeStart = Date()
    attempt.client.resume()
    while keys() == keysBefore && Date().timeIntervalSince(resumeStart) < 10 { pump(0.005) }
    let resumeMs = keys() > keysBefore ? Int(Date().timeIntervalSince(resumeStart) * 1000) : nil
    attempt.close()
    attempt.lock.lock()
    let stats = attempt.recorder.read { $0.stats.last }
    let summary = """
      real-host: port \(found!.port), connected \(handoffMs) ms after the ticket, \
      first frame \(firstFrameMs.map { "\($0) ms" } ?? "none"), \
      decoded \(attempt.recorder.read { $0.frames }) frames in \(String(format: "%.1f", elapsed)) s \
      (\(String(format: "%.1f", Double(attempt.recorder.read { $0.frames }) / elapsed)) fps), \
      video frames on the wire \(attempt.frames), keyframes \(attempt.keyframes), \
      \(String(format: "%.1f", Double(idleBytes) * 8 / elapsed / 1000)) kbit/s, \
      codec \(attempt.codec.map { "\($0)" } ?? "?"), \
      size \(attempt.recorder.read { $0.sizes.first.map { "\($0.0)x\($0.1)" } ?? "?" }), \
      host target \(stats.map { "\($0.targetBitsPerSecond / 1000) kbit/s" } ?? "?"), \
      refines \(stats.map { "\($0.refines)" } ?? "?"), \
      stages \(attempt.recorder.read { $0.stages }), skipped \(tried.count) port tries, \
      paused: \(pausedBytes) bytes in the 2 s after 1 s, resume to keyframe \(resumeMs.map { "\($0) ms" } ?? "none")
      real-host-breakdown: preset \(preset.isEmpty ? "-" : preset), \(breakdown(attempt)), \
      size after settings \(attempt.recorder.read { $0.sizes.last.map { "\($0.0)x\($0.1)" } ?? "?" }), \
      low-latency \(attempt.recorder.read { $0.timings.last.map { $0.3 ? "on" : "off" } ?? "?" }), \
      cursor messages \(attempt.recorder.read { $0.cursors.count }), cursor shapes \(attempt.recorder.read { $0.cursorImages.count })
      """
    attempt.lock.unlock()
    print(summary)
    XCTAssertNotNil(firstFrameMs, summary)
  }

  /// Opt-in (SHINPHONY_SH_REAL_REGION set): connect like the smoke, ask for
  /// the middle half of the picture (a 2x zoom on the centre), and measure
  /// the region's size, time to its first frame and to the refine keyframe,
  /// and kbit/s over the next 10 s.
  func testScreenHostRealZoomRegion() throws {
    let env = ProcessInfo.processInfo.environment
    guard env["SHINPHONY_SH_REAL_REGION"] != nil else { throw XCTSkip("real region check not requested") }
    let token = ScreenHostToken.make()
    let nonce = String(ScreenHostToken.make().prefix(16))
    try handOver(token: token, nonce: nonce)
    func pump(_ s: Double) { RunLoop.current.run(until: Date().addingTimeInterval(s)) }
    var attempt: Attempt?
    let started = Date()
    scan: while Date().timeIntervalSince(started) < 15 {
      for port in Int(ScreenHostServer.defaultPorts.lowerBound)...Int(ScreenHostServer.defaultPorts.upperBound) {
        let a = Attempt(port: port, token: token, maxW: 0, maxH: 0)
        var end = Date().addingTimeInterval(1.5)
        var extended = false
        while Date() < end && !a.connected && !a.ended {
          if a.wasAccepted && !extended { end = Date().addingTimeInterval(10); extended = true }
          pump(0.01)
        }
        if a.connected { attempt = a; break scan }
        a.close()
      }
      pump(0.5)
    }
    let a = try XCTUnwrap(attempt, "no host answered")
    let full = try XCTUnwrap(a.recorder.read { $0.sizes.first })
    let end0 = Date().addingTimeInterval(5)
    while a.recorder.read({ $0.frames == 0 }) && Date() < end0 { pump(0.01) }
    pump(1.5)
    let refinesBefore = a.recorder.read { $0.stats.last?.refines ?? 0 }
    let custom = (env["SHINPHONY_SH_REAL_REGION"] ?? "").split(separator: ",").compactMap { Int($0) }
    let (x, y, w, h) = custom.count == 4 ? (custom[0], custom[1], custom[2], custom[3])
      : (full.0 / 4 & ~1, full.1 / 4 & ~1, full.0 / 2 & ~1, full.1 / 2 & ~1)
    func keys() -> Int { a.lock.lock(); defer { a.lock.unlock() }; return a.keyframes }
    let keysAtAsk = keys()
    let asked = Date()
    a.client.requestRegion(x: x, y: y, width: w, height: h)
    while a.recorder.read({ $0.regions.isEmpty }) && Date().timeIntervalSince(asked) < 5 { pump(0.005) }
    let regionMs = Int(Date().timeIntervalSince(asked) * 1000)
    let regionSize = a.client.copyPixelBuffer().map { "\(CVPixelBufferGetWidth($0))x\(CVPixelBufferGetHeight($0))" }
    while keys() < keysAtAsk + 2 && Date().timeIntervalSince(asked) < 5 { pump(0.002) }
    let sharpMs = keys() >= keysAtAsk + 2 ? Int(Date().timeIntervalSince(asked) * 1000) : nil
    pump(1.2)
    let refined = a.recorder.read { ($0.stats.last?.refines ?? 0) > refinesBefore }
    a.lock.lock(); let b0 = a.bytesIn, f0 = a.frames; a.lock.unlock()
    pump(10)
    a.lock.lock(); let b1 = a.bytesIn, f1 = a.frames; a.lock.unlock()
    a.client.requestRegion(x: 0, y: 0, width: 0, height: 0)
    pump(1)
    let summary = """
      real-region: full \(full.0)x\(full.1), asked \(x),\(y) \(w)x\(h), region frame \(regionSize ?? "?") after \
      \(a.recorder.read { $0.regions.isEmpty } ? "none" : "\(regionMs) ms"), sharp (refine) after \
      \(sharpMs.map { "\($0) ms" } ?? "none") (host refines up: \(refined)), \(String(format: "%.1f", Double(b1 - b0) * 8 / 10 / 1000)) kbit/s \
      over the next 10 s (\(f1 - f0) frames), back to whole: \(a.recorder.read { $0.regions.last.map { $0.2 == 0 } ?? false })
      """
    a.close()
    print(summary)
    XCTAssertFalse(a.recorder.read { $0.regions.isEmpty }, summary)
  }

  /// Opt-in (SHINPHONY_SH_REAL_CARET set): watch the caret for a few seconds
  /// without any input and report whether Accessibility carets arrive (a
  /// sandboxed app may not be allowed to read them). Only the rectangle is
  /// read, never text.
  func testScreenHostRealCaretWatch() throws {
    let env = ProcessInfo.processInfo.environment
    guard env["SHINPHONY_SH_REAL_CARET"] != nil else { throw XCTSkip("real caret check not requested") }
    let token = ScreenHostToken.make()
    let nonce = String(ScreenHostToken.make().prefix(16))
    try handOver(token: token, nonce: nonce)
    func pump(_ s: Double) { RunLoop.current.run(until: Date().addingTimeInterval(s)) }
    var attempt: Attempt?
    let started = Date()
    scan: while Date().timeIntervalSince(started) < 15 {
      for port in Int(ScreenHostServer.defaultPorts.lowerBound)...Int(ScreenHostServer.defaultPorts.upperBound) {
        let a = Attempt(port: port, token: token, maxW: 0, maxH: 0)
        var end = Date().addingTimeInterval(1.5)
        var extended = false
        while Date() < end && !a.connected && !a.ended {
          if a.wasAccepted && !extended { end = Date().addingTimeInterval(10); extended = true }
          pump(0.01)
        }
        if a.connected { attempt = a; break scan }
        a.close()
      }
      pump(0.5)
    }
    let a = try XCTUnwrap(attempt, "no host answered")
    a.client.setCaretWatch(true)
    pump(Double(env["SHINPHONY_SH_REAL_CARET"] ?? "") ?? 5)
    a.client.setCaretWatch(false)
    let carets = a.recorder.read { $0.carets }
    a.close()
    let accessibility = carets.filter { $0.4 == 1 }
    print("real-caret: \(carets.count) caret messages, \(accessibility.count) from Accessibility" +
          (accessibility.last.map { ", last \($0.2)x\($0.3) at \($0.0),\($0.1)" } ?? ""))
  }

  /// Opt-in (SHINPHONY_SH_REAL_TEXT = the bench text window's directory, see
  /// Bench/bench_text.swift): types one Text message into the
  /// bench's own window and compares what arrived. Refuses unless the console
  /// has been idle for 20 s and the bench window is key and active.
  func testScreenHostRealTypesUnicode() throws {
    let env = ProcessInfo.processInfo.environment
    guard let dirPath = env["SHINPHONY_SH_REAL_TEXT"] else { throw XCTSkip("real text check not requested") }
    let dir = URL(fileURLWithPath: dirPath)
    let fm = FileManager.default
    let anyInput = CGEventType(rawValue: ~0)!
    let idle = CGEventSource.secondsSinceLastEventType(.combinedSessionState, eventType: anyInput)
    guard idle >= 20 else { throw XCTSkip("console not idle (\(Int(idle)) s); nothing typed") }
    func ready() -> Bool {
      fm.fileExists(atPath: dir.appendingPathComponent("ready").path)
        && !fm.fileExists(atPath: dir.appendingPathComponent("lost").path)
    }
    func pump(_ s: Double) { RunLoop.current.run(until: Date().addingTimeInterval(s)) }
    let waitReady = Date()
    while !ready() && Date().timeIntervalSince(waitReady) < 10 { pump(0.1) }
    guard ready() else { throw XCTSkip("bench text window is not key; nothing typed") }
    let token = ScreenHostToken.make()
    let nonce = String(ScreenHostToken.make().prefix(16))
    try handOver(token: token, nonce: nonce)
    var attempt: Attempt?
    let started = Date()
    scan: while Date().timeIntervalSince(started) < 15 {
      for port in Int(ScreenHostServer.defaultPorts.lowerBound)...Int(ScreenHostServer.defaultPorts.upperBound) {
        let a = Attempt(port: port, token: token, maxW: 0, maxH: 0)
        var end = Date().addingTimeInterval(1.5)
        var extended = false
        while Date() < end && !a.connected && !a.ended {
          if a.wasAccepted && !extended { end = Date().addingTimeInterval(10); extended = true }
          pump(0.01)
        }
        if a.connected { attempt = a; break scan }
        a.close()
      }
      pump(0.5)
    }
    let a = try XCTUnwrap(attempt, "no host answered")
    defer { a.close() }
    let idleNow = CGEventSource.secondsSinceLastEventType(.combinedSessionState, eventType: anyInput)
    guard ready(), idleNow >= 5 else { throw XCTSkip("focus or console changed; nothing typed") }
    let sample = "你好, Mac — ñ é ü 👋🏽 日本語\nline 2: \u{1F468}\u{200D}\u{1F469}\u{200D}\u{1F467} done"
    a.client.sendText(sample)
    let typedURL = dir.appendingPathComponent("typed.txt")
    var typed = ""
    let sent = Date()
    while Date().timeIntervalSince(sent) < 5 {
      pump(0.1)
      typed = (try? String(contentsOf: typedURL, encoding: .utf8)) ?? ""
      if typed == sample { break }
    }
    let lost = fm.fileExists(atPath: dir.appendingPathComponent("lost").path)
    print("real-text: \(typed == sample ? "match" : "MISMATCH") after \(Int(Date().timeIntervalSince(sent) * 1000)) ms, " +
          "\(typed.count) of \(sample.count) characters, focus \(lost ? "LOST" : "kept")")
    XCTAssertFalse(lost)
    XCTAssertEqual(typed, sample)
  }
}
#endif
