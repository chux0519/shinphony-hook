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
}
