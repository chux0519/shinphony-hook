import 'package:flutter/foundation.dart';

import 'hook_cli.dart';
import 'login_item.dart';
import 'models.dart';
import 'screen_host.dart';

/// The app's view of Hook, refreshed from the CLI.
class HookModel extends ChangeNotifier {
  final HookSource? source;
  final ScreenHostControl host;
  final bool macos;
  final LoginItem? login;
  LoginItemState loginState = LoginItemState.unsupported;
  String? loginError;

  String? version;
  ScreenStatus screen = const ScreenStatus();
  List<Pairing> pairings = const [];
  String? screenError;
  /// The installed Hook predates these commands: the view asks for an update.
  bool screenUnsupported = false;
  bool pairingsUnsupported = false;
  String? hostError;
  String? pairingsError;
  String? retireError;
  bool loaded = false;

  HookModel(this.source, {this.host = const UnavailableScreenHost(), this.login, this.macos = false});

  bool get hookInstalled => source != null;

  Future<void> refresh() async {
    if (host.available) {
      try {
        await host.refresh(); // the user may have just granted something
      } catch (_) {
        // the CLI status below still tells what is known
      }
    }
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
        screenUnsupported = false;
      } on CliUnsupported {
        screenError = null;
        screenUnsupported = true;
      } catch (e) {
        screenError = '$e';
      }
      try {
        pairings = await s.pairings();
        pairingsError = null;
        pairingsUnsupported = false;
      } on CliUnsupported {
        pairingsError = null;
        pairingsUnsupported = true;
      } catch (e) {
        pairingsError = '$e';
      }
    }
    final l = login;
    if (l != null) {
      try {
        loginState = await l.status();
      } catch (_) {
        loginState = LoginItemState.unsupported;
      }
    }
    loaded = true;
    notifyListeners();
  }

  /// The user's Allow button: ask the host for a grant, then re-read.
  Future<void> requestGrant({required bool screen}) async {
    if (!host.available) return;
    try {
      await (screen ? host.requestScreenRecording() : host.requestAccessibility());
      hostError = null;
    } catch (e) {
      hostError = '$e';
    }
    await refresh();
  }

  /// Retires a pairing; the caller has asked the user first.
  Future<void> retirePairing(String profile) async {
    final s = source;
    if (s == null) return;
    try {
      await s.retirePairing(profile);
      retireError = null;
    } catch (e) {
      retireError = 'Could not retire $profile: $e';
      notifyListeners();
      return;
    }
    await refresh();
  }

  Future<void> setOpenAtLogin(bool on) async {
    final l = login;
    if (l == null) return;
    try {
      await l.setEnabled(on);
      loginError = null;
      loginState = await l.status();
    } catch (e) {
      loginError = '$e';
    }
    notifyListeners();
  }

  Future<void> setScreenEnabled(bool on) async {
    if (!host.available) return;
    try {
      await host.setEnabled(on);
      hostError = null;
    } catch (e) {
      hostError = '$e';
      notifyListeners();
      return;
    }
    await refresh();
  }
}
