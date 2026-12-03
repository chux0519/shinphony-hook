# Shinphony Hook app

Desktop companion for Hook (macOS, Windows, Linux): a menu bar / tray app with
three views.

- **Status**: Hook version and paired phones.
- **Remote screen**: the switch, the grants (with System Settings links on
  macOS) and the desktop state. The screen host itself is linked into the macOS
  and Windows runners; see `../docs/screen-host.md` for the CLI contract.
- **About**.

The app reads Hook only through the CLI's JSON commands
(`screen status --json`, `pairings --json`, `version`), never Hook's private
files. It finds the CLI through `SHINPHONY_HOOK_CLI`, else the path Hook
writes to `~/.shinphony-agent/cli.json`, else the newest
`shinphony-hook-<sha256>` there.

```sh
flutter test
flutter run -d macos   # or windows / linux
```

Tray glyphs: `swift tool/make_tray_icons.swift assets/tray`, then
`python3 tool/png_to_ico.py assets/tray/tray.png assets/tray/tray.ico`.
