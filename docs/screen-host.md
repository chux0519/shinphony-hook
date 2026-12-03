# Remote screen host: CLI contract (v1)

The remote screen host runs inside the Hook App in the user's desktop session.
The phone reaches it over SSH through two commands of the Hook CLI. The CLI owns
the state directory path (`--state-dir`, default `~/.shinphony-agent`; symlinks
in it are resolved before the private-directory checks) and passes it to the
host library; nothing here needs the Shinphony desktop app.

All files live in `<state>/screen-host/`.

## `shinphony-hook screen status --json`

```json
{"v":1,"installed":true,"running":true,"enabled":true,
 "permissions":{"screen":true,"input":false},"desktop":"active","ports":[47310]}
```

- `installed`: the Hook App is present (`screenHostAppPath`, per OS).
- `running`: `status.json` names a process that is alive **and** whose start time
  is within 5 s of `startedAt` (guards against PID reuse).
- `enabled`, `permissions`: the host's last `status.json`, also when it stopped;
  all false when there is none.
- `desktop`: `active|locked|none` from the OS (`screenConsoleDesktop`); a running
  host that reports `locked` wins over `active`.
- `ports`: `[port]` while the running host is listening, else `[]`.

## `shinphony-hook screen arm --json`

Reads exactly one object from **stdin** (never argv):
`{"v":1,"token":"<64 lowercase hex>","nonce":"<16 lowercase hex>"}`.
Prints `{"ok":true}` or `{"ok":false,"reason":"…"}`:

| reason | when |
|---|---|
| `bad-request` | input not exactly the object above, or the nonce already has a ticket |
| `not-installed` | no Hook App |
| `host-off` | the host's last status says switched off, the launch failed, or the host answered `host-off` / something unknown |
| `no-desktop` | nobody signed in at the console |
| `locked` | the console or the running host reports a locked desktop |
| `permission-missing` | a running host lacks the screen grant, or the host answered so |
| `timeout` | no ack within 5 s |
| `state-dir` | the state directory (after resolving symlinks in its path) is not private to this user |

Checks run in this order and none of them starts the app. Otherwise the CLI
writes the ticket, starts or wakes the app (`launchScreenHost`), and waits.

## Ticket and ack

- `tickets/` is `0700` (Windows: owner-only ACL, owner = the signed-in user).
- Ticket `tickets/<nonce>.json` is written as `.<nonce>.tmp` (`0600`, owner-only)
  and renamed. Body: `{"v":1,"token":"…","nonce":"…"}`; the nonce equals the file name.
- The host ignores dotfiles and names that are not `<16 hex>.json`, refuses
  symlinks, other owners and group/world bits (Windows: an ACL granting anyone
  but the owner, SYSTEM and Administrators), deletes the ticket, then arms the
  token: single use, 60 s, a nonce seen before is refused.
- Ack `tickets/<nonce>.ack`, written atomically by the host:
  `{"v":1,"ok":true}` or `{"v":1,"ok":false,"reason":"host-off|permission-missing|locked"}`.
  The CLI deletes it after reading; on timeout it deletes its ticket.
- The host sweeps tickets and acks older than 60 s.

## `status.json` (written by the host)

Rewritten atomically on every change:

```json
{"v":1,"pid":1234,"startedAt":1764720000000,"enabled":true,"listening":true,
 "port":47310,"permissions":{"screen":true,"input":true},"desktop":"active",
 "session":false}
```

`startedAt` is the host process start in unix milliseconds. `session` is true
while an authenticated client session is open (rewritten when one starts and when
it ends); the Hook App does not update itself while it is true. Another `v` is ignored.

## Per-OS pieces (Go)

`screenHostAppPath() (string, bool)`, `launchScreenHost(stateDir string) error`,
`screenConsoleDesktop() string` in `screen_launch_<os>.go`; the process start
time in `screen_proc_<os>.go`. Linux and other targets report not installed.

Every launcher starts the app with `--background --state-dir <the CLI's state dir>`;
the app (for `cli.json` and its CLI calls) and its host take the state dir from
`--state-dir`, else `SHINPHONY_HOOK_STATE_DIR`, else `~/.shinphony-agent`.

### macOS

- App: the bundle with id `net.potafree.shinphony.hook`, first found in
  `/Applications`, then `~/Applications` (a real bundle directory; links are not followed).
- Launch: `open -g -a <that path> --args --background --state-dir <the CLI's state dir>`.
  Opening by path never wakes a development build with the same bundle id.
- The host takes its state dir from `--state-dir` in its arguments, else
  `SHINPHONY_HOOK_STATE_DIR`, else `~/.shinphony-agent`. An app that already runs
  keeps the state dir it started with and ignores new arguments; if that differs
  from the CLI's, no ack arrives and `screen arm` answers `timeout`. Installed
  Hooks always use the default, so app and CLI agree.
- Desktop: from the console users (`ioreg`): `active` for this user's session on
  the console, `locked` when its screen is locked, else `none`.
- The user's switch: `<state>/screen-host/switch.json` (`{"v":1,"enabled":true}`,
  owner-only), so app instances on different state dirs keep their own. Older
  builds kept it app-wide; that value moves into the default state dir once.

### Windows

- App: `shinphony_hook_app.exe`, first found of `<Hook folder>\hook-app\` and
  `%LOCALAPPDATA%\Programs\Shinphony Hook\` (a regular file; links are not followed).
- Launch: a process started from an SSH session has no desktop, so the CLI registers
  the scheduled task `Shinphony Hook App` (this user, interactive token of the signed-in
  session, limited rights, no trigger, no time limit, one instance; arguments
  `--background --state-dir "<the CLI's state folder>"`) and runs it. When the
  app already runs, nothing is started: the running host watches the tickets folder. The
  app keeps itself to one instance per session.
- Desktop: the console session from WTS (`WTSGetActiveConsoleSessionId`,
  `WTSSessionInfoEx`): `none` when nobody or another user is signed in there or the
  session is disconnected, `locked` when its lock state says so, else `active`.

## `cli.json`: where the current CLI is

`<state>/cli.json` = `{"v":1,"path":"<absolute path of the current binary>"}`,
`0600`, rewritten atomically by `install-service`, `apply-update` /
`ensure-service`, and at service start (only when the service runs the managed
copy in that state directory). The Hook App reads it to find the CLI;
`SHINPHONY_HOOK_CLI` overrides it.
