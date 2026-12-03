import Cocoa
import FlutterMacOS
import ServiceManagement

class MainFlutterWindow: NSWindow {
  override func awakeFromNib() {
    let flutterViewController = FlutterViewController()
    let windowFrame = self.frame
    self.contentViewController = flutterViewController
    self.setFrame(windowFrame, display: true)
    // Shinphony Dark is the only theme: the title bar follows it.
    self.appearance = NSAppearance(named: .darkAqua)
    self.titlebarAppearsTransparent = true
    self.backgroundColor = NSColor(red: 0x10 / 255.0, green: 0x12 / 255.0, blue: 0x11 / 255.0, alpha: 1)

    RegisterGeneratedPlugins(registry: flutterViewController)
    LoginItemChannel.register(messenger: flutterViewController.engine.binaryMessenger)
    ScreenHost.attach(flutterViewController.engine.binaryMessenger)
    AppChannel.register(messenger: flutterViewController.engine.binaryMessenger)

    super.awakeFromNib()
  }
}

/// net.potafree.shinphony.hook/login-item: status() -> "enabled" |
/// "notRegistered" | "requiresApproval" | "notFound" | "unsupported";
/// setEnabled(bool) registers or unregisters the app (SMAppService, macOS 13+).
enum LoginItemChannel {
  static func register(messenger: FlutterBinaryMessenger) {
    let channel = FlutterMethodChannel(name: "net.potafree.shinphony.hook/login-item", binaryMessenger: messenger)
    channel.setMethodCallHandler { call, result in
      guard #available(macOS 13.0, *) else {
        result(call.method == "status" ? "unsupported" : FlutterError(code: "unsupported", message: "Needs macOS 13 or later", details: nil))
        return
      }
      let service = SMAppService.mainApp
      switch call.method {
      case "status":
        switch service.status {
        case .enabled: result("enabled")
        case .requiresApproval: result("requiresApproval")
        case .notFound: result("notFound")
        default: result("notRegistered")
        }
      case "setEnabled":
        guard let on = call.arguments as? Bool else {
          result(FlutterError(code: "bad-argument", message: "setEnabled takes a bool", details: nil))
          return
        }
        do {
          if on { try service.register() } else { try service.unregister() }
          result(nil)
        } catch {
          result(FlutterError(code: "failed", message: error.localizedDescription, details: nil))
        }
      default:
        result(FlutterMethodNotImplemented)
      }
    }
  }
}

/// net.potafree.shinphony.hook/app: quit() ends the app through
/// NSApp.terminate, so applicationWillTerminate shuts the screen host down.
enum AppChannel {
  private static var channel: FlutterMethodChannel?

  static func register(messenger: FlutterBinaryMessenger) {
    let channel = FlutterMethodChannel(name: "net.potafree.shinphony.hook/app", binaryMessenger: messenger)
    channel.setMethodCallHandler { call, result in
      switch call.method {
      case "quit":
        result(nil)
        DispatchQueue.main.async { NSApp.terminate(nil) }
      default:
        result(FlutterMethodNotImplemented)
      }
    }
    Self.channel = channel
  }
}
