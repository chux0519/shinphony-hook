import FlutterMacOS
import ShinphonyScreenHost

/// The Hook App's screen host (native/screen-host-mac): started at launch,
/// shut down at quit, reached from Dart over
/// `net.potafree.shinphony.hook/screen-host`.
enum ScreenHost {
  static let controller = ScreenHostController(
    stateDirectory: ScreenHostMethods.stateDirectory(arguments: ProcessInfo.processInfo.arguments))
  private static var channel: FlutterMethodChannel?

  static func attach(_ messenger: FlutterBinaryMessenger) {
    let methods = ScreenHostMethods(controller: controller)
    let channel = FlutterMethodChannel(name: "net.potafree.shinphony.hook/screen-host", binaryMessenger: messenger)
    channel.setMethodCallHandler { call, result in
      switch methods.call(call.method, arguments: call.arguments) {
      case let .status(map): result(map)
      case .notImplemented: result(FlutterMethodNotImplemented)
      case .badArguments: result(FlutterError(code: "bad-arguments", message: call.method, details: nil))
      }
    }
    Self.channel = channel
  }
}
