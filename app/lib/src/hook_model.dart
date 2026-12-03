import 'package:flutter/foundation.dart';

import 'hook_cli.dart';
import 'models.dart';
import 'screen_host.dart';

/// The app's view of Hook, refreshed from the CLI.
class HookModel extends ChangeNotifier {
  final HookSource? source;
  final ScreenHostControl host;
  final bool macos;

  String? version;
  ScreenStatus screen = const ScreenStatus();
  List<Pairing> pairings = const [];
  String? screenError;
  String? pairingsError;
  bool loaded = false;

  HookModel(this.source, {this.host = const UnavailableScreenHost(), this.macos = false});

  bool get hookInstalled => source != null;

  Future<void> refresh() async {
    final s = source;
    if (s != null) {
      try {
        version = await s.version();
      } catch (_) {
        version = null;
      }
      try {
        screen = await s.screenStatus();
        screenError = null;
      } catch (e) {
        screenError = '$e';
      }
      try {
        pairings = await s.pairings();
        pairingsError = null;
      } catch (e) {
        pairingsError = '$e';
      }
    }
    loaded = true;
    notifyListeners();
  }

  Future<void> setScreenEnabled(bool on) async {
    if (!host.available) return;
    await host.setEnabled(on);
    await refresh();
  }
}
