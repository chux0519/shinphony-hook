import 'package:flutter/material.dart';

import '../tokens.dart';
import '../updates.dart';

/// Status > Hook > Updates: the automatic switch, Check for updates, Update
/// now, progress and the verified result.
class UpdatesCard extends StatelessWidget {
  final Updates updates;
  const UpdatesCard({super.key, required this.updates});

  String _seq(int? s) => s == null || s <= 0 ? 'unknown' : 'hook-v$s';

  (String, Color)? _line(Updates u) => switch (u.phase) {
        UpdatePhase.idle => u.message == null ? null : (u.message!, Tok.danger),
        UpdatePhase.checking => ('Checking…', Tok.text2),
        UpdatePhase.available => (
            [
              if ((u.available ?? 0) > u.installed) 'Hook ${_seq(u.available)} is available (installed ${_seq(u.installed)}).',
              if (u.appInstalled && u.appUpdateAvailable)
                'App ${u.appAvailableVersion ?? 'update'} is available (installed ${u.appVersion ?? 'unknown'}).',
            ].join('\n'),
            Tok.text
          ),
        UpdatePhase.upToDate => ('Up to date (${_seq(u.installed)}).', Tok.text2),
        UpdatePhase.updating => ('Downloading, verifying and installing…', Tok.text2),
        UpdatePhase.verifying => ('Waiting for Hook to restart on ${_seq(u.available)}…', Tok.text2),
        UpdatePhase.done => ('Updated to ${_seq(u.installed)} and running.', Tok.success),
        UpdatePhase.failed => (u.message ?? 'Update failed.', Tok.danger),
        UpdatePhase.appRestarting => ('Installing the app update; Shinphony Hook restarts in a moment…', Tok.text2),
      };

  @override
  Widget build(BuildContext context) => ListenableBuilder(
        listenable: updates,
        builder: (context, _) {
          final u = updates;
          final line = _line(u);
          final updateOffered = u.canUpdateNow && (!u.supported || u.phase == UpdatePhase.available);
          return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            if (u.supported && u.configured)
              Row(children: [
                const Expanded(child: Text('Automatic updates', style: Tok.body)),
                Switch(key: const Key('auto-update'), value: u.automatic, onChanged: u.busy ? null : u.setAutomatic),
              ]),
            const SizedBox(height: Tok.xs),
            Wrap(spacing: Tok.sm, runSpacing: Tok.xs, children: [
              if (u.supported && u.configured)
                OutlinedButton(
                  style: OutlinedButton.styleFrom(foregroundColor: Tok.text, side: const BorderSide(color: Tok.border)),
                  onPressed: u.busy ? null : u.check,
                  child: const Text('Check for updates'),
                ),
              if (updateOffered)
                FilledButton(
                  style: FilledButton.styleFrom(backgroundColor: Tok.accent, foregroundColor: Tok.canvas),
                  onPressed: u.busy ? null : u.updateNow,
                  child: const Text('Update now'),
                ),
            ]),
            if (u.appLastMessage != null && u.phase == UpdatePhase.idle) ...[
              const SizedBox(height: Tok.sm),
              Text(u.appLastMessage!,
                  style: Tok.secondary.copyWith(color: u.appLastMessage!.startsWith('App updated') ? Tok.success : Tok.warning)),
            ],
            if (line != null) ...[
              const SizedBox(height: Tok.sm),
              Text(line.$1, style: Tok.secondary.copyWith(color: line.$2)),
            ],
          ]);
        },
      );
}
