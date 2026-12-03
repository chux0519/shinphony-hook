import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/app_quit.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const channel = MethodChannel(appChannelName);
  final messenger = TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
  tearDown(() => messenger.setMockMethodCallHandler(channel, null));

  late List<String> steps;
  AppQuit quitter({required bool macos}) => AppQuit(
        macos: macos,
        removeTray: () async => steps.add('tray'),
        closeWindow: () async => steps.add('close'),
        hardExit: () => steps.add('exit'),
        fallbackAfter: Duration.zero,
      );
  setUp(() => steps = []);

  test('macOS asks the runner to terminate the app (host shutdown runs there)', () async {
    final calls = <String>[];
    messenger.setMockMethodCallHandler(channel, (call) async {
      calls.add(call.method);
      return null;
    });
    await quitter(macos: true).quit();
    expect(calls, ['quit']);
    expect(steps, ['tray']);
  });

  test('macOS without the handler falls back to closing', () async {
    await quitter(macos: true).quit();
    expect(steps, ['tray', 'close', 'exit']);
  });

  test('Windows and Linux close the window, exit only as a fallback', () async {
    await quitter(macos: false).quit();
    expect(steps, ['tray', 'close', 'exit']);
  });
}
