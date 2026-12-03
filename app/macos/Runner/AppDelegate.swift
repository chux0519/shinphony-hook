import Cocoa
import FlutterMacOS

@main
class AppDelegate: FlutterAppDelegate {
  override func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
    return true
  }

  override func applicationSupportsSecureRestorableState(_ app: NSApplication) -> Bool {
    return true
  }

  override func applicationDidFinishLaunching(_ notification: Notification) {
    ScreenHost.controller.start()
    super.applicationDidFinishLaunching(notification)
  }

  override func applicationDidBecomeActive(_ notification: Notification) {
    ScreenHost.controller.refresh()
    super.applicationDidBecomeActive(notification)
  }

  override func applicationWillTerminate(_ notification: Notification) {
    ScreenHost.controller.shutdown()
    super.applicationWillTerminate(notification)
  }
}
