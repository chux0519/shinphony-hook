import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/screen_host.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  final messenger = TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
  const channel = MethodChannel(screenHostChannelName);

  late List<MethodCall> calls;
  setUp(() {
    calls = [];
    messenger.setMockMethodCallHandler(channel, (call) async {
      calls.add(call);
      return null;
    });
  });
  tearDown(() => messenger.setMockMethodCallHandler(channel, null));

  test('the runner channel name is the one the macOS runner listens on', () {
    expect(screenHostChannelName, 'net.potafree.shinphony.hook/screen-host');
  });

  test('the linked host switches through the runner and can be refreshed', () async {
    const host = ChannelScreenHost();
    expect(host.available, isTrue);
    await host.setEnabled(true);
    await host.setEnabled(false);
    await host.refresh();
    expect(calls.map((c) => (c.method, c.arguments)).toList(), [
      ('setEnabled', {'on': true}),
      ('setEnabled', {'on': false}),
      ('refresh', null),
    ]);
  });

  test('permission requests go to the runner only when asked', () async {
    const host = ChannelScreenHost();
    await host.requestScreenRecording();
    await host.requestAccessibility();
    expect(calls.map((c) => c.method).toList(), ['requestScreenRecording', 'requestAccessibility']);
  });

  test('macOS gets the linked host, other systems none yet', () {
    expect(screenHostFor(macos: true), isA<ChannelScreenHost>());
    expect(screenHostFor(macos: false).available, isFalse);
  });
}
