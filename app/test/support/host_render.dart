import 'dart:io';
import 'dart:ui' as ui;

import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/app.dart';
import 'package:shinphony_hook_app/src/hook_cli.dart';
import 'package:shinphony_hook_app/src/hook_model.dart';
import 'package:shinphony_hook_app/src/models.dart';
import 'package:shinphony_hook_app/src/screen_host.dart';

/// A Hook that answers from fixed data: no CLI, no state directory.
class FixtureSource implements HookSource {
  FixtureSource(this.status, [this.list = const []]);
  final ScreenStatus status;
  final List<Pairing> list;
  @override
  String get cliPath => '/Users/me/.shinphony-agent/shinphony-hook';
  @override
  Future<String> version() async => 'hook-v2026120303';
  @override
  Future<BuildInfo> buildInfo() async => BuildInfo(sequence: 2026120303, platform: 'darwin-arm64');
  @override
  Future<ScreenStatus> screenStatus() async => status;
  @override
  Future<List<Pairing>> pairings() async => list;
  @override
  Future<void> retirePairing(String profile) async {}
}

/// A screen host that is part of the build and answers nothing on its own.
class FixtureHost implements ScreenHostControl {
  const FixtureHost();
  @override
  bool get available => true;
  @override
  Future<void> setEnabled(bool on) async {}
  @override
  Future<ScreenStatus?> refresh() async => null;
  @override
  Future<void> requestScreenRecording() async {}
  @override
  Future<void> requestAccessibility() async {}
}

ScreenStatus fixtureStatus({bool enabled = true, bool screen = true, bool input = true, String desktop = 'active'}) =>
    ScreenStatus.fromJson({
      'v': 1, 'installed': true, 'running': true, 'enabled': enabled,
      'permissions': {'screen': screen, 'input': input}, 'desktop': desktop, 'ports': [47310],
    });

class HostRenderScene {
  const HostRenderScene(this.name, this.status, {this.tab = 1, this.macos = true});
  final String name;
  final ScreenStatus Function() status;
  final int tab;
  final bool macos;
}

/// The window size of the app (lib/main.dart) at 2x.
const hostRenderSize = Size(760, 520);
const hostRenderScale = 2.0;

final hostRenderScenes = <HostRenderScene>[
  HostRenderScene('remote-screen-ready', fixtureStatus),
  HostRenderScene('remote-screen-needs-grants', () => fixtureStatus(screen: false, input: false)),
  HostRenderScene('remote-screen-off', () => fixtureStatus(enabled: false)),
  HostRenderScene('remote-screen-windows-ready', fixtureStatus, macos: false),
];

/// The host's system face for text (SF on macOS) so renders read like the app;
/// elsewhere the test font stays.
Future<void> loadHostFonts() async {
  final sf = File('/System/Library/Fonts/SFNS.ttf');
  if (sf.existsSync()) {
    final bytes = ByteData.sublistView(sf.readAsBytesSync());
    for (final name in ['Roboto', '.AppleSystemUIFont', 'FlutterTest', 'Ahem', 'CupertinoSystemText', 'CupertinoSystemDisplay']) {
      await (FontLoader(name)..addFont(Future.value(bytes))).load();
    }
  }
  await (FontLoader('MaterialIcons')..addFont(rootBundle.load('fonts/MaterialIcons-Regular.otf'))).load();
}

Future<File> renderScene(WidgetTester t, HostRenderScene scene, Directory out) async {
  final model = HookModel(FixtureSource(scene.status()), host: const FixtureHost(), macos: scene.macos);
  await t.runAsync(model.refresh);
  t.view.physicalSize = hostRenderSize * hostRenderScale;
  t.view.devicePixelRatio = hostRenderScale;
  addTearDown(t.view.reset);
  final key = GlobalKey();
  await t.pumpWidget(RepaintBoundary(key: key, child: HookApp(model: model, initialTab: scene.tab)));
  await t.pumpAndSettle();
  final boundary = key.currentContext!.findRenderObject()! as RenderRepaintBoundary;
  final file = File('${out.path}/${scene.name}.png');
  await t.runAsync(() async {
    final image = await boundary.toImage(pixelRatio: hostRenderScale);
    final data = await image.toByteData(format: ui.ImageByteFormat.png);
    image.dispose();
    out.createSync(recursive: true);
    file.writeAsBytesSync(data!.buffer.asUint8List());
  });
  return file;
}
