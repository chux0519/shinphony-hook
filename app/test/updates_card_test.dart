import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shinphony_hook_app/src/hook_cli.dart';
import 'package:shinphony_hook_app/src/tokens.dart';
import 'package:shinphony_hook_app/src/updates.dart';
import 'package:shinphony_hook_app/src/views/updates_card.dart';

ProcessResult ok(String out) => ProcessResult(1, 0, out, '');

Future<Updates> pumpCard(WidgetTester t, Map<String, List<ProcessResult>> answers) async {
  Future<ProcessResult> run(String exe, List<String> args) async {
    final list = answers[args.join(' ')];
    if (list == null) return ProcessResult(1, 1, '', 'usage: x');
    return list.length == 1 ? list.first : list.removeAt(0);
  }

  final u = Updates(HookCli('/x', runner: run), poll: Duration.zero, verifyFor: const Duration(milliseconds: 50));
  await u.load();
  await t.pumpWidget(MaterialApp(theme: Tok.theme(), home: Scaffold(body: UpdatesCard(updates: u))));
  await t.pumpAndSettle();
  return u;
}

void main() {
  testWidgets('check, then update now, then running', (t) async {
    await pumpCard(t, {
      'update --json': [ok('{"configured":true,"automatic":true,"installed":2026113001}')],
      'update --check --json': [ok('{"installed":2026113001,"available":2026120301,"updateAvailable":true}')],
      'update --now --json': [ok('{"updated":true,"installed":2026113001,"available":2026120301,"state":"healthy"}')],
      'status': [ok('{"releaseSequence":2026120301,"executable":"/b"}')],
    });
    expect(find.text('Automatic updates'), findsOneWidget);
    await t.tap(find.text('Check for updates'));
    await t.pumpAndSettle();
    expect(find.textContaining('hook-v2026120301 is available'), findsOneWidget);
    await t.tap(find.text('Update now'));
    await t.pumpAndSettle();
    expect(find.textContaining('Updated to hook-v2026120301'), findsOneWidget);
  });

  testWidgets('up to date', (t) async {
    await pumpCard(t, {
      'update --json': [ok('{"configured":true,"automatic":false,"installed":5}')],
      'update --check --json': [ok('{"installed":5,"available":5,"updateAvailable":false}')],
    });
    await t.tap(find.text('Check for updates'));
    await t.pumpAndSettle();
    expect(find.textContaining('Up to date'), findsOneWidget);
  });

  testWidgets('the automatic switch drives the CLI', (t) async {
    final u = await pumpCard(t, {
      'update --json': [ok('{"configured":true,"automatic":true,"installed":5}')],
      'update --auto off --json': [ok('{"automatic":false}')],
    });
    await t.tap(find.byKey(const Key('auto-update')));
    await t.pumpAndSettle();
    expect(u.automatic, isFalse);
  });

  testWidgets('an older Hook: update now only, no switch, no check', (t) async {
    await pumpCard(t, {
      'build-info': [ok('{"sequence":2026113001,"apiVersion":2,"platform":"darwin-arm64"}')],
    });
    expect(find.text('Automatic updates'), findsNothing);
    expect(find.text('Check for updates'), findsNothing);
    expect(find.text('Update now'), findsOneWidget);
  });
}
