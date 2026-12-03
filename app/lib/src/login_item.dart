import 'dart:io';

import 'package:flutter/services.dart';

/// Opt-in start at login. Windows and Linux start the app with
/// [backgroundFlag] so no window opens; macOS registers the app itself
/// (SMAppService) through the runner.
const backgroundFlag = '--background';
const loginItemChannelName = 'net.potafree.shinphony.hook/login-item';
const _appName = 'Shinphony Hook';

bool launchedInBackground(List<String> args) => args.contains(backgroundFlag);

enum LoginItemState { on, off, needsApproval, unsupported }

class LoginItemFailure implements Exception {
  final String message;
  const LoginItemFailure(this.message);
  @override
  String toString() => message;
}

abstract interface class LoginItem {
  Future<LoginItemState> status();
  Future<void> setEnabled(bool on);
}

LoginItem platformLoginItem() {
  final exe = Platform.resolvedExecutable;
  if (Platform.isMacOS) return const MacLoginItem();
  if (Platform.isWindows) return WindowsLoginItem(executable: exe);
  final config = Platform.environment['XDG_CONFIG_HOME'];
  final home = Platform.environment['HOME'];
  return LinuxLoginItem(
      configHome: (config != null && config.startsWith('/')) ? config : '${home ?? ''}/.config', executable: exe);
}

/// macOS 13+: SMAppService.mainApp through the runner.
class MacLoginItem implements LoginItem {
  static const _channel = MethodChannel(loginItemChannelName);
  const MacLoginItem();

  @override
  Future<LoginItemState> status() async {
    try {
      return switch (await _channel.invokeMethod<String>('status')) {
        'enabled' => LoginItemState.on,
        'requiresApproval' => LoginItemState.needsApproval,
        'unsupported' => LoginItemState.unsupported,
        _ => LoginItemState.off,
      };
    } on MissingPluginException {
      return LoginItemState.unsupported;
    } on PlatformException {
      return LoginItemState.unsupported;
    }
  }

  @override
  Future<void> setEnabled(bool on) async {
    try {
      await _channel.invokeMethod<void>('setEnabled', on);
    } on PlatformException catch (e) {
      throw LoginItemFailure(e.message ?? e.code);
    } on MissingPluginException {
      throw const LoginItemFailure('Not available in this build');
    }
  }
}

typedef RegRunner = Future<ProcessResult> Function(String exe, List<String> args);

/// Windows: a value under HKCU\...\Run, written with reg.exe.
class WindowsLoginItem implements LoginItem {
  static const _key = r'HKCU\Software\Microsoft\Windows\CurrentVersion\Run';
  final String executable;
  final RegRunner _run;
  WindowsLoginItem({required this.executable, RegRunner? runner}) : _run = runner ?? Process.run;

  @override
  Future<LoginItemState> status() async {
    final r = await _run('reg.exe', ['query', _key, '/v', _appName]);
    return r.exitCode == 0 && '${r.stdout}'.contains(_appName) ? LoginItemState.on : LoginItemState.off;
  }

  @override
  Future<void> setEnabled(bool on) async {
    final args = on
        ? ['add', _key, '/v', _appName, '/t', 'REG_SZ', '/d', '"$executable" $backgroundFlag', '/f']
        : ['delete', _key, '/v', _appName, '/f'];
    final r = await _run('reg.exe', args);
    if (r.exitCode != 0 && on) throw LoginItemFailure('${r.stderr}'.trim());
    // Deleting a value that is not there fails too; off is off.
  }
}

/// Linux: an XDG autostart desktop entry.
class LinuxLoginItem implements LoginItem {
  final String configHome;
  final String executable;
  LinuxLoginItem({required this.configHome, required this.executable});

  File get _entry => File('$configHome/autostart/net.potafree.shinphony.hook.desktop');

  /// Desktop Entry Exec quoting: quote, and escape " ` $ and \.
  static String _quote(String arg) => '"${arg.replaceAllMapped(RegExp(r'["`$\\]'), (m) => '\\\\${m[0]}')}"';

  @override
  Future<LoginItemState> status() async {
    if (!_entry.existsSync()) return LoginItemState.off;
    final lines = _entry.readAsLinesSync();
    final disabled = lines.contains('Hidden=true') || lines.contains('X-GNOME-Autostart-enabled=false');
    return disabled ? LoginItemState.off : LoginItemState.on;
  }

  @override
  Future<void> setEnabled(bool on) async {
    try {
      if (!on) {
        if (_entry.existsSync()) _entry.deleteSync();
        return;
      }
      _entry.parent.createSync(recursive: true);
      final tmp = File('${_entry.path}.tmp');
      tmp.writeAsStringSync('[Desktop Entry]\n'
          'Type=Application\n'
          'Name=$_appName\n'
          'Exec=${_quote(executable)} $backgroundFlag\n'
          'X-GNOME-Autostart-enabled=true\n');
      tmp.renameSync(_entry.path);
    } on FileSystemException catch (e) {
      throw LoginItemFailure(e.message);
    }
  }
}
