import 'package:flutter/services.dart';

/// `quit` on this channel ends the app through the platform (macOS:
/// NSApp.terminate), so the runner's shutdown runs: the screen host stops and
/// clears its status instead of leaving a dead pid behind.
const appChannelName = 'net.potafree.shinphony.hook/app';

class AppQuit {
  static const _channel = MethodChannel(appChannelName);
  final bool macos;
  final Future<void> Function() removeTray;
  final Future<void> Function() closeWindow;
  final void Function() hardExit;

  /// How long a normal close may take before the process is ended anyway.
  final Duration fallbackAfter;

  const AppQuit({
    required this.macos,
    required this.removeTray,
    required this.closeWindow,
    required this.hardExit,
    this.fallbackAfter = const Duration(seconds: 3),
  });

  Future<void> quit() async {
    await removeTray();
    if (macos) {
      try {
        await _channel.invokeMethod<void>('quit');
        return; // the app terminates
      } on MissingPluginException {
        // an older runner: close as elsewhere
      } on PlatformException {
        // same
      }
    }
    // Windows and Linux: closing the last window ends the runner's message
    // loop, so the process exits normally.
    await closeWindow();
    await Future<void>.delayed(fallbackAfter);
    hardExit();
  }
}
