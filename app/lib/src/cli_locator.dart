import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';

final _managed = RegExp(r'^shinphony-hook-[0-9a-f]{64}(\.exe)?$');

/// The service Hook registers for a state directory: the launchd label, the
/// systemd unit and the scheduled task name (serviceName in service.go).
String hookServiceLabel(String stateDir) =>
    'net.potafree.shinphony.agent.${sha256.convert(utf8.encode(stateDir)).toString().substring(0, 12)}';

/// Finds the Hook CLI: SHINPHONY_HOOK_CLI when set, else the binary Hook
/// names in ~/.shinphony-agent/cli.json, else the binary its service runs
/// (older Hooks write no cli.json), else the newest managed binary there.
String? locateHookCli({
  required Map<String, String> env,
  required String? home,
  required bool windows,
  String? Function(String stateDir)? serviceDefinition,
}) {
  final override = env['SHINPHONY_HOOK_CLI'];
  if (override != null && override.isNotEmpty) return override;
  if (home == null) return null;
  final dir = Directory('$home${Platform.pathSeparator}.shinphony-agent');
  if (!dir.existsSync()) return null;
  final named = _named(File('${dir.path}${Platform.pathSeparator}cli.json'));
  if (named != null) return named;
  final served = _served(serviceDefinition?.call(dir.path), dir.path, windows);
  if (served != null) return served;
  File? best;
  DateTime? bestTime;
  for (final e in dir.listSync(followLinks: false)) {
    if (e is! File) continue;
    final name = e.uri.pathSegments.last;
    final m = _managed.firstMatch(name);
    if (m == null || (m.group(1) != null) != windows) continue;
    final t = e.lastModifiedSync();
    if (bestTime == null || t.isAfter(bestTime)) {
      best = e;
      bestTime = t;
    }
  }
  return best?.path;
}

/// The path in cli.json ({"v":1,"path":...}) when it is absolute and exists.
String? _named(File f) {
  try {
    final j = jsonDecode(f.readAsStringSync());
    if (j is! Map || j['v'] != 1 || j['path'] is! String) return null;
    final path = j['path'] as String;
    if (!File(path).isAbsolute || !File(path).existsSync()) return null;
    return path;
  } catch (_) {
    return null;
  }
}

/// The first managed binary in this state directory that the service
/// definition names and that exists.
String? _served(String? definition, String stateDir, bool windows) {
  if (definition == null) return null;
  final sep = RegExp.escape(windows ? r'\' : '/');
  final exe = windows ? r'\.exe' : '';
  final re = RegExp('${RegExp.escape(stateDir)}$sep(shinphony-hook-[0-9a-f]{64}$exe)', caseSensitive: !windows);
  for (final m in re.allMatches(definition)) {
    final path = m.group(0)!;
    if (File(path).existsSync()) return path;
  }
  return null;
}

/// Reads this OS's service definition for [stateDir] (read only): the
/// LaunchAgent plist, the systemd user unit, or the scheduled task's XML.
String? platformServiceDefinition(String stateDir) {
  final label = hookServiceLabel(stateDir);
  final home = platformHome();
  try {
    if (Platform.isMacOS && home != null) {
      return File('$home/Library/LaunchAgents/$label.plist').readAsStringSync();
    }
    if (Platform.isLinux && home != null) {
      return File('$home/.config/systemd/user/$label.service').readAsStringSync();
    }
    if (Platform.isWindows) {
      final r = Process.runSync('schtasks.exe', ['/query', '/tn', label, '/xml']);
      return r.exitCode == 0 ? '${r.stdout}' : null;
    }
  } catch (_) {
    // no service
  }
  return null;
}

String? platformHome() => Platform.environment[Platform.isWindows ? 'USERPROFILE' : 'HOME'];
