#if os(macOS)
import Foundation

public final class ScreenHostMethods {
  public enum Result: Equatable { case ok, notImplemented, badArguments }
  public init(controller: ScreenHostController, requestScreenRecording: @escaping () -> Void = {},
              requestAccessibility: @escaping () -> Void = {}) {}
  public func call(_ method: String, arguments: Any?) -> Result { .notImplemented }
  public static func stateDirectory(environment: [String: String], home: URL) -> URL { home }
}
#endif
