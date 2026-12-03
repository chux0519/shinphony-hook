import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/models.dart';

void main() {
  test('an empty or other-version status is unknown and off', () {
    for (final j in [<String, dynamic>{}, {'v': 2, 'installed': true, 'running': true}]) {
      final s = ScreenStatus.fromJson(j);
      expect(s.known, isFalse);
      expect(s.installed, isFalse);
      expect(s.running, isFalse);
      expect(s.desktop, DesktopState.unknown);
    }
  });

  test('wrong types read as off', () {
    final s = ScreenStatus.fromJson({'v': 1, 'installed': 'yes', 'permissions': 3, 'desktop': 7, 'ports': 'x'});
    expect(s.known, isTrue);
    expect(s.installed, isFalse);
    expect(s.screenPermission, isFalse);
    expect(s.desktop, DesktopState.unknown);
    expect(s.ports, isEmpty);
  });

  test('desktop states', () {
    expect(DesktopState.parse('active'), DesktopState.active);
    expect(DesktopState.parse('locked'), DesktopState.locked);
    expect(DesktopState.parse('none'), DesktopState.none);
    expect(DesktopState.parse('other'), DesktopState.unknown);
  });

  test('the in-process host status (status.json schema)', () {
    final s = ScreenStatus.fromHost({
      'v': 1, 'pid': 42, 'startedAt': 1, 'enabled': true, 'listening': true, 'port': 47310,
      'permissions': {'screen': true, 'input': false}, 'desktop': 'locked',
    });
    expect(s.known && s.installed && s.running && s.enabled, isTrue);
    expect(s.screenPermission, isTrue);
    expect(s.inputPermission, isFalse);
    expect(s.desktop, DesktopState.locked);
    expect(s.ports, [47310]);
  });

  test('a host not listening has no port; another version is unknown', () {
    final s = ScreenStatus.fromHost({'v': 1, 'enabled': false, 'listening': false, 'port': 47310});
    expect(s.ports, isEmpty);
    expect(s.enabled, isFalse);
    expect(ScreenStatus.fromHost({'v': 2, 'enabled': true}).known, isFalse);
  });
}
