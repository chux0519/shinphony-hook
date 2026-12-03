// The 0.5-style tray/window API, kept by these packages as a bridge.
// ignore_for_file: deprecated_member_use
import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:tray_manager/legacy.dart';
import 'package:window_manager/legacy.dart';

import 'src/app.dart';
import 'src/app_quit.dart';
import 'src/cli_locator.dart';
import 'src/hook_cli.dart';
import 'src/hook_model.dart';
import 'src/login_item.dart';
import 'src/screen_host.dart';
import 'src/state_dir.dart';

/// How often the window's numbers are refreshed from the CLI.
const refreshEvery = Duration(seconds: 10);

Future<void> main(List<String> args) async {
  WidgetsFlutterBinding.ensureInitialized();
  await windowManager.ensureInitialized();

  final stateDir = resolveStateDir(args, Platform.environment, platformHome(), windows: Platform.isWindows);

  final cli = locateHookCli(
      env: Platform.environment,
      stateDir: stateDir,
      windows: Platform.isWindows,
      serviceDefinition: platformServiceDefinition);
  final host = await MethodChannelScreenHost.connect();
  final model = HookModel(cli == null ? null : HookCli(cli, stateDir: stateDir),
      host: host, login: platformLoginItem(), macos: Platform.isMacOS);
  unawaited(model.refresh());
  Timer.periodic(refreshEvery, (_) => model.refresh());

  await windowManager.waitUntilReadyToShow(
    const WindowOptions(
      size: Size(760, 520),
      minimumSize: Size(620, 420),
      title: 'Shinphony Hook',
      center: true,
      skipTaskbar: false,
    ),
    () async {
      // Closing the window keeps the app in the menu bar / tray.
      await windowManager.setPreventClose(true);
      // Started at login: only the menu bar / tray icon.
      if (launchedInBackground(args)) return;
      await windowManager.show();
      await windowManager.focus();
    },
  );
  await _Tray(model).install();
  runApp(HookApp(model: model));
}

class _Tray with TrayListener, WindowListener {
  final HookModel model;
  _Tray(this.model);

  Future<void> install() async {
    await trayManager.setIcon(
      Platform.isMacOS
          ? 'assets/tray/tray_template.png'
          : Platform.isWindows
              ? 'assets/tray/tray.ico'
              : 'assets/tray/tray.png',
      isTemplate: Platform.isMacOS,
    );
    await trayManager.setToolTip('Shinphony Hook');
    await trayManager.setContextMenu(Menu(items: [
      MenuItem(key: 'open', label: 'Open Shinphony Hook', onClick: (_) => _show()),
      MenuItem.separator(),
      MenuItem(key: 'quit', label: 'Quit', onClick: (_) => _quit()),
    ]));
    trayManager.addListener(this);
    windowManager.addListener(this);
  }

  Future<void> _show() async {
    await windowManager.show();
    await windowManager.focus();
    unawaited(model.refresh());
  }

  Future<void> _quit() => AppQuit(
        macos: Platform.isMacOS,
        removeTray: trayManager.destroy,
        closeWindow: () async {
          await windowManager.setPreventClose(false);
          await windowManager.destroy();
        },
        hardExit: () => exit(0),
      ).quit();

  @override
  void onTrayIconMouseDown() => trayManager.popUpContextMenu();

  @override
  void onTrayIconRightMouseDown() => trayManager.popUpContextMenu();

  @override
  void onWindowClose() => windowManager.hide();
}
