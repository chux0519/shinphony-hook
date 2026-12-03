import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/hook_cli.dart';
import 'package:shinphony_hook_app/src/state_dir.dart';

void main() {
  const home = '/home/example';

  test('--state-dir wins, in both forms', () {
    expect(resolveStateDir(['--background', '--state-dir', '/srv/hook'], {}, home, windows: false), '/srv/hook');
    expect(resolveStateDir(['--state-dir=/srv/hook'], {'SHINPHONY_HOOK_STATE_DIR': '/x'}, home, windows: false),
        '/srv/hook');
  });

  test('then SHINPHONY_HOOK_STATE_DIR, then the default', () {
    expect(resolveStateDir([], {'SHINPHONY_HOOK_STATE_DIR': '/srv/env'}, home, windows: false), '/srv/env');
    expect(resolveStateDir([], {}, home, windows: false), '/home/example/.shinphony-agent');
    expect(resolveStateDir([], {}, r'C:\Users\example', windows: true), r'C:\Users\example\.shinphony-agent');
  });

  test('a relative or missing value is ignored', () {
    expect(resolveStateDir(['--state-dir', 'rel/dir'], {}, home, windows: false), '/home/example/.shinphony-agent');
    expect(resolveStateDir(['--state-dir'], {'SHINPHONY_HOOK_STATE_DIR': 'rel'}, home, windows: false),
        '/home/example/.shinphony-agent');
    expect(resolveStateDir(['--state-dir', r'C:\Hook\state'], {}, r'C:\Users\example', windows: true), r'C:\Hook\state');
  });

  test('no home and no flag: none', () {
    expect(resolveStateDir([], {}, null, windows: false), isNull);
  });

  test('every CLI call carries --state-dir', () async {
    final calls = <List<String>>[];
    Future<ProcessResult> run(String exe, List<String> args) async {
      calls.add(args);
      return ProcessResult(1, 0, args.contains('version') ? '0.1.0\n' : '{"sequence":1,"platform":"x"}', '');
    }

    final cli = HookCli('/x', stateDir: '/srv/hook', runner: run);
    await cli.version();
    await cli.buildInfo();
    expect(calls, [
      ['--state-dir', '/srv/hook', 'version'],
      ['--state-dir', '/srv/hook', 'build-info'],
    ]);
  });
}
