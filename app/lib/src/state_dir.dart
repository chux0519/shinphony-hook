/// The Hook state directory this app works with: `--state-dir <absolute>`
/// (or `--state-dir=<absolute>`), else SHINPHONY_HOOK_STATE_DIR, else
/// `~/.shinphony-agent`. Launchers start the app with the CLI's own state
/// directory so both sides agree.
String? resolveStateDir(List<String> args, Map<String, String> env, String? home, {required bool windows}) {
  bool absolute(String p) => windows ? RegExp(r'^[A-Za-z]:\\').hasMatch(p) : p.startsWith('/');
  for (var i = 0; i < args.length; i++) {
    String? v;
    if (args[i] == '--state-dir' && i + 1 < args.length) {
      v = args[i + 1];
    } else if (args[i].startsWith('--state-dir=')) {
      v = args[i].substring('--state-dir='.length);
    }
    if (v != null && absolute(v)) return v;
  }
  final e = env['SHINPHONY_HOOK_STATE_DIR'];
  if (e != null && absolute(e)) return e;
  if (home == null) return null;
  return '$home${windows ? r'\' : '/'}.shinphony-agent';
}
