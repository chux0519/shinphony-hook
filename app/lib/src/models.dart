/// What the Hook CLI prints, read defensively: a field of the wrong type reads
/// as off, an unknown version as nothing known.
library;

enum DesktopState {
  active,
  locked,
  none,
  unknown;

  static DesktopState parse(Object? v) => switch (v) {
        'active' => active,
        'locked' => locked,
        'none' => none,
        _ => unknown,
      };
}

bool _bool(Object? v) => v is bool && v;

/// `shinphony-hook screen status --json` (docs/screen-host.md).
class ScreenStatus {
  final bool known;
  final bool installed;
  final bool running;
  final bool enabled;
  final bool screenPermission;
  final bool inputPermission;
  final DesktopState desktop;
  final List<int> ports;

  const ScreenStatus({
    this.known = false,
    this.installed = false,
    this.running = false,
    this.enabled = false,
    this.screenPermission = false,
    this.inputPermission = false,
    this.desktop = DesktopState.unknown,
    this.ports = const [],
  });

  /// The in-process host's status: the schema of its status.json
  /// (docs/screen-host.md). Being in this app, it is installed and running.
  factory ScreenStatus.fromHost(Map<Object?, Object?> j) {
    if (j['v'] != 1) return const ScreenStatus();
    final perms = j['permissions'] is Map ? j['permissions'] as Map : const {};
    final port = j['port'] is int ? j['port'] as int : 0;
    return ScreenStatus(
      known: true,
      installed: true,
      running: true,
      enabled: _bool(j['enabled']),
      screenPermission: _bool(perms['screen']),
      inputPermission: _bool(perms['input']),
      desktop: DesktopState.parse(j['desktop']),
      ports: _bool(j['listening']) && port > 0 ? [port] : const [],
    );
  }

  factory ScreenStatus.fromJson(Map<String, dynamic> j) {
    if (j['v'] != 1) return const ScreenStatus();
    final perms = j['permissions'] is Map ? j['permissions'] as Map : const {};
    final ports = j['ports'] is List ? (j['ports'] as List).whereType<int>().toList() : <int>[];
    return ScreenStatus(
      known: true,
      installed: _bool(j['installed']),
      running: _bool(j['running']),
      enabled: _bool(j['enabled']),
      screenPermission: _bool(perms['screen']),
      inputPermission: _bool(perms['input']),
      desktop: DesktopState.parse(j['desktop']),
      ports: ports,
    );
  }
}

/// One entry of `shinphony-hook pairings --json`: what the phone may see,
/// never a token.
class Pairing {
  final String profile;
  final String lane;
  final bool private;
  final DateTime? created;
  final String? lastCode;
  final DateTime? lastAt;

  const Pairing({required this.profile, this.lane = '', this.private = false, this.created, this.lastCode, this.lastAt});

  factory Pairing.fromJson(Map<String, dynamic> j) {
    final last = j['last'] is Map ? j['last'] as Map : null;
    DateTime? time(Object? v) => v is String ? DateTime.tryParse(v) : null;
    return Pairing(
      profile: j['profile'] is String ? j['profile'] as String : '',
      lane: j['lane'] is String ? j['lane'] as String : '',
      private: _bool(j['private']),
      created: time(j['created']),
      lastCode: last?['code'] is String ? last!['code'] as String : null,
      lastAt: time(last?['at']),
    );
  }
}

/// The first Hook release that answers `screen status/arm` (phone → host).
const firstScreenRelease = 2026120301;

/// `shinphony-hook build-info`: the release sequence (0 = development build).
class BuildInfo {
  final int sequence;
  final String platform;
  const BuildInfo({this.sequence = 0, this.platform = ''});
  factory BuildInfo.fromJson(Map<String, dynamic> j) => BuildInfo(
        sequence: j['sequence'] is int ? j['sequence'] as int : 0,
        platform: j['platform'] is String ? j['platform'] as String : '',
      );
  String? get release => sequence > 0 ? 'hook-v$sequence' : null;
}
