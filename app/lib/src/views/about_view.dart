import 'package:flutter/material.dart';

import '../hook_model.dart';
import '../tokens.dart';

const appVersion = '0.1.0';

class AboutView extends StatelessWidget {
  final HookModel model;
  const AboutView({super.key, required this.model});

  Widget _row(String k, String v) => Padding(
        padding: const EdgeInsets.symmetric(vertical: Tok.xs),
        child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          SizedBox(width: 120, child: Text(k, style: Tok.secondary)),
          Expanded(child: SelectableText(v, style: Tok.body)),
        ]),
      );

  @override
  Widget build(BuildContext context) => ListView(
        padding: const EdgeInsets.all(Tok.xl),
        children: [
          const Text('About', style: Tok.pageTitle),
          const SizedBox(height: Tok.lg),
          TokCard(
            child: Column(children: [
              _row('App', 'Shinphony Hook $appVersion'),
              _row('Hook CLI', model.source?.cliPath ?? 'Not found'),
              _row('Source', 'github.com/potafree/shinphony-hook'),
              _row('License', 'Apache-2.0'),
            ]),
          ),
        ],
      );
}
