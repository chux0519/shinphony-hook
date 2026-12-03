import 'dart:io';

import 'package:flutter/material.dart';

import '../hook_model.dart';
import '../login_item.dart';
import '../models.dart';
import '../tokens.dart';
import 'updates_card.dart';

/// …/shinphony-hook-e8d62b92 for a managed binary, else the path itself.
String shortBinary(String path) {
  final m = RegExp(r'[\\/](shinphony-hook-[0-9a-f]{8})[0-9a-f]{56}(\.exe)?$').firstMatch(path);
  return m == null ? path : '…/${m.group(1)}';
}

/// "13:00" today, "Dec 1 13:00" this year, else "2025-12-01".
String friendlyTime(DateTime? t, {DateTime? now}) {
  if (t == null) return '';
  final l = t.toLocal();
  final n = (now ?? DateTime.now()).toLocal();
  String two(int v) => v.toString().padLeft(2, '0');
  const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
  if (l.year == n.year && l.month == n.month && l.day == n.day) return '${two(l.hour)}:${two(l.minute)}';
  if (l.year == n.year) return '${months[l.month - 1]} ${l.day} ${two(l.hour)}:${two(l.minute)}';
  return '${l.year}-${two(l.month)}-${two(l.day)}';
}

String shortTime(DateTime? t) {
  if (t == null) return '';
  final l = t.toLocal();
  String two(int v) => v.toString().padLeft(2, '0');
  return '${l.year}-${two(l.month)}-${two(l.day)} ${two(l.hour)}:${two(l.minute)}';
}

/// macOS System Settings > General > Login Items.
const macLoginItemsPane = 'x-apple.systempreferences:com.apple.LoginItems-Settings.extension';

class StatusView extends StatelessWidget {
  final HookModel model;
  final Future<void> Function(String url) openUrl;
  const StatusView({super.key, required this.model, this.openUrl = _openWithSystem});

  static Future<void> _openWithSystem(String url) async {
    if (Platform.isMacOS) await Process.run('open', [url]);
  }

  Widget _login() {
    final st = model.loginState;
    return TokCard(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          const Expanded(child: Text('Open at login', style: Tok.body)),
          Switch(
            key: const Key('login-item'),
            value: st == LoginItemState.on || st == LoginItemState.needsApproval,
            onChanged: model.setOpenAtLogin,
          ),
        ]),
        if (st == LoginItemState.needsApproval) ...[
          const SizedBox(height: Tok.xs),
          Row(children: [
            const Expanded(
                child: Text('Waiting for your approval in System Settings, Login Items.', style: Tok.caption)),
            TextButton(
              style: TextButton.styleFrom(foregroundColor: Tok.accent),
              onPressed: () => openUrl(macLoginItemsPane),
              child: const Text('Open Login Items'),
            ),
          ]),
        ],
        if (model.loginError != null) ...[
          const SizedBox(height: Tok.xs),
          Text(model.loginError!, style: Tok.caption.copyWith(color: Tok.danger)),
        ],
      ]),
    );
  }

  @override
  Widget build(BuildContext context) {
    return ListView(
      padding: const EdgeInsets.all(Tok.xl),
      children: [
        const Text('Status', style: Tok.pageTitle),
        const SectionLabel('Hook'),
        TokCard(
          child: Column(children: [
            Row(children: [
              StatusDot(model.version != null ? Tok.success : Tok.text3),
              const SizedBox(width: Tok.md),
              const Expanded(child: Text('Release', style: Tok.body)),
              Text(model.hookVersionLabel ?? 'Unknown',
                  style: Tok.secondary),
            ]),
            const SizedBox(height: Tok.sm),
            Row(children: [
              const SizedBox(width: 8 + Tok.md),
              const Expanded(child: Text('In use', style: Tok.caption)),
              Flexible(
                flex: 3,
                child: Tooltip(
                  message: model.source?.cliPath ?? '',
                  child: Text(shortBinary(model.source?.cliPath ?? ''),
                      maxLines: 1, overflow: TextOverflow.ellipsis, textAlign: TextAlign.end, style: Tok.caption),
                ),
              ),
            ]),
            if (model.updates != null) ...[
              const Divider(height: Tok.xl),
              UpdatesCard(updates: model.updates!),
            ],
          ]),
        ),
        if (model.login != null && model.loginState != LoginItemState.unsupported) ...[
          const SectionLabel('This app'),
          _login(),
        ],
        const SectionLabel('Paired phones'),
        if (model.retireError != null)
          Padding(
            padding: const EdgeInsets.only(bottom: Tok.sm),
            child: Text(model.retireError!, style: Tok.secondary.copyWith(color: Tok.danger)),
          ),
        if (model.pairingsUnsupported)
          UpdateHookCard(version: model.hookVersionLabel)
        else if (model.pairingsError != null)
          Text('Could not read pairings: ${model.pairingsError}', style: Tok.secondary.copyWith(color: Tok.danger))
        else if (model.pairings.isEmpty)
          const TokCard(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text('No phones paired yet', style: Tok.body),
              SizedBox(height: Tok.xs),
              Text('To pair, on your phone open Shinphony app > this computer > Notifications.', style: Tok.secondary),
            ]),
          )
        else
          TokCard(
            child: Column(children: [
              for (final (i, p) in model.pairings.indexed) ...[
                if (i > 0) const Divider(height: Tok.xl),
                _pairing(context, p),
              ],
            ]),
          ),
      ],
    );
  }

  Future<void> _confirmRetire(BuildContext context, Pairing p) async {
    final yes = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        backgroundColor: Tok.raised,
        title: Text('Retire ${p.profile}?', style: Tok.title),
        content: const Text(
            'This phone stops getting notifications and sessions from this computer until it pairs again.',
            style: Tok.secondary),
        actions: [
          TextButton(
            style: TextButton.styleFrom(foregroundColor: Tok.text2),
            onPressed: () => Navigator.pop(context, false),
            child: const Text('Cancel'),
          ),
          TextButton(
            style: TextButton.styleFrom(foregroundColor: Tok.danger),
            onPressed: () => Navigator.pop(context, true),
            child: const Text('Retire'),
          ),
        ],
      ),
    );
    if (yes == true) await model.retirePairing(p.profile);
  }

  Widget _pairing(BuildContext context, Pairing p) => Row(children: [
        Expanded(
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            // The phone's tag is never shown and no name is stored: the paired
            // date names the row, the short id tells two apart.
            Text(p.created == null ? 'Phone' : 'Phone paired ${friendlyTime(p.created)}',
                maxLines: 1, overflow: TextOverflow.ellipsis, style: Tok.body),
            const SizedBox(height: 2),
            Text(
                [
                  if (p.lane.isNotEmpty) p.lane,
                  if (p.private) 'private',
                  p.profile.length > 8 ? p.profile.substring(0, 8) : p.profile,
                ].join(' · '),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: Tok.caption),
          ]),
        ),
        if (p.lastCode != null)
          Text('Last: ${p.lastCode} ${friendlyTime(p.lastAt)}', maxLines: 1, style: Tok.secondary),
        const SizedBox(width: Tok.sm),
        TextButton(
          key: Key('retire-${p.profile}'),
          style: TextButton.styleFrom(foregroundColor: Tok.text2),
          onPressed: () => _confirmRetire(context, p),
          child: const Text('Retire…'),
        ),
      ]);
}
