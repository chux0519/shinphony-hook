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
    expect(locateHookCli(env: {'SHINPHONY_HOOK_CLI': '/opt/x/shinphony-hook'}, home: home.path, windows: false),
        '/opt/x/shinphony-hook');
  });

  test('the newest managed binary', () {
    managed('a', DateTime(2026, 11, 1));
    final newest = managed('b', DateTime(2026, 12, 1));
    managed('c', DateTime(2026, 10, 1));
    expect(locateHookCli(env: {}, home: home.path, windows: false), newest.path);
  });

  test('ignores names that are not a managed binary', () {
    final dir = Directory('${home.path}/.shinphony-agent')..createSync();
    File('${dir.path}/shinphony-hook-${'a' * 63}').writeAsStringSync('x');
    File('${dir.path}/shinphony-hook-${'g' * 64}').writeAsStringSync('x');
    File('${dir.path}/state.db').writeAsStringSync('x');
    expect(locateHookCli(env: {}, home: home.path, windows: false), isNull);
  });

  test('windows binaries carry .exe', () {
    managed('a', DateTime(2026, 11, 1));
    final exe = managed('b', DateTime(2026, 12, 1), windows: true);
    expect(locateHookCli(env: {}, home: home.path, windows: true), exe.path);
  });

  test('nothing installed', () {
    expect(locateHookCli(env: {}, home: home.path, windows: false), isNull);
  });
}
