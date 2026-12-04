# Shinphony Hook app

Desktop companion for Hook on macOS, Windows and Linux: a menu bar / tray app
that shows Hook's state and hosts the remote screen. Linux servers without a
desktop keep using the `shinphony-hook` command line.

Views:

- **Status**: Hook version, paired phones with their last delivery (each can
  be retired after a confirmation: `pairings --retire-profile`), and
  *Open at login* (opt-in).
- **Remote screen**: the switch, the two grants (Screen Recording and
  Accessibility, with System Settings links on macOS), the desktop state and
  the listening port.
- **About**: app version, the CLI in use, source and license.

Closing the window keeps the app in the menu bar / tray; *Quit* is in the tray
menu. On macOS the app has no Dock icon (`LSUIElement`).

## Build and run

Requirements: Flutter stable (3.47 or later) with desktop support for the
target OS.

```sh
cd app
flutter pub get
flutter test
flutter analyze
```

| OS | Run | Notes |
|---|---|---|
| macOS 12+ | `flutter run -d macos` | Bundle id `net.potafree.shinphony.hook`; no App Sandbox (the app runs the Hook CLI). Start at login needs macOS 13+. |
| Windows 10/11 | `flutter run -d windows` | Visual Studio with the C++ desktop workload. |
| Linux | `flutter run -d linux` | GTK 3 dev packages; a tray needs a panel with StatusNotifier / AppIndicator support. |

`--background` (used by start at login on Windows and Linux) starts with the
tray icon only and no window.

`--state-dir <absolute path>` (or `SHINPHONY_HOOK_STATE_DIR`; default
`~/.shinphony-agent`) is the Hook state directory the app works with: it looks
for `cli.json` and the CLI there and passes `--state-dir` to every CLI call.
Launchers start the app with the CLI's own state directory, e.g.
`--background --state-dir <dir>`.

On Windows one app runs per session (named mutex
`Local\net.potafree.shinphony.hook`): a second launch brings the running
app's window forward, or exits quietly when it has `--background`.

### Host renders

```sh
HOOK_HOST_RENDER_OUT=build/host-render flutter test test/host_render_test.dart
```

renders the Remote screen view from fixture data (no Hook, no state directory)
to PNG files at the window size, 2x: ready, missing grants, switched off and
Windows. On macOS the text uses the system face; elsewhere the test font.
`build/` is not in git. Without the variable the test renders to a temporary
directory and only checks the files.

### Local macOS package

```sh
sh tool/package_macos.sh [out-dir]     # default out-dir: app/dist (ignored by git)
```

Builds the Release app, checks the bundle (id, `LSUIElement`, executable),
copies `Shinphony Hook.app` to the out dir and writes
`shinphony-hook-app-<version>-macos.zip` with a `.sha256`. The app has
Flutter's ad-hoc signature only; Developer ID signing and notarization are a
separate step. Remote screen grants are tied to the signature, so expect to grant
again once the signed build replaces a local one.
`sh tool/test_package_macos.sh` tests the bundle check without building.

## How the app finds the Hook CLI

The app reads Hook only through the CLI's JSON commands (`version`,
`screen status --json`, `pairings --json`, `pairings --retire-profile`), never Hook's private files. It
uses the first of:

1. `SHINPHONY_HOOK_CLI` (absolute path), for development;
2. `<state dir>/cli.json` = `{"v":1,"path":"<absolute path>"}`, which
   Hook rewrites on install, update and service start (used when the path
   exists);
3. the newest `shinphony-hook-<sha256>` (`.exe` on Windows) in
   `~/.shinphony-agent`.

With none of these the app shows "Hook is not installed on this computer".

For UI work without a real Hook, point `SHINPHONY_HOOK_CLI` at a script that
prints canned JSON for those three commands.

## Hook updates

Status → Hook shows the release in use and, with a Hook that has the `update`
command: *Automatic updates* (`update --auto on|off --json`), *Check for
updates* (`update --check --json`: signed metadata only, nothing downloaded)
and *Update now* (`update --now --json`: verified download and apply, also
with automatic updates off). An older Hook offers *Update now* through
`check-update --min-sequence`, which needs automatic updates on.

Success is shown only once the running service reports the new release
(`status`: `releaseSequence`); a download or an applied binary alone is not
success. Afterwards the app finds the CLI again (the new `cli.json`).

## Hook App updates

The app itself ships in Hook's signed (TUF) release as `app/darwin-universal`
and `app/windows-<arch>`. The target's custom metadata:
`{"kind":"app","platform","version":"<CFBundleShortVersionString>+<CFBundleVersion>","sequence":<release sequence>,"apiVersion":1,"bundleId","teamId","minHook"}`
(`teamId` and `bundleId` come from the release's own pin; `minHook` 0 = any Hook
that has the `app` command). The CLI installs and updates it; the app never
replaces itself:

