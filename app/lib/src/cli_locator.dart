import 'dart:io';

final _managed = RegExp(r'^shinphony-hook-[0-9a-f]{64}(\.exe)?$');

/// Finds the Hook CLI: SHINPHONY_HOOK_CLI when set, else the newest managed
/// binary the installer put in ~/.shinphony-agent. Only file names and
/// modification times are read.
String? locateHookCli({required Map<String, String> env, required String? home, required bool windows}) {
  final override = env['SHINPHONY_HOOK_CLI'];
  if (override != null && override.isNotEmpty) return override;
  if (home == null) return null;
  final dir = Directory('$home${Platform.pathSeparator}.shinphony-agent');
  if (!dir.existsSync()) return null;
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

String? platformHome() => Platform.environment[Platform.isWindows ? 'USERPROFILE' : 'HOME'];
