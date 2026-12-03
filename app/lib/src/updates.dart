import 'dart:async';

import 'package:flutter/foundation.dart';

import 'hook_cli.dart';

enum UpdatePhase { idle, checking, available, upToDate, updating, verifying, done, failed, appRestarting }

/// Hook's own updates, through the CLI: `update --json` (switch, installed),
/// `update --check --json`, `update --now --json`, `update --auto on|off`.
/// An older Hook without `update` can still update now through
/// `check-update --min-sequence` (only with automatic updates on).
///
/// Success is reported only when the running service says it runs the new
/// release (`status`: releaseSequence), never on a download alone.
class Updates extends ChangeNotifier {
  HookCli cli;
  final Duration poll;
  final Duration verifyFor;

  Updates(this.cli,
      {this.poll = const Duration(seconds: 2),
      this.verifyFor = const Duration(seconds: 90),
      this.onUpdated,
      Future<void> Function(List<String> args)? detach})
      // ignore: prefer_initializing_formals
      : _detach = detach;

  final Future<void> Function(List<String> args)? _detach;
  Future<void> detach(List<String> args) => (_detach ?? cli.startDetached)(args);

  // The Hook App itself (`app status|check|update`), from the same release.
  bool appSupported = false;
  bool appInstalled = false;

  /// The app's own version (`<short>+<build>`); its release sequence only when
  /// Hook installed it (an app installed by hand is unknown).
  String? appVersion;
  String? appAvailableVersion;
  bool appUpdateAvailable = false;

  /// The recorded outcome of an app update that ran while this app restarted.
  String? appLastMessage;

  /// Called once the service runs the new release.
  final void Function()? onUpdated;

  static const _updateTimeout = Duration(minutes: 6);
  static const _forceSequence = '9999999999';

  bool loaded = false;
  bool supported = false;
  bool configured = false;
  bool automatic = false;
  int installed = 0;
  int? available;
  String? runningExecutable;
  UpdatePhase phase = UpdatePhase.idle;
  String? message;

  bool get busy => phase == UpdatePhase.checking || phase == UpdatePhase.updating || phase == UpdatePhase.verifying;

  /// Update now is offered by the `update` command, or on an older release
  /// build through check-update.
  bool get canUpdateNow => supported ? configured : installed > 0;

  void _set(UpdatePhase p, [String? m]) {
    phase = p;
    message = m;
    notifyListeners();
  }

  Future<void> load() async {
    try {
      final j = await cli.runJson(['update', '--json']);
      supported = true;
      configured = j['configured'] == true;
      automatic = j['automatic'] == true;
      installed = j['installed'] is int ? j['installed'] as int : 0;
    } on CliUnsupported {
      supported = false;
      try {
        installed = (await cli.buildInfo()).sequence;
      } catch (_) {
        installed = 0;
      }
    } catch (e) {
      message = '$e';
    }
    await _loadApp();
    loaded = true;
    notifyListeners();
  }

  Future<void> _loadApp() async {
    try {
      final j = await cli.runJson(['app', 'status', '--json']);
      appSupported = true;
      appInstalled = j['installed'] == true;
      appVersion = j['version'] is String && (j['version'] as String).isNotEmpty ? j['version'] as String : null;
      final last = j['last'];
      appLastMessage = null;
      if (last is Map && last['at'] is int &&
          DateTime.now().difference(DateTime.fromMillisecondsSinceEpoch((last['at'] as int) * 1000)) <
              const Duration(minutes: 15)) {
        final v = last['version'] is String && (last['version'] as String).isNotEmpty
            ? last['version'] as String
            : 'hook-v${last['sequence']}';
        appLastMessage = switch (last['result']) {
          'updated' || 'installed' => 'App updated to $v.',
          'rolled_back' => 'The app update to $v did not start; the previous app is back.',
          _ => 'App update failed: ${last['code']}.',
        };
      }
    } catch (_) {
      appSupported = false;
    }
  }

