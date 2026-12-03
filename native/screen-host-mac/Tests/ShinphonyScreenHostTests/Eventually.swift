import Foundation

/// Runs the run loop until [condition] holds or [timeout] passes; true when it
/// held. Tests wait for what they need instead of sleeping a fixed time, so a
/// loaded machine is slower but not red.
@discardableResult
func eventually(_ timeout: TimeInterval = 10, _ condition: () -> Bool) -> Bool {
  let end = Date().addingTimeInterval(timeout)
  while !condition() {
    if Date() >= end { return false }
    RunLoop.current.run(until: Date().addingTimeInterval(0.01))
  }
  return true
}