| Command | Does |
|---|---|
| `app status --json` | installed, path, version, `known` (+ `sequence`, `sha256` from the record), and the `last` install/update result |
| `app check --json` | signed metadata only: `available`, `availableVersion`, `updateAvailable` |
| `app install --json` / `app update --json` | download (TUF hash), unpack beside the app, verify, quit the running app, swap folders (previous kept as `.<name>.old`), start it with `--background --state-dir`, then wait up to 30 s for its host to rewrite `status.json`; otherwise put the previous app back and start it |

- Installed identity = the CLI's record `<state>/updates/hook-app.json`
  (`path`, target `sha256`, release `sequence`, `version`), written after a
  healthy install/update. `app update` installs when the signed target's sha256
  differs from the recorded one **and** its sequence is newer. An app without a
  record for its path (installed by hand) is unknown and is offered the release.
- `CFBundleVersion` is the app's own build number (display and checks only):
  macOS verification = bundle id, the bundle's version equal to the signed
  `version`, `codesign --verify --deep --strict` against the designated
  requirement (bundle id + `teamId`) and `spctl` (notarized). A fresh install
  goes to `~/Applications`.
- Windows: unsigned for now (integrity from TUF).
  The release zip comes from `tool/release_windows.ps1 <commit> <out-dir>
  -BuildNumber <n> -Release` on a Windows machine with Flutter 3.47.9: it builds
  the commit in a clean worktree and writes
  `shinphony-hook-app-<short>-<n>-windows-<arch>.zip` (the runner folder in one
  top folder `Shinphony Hook`; no `+` in asset names), its `.sha256` and
  `manifest.json`; `-NameOnly` prints the asset and staging release names.
  `tool/verify_windows_release.ps1` checks such a zip: layout,
  `shinphony_hook_app.exe` and `flutter_windows.dll`, the PE machine and the
  VERSIONINFO ProductVersion `<short>+<n>`. Tests:
  `tool/test_release_windows.ps1` (builds nothing).
- Refused while a remote screen session is open (`status.json` `session`) and
  when `minHook` is above this Hook.
- Tests and CI only: `SHINPHONY_HOOK_APP_DIR=<absolute directory>` makes the
  CLI look for, install and launch the app in that directory and nowhere else
  (`<dir>/Shinphony Hook.app`; Windows `<dir>\Shinphony Hook\`). It must be an
  existing directory, not a symlink; anything else is refused
  (`app_dir_invalid`), never a fallback to the real location. On macOS the app
  is then opened as a separate instance (`open -n`).
- Quitting before a swap (macOS) targets only the instance launched from the
  bundle being replaced (`NSRunningApplication.terminate` for the running apps
  whose bundle resolves to that path); another copy with the same bundle id
  keeps running.

*Update now* in the app updates Hook first (verified as above), then starts
`app update` detached; the app quits, restarts on the new release and shows the
recorded result.

## Channels to the runner

The native runner answers two method channels. Every method returns `null`
unless noted; failures are `PlatformException`s whose message is shown to the
user. A runner without a handler makes the feature read-only or hidden.

### `net.potafree.shinphony.hook/screen-host`

| Method | Argument | Meaning |
|---|---|---|
| `refresh` | none | Re-check the grants and the desktop and rewrite `status.json`. Called once at start (no handler = no screen host in this build) and before each status read. |
| `setEnabled` | `bool` | Switch the remote screen host on or off. |

The host itself and its files (tickets, acks, `status.json`) are described in
[`../docs/screen-host.md`](../docs/screen-host.md).

### `net.potafree.shinphony.hook/login-item`

| Method | Argument | Result |
|---|---|---|
| `status` | none | `enabled`, `notRegistered`, `requiresApproval`, `notFound` or `unsupported` |
| `setEnabled` | `bool` | Register or unregister the app as a login item. |

Implemented on macOS (SMAppService, macOS 13+) in
`macos/Runner/MainFlutterWindow.swift`. Windows (HKCU `...\CurrentVersion\Run`
value via `reg.exe`) and Linux (XDG autostart entry
`net.potafree.shinphony.hook.desktop`) are done in Dart and need no channel.

## Tools

- `tool/make_icons.sh` (macOS): every app and tray icon from the source
  `assets/icon/app_icon_1024.png` - the macOS AppIcon set (tile with margin),
  `windows/runner/resources/app_icon.ico`, `assets/icon/app_icon_256.png`
  (Linux window icon), `assets/tray/tray.png` / `tray.ico`, and the menu bar
  template drawn by `tool/make_tray_icons.swift`. `tool/png_to_ico.py` writes
  the .ico files (`python3 tool/test_png_to_ico.py` tests it).
- `tool/package_macos.sh`, `tool/test_package_macos.sh`: see above.
