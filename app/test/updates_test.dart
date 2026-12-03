import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/hook_cli.dart';
import 'package:shinphony_hook_app/src/updates.dart';

ProcessResult ok(String out) => ProcessResult(1, 0, out, '');
ProcessResult usage() => ProcessResult(1, 1, '', 'usage: shinphony-hook [flags] init|status\n');

class Script {
  final calls = <String>[];
  final Map<String, List<ProcessResult>> answers;
  Script(this.answers);
  Future<ProcessResult> call(String exe, List<String> args) async {
    final key = args.join(' ');
    calls.add(key);
    final list = answers[key];
    if (list == null || list.isEmpty) return ProcessResult(1, 1, '', 'unexpected $key');
    return list.length == 1 ? list.first : list.removeAt(0);
  }
}

final detached = <List<String>>[];
Updates updates(Script s) => Updates(HookCli('/x', runner: s.call),
    poll: Duration.zero, verifyFor: const Duration(milliseconds: 50), detach: (args) async => detached.add(args));

void main() {
  test('status: switch and installed release', () async {
    final s = Script({'update --json': [ok('{"configured":true,"automatic":false,"installed":2026113001,"last":{"state":"healthy"}}')]});
    final u = updates(s);
    await u.load();
    expect(u.supported, isTrue);
    expect(u.automatic, isFalse);
    expect(u.installed, 2026113001);
  });

  test('check: available release, nothing downloaded', () async {
    final s = Script({
      'update --json': [ok('{"configured":true,"automatic":true,"installed":2026113001}')],
      'update --check --json': [ok('{"installed":2026113001,"available":2026120301,"updateAvailable":true}')],
    });
    final u = updates(s);
    await u.load();
    await u.check();
    expect(u.phase, UpdatePhase.available);
    expect(u.available, 2026120301);
    expect(s.calls, ['update --json', 'app status --json', 'update --check --json']);
  });

  test('check: up to date', () async {
    final s = Script({
      'update --json': [ok('{"configured":true,"automatic":true,"installed":5}')],
      'update --check --json': [ok('{"installed":5,"available":5,"updateAvailable":false}')],
    });
    final u = updates(s);
    await u.load();
    await u.check();
    expect(u.phase, UpdatePhase.upToDate);
  });

  test('update now succeeds only when the running service reports the new release', () async {
    final s = Script({
      'update --json': [ok('{"configured":true,"automatic":false,"installed":1}')],
      'update --now --json': [ok('{"updated":true,"installed":1,"available":2,"state":"healthy"}')],
      'status': [
        ok('{"releaseSequence":1,"executable":"/a"}'),
        ok('{"releaseSequence":2,"executable":"/b"}'),
      ],
    });
    final u = updates(s);
    await u.load();
    await u.updateNow();
    expect(u.phase, UpdatePhase.done);
    expect(u.installed, 2);
    expect(u.runningExecutable, '/b');
  });

  test('update now: downloaded and applied but the service still runs the old release is a failure', () async {
    final s = Script({
      'update --json': [ok('{"configured":true,"automatic":true,"installed":1}')],
      'update --now --json': [ok('{"updated":true,"installed":1,"available":2,"state":"healthy"}')],
      'status': [ok('{"releaseSequence":1,"executable":"/a"}')],
    });
    final u = updates(s);
    await u.load();
    await u.updateNow();
    expect(u.phase, UpdatePhase.failed);
    expect(u.message, contains('still runs'));
  });

  test('update now: the CLI error code is shown', () async {
    final s = Script({
      'update --json': [ok('{"configured":true,"automatic":true,"installed":1}')],
      'update --now --json': [ProcessResult(1, 1, '{"error":"release_identity_mismatch"}', 'release_identity_mismatch')],
    });
    final u = updates(s);
    await u.load();
    await u.updateNow();
    expect(u.phase, UpdatePhase.failed);
    expect(u.message, contains('release_identity_mismatch'));
  });

  test('update now when already current', () async {
    final s = Script({
      'update --json': [ok('{"configured":true,"automatic":true,"installed":5}')],
      'update --now --json': [ok('{"updated":false,"installed":5,"available":5,"state":"healthy"}')],
    });
    final u = updates(s);
    await u.load();
    await u.updateNow();
    expect(u.phase, UpdatePhase.upToDate);
  });

  test('the automatic switch', () async {
    final s = Script({
      'update --json': [ok('{"configured":true,"automatic":true,"installed":5}')],
      'update --auto off --json': [ok('{"automatic":false}')],
    });
    final u = updates(s);
    await u.load();
    await u.setAutomatic(false);
    expect(u.automatic, isFalse);
  });

  test('an older Hook without `update`: update now through check-update --min-sequence', () async {
    final s = Script({
      'update --json': [usage()],
      'build-info': [ok('{"sequence":2026113001,"apiVersion":2,"platform":"darwin-arm64"}')],
      'check-update --min-sequence 9999999999': [ok('{"state":"healthy","sequence":2026120301}')],
      'status': [ok('{"releaseSequence":2026120301,"executable":"/b"}')],
    });
    final u = updates(s);
    await u.load();
    expect(u.supported, isFalse);
    expect(u.canUpdateNow, isTrue);
    await u.updateNow();
    expect(u.phase, UpdatePhase.done);
    expect(u.installed, 2026120301);
  });

  test('an older Hook with automatic updates off says so', () async {
    final s = Script({
      'update --json': [usage()],
      'build-info': [ok('{"sequence":2026113001,"apiVersion":2,"platform":"darwin-arm64"}')],
      'check-update --min-sequence 9999999999': [ProcessResult(1, 1, '', 'automatic_updates_disabled\n')],
    });
    final u = updates(s);
    await u.load();
    await u.updateNow();
    expect(u.phase, UpdatePhase.failed);
    expect(u.message, contains('automatic updates'));
  });

  group('the app too', () {
    setUp(detached.clear);

    test('check covers Hook and app', () async {
      final s = Script({
        'update --json': [ok('{"configured":true,"automatic":true,"installed":5}')],
        'app status --json': [ok('{"installed":true,"known":true,"sequence":4,"version":"0.1.0+1","platform":"darwin-universal"}')],
        'update --check --json': [ok('{"installed":5,"available":5,"updateAvailable":false}')],
        'app check --json': [ok('{"installed":true,"known":true,"sequence":4,"available":5,"availableVersion":"0.1.0+2","updateAvailable":true}')],
      });
      final u = updates(s);
      await u.load();
      expect(u.appInstalled, isTrue);
      expect(u.appVersion, '0.1.0+1');
      await u.check();
      expect(u.phase, UpdatePhase.available);
      expect(u.available, 5);
      expect(u.appAvailableVersion, '0.1.0+2');
    });

    test('update now: Hook first (verified), then the app update starts detached', () async {
      final s = Script({
        'update --json': [ok('{"configured":true,"automatic":true,"installed":1}')],
        'app status --json': [ok('{"installed":true,"sequence":1,"platform":"darwin-universal"}')],
        'update --now --json': [ok('{"updated":true,"installed":1,"available":2,"state":"healthy"}')],
        'status': [ok('{"releaseSequence":2,"executable":"/b"}')],
        'app check --json': [ok('{"installed":true,"sequence":1,"available":2,"updateAvailable":true}')],
      });
      final u = updates(s);
      await u.load();
      await u.updateNow();
      expect(s.calls.indexOf('update --now --json'), lessThan(s.calls.indexOf('app check --json')));
      expect(detached, [['app', 'update', '--json']]);
      expect(u.phase, UpdatePhase.appRestarting);
    });

    test('a failed Hook update does not start the app update', () async {
      final s = Script({
        'update --json': [ok('{"configured":true,"automatic":true,"installed":1}')],
        'app status --json': [ok('{"installed":true,"sequence":1,"platform":"darwin-universal"}')],
        'update --now --json': [ProcessResult(1, 1, '', 'release_identity_mismatch')],
      });
      final u = updates(s);
      await u.load();
      await u.updateNow();
      expect(u.phase, UpdatePhase.failed);
      expect(detached, isEmpty);
    });

    test('Hook current, app older: only the app', () async {
      final s = Script({
        'update --json': [ok('{"configured":true,"automatic":true,"installed":2}')],
        'app status --json': [ok('{"installed":true,"sequence":1,"platform":"darwin-universal"}')],
        'update --now --json': [ok('{"updated":false,"installed":2,"available":2,"state":"healthy"}')],
        'app check --json': [ok('{"installed":true,"sequence":1,"available":2,"updateAvailable":true}')],
      });
      final u = updates(s);
      await u.load();
      await u.updateNow();
      expect(detached, [['app', 'update', '--json']]);
    });

    test('the restarted app shows the recorded result', () async {
      final now = DateTime.now().millisecondsSinceEpoch ~/ 1000;
      for (final (last, want) in [
        ('{"result":"updated","code":"","sequence":2,"version":"0.1.0+2","at":$now}', 'App updated to 0.1.0+2'),
        ('{"result":"rolled_back","code":"app_unhealthy_rolled_back","sequence":2,"version":"0.1.0+2","at":$now}', 'previous app'),
        ('{"result":"failed","code":"app_signature_refused","sequence":2,"at":$now}', 'app_signature_refused'),
      ]) {
        final s = Script({
          'update --json': [ok('{"configured":true,"automatic":true,"installed":2}')],
          'app status --json': [ok('{"installed":true,"sequence":2,"platform":"darwin-universal","last":$last}')],
        });
        final u = updates(s);
        await u.load();
        expect(u.appLastMessage, contains(want));
      }
    });

    test('an old result is not shown again', () async {
      final s = Script({
        'update --json': [ok('{"configured":true,"automatic":true,"installed":2}')],
        'app status --json': [ok('{"installed":true,"sequence":2,"platform":"darwin-universal","last":{"result":"updated","sequence":2,"at":1}}')],
      });
      final u = updates(s);
      await u.load();
      expect(u.appLastMessage, isNull);
    });

    test('a Hook without the app command: Hook only', () async {
      final s = Script({
        'update --json': [ok('{"configured":true,"automatic":true,"installed":2}')],
        'app status --json': [usage()],
        'update --now --json': [ok('{"updated":false,"installed":2,"available":2,"state":"healthy"}')],
      });
      final u = updates(s);
      await u.load();
      expect(u.appSupported, isFalse);
      await u.updateNow();
      expect(u.phase, UpdatePhase.upToDate);
      expect(detached, isEmpty);
    });
  });

  test('an app installed by hand (unknown identity) is offered the release', () async {
    detached.clear();
    final s = Script({
      'update --json': [ok('{"configured":true,"automatic":true,"installed":2}')],
      'app status --json': [ok('{"installed":true,"known":false,"version":"0.1.0+1","platform":"darwin-universal"}')],
      'update --now --json': [ok('{"updated":false,"installed":2,"available":2,"state":"healthy"}')],
      'app check --json': [ok('{"installed":true,"known":false,"available":2,"availableVersion":"0.1.0+2","updateAvailable":true}')],
    });
    final u = updates(s);
    await u.load();
    await u.updateNow();
    expect(detached, [['app', 'update', '--json']]);
  });
}
