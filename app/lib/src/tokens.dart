import 'package:flutter/material.dart';

/// Shinphony Dark tokens (the App's DESIGN.md), the only theme for now.
abstract final class Tok {
  static const canvas = Color(0xFF101211);
  static const frame = Color(0xFF151716);
  static const raised = Color(0xFF1C1F1D);
  static const text = Color(0xFFE4E8E5);
  static const text2 = Color(0xFFB1BBB4);
  static const text3 = Color(0xFF858D87);
  static const hairline = Color(0x14E4E8E5);
  static const border = Color(0xFF303831);
  static const accent = Color(0xFF80C69A);
  static const accentSubtle = Color(0xFF354C3D);
  static const success = Color(0xFFA6D189);
  static const warning = Color(0xFFE5C890);
  static const danger = Color(0xFFE78284);

  static const rControl = 10.0;
  static const rCard = 14.0;
  static const xs = 4.0, sm = 8.0, md = 12.0, lg = 16.0, xl = 24.0;

  static const pageTitle = TextStyle(fontSize: 17, fontWeight: FontWeight.w600, height: 1.3, color: text);
  static const title = TextStyle(fontSize: 15, fontWeight: FontWeight.w600, height: 1.35, color: text);
  static const body = TextStyle(fontSize: 15, height: 1.4, color: text);
  static const secondary = TextStyle(fontSize: 13, height: 1.35, color: text2);
  static const caption = TextStyle(fontSize: 12, height: 1.3, color: text3);
  static const sectionLabel = TextStyle(fontSize: 11, fontWeight: FontWeight.w600, letterSpacing: 0.6, color: text3);

  static ThemeData theme() {
    final base = ThemeData(brightness: Brightness.dark, useMaterial3: true);
    return base.copyWith(
      scaffoldBackgroundColor: canvas,
      colorScheme: base.colorScheme.copyWith(primary: accent, onPrimary: canvas, surface: frame, onSurface: text),
      dividerColor: hairline,
      switchTheme: SwitchThemeData(
        thumbColor: WidgetStateProperty.resolveWith((s) => s.contains(WidgetState.selected) ? canvas : text2),
        trackColor: WidgetStateProperty.resolveWith((s) => s.contains(WidgetState.selected) ? accent : raised),
        trackOutlineColor: const WidgetStatePropertyAll(border),
      ),
    );
  }
}

/// A frame-coloured card (DESIGN.md `card`).
class TokCard extends StatelessWidget {
  final Widget child;
  const TokCard({super.key, required this.child});
  @override
  Widget build(BuildContext context) => Container(
        width: double.infinity,
        padding: const EdgeInsets.all(Tok.lg),
        decoration: BoxDecoration(color: Tok.frame, borderRadius: BorderRadius.circular(Tok.rCard)),
        child: child,
      );
}

class SectionLabel extends StatelessWidget {
  final String text;
  const SectionLabel(this.text, {super.key});
  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.only(top: Tok.xl, bottom: Tok.sm),
        child: Text(text.toUpperCase(), style: Tok.sectionLabel),
      );
}

/// A small coloured dot: status colour only where there is status.
class StatusDot extends StatelessWidget {
  final Color color;
  const StatusDot(this.color, {super.key});
  @override
  Widget build(BuildContext context) =>
      Container(width: 8, height: 8, decoration: BoxDecoration(color: color, shape: BoxShape.circle));
}

/// Shown where the installed Hook is older than this app.
class UpdateHookCard extends StatelessWidget {
  final String? version;
  const UpdateHookCard({super.key, this.version});
  @override
  Widget build(BuildContext context) => TokCard(
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const Text('Update Hook to use this', style: Tok.title),
          const SizedBox(height: Tok.xs),
          Text(
            'The installed Hook${version == null ? '' : ' ($version)'} is older than this app. '
            'Update it from the Shinphony app (server settings), then reopen this window.',
            style: Tok.secondary,
          ),
        ]),
      );
}
