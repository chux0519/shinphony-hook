/// The screen host linked into this app (macOS and Windows runners). Until a
/// runner provides one, the switch is shown but cannot be changed.
abstract interface class ScreenHostControl {
  bool get available;
  Future<void> setEnabled(bool on);
}

class UnavailableScreenHost implements ScreenHostControl {
  const UnavailableScreenHost();
  @override
  bool get available => false;
  @override
  Future<void> setEnabled(bool on) async {}
}
