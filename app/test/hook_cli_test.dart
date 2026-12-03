import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/hook_cli.dart';
import 'package:shinphony_hook_app/src/models.dart';

class FakeRunner {
  final calls = <List<String>>[];
  final Map<String, ProcessResult> answers;
  FakeRunner(this.answers);

  Future<ProcessResult> call(String exe, List<String> args) async {
    calls.add([exe, ...args]);
    final a = answers[args.join(' ')];
    if (a == null) throw ProcessException(exe, args, 'not found');
    return a;
  }
}

ProcessResult ok(String out) => ProcessResult(1, 0, out, '');

void main() {
  const statusJson = '{"v":1,"installed":true,"running":true,"enabled":true,'
      '"permissions":{"screen":true,"input":false},"desktop":"locked","ports":[47310]}';

  test('screen status runs the JSON command and parses it', () async {
    final r = FakeRunner({'screen status --json': ok(statusJson)});
    final cli = HookCli('/opt/hook/shinphony-hook', runner: r.call);
    final s = await cli.screenStatus();
    expect(r.calls.single, ['/opt/hook/shinphony-hook', 'screen', 'status', '--json']);
    expect(s.installed, isTrue);
    expect(s.running, isTrue);
    expect(s.enabled, isTrue);
    expect(s.screenPermission, isTrue);
    expect(s.inputPermission, isFalse);
    expect(s.desktop, DesktopState.locked);
    expect(s.ports, [47310]);
  });

  test('a failing command is a CliFailure with its stderr', () async {
    final r = FakeRunner({'screen status --json': ProcessResult(1, 1, '', 'usage: x\n')});
    final cli = HookCli('/opt/hook/shinphony-hook', runner: r.call);
    expect(cli.screenStatus(), throwsA(isA<CliFailure>().having((e) => e.message, 'message', 'usage: x')));
  });

  test('output that is not JSON is a CliFailure', () async {
    final r = FakeRunner({'screen status --json': ok('hello')});
    final cli = HookCli('/opt/hook/shinphony-hook', runner: r.call);
    expect(cli.screenStatus(), throwsA(isA<CliFailure>()));
  });

  test('a missing binary is a CliFailure', () async {
    final cli = HookCli('/opt/hook/shinphony-hook', runner: FakeRunner({}).call);
    expect(cli.version(), throwsA(isA<CliFailure>()));
  });

  test('version trims the output', () async {
    final r = FakeRunner({'version': ok('0.1.0-dev\n')});
    expect(await HookCli('/x', runner: r.call).version(), '0.1.0-dev');
  });

  test('pairings reads the phone-facing list', () async {
    final body = jsonEncode({
      'pairings': [
        {'profile': 'phone-a', 'lane': 'relay', 'private': false, 'created': '2026-11-30T10:00:00Z',
         'last': {'code': 'delivered', 'at': '2026-12-01T08:00:00Z'}, 'thisPhone': 'unknown'},
        {'profile': 'phone-b', 'lane': 'direct', 'private': true, 'created': '2026-11-29T10:00:00Z', 'last': null, 'thisPhone': 'unknown'},
      ],
      'retired': [],
    });
    final r = FakeRunner({'pairings --json': ok(body)});
    final list = await HookCli('/x', runner: r.call).pairings();
    expect(list.map((p) => p.profile), ['phone-a', 'phone-b']);
    expect(list.first.lastCode, 'delivered');
    expect(list.first.lastAt, DateTime.utc(2026, 12, 1, 8));
    expect(list.last.lastCode, isNull);
    expect(list.last.private, isTrue);
  });

  test('pairings error answer is a CliFailure', () async {
    final r = FakeRunner({'pairings --json': ok('{"error":"unsafe_state_directory"}')});
    expect(HookCli('/x', runner: r.call).pairings(),
        throwsA(isA<CliFailure>().having((e) => e.message, 'message', 'unsafe_state_directory')));
  });

  test('retire runs --retire-profile with the profile as its own argument', () async {
    final r = FakeRunner({'pairings --retire-profile phone-a': ok('{"retired":"phone-a"}\n')});
    await HookCli('/x', runner: r.call).retirePairing('phone-a');
    expect(r.calls.single, ['/x', 'pairings', '--retire-profile', 'phone-a']);
  });

  test('retire error code comes back as CliFailure', () async {
    final r = FakeRunner({'pairings --retire-profile nobody': ProcessResult(1, 1, '{"error":"unknown_profile"}\n', 'unknown_profile\n')});
    expect(HookCli('/x', runner: r.call).retirePairing('nobody'),
        throwsA(isA<CliFailure>().having((e) => e.message, 'message', 'unknown_profile')));
  });

  test('retire refuses a profile that would read as a flag, without running anything', () async {
    final r = FakeRunner({});
    for (final p in ['', '--stdin', '-x']) {
      expect(HookCli('/x', runner: r.call).retirePairing(p), throwsA(isA<CliFailure>()));
    }
    expect(r.calls, isEmpty);
  });

  test('retire with an unexpected answer is a CliFailure', () async {
    final r = FakeRunner({'pairings --retire-profile phone-a': ok('{"retired":"phone-b"}')});
    expect(HookCli('/x', runner: r.call).retirePairing('phone-a'), throwsA(isA<CliFailure>()));
  });

  test('an older Hook without the command is CliUnsupported (usage error)', () async {
    final r = FakeRunner({
      'screen status --json': ProcessResult(1, 1, '', 'usage: shinphony-hook [flags] init|install-service|status\n'),
    });
    expect(HookCli('/x', runner: r.call).screenStatus(), throwsA(isA<CliUnsupported>()));
  });

  test('an older Hook printing text instead of JSON is CliUnsupported', () async {
    final r = FakeRunner({'pairings --json': ok('phone-a  relay  2026-11-30\n')});
    expect(HookCli('/x', runner: r.call).pairings(), throwsA(isA<CliUnsupported>()));
  });

  test('a real error is not mistaken for an older Hook', () async {
    final r = FakeRunner({'pairings --json': ProcessResult(1, 1, '{"error":"unsafe_state_directory"}', 'unsafe_state_directory')});
    expect(HookCli('/x', runner: r.call).pairings(),
        throwsA(allOf(isA<CliFailure>(), isNot(isA<CliUnsupported>()))));
  });

  test('an older Hook whose usage line follows other stderr lines is still CliUnsupported', () async {
    final r = FakeRunner({
      'screen status --json': ProcessResult(1, 1, '',
          'state directory repaired: removed a stale lock\r\nusage: shinphony-hook [flags] init|status\r\n'),
    });
    expect(HookCli('/x', runner: r.call).screenStatus(), throwsA(isA<CliUnsupported>()));
  });

  test('usage mentioned inside an error is not an older Hook', () async {
    final r = FakeRunner({'screen status --json': ProcessResult(1, 1, '', 'bad state: see usage: docs')});
    expect(HookCli('/x', runner: r.call).screenStatus(),
        throwsA(allOf(isA<CliFailure>(), isNot(isA<CliUnsupported>()))));
  });

  test('build-info gives the release sequence', () async {
    final r = FakeRunner({'build-info': ok('{"sequence":2026113001,"apiVersion":2,"platform":"darwin-arm64"}\n')});
    final b = await HookCli('/x', runner: r.call).buildInfo();
    expect(b.sequence, 2026113001);
    expect(b.platform, 'darwin-arm64');
  });
}
