import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/screen_host.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const channel = MethodChannel(screenHostChannelName);
  final messenger = TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
  tearDown(() => messenger.setMockMethodCallHandler(channel, null));

  test('the channel name is the agreed one', () {
    expect(screenHostChannelName, 'net.potafree.shinphony.hook/screen-host');
  });

  test('a runner without the host is unavailable', () async {
    final host = await MethodChannelScreenHost.connect();
    expect(host.available, isFalse);
    await host.setEnabled(true); // a no-op, never throws
  });

  test('a runner with the host: refresh at connect, setEnabled passes the bool', () async {
    final calls = <MethodCall>[];
    messenger.setMockMethodCallHandler(channel, (call) async {
      calls.add(call);
      return null;
    });
    final host = await MethodChannelScreenHost.connect();
    expect(host.available, isTrue);
    expect(await host.refresh(), isNull); // an older runner answers null
    await host.setEnabled(true);
    await host.setEnabled(false);
    await host.refresh();
    expect(calls.map((c) => '${c.method}:${c.arguments}'), ['refresh:null', 'refresh:null', 'setEnabled:true', 'setEnabled:false', 'refresh:null']);
  });

  test('a host error surfaces as ScreenHostFailure', () async {
    messenger.setMockMethodCallHandler(channel, (call) async {
      if (call.method == 'setEnabled') throw PlatformException(code: 'denied', message: 'no grant');
      return null;
    });
    final host = await MethodChannelScreenHost.connect();
    expect(host.setEnabled(true), throwsA(isA<ScreenHostFailure>().having((e) => e.message, 'message', 'no grant')));
  });

  test('permission requests go to the runner', () async {
    final calls = <String>[];
    messenger.setMockMethodCallHandler(channel, (call) async {
      calls.add(call.method);
      return null;
    });
    final host = await MethodChannelScreenHost.connect();
    await host.requestScreenRecording();
    await host.requestAccessibility();
    expect(calls, ['refresh', 'requestScreenRecording', 'requestAccessibility']);
  });

  test('refresh returns the host status map', () async {
    messenger.setMockMethodCallHandler(channel, (call) async {
      if (call.method == 'refresh') {
        return {'v': 1, 'enabled': true, 'listening': true, 'port': 47311,
          'permissions': {'screen': true, 'input': true}, 'desktop': 'active'};
      }
      return null;
    });
    final host = await MethodChannelScreenHost.connect();
    final s = await host.refresh();
    expect(s, isNotNull);
    expect(s!.enabled, isTrue);
    expect(s.ports, [47311]);
  });
}
