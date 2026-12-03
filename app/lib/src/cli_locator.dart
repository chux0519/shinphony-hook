import 'dart:convert';
import 'dart:io';

final _managed = RegExp(r'^shinphony-hook-[0-9a-f]{64}(\.exe)?$');

/// Finds the Hook CLI: SHINPHONY_HOOK_CLI when set, else the binary Hook
/// names in ~/.shinphony-agent/cli.json, else the newest managed binary there.
String? locateHookCli({required Map<String, String> env, required String? home, required bool windows}) {
  final override = env['SHINPHONY_HOOK_CLI'];
  if (override != null && override.isNotEmpty) return override;
  if (home == null) return null;
  final dir = Directory('$home${Platform.pathSeparator}.shinphony-agent');
  if (!dir.existsSync()) return null;
  final named = _named(File('${dir.path}${Platform.pathSeparator}cli.json'));
  if (named != null) return named;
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

String? platformHome() => Platform.environment[Platform.isWindows ? 'USERPROFILE' : 'HOME'];
