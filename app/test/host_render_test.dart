import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

import 'support/host_render.dart';

/// Renders the app's screens to PNG files on the host, for docs and videos.
/// Writes to HOOK_HOST_RENDER_OUT when set (for example `build/host-render`),
/// otherwise to a temporary directory that is removed afterwards.
void main() {
  final requested = Platform.environment['HOOK_HOST_RENDER_OUT'];
  final out = requested == null || requested.isEmpty
      ? Directory.systemTemp.createTempSync('hook-host-render-')
      : Directory(requested);
  if (requested == null || requested.isEmpty) {
    tearDownAll(() => out.deleteSync(recursive: true));
  }

  setUpAll(loadHostFonts);

  for (final scene in hostRenderScenes) {
    testWidgets('host render: ${scene.name}', (t) async {
      final file = await renderScene(t, scene, out);
      final bytes = file.readAsBytesSync();
      expect(bytes.sublist(0, 8), [0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A]);
      expect(file.path, endsWith('${scene.name}.png'));
    });
  }

  test('host render: the remote screen scenes cover granted and missing grants', () {
    expect(hostRenderScenes.map((s) => s.name), containsAll(['remote-screen-ready', 'remote-screen-needs-grants']));
  });
}
