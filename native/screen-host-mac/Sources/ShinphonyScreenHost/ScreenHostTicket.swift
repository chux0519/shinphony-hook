import Foundation

/// A client's token handed over by `shinphony-hook screen arm`
/// (docs/screen-protocol.md › Handoff).
public struct ScreenHostTicket: Equatable {
  public let token: String
  public let nonce: String
  public init(token: String, nonce: String) {
    self.token = token
    self.nonce = nonce
  }
}

/// The host's answer, written to `<nonce>.ack` for the CLI.
public enum ScreenHostTicketAck: Equatable {
  public enum Reason: String { case hostOff = "host-off", permissionMissing = "permission-missing", locked }
  case ok
  case refused(Reason)

  var json: Data {
    switch self {
    case .ok: return Data(#"{"v":1,"ok":true}"#.utf8)
    case .refused(let reason): return Data(#"{"v":1,"ok":false,"reason":"\#(reason.rawValue)"}"#.utf8)
    }
  }
}

/// Watches `<state>/screen-host/tickets` for `<nonce>.json` tickets. A ticket
/// is used once: it is read without following links, checked (a regular file
/// of this user that nobody else can read, in a directory nobody else can
/// use), deleted, and only then given to the handler; its answer is written
/// atomically as `<nonce>.ack`. Tickets, acks and temp files older than the
/// token lifetime are swept.
public final class ScreenHostTicketWatcher {
  /// Seconds a ticket or ack lives; the same as an armed token.
  public static let lifetime: TimeInterval = 60
  static let maxTicketBytes = 4096

  public let directory: URL
  private let screenHost: URL
  private let handle: (ScreenHostTicket) -> ScreenHostTicketAck?
  private let queue = DispatchQueue(label: "shinphony.screen-host.tickets")
  private let onQueue = DispatchSpecificKey<Bool>()
  private var source: DispatchSourceFileSystemObject?
  private var timer: DispatchSourceTimer?

  /// `stateDirectory` is the Hook state dir the CLI uses.
  public init(stateDirectory: URL, handle: @escaping (ScreenHostTicket) -> ScreenHostTicketAck?) {
    screenHost = stateDirectory.appendingPathComponent("screen-host", isDirectory: true)
    directory = screenHost.appendingPathComponent("tickets", isDirectory: true)
    self.handle = handle
    queue.setSpecific(key: onQueue, value: true)
  }

  deinit {
    source?.cancel()
    timer?.cancel()
  }

  /// Creates the owner-only directories when missing, handles waiting
  /// tickets, then reacts to every change in the directory.
  public func start() {
    queue.sync {
      guard timer == nil else { return }
      mkdir(screenHost.path, 0o700)
      mkdir(directory.path, 0o700)
      watch()
      let t = DispatchSource.makeTimerSource(queue: queue)
      t.schedule(deadline: .now() + 15, repeating: 15)
      t.setEventHandler { [weak self] in
        guard let self else { return }
        if self.source == nil { self.watch() }
        self.scanOnQueue()
      }
      t.resume()
      timer = t
      scanOnQueue()
    }
  }

  public func stop() {
    queue.sync {
      source?.cancel()
      source = nil
      timer?.cancel()
      timer = nil
    }
  }

  /// Handles waiting tickets now.
  public func scan() {
    if DispatchQueue.getSpecific(key: onQueue) == true { scanOnQueue() } else { queue.sync { scanOnQueue() } }
  }

  private func watch() {
    guard Self.ownerOnlyDirectory(directory.path) else { return }
    let fd = open(directory.path, O_EVTONLY | O_NOFOLLOW)
    guard fd >= 0 else { return }
    let s = DispatchSource.makeFileSystemObjectSource(fileDescriptor: fd, eventMask: [.write, .rename, .delete],
                                                      queue: queue)
    s.setEventHandler { [weak self] in self?.scanOnQueue() }
    s.setCancelHandler { close(fd) }
    s.resume()
    source = s
  }

  private func scanOnQueue() {
    guard Self.ownerOnlyDirectory(directory.path),
          let names = try? FileManager.default.contentsOfDirectory(atPath: directory.path) else { return }
    let now = Date().timeIntervalSince1970
    for name in names.sorted() {
      let path = directory.appendingPathComponent(name).path
      var st = stat()
      guard lstat(path, &st) == 0 else { continue }
      if Self.isOurs(name) && now - TimeInterval(st.st_mtimespec.tv_sec) > Self.lifetime {
        unlink(path)
        continue
      }
      if let nonce = Self.ticketNonce(name) { take(path, nonce: nonce) }
    }
  }

  private func take(_ path: String, nonce: String) {
    let ticket = Self.readTicket(path, nonce: nonce)
    unlink(path)
    guard let ticket, let answer = handle(ticket) else { return }
    writeAck(answer, nonce: nonce)
  }

  private func writeAck(_ answer: ScreenHostTicketAck, nonce: String) {
    let temp = directory.appendingPathComponent(".\(nonce).ack.tmp").path
    unlink(temp)
    let fd = open(temp, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW, 0o600)
    guard fd >= 0 else { return }
    let data = answer.json
    let written = data.withUnsafeBytes { write(fd, $0.baseAddress, $0.count) }
    close(fd)
    if written != data.count || rename(temp, directory.appendingPathComponent("\(nonce).ack").path) != 0 {
      unlink(temp)
    }
  }

  /// The ticket at `path`, or nil when it is a link, not a regular file of
  /// this user, readable by anyone else, too large or malformed.
  static func readTicket(_ path: String, nonce: String) -> ScreenHostTicket? {
    let fd = open(path, O_RDONLY | O_NOFOLLOW | O_NONBLOCK)
    guard fd >= 0 else { return nil }
    defer { close(fd) }
    var st = stat()
    guard fstat(fd, &st) == 0, (st.st_mode & S_IFMT) == S_IFREG, st.st_uid == getuid(), st.st_mode & 0o077 == 0,
          st.st_size <= maxTicketBytes else { return nil }
    var buffer = [UInt8](repeating: 0, count: maxTicketBytes + 1)
    let count = read(fd, &buffer, buffer.count)
    guard count > 0, count <= maxTicketBytes,
          let object = try? JSONSerialization.jsonObject(with: Data(buffer[0..<count])) as? [String: Any],
          Set(object.keys) == ["v", "token", "nonce"],
          let v = object["v"] as? NSNumber, CFGetTypeID(v) == CFNumberGetTypeID(), v.intValue == 1,
          let token = object["token"] as? String, isHex(token, count: 64),
          object["nonce"] as? String == nonce else { return nil }
    return ScreenHostTicket(token: token, nonce: nonce)
  }

  static func ownerOnlyDirectory(_ path: String) -> Bool {
    var st = stat()
    return lstat(path, &st) == 0 && (st.st_mode & S_IFMT) == S_IFDIR && st.st_uid == getuid()
      && st.st_mode & 0o077 == 0
  }

  /// `<16 hex>.json` -> the nonce.
  static func ticketNonce(_ name: String) -> String? {
    guard name.hasSuffix(".json") else { return nil }
    let nonce = String(name.dropLast(5))
    return isHex(nonce, count: 16) ? nonce : nil
  }

  /// Names this handoff writes: tickets, acks and dot-prefixed temp files.
  static func isOurs(_ name: String) -> Bool {
    if name.hasPrefix(".") && name.hasSuffix(".tmp") { return true }
    for suffix in [".json", ".ack"] where name.hasSuffix(suffix) {
      return isHex(String(name.dropLast(suffix.count)), count: 16)
    }
    return false
  }

  static func isHex(_ s: String, count: Int) -> Bool {
    s.utf8.count == count && s.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
  }
}
