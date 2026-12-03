import Foundation

public protocol ScreenHostServing: AnyObject {
  var listeningPort: Int { get }
  var onStateChange: ((String) -> Void)? { get set }
  func start()
  func stop()
  func arm(token: String, nonce: String) -> Bool
}

public struct ScreenHostEnvironment {
  public var screenRecording: () -> Bool
  public var accessibility: () -> Bool
  public var locked: () -> Bool
  public var makeServer: () -> ScreenHostServing
  public init(screenRecording: @escaping () -> Bool, accessibility: @escaping () -> Bool,
              locked: @escaping () -> Bool, makeServer: @escaping () -> ScreenHostServing) {
    self.screenRecording = screenRecording
    self.accessibility = accessibility
    self.locked = locked
    self.makeServer = makeServer
  }
}

public enum ScreenHostStatusFile {
  public static func processStartMillis(pid: pid_t) -> Int64? { nil }
}

public final class ScreenHostController {
  public init(stateDirectory: URL, defaults: UserDefaults = .standard, environment: ScreenHostEnvironment) {}
  public func start() {}
  public func shutdown() {}
  public func refresh() {}
  public func setEnabled(_ on: Bool) {}
  public func handle(_ ticket: ScreenHostTicket) -> ScreenHostTicketAck? { nil }
}