  /// The app's own update, when there is one: started detached because the
  /// update quits this app and starts the new one.
  Future<bool> _startAppUpdate() async {
    if (!appSupported || !appInstalled) return false;
    try {
      final j = await cli.runJson(['app', 'check', '--json']);
      appAvailableVersion = j['availableVersion'] is String ? j['availableVersion'] as String : null;
      appUpdateAvailable = j['updateAvailable'] == true;
      if (!appUpdateAvailable) return false;
      await detach(['app', 'update', '--json']);
      _set(UpdatePhase.appRestarting);
      return true;
    } catch (_) {
      return false; // no app release yet: Hook only
    }
  }

  Future<void> check() async {
    if (!supported || busy) return;
    _set(UpdatePhase.checking);
    try {
      final j = await cli.runJson(['update', '--check', '--json']);
      available = j['available'] is int ? j['available'] as int : null;
      var any = j['updateAvailable'] == true;
      if (appSupported && appInstalled) {
        try {
          final a = await cli.runJson(['app', 'check', '--json']);
          appAvailableVersion = a['availableVersion'] is String ? a['availableVersion'] as String : null;
          appUpdateAvailable = a['updateAvailable'] == true;
          any = any || appUpdateAvailable;
        } catch (_) {
          appUpdateAvailable = false; // no app release yet
        }
      }
      _set(any ? UpdatePhase.available : UpdatePhase.upToDate);
    } catch (e) {
      _set(UpdatePhase.failed, 'Could not check: $e');
    }
  }

  Future<void> setAutomatic(bool on) async {
    if (!supported) return;
    try {
      final j = await cli.runJson(['update', '--auto', on ? 'on' : 'off', '--json']);
      automatic = j['automatic'] == true;
      message = null;
    } catch (e) {
      message = 'Could not change automatic updates: $e';
    }
    notifyListeners();
  }

  Future<void> updateNow() async {
    if (busy || !canUpdateNow) return;
    _set(UpdatePhase.updating);
    int target;
    try {
      if (supported) {
        final j = await cli.runJson(['update', '--now', '--json'], timeout: _updateTimeout);
        target = j['available'] is int ? j['available'] as int : 0;
        if (j['updated'] != true) {
          available = target;
          if (!await _startAppUpdate()) _set(UpdatePhase.upToDate);
          return;
        }
      } else {
        final j = await cli.runJson(['check-update', '--min-sequence', _forceSequence], timeout: _updateTimeout);
        target = j['sequence'] is int ? j['sequence'] as int : 0;
        if (j['state'] != 'healthy') {
          _set(UpdatePhase.failed, 'Update did not finish (${j['state']}).');
          return;
        }
        if (target <= installed) {
          _set(UpdatePhase.upToDate);
          return;
        }
      }
    } on CliFailure catch (e) {
      _set(
          UpdatePhase.failed,
          e.message.contains('automatic_updates_disabled')
              ? 'This Hook updates only with automatic updates on. Turn them on, or update Hook from the Shinphony app.'
              : 'Update failed: ${e.message}');
      return;
    }
    available = target;
    await _verify(target);
  }

  /// Waits for the service to run [target].
  Future<void> _verify(int target) async {
    _set(UpdatePhase.verifying);
    final until = DateTime.now().add(verifyFor);
    int? running;
    do {
      try {
        final j = await cli.runJson(['status']);
        running = j['releaseSequence'] is int ? j['releaseSequence'] as int : null;
        if (running == target) {
          installed = target;
          runningExecutable = j['executable'] is String ? j['executable'] as String : null;
          _set(UpdatePhase.done);
          onUpdated?.call();
          // Hook first, then the app (it may need this Hook).
          await _startAppUpdate();
          return;
        }
      } catch (_) {
        // the service is restarting
      }
      await Future<void>.delayed(poll);
    } while (DateTime.now().isBefore(until));
    _set(
        UpdatePhase.failed,
        'hook-v$target was installed, but the service still runs '
        '${running == null ? 'an unknown release' : 'hook-v$running'}.');
  }
}
