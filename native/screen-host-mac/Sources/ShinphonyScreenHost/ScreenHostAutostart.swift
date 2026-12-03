import Foundation

/// Remembers whether the user switched the screen host on in the Hook App,
/// so the app can bring it back at launch without asking for anything.
public struct ScreenHostAutostart {
  public static let key = "shinphony.screenHost.enabled"
  private let defaults: UserDefaults
  private let screenRecordingAllowed: () -> Bool

  public init(defaults: UserDefaults = .standard, screenRecordingAllowed: @escaping () -> Bool) {
    self.defaults = defaults
    self.screenRecordingAllowed = screenRecordingAllowed
  }

  /// A URL handoff may arm the host: switched on by the user and Screen
  /// Recording allowed (no prompt).
  public var allowsHandoff: Bool { defaults.bool(forKey: Self.key) && screenRecordingAllowed() }

  public func remember(on: Bool) {
    defaults.set(on, forKey: Self.key)
  }

  /// Starts the host only if the user left it on and Screen Recording is
  /// already allowed; never requests a permission.
  public func restore(start: () -> Void) {
    if defaults.bool(forKey: Self.key) && screenRecordingAllowed() { start() }
  }
}
