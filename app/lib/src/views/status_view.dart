import 'package:flutter/material.dart';

import '../hook_model.dart';
import '../models.dart';
import '../tokens.dart';

String shortTime(DateTime? t) {
  if (t == null) return '';
  final l = t.toLocal();
  String two(int v) => v.toString().padLeft(2, '0');
  return '${l.year}-${two(l.month)}-${two(l.day)} ${two(l.hour)}:${two(l.minute)}';
}

class StatusView extends StatelessWidget {
  final HookModel model;
  const StatusView({super.key, required this.model});

  @override
  Widget build(BuildContext context) {
    return ListView(
      padding: const EdgeInsets.all(Tok.xl),
      children: [
        const Text('Status', style: Tok.pageTitle),
        const SectionLabel('Hook'),
        TokCard(
          child: Row(children: [
            StatusDot(model.version != null ? Tok.success : Tok.text3),
            const SizedBox(width: Tok.md),
            const Expanded(child: Text('Version', style: Tok.body)),
            Text(model.version ?? 'Unknown', style: Tok.secondary),
          ]),
        ),
        const SectionLabel('Paired phones'),
        if (model.pairingsError != null)
          Text('Could not read pairings: ${model.pairingsError}', style: Tok.secondary.copyWith(color: Tok.danger))
        else if (model.pairings.isEmpty)
          const TokCard(child: Text('No phone is paired yet. Pair from the Shinphony app.', style: Tok.secondary))
        else
          TokCard(
            child: Column(children: [
              for (final (i, p) in model.pairings.indexed) ...[
                if (i > 0) const Divider(height: Tok.xl),
                _pairing(p),
              ],
            ]),
          ),
      ],
    );
  }

  Widget _pairing(Pairing p) => Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Expanded(
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text(p.profile, style: Tok.body),
            const SizedBox(height: 2),
            Text([if (p.lane.isNotEmpty) p.lane, if (p.private) 'private', if (p.created != null) 'paired ${shortTime(p.created)}'].join(' · '),
                style: Tok.caption),
          ]),
        ),
        if (p.lastCode != null) Text('Last: ${p.lastCode} ${shortTime(p.lastAt)}', style: Tok.secondary),
      ]);
}
