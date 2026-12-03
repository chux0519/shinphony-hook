import Foundation

public struct ScreenHostTicket: Equatable {
  public let token: String
  public let nonce: String
  public init(token: String, nonce: String) {
    self.token = token
    self.nonce = nonce
  }
}

public enum ScreenHostTicketAck: Equatable {
  public enum Reason: String { case hostOff = "host-off", permissionMissing = "permission-missing", locked }
  case ok
  case refused(Reason)
}

public final class ScreenHostTicketWatcher {
  public init(stateDirectory: URL, handle: @escaping (ScreenHostTicket) -> ScreenHostTicketAck?) {}
  public func start() {}
  public func stop() {}
  public func scan() {}
}
