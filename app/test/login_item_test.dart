import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/login_item.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('Linux XDG autostart', () {
    late Directory config;
    setUp(() => config = Directory.systemTemp.createTempSync('hook-app-xdg-'));
    tearDown(() => config.deleteSync(recursive: true));

    File entry() => File('${config.path}/autostart/net.potafree.shinphony.hook.desktop');

    test('off until switched on', () async {
      final item = LinuxLoginItem(configHome: config.path, executable: '/opt/hook app/shinphony_hook_app');
      expect(await item.status(), LoginItemState.off);
      expect(entry().existsSync(), isFalse);
    });

    test('on writes a desktop entry that starts in the background; off removes it', () async {
      final item = LinuxLoginItem(configHome: config.path, executable: r'/opt/hook app/sh"ip$');
      await item.setEnabled(true);
      final body = entry().readAsStringSync();
      expect(body, startsWith('[Desktop Entry]\n'));
      expect(body, contains('Type=Application\n'));
      expect(body, contains('Name=Shinphony Hook\n'));
      expect(body, contains(r'Exec="/opt/hook app/sh\\"ip\\$" --background' '\n'));
      expect(await item.status(), LoginItemState.on);
      await item.setEnabled(false);
      expect(entry().existsSync(), isFalse);
      expect(await item.status(), LoginItemState.off);
      await item.setEnabled(false); // twice is fine
    });

    test('an entry the user disabled reads as off', () async {
      final item = LinuxLoginItem(configHome: config.path, executable: '/opt/x');
      await item.setEnabled(true);
      entry().writeAsStringSync('${entry().readAsStringSync()}Hidden=true\n');
      expect(await item.status(), LoginItemState.off);
    });
  });

  group('Windows Run key', () {
    const key = r'HKCU\Software\Microsoft\Windows\CurrentVersion\Run';
    late List<List<String>> calls;
    late int queryExit;
    late String queryOut;
    Future<ProcessResult> runner(String exe, List<String> args) async {
      calls.add([exe, ...args]);
      if (args.first == 'query') return ProcessResult(1, queryExit, queryOut, '');
      return ProcessResult(1, 0, '', '');
    }

    setUp(() {
      calls = [];
      queryExit = 1;
      queryOut = '';
    });

    test('status reads the value', () async {
      final item = WindowsLoginItem(executable: r'C:\Apps\Hook\shinphony_hook_app.exe', runner: runner);
      expect(await item.status(), LoginItemState.off);
      queryExit = 0;
      queryOut = '    Shinphony Hook    REG_SZ    "C:\\Apps\\Hook\\shinphony_hook_app.exe" --background\r\n';
      expect(await item.status(), LoginItemState.on);
      expect(calls.first, ['reg.exe', 'query', key, '/v', 'Shinphony Hook']);
    });

    test('on and off', () async {
      final item = WindowsLoginItem(executable: r'C:\Apps\Hook\shinphony_hook_app.exe', runner: runner);
      await item.setEnabled(true);
      await item.setEnabled(false);
      expect(calls, [
        ['reg.exe', 'add', key, '/v', 'Shinphony Hook', '/t', 'REG_SZ', '/d', r'"C:\Apps\Hook\shinphony_hook_app.exe" --background', '/f'],
        ['reg.exe', 'delete', key, '/v', 'Shinphony Hook', '/f'],
      ]);
    });

    test('a failing reg.exe is a LoginItemFailure', () async {
      final item = WindowsLoginItem(
          executable: r'C:\x.exe', runner: (e, a) async => ProcessResult(1, 1, '', 'ERROR: Access is denied.'));
      expect(item.setEnabled(true), throwsA(isA<LoginItemFailure>()));
    });
  });

  group('macOS SMAppService', () {
    const channel = MethodChannel(loginItemChannelName);
    final messenger = TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    tearDown(() => messenger.setMockMethodCallHandler(channel, null));

    test('states and calls', () async {
      var state = 'notRegistered';
      final calls = <String>[];
      messenger.setMockMethodCallHandler(channel, (call) async {
        calls.add('${call.method}:${call.arguments}');
        if (call.method == 'status') return state;
        return null;
      });
      const item = MacLoginItem();
      expect(await item.status(), LoginItemState.off);
      state = 'enabled';
      expect(await item.status(), LoginItemState.on);
      state = 'requiresApproval';
      expect(await item.status(), LoginItemState.needsApproval);
      await item.setEnabled(true);
      expect(calls.last, 'setEnabled:true');
    });

    test('a runner without the channel is unsupported', () async {
      expect(await const MacLoginItem().status(), LoginItemState.unsupported);
    });

    test('an error is a LoginItemFailure', () async {
      messenger.setMockMethodCallHandler(channel, (call) async {
        throw PlatformException(code: 'failed', message: 'Operation not permitted');
      });
      expect(const MacLoginItem().setEnabled(true),
          throwsA(isA<LoginItemFailure>().having((e) => e.message, 'message', 'Operation not permitted')));
    });
  });

  test('background launch flag', () {
    expect(launchedInBackground(['--background']), isTrue);
    expect(launchedInBackground([]), isFalse);
  });
}
