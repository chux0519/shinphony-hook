import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/cli_locator.dart';

void main() {
  late Directory home;
  setUp(() => home = Directory.systemTemp.createTempSync('hook-app-home-'));
  tearDown(() => home.deleteSync(recursive: true));

  String hash(String c) => c * 64;

  File managed(String c, DateTime modified, {bool windows = false}) {
    final dir = Directory('${home.path}/.shinphony-agent')..createSync();
    final f = File('${dir.path}/shinphony-hook-${hash(c)}${windows ? '.exe' : ''}')..writeAsStringSync('bin');
    f.setLastModifiedSync(modified);
    return f;
  }

  test('the override wins', () {
    managed('a', DateTime(2026, 12, 1));
    expect(locateHookCli(env: {'SHINPHONY_HOOK_CLI': '/opt/x/shinphony-hook'}, stateDir: '${home.path}/.shinphony-agent', windows: false),
        '/opt/x/shinphony-hook');
  });

  test('the newest managed binary', () {
    managed('a', DateTime(2026, 11, 1));
    final newest = managed('b', DateTime(2026, 12, 1));
    managed('c', DateTime(2026, 10, 1));
    expect(locateHookCli(env: {}, stateDir: '${home.path}/.shinphony-agent', windows: false), newest.path);
  });

  test('ignores names that are not a managed binary', () {
    final dir = Directory('${home.path}/.shinphony-agent')..createSync();
    File('${dir.path}/shinphony-hook-${'a' * 63}').writeAsStringSync('x');
    File('${dir.path}/shinphony-hook-${'g' * 64}').writeAsStringSync('x');
    File('${dir.path}/state.db').writeAsStringSync('x');
    expect(locateHookCli(env: {}, stateDir: '${home.path}/.shinphony-agent', windows: false), isNull);
  });

  test('windows binaries carry .exe', () {
    managed('a', DateTime(2026, 11, 1));
    final exe = managed('b', DateTime(2026, 12, 1), windows: true);
    expect(locateHookCli(env: {}, stateDir: '${home.path}/.shinphony-agent', windows: true), exe.path);
  });

  void cliJson(String body) {
    final dir = Directory('${home.path}/.shinphony-agent')..createSync(recursive: true);
    File('${dir.path}/cli.json').writeAsStringSync(body);
  }

  test('cli.json names the current binary, even when older than another', () {
    final current = managed('a', DateTime(2026, 11, 1));
    managed('b', DateTime(2026, 12, 1));
    cliJson('{"v":1,"path":"${current.path}"}');
    expect(locateHookCli(env: {}, stateDir: '${home.path}/.shinphony-agent', windows: false), current.path);
  });

  test('the override still beats cli.json', () {
    final current = managed('a', DateTime(2026, 11, 1));
    cliJson('{"v":1,"path":"${current.path}"}');
    expect(locateHookCli(env: {'SHINPHONY_HOOK_CLI': '/opt/x/shinphony-hook'}, stateDir: '${home.path}/.shinphony-agent', windows: false),
        '/opt/x/shinphony-hook');
  });

  test('a bad or stale cli.json falls back to the newest binary', () {
    final newest = managed('b', DateTime(2026, 12, 1));
    for (final body in [
      'junk',
      '{"v":2,"path":"${newest.path}"}',
      '{"v":1,"path":"relative/shinphony-hook"}',
      '{"v":1,"path":"${home.path}/.shinphony-agent/shinphony-hook-${hash('c')}"}',
      '{"v":1}',
    ]) {
      cliJson(body);
      expect(locateHookCli(env: {}, stateDir: '${home.path}/.shinphony-agent', windows: false), newest.path, reason: body);
    }
  });

  test('the service label follows the state directory', () {
    expect(hookServiceLabel('/home/example/.shinphony-agent'), 'net.potafree.shinphony.agent.113d2e6b56cd');
  });

  test('without cli.json: the binary the service runs, even when older', () {
    final running = managed('a', DateTime(2026, 11, 1));
    managed('b', DateTime(2026, 12, 1));
    final plist = '<plist><dict><key>ProgramArguments</key><array><string>${running.path}</string>'
        '<string>--state-dir</string><string>${home.path}/.shinphony-agent</string><string>serve</string></array></dict></plist>';
    String? definition(String stateDir) => stateDir == '${home.path}/.shinphony-agent' ? plist : null;
    expect(locateHookCli(env: {}, stateDir: '${home.path}/.shinphony-agent', windows: false, serviceDefinition: definition), running.path);
  });

  test('a service naming a binary that is gone or elsewhere is ignored', () {
    final newest = managed('b', DateTime(2026, 12, 1));
    for (final text in [
      'ExecStart="${home.path}/.shinphony-agent/shinphony-hook-${hash('c')}" serve',
      'ExecStart="/tmp/shinphony-hook-${hash('b')}" serve',
      'nothing here',
    ]) {
      expect(locateHookCli(env: {}, stateDir: '${home.path}/.shinphony-agent', windows: false, serviceDefinition: (_) => text), newest.path,
          reason: text);
    }
  });

  test('cli.json still comes before the service', () {
    final current = managed('a', DateTime(2026, 11, 1));
    final other = managed('b', DateTime(2026, 12, 1));
    cliJson('{"v":1,"path":"${current.path}"}');
    expect(
        locateHookCli(env: {}, stateDir: '${home.path}/.shinphony-agent', windows: false, serviceDefinition: (_) => 'ExecStart="${other.path}"'),
        current.path);
  });

  test('nothing installed', () {
    expect(locateHookCli(env: {}, stateDir: '${home.path}/.shinphony-agent', windows: false), isNull);
  });
}
