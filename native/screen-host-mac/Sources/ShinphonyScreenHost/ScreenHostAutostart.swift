import Foundation

/// Remembers whether the user switched the screen host on in the Hook App,
/// so the app can bring it back at launch without asking for anything.
public struct ScreenHostAutostart {
  public static let key = "shinphony.screenHost.enabled"
  public static let legacyKey = key
  public init(stateDirectory: URL, legacyDefaults: UserDefaults?, home: URL,
              screenRecordingAllowed: @escaping () -> Bool) {
    self.init(defaults: legacyDefaults ?? .standard, screenRecordingAllowed: screenRecordingAllowed)
  }
  private let defaults: UserDefaults
  private let screenRecordingAllowed: () -> Bool

  public init(defaults: UserDefaults = .standard, screenRecordingAllowed: @escaping () -> Bool) {
    self.defaults = defaults
    self.screenRecordingAllowed = screenRecordingAllowed
  }

  /// The user's switch.
  public var enabled: Bool { defaults.bool(forKey: Self.key) }

  public func remember(on: Bool) {
    defaults.set(on, forKey: Self.key)
  }

  /// Starts the host only if the user left it on and Screen Recording is
  /// already allowed; never requests a permission.
  public func restore(start: () -> Void) {
    if defaults.bool(forKey: Self.key) && screenRecordingAllowed() { start() }
  }
}
