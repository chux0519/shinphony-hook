import Foundation

/// Remembers whether the user switched the screen host on in the Hook App, in
/// `<state>/screen-host/switch.json` (`{"v":1,"enabled":true}`, owner-only,
/// as on Windows), so the app brings it back at launch without asking for
/// anything and two instances on different state dirs keep their own switch.
public struct ScreenHostAutostart {
  /// Where older builds kept the switch for the whole app; moved into the
  /// default state dir (`~/.shinphony-agent`) once.
  public static let legacyKey = "shinphony.screenHost.enabled"

  private let file: URL
  private let legacyDefaults: UserDefaults?
  private let isDefaultStateDirectory: Bool
  private let screenRecordingAllowed: () -> Bool

  public init(stateDirectory: URL, legacyDefaults: UserDefaults? = .standard,
              home: URL = FileManager.default.homeDirectoryForCurrentUser,
              screenRecordingAllowed: @escaping () -> Bool) {
    file = stateDirectory.appendingPathComponent("screen-host/switch.json")
    self.legacyDefaults = legacyDefaults
    isDefaultStateDirectory = stateDirectory.standardizedFileURL.path
      == home.appendingPathComponent(".shinphony-agent").standardizedFileURL.path
    self.screenRecordingAllowed = screenRecordingAllowed
  }

  /// The user's switch; off when the file is missing, not this user's, open
  /// to others, a link, or unreadable.
  public var enabled: Bool {
    migrateLegacy()
    return Self.read(file.path) ?? false
  }

  public func remember(on: Bool) {
    write(on)
  }

  /// Starts the host only if the user left it on and Screen Recording is
  /// already allowed; never requests a permission.
  public func restore(start: () -> Void) {
    if enabled && screenRecordingAllowed() { start() }
  }

  private func migrateLegacy() {
    guard isDefaultStateDirectory, let defaults = legacyDefaults,
          let old = defaults.object(forKey: Self.legacyKey) as? Bool else { return }
    var st = stat()
    if lstat(file.path, &st) != 0 { write(old) }
    defaults.removeObject(forKey: Self.legacyKey)
  }

  private func write(_ on: Bool) {
    let dir = file.deletingLastPathComponent().path
    mkdir(file.deletingLastPathComponent().deletingLastPathComponent().path, 0o700)
    mkdir(dir, 0o700)
    let temp = dir + "/.switch.json.tmp"
    unlink(temp)
    let fd = open(temp, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW, 0o600)
    guard fd >= 0 else { return }
    let data = Data((on ? #"{"v":1,"enabled":true}"# : #"{"v":1,"enabled":false}"#).utf8)
    let written = data.withUnsafeBytes { Darwin.write(fd, $0.baseAddress, $0.count) }
    close(fd)
    if written != data.count || rename(temp, file.path) != 0 { unlink(temp) }
  }

  static func read(_ path: String) -> Bool? {
    let fd = open(path, O_RDONLY | O_NOFOLLOW | O_NONBLOCK)
    guard fd >= 0 else { return nil }
    defer { close(fd) }
    var st = stat()
    guard fstat(fd, &st) == 0, (st.st_mode & S_IFMT) == S_IFREG, st.st_uid == getuid(), st.st_mode & 0o077 == 0
    else { return nil }
    var buffer = [UInt8](repeating: 0, count: 256)
    let count = Darwin.read(fd, &buffer, buffer.count)
    guard count > 0,
          let json = try? JSONSerialization.jsonObject(with: Data(buffer[0..<count])) as? [String: Any],
          (json["v"] as? NSNumber)?.intValue == 1, let on = json["enabled"] as? Bool else { return nil }
    return on
  }
}
