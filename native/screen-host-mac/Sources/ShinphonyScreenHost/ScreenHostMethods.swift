#if os(macOS)
import Foundation

/// The Hook App's method channel (`net.potafree.shinphony.hook/screen-host`)
/// without Flutter: the runner forwards each call here and maps the result.
public final class ScreenHostMethods {
  public enum Result: Equatable {
    case notImplemented, badArguments
    /// The host's status after the call (the status.json schema).
    case status([String: Any])
    public static func == (a: Result, b: Result) -> Bool {
      switch (a, b) {
      case (.notImplemented, .notImplemented), (.badArguments, .badArguments): return true
      case let (.status(x), .status(y)): return NSDictionary(dictionary: x) == NSDictionary(dictionary: y)
      default: return false
      }
    }
  }

  private let controller: ScreenHostController
  private let requestScreenRecording: () -> Void
  private let requestAccessibility: () -> Void

  public init(controller: ScreenHostController,
              requestScreenRecording: @escaping () -> Void = MacScreenHostPermissions.requestScreenRecording,
              requestAccessibility: @escaping () -> Void = MacScreenHostPermissions.requestAccessibility) {
    self.controller = controller
    self.requestScreenRecording = requestScreenRecording
    self.requestAccessibility = requestAccessibility
  }

  /// `setEnabled` (a bool), `refresh`, and the two permission requests,
  /// each answered with the host's status,
  /// which run only on their own call (the user's button in the app).
  public func call(_ method: String, arguments: Any?) -> Result {
    switch method {
    case "setEnabled":
      guard let on = arguments as? NSNumber, CFGetTypeID(on) == CFBooleanGetTypeID() else { return .badArguments }
      controller.setEnabled(on.boolValue)
    case "refresh":
      break
    case "requestScreenRecording":
      requestScreenRecording()
    case "requestAccessibility":
      requestAccessibility()
    default:
      return .notImplemented
    }
    return .status(controller.refresh())
  }

  /// The Hook state dir: an absolute `SHINPHONY_HOOK_STATE_DIR`, else the
  /// CLI's default `--state-dir` (`~/.shinphony-agent`).
  /// The Hook state dir: an absolute `--state-dir` in the launch arguments
  /// (the CLI starts the app with its own), else the environment and the
  /// default below.
  public static func stateDirectory(arguments: [String],
                                    environment: [String: String] = ProcessInfo.processInfo.environment,
                                    home: URL = FileManager.default.homeDirectoryForCurrentUser) -> URL {
    var given: String?
    var options = arguments.dropFirst().makeIterator()
    while let arg = options.next() {
      if arg == "--state-dir" {
        given = options.next()
      } else if arg.hasPrefix("--state-dir=") {
        given = String(arg.dropFirst("--state-dir=".count))
      }
    }
    if let given, given.hasPrefix("/") { return URL(fileURLWithPath: given, isDirectory: true) }
    return stateDirectory(environment: environment, home: home)
  }

  public static func stateDirectory(environment: [String: String] = ProcessInfo.processInfo.environment,
                                    home: URL = FileManager.default.homeDirectoryForCurrentUser) -> URL {
    if let dir = environment["SHINPHONY_HOOK_STATE_DIR"], dir.hasPrefix("/") {
      return URL(fileURLWithPath: dir, isDirectory: true)
    }
    return home.appendingPathComponent(".shinphony-agent", isDirectory: true)
  }
}
#endif
