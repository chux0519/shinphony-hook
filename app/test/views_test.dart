import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/app.dart';
import 'package:shinphony_hook_app/src/hook_cli.dart';
import 'package:shinphony_hook_app/src/hook_model.dart';
import 'package:shinphony_hook_app/src/models.dart';
import 'package:shinphony_hook_app/src/screen_host.dart';

class FakeSource implements HookSource {
  ScreenStatus status;
  List<Pairing> list;
  String? failWith;
  FakeSource(this.status, [this.list = const []]);
  @override
  String get cliPath => '/opt/hook/shinphony-hook';
  @override
  Future<String> version() async => '0.1.0-test';
  @override
  Future<ScreenStatus> screenStatus() async {
    if (failWith != null) throw Exception(failWith);
    return status;
  }

  @override
  Future<List<Pairing>> pairings() async => list;
}

class FakeHost implements ScreenHostControl {
  @override
  bool get available => true;
  final toggles = <bool>[];
  @override
  Future<void> setEnabled(bool on) async {
    if (failWith != null) throw ScreenHostFailure(failWith!);
    toggles.add(on);
  }

  String? failWith;
  int refreshes = 0;
  @override
  Future<void> refresh() async => refreshes++;
}

ScreenStatus status({bool installed = true, bool running = true, bool enabled = true, bool screen = true,
        bool input = true, String desktop = 'active', List<int> ports = const [47310]}) =>
    ScreenStatus.fromJson({
      'v': 1, 'installed': installed, 'running': running, 'enabled': enabled,
      'permissions': {'screen': screen, 'input': input}, 'desktop': desktop, 'ports': ports,
    });

Future<HookModel> pump(WidgetTester t, HookSource? src, {ScreenHostControl? host, bool macos = true, int tab = 0}) async {
  final model = HookModel(src, host: host ?? const UnavailableScreenHost(), macos: macos);
  await model.refresh();
  t.view.physicalSize = const Size(900, 640);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.reset);
  await t.pumpWidget(HookApp(model: model, initialTab: tab));
  await t.pumpAndSettle();
  return model;
}

void main() {
  testWidgets('status shows the Hook version and paired phones', (t) async {
    final src = FakeSource(status(), [
      Pairing.fromJson({'profile': 'phone-a', 'lane': 'relay', 'private': false, 'created': '2026-11-30T10:00:00Z',
        'last': {'code': 'delivered', 'at': '2026-12-01T08:00:00Z'}}),
    ]);
    await pump(t, src);
    expect(find.text('0.1.0-test'), findsOneWidget);
    expect(find.text('phone-a'), findsOneWidget);
    expect(find.textContaining('delivered'), findsOneWidget);
  });

  testWidgets('no Hook on this computer', (t) async {
    await pump(t, null);
    expect(find.textContaining('Hook is not installed'), findsOneWidget);
  });

  testWidgets('remote screen: ready', (t) async {
    await pump(t, FakeSource(status()), tab: 1);
    expect(find.text('Ready'), findsOneWidget);
    expect(find.textContaining('47310'), findsOneWidget);
    expect(find.text('Open System Settings'), findsNothing);
  });

  testWidgets('remote screen: missing grants link to System Settings on macOS', (t) async {
    await pump(t, FakeSource(status(screen: false, input: false)), tab: 1);
    expect(find.text('Screen Recording'), findsOneWidget);
    expect(find.text('Accessibility'), findsOneWidget);
    expect(find.text('Open System Settings'), findsNWidgets(2));
  });

  testWidgets('remote screen: no macOS links elsewhere', (t) async {
    await pump(t, FakeSource(status(screen: false, input: false)), tab: 1, macos: false);
    expect(find.text('Open System Settings'), findsNothing);
  });

  testWidgets('remote screen: locked desktop', (t) async {
    await pump(t, FakeSource(status(desktop: 'locked')), tab: 1);
    expect(find.textContaining('locked'), findsWidgets);
  });

  testWidgets('remote screen: the switch drives the host', (t) async {
    final host = FakeHost();
    await pump(t, FakeSource(status(enabled: false)), tab: 1, host: host);
    await t.tap(find.byType(Switch));
    await t.pumpAndSettle();
    expect(host.toggles, [true]);
  });

  testWidgets('remote screen: a refresh asks the host to re-check first', (t) async {
    final host = FakeHost();
    await pump(t, FakeSource(status()), tab: 1, host: host);
    expect(host.refreshes, 1);
  });

  testWidgets('remote screen: a host refusal is shown', (t) async {
    final host = FakeHost()..failWith = 'no grant';
    await pump(t, FakeSource(status(enabled: false)), tab: 1, host: host);
    await t.tap(find.byType(Switch));
    await t.pumpAndSettle();
    expect(find.textContaining('no grant'), findsOneWidget);
  });

  testWidgets('remote screen: switch disabled without a host in this build', (t) async {
    await pump(t, FakeSource(status(enabled: false)), tab: 1);
    final sw = t.widget<Switch>(find.byType(Switch));
    expect(sw.onChanged, isNull);
  });

  testWidgets('a failing CLI shows the error, not a crash', (t) async {
    final src = FakeSource(status())..failWith = 'boom';
    await pump(t, src, tab: 1);
    expect(find.textContaining('boom'), findsOneWidget);
  });

  testWidgets('about names the CLI path and license', (t) async {
    await pump(t, FakeSource(status()), tab: 2);
    expect(find.text('/opt/hook/shinphony-hook'), findsOneWidget);
    expect(find.textContaining('Apache-2.0'), findsOneWidget);
  });
}
