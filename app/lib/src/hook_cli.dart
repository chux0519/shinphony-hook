import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'models.dart';

/// Everything the app reads about Hook. The app never parses Hook's private
/// files: it asks the CLI's JSON commands.
abstract interface class HookSource {
  String get cliPath;
  Future<String> version();
  Future<BuildInfo> buildInfo();
  Future<ScreenStatus> screenStatus();
  Future<List<Pairing>> pairings();

  /// Retires one of this computer's pairings (`pairings --retire-profile`):
  /// that phone gets nothing from here until it pairs again.
  Future<void> retirePairing(String profile);
}

class CliFailure implements Exception {
  final String message;
  const CliFailure(this.message);
  @override
  String toString() => message;
}

/// The installed Hook is older than this app: it does not know the command
/// (it prints its usage) or does not answer it in JSON.
class CliUnsupported extends CliFailure {
  const CliUnsupported(super.message);
}

typedef ProcessRunner = Future<ProcessResult> Function(String executable, List<String> args);

Future<ProcessResult> _run(String exe, List<String> args) =>
    Process.run(exe, args, stdoutEncoding: utf8, stderrEncoding: utf8);

class HookCli implements HookSource {
  @override
  final String cliPath;
  final ProcessRunner _runner;
  final Duration timeout;

  /// Passed as --state-dir to every call, so the CLI and the app use the same
  /// state directory.
  final String? stateDir;

  HookCli(this.cliPath, {this.stateDir, ProcessRunner? runner, this.timeout = const Duration(seconds: 15)})
      : _runner = runner ?? _run;

  Future<String> _out(List<String> args, {Duration? timeout}) async {
    final limit = timeout ?? this.timeout;
    final ProcessResult r;
    try {
      r = await _runner(cliPath, [if (stateDir != null) ...['--state-dir', stateDir!], ...args]).timeout(limit);
    } on TimeoutException {
      throw CliFailure('${args.first}: no answer within ${limit.inSeconds} s');
    } on ProcessException catch (e) {
      throw CliFailure(e.message);
    }
    if (r.exitCode != 0) {
      final err = '${r.stderr}'.trim();
      // Other notes (state directory repairs) may come before the usage line.
      if (err.split(RegExp(r'\r?\n')).any((l) => l.trimLeft().startsWith('usage:'))) {
        throw CliUnsupported(err);
      }
      throw CliFailure(err.isEmpty ? '${args.first}: exit ${r.exitCode}' : err);
    }
    return '${r.stdout}';
  }

  /// Starts a command that outlives this app (no pipes: the app may quit
  /// while it runs, e.g. `app update`).
  Future<void> startDetached(List<String> args) async {
    await Process.start(cliPath, [if (stateDir != null) ...['--state-dir', stateDir!], ...args],
        mode: ProcessStartMode.detached);
  }

  /// Runs a JSON command (an error answer {"error": code} comes back as a
  /// CliFailure with that code).
  Future<Map<String, dynamic>> runJson(List<String> args, {Duration? timeout}) async {
    final j = await _json(args, timeout: timeout);
    if (j['error'] is String) throw CliFailure(j['error'] as String);
    return j;
  }

  Future<Map<String, dynamic>> _json(List<String> args, {Duration? timeout}) async {
    final out = await _out(args, timeout: timeout);
    try {
      final v = jsonDecode(out);
      if (v is Map<String, dynamic>) return v;
    } on FormatException {
      // fall through
    }
    throw CliUnsupported('${args.first}: unexpected output');
  }

  @override
  Future<String> version() async => (await _out(['version'])).trim();

  @override
  Future<BuildInfo> buildInfo() async => BuildInfo.fromJson(await _json(['build-info']));

  @override
  Future<ScreenStatus> screenStatus() async => ScreenStatus.fromJson(await _json(['screen', 'status', '--json']));

  @override
  Future<List<Pairing>> pairings() async {
    final j = await _json(['pairings', '--json']);
    if (j['error'] is String) throw CliFailure(j['error'] as String);
    final list = j['pairings'] is List ? j['pairings'] as List : const [];
    return list.whereType<Map<String, dynamic>>().map(Pairing.fromJson).toList();
  }

  @override
  Future<void> retirePairing(String profile) async {
    // The profile is its own argument; one that reads as a flag never runs.
    if (profile.isEmpty || profile.startsWith('-')) throw CliFailure('invalid profile');
    final j = await _json(['pairings', '--retire-profile', profile]);
    if (j['error'] is String) throw CliFailure(j['error'] as String);
    if (j['retired'] != profile) throw const CliFailure('pairings: unexpected answer');
  }
}
