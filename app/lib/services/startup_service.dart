import 'dart:io';

import 'package:flutter/services.dart';

/// An AppImage runs from a temporary mount, so use the image file itself.
String get appLaunchPath =>
    Platform.environment['APPIMAGE'] ?? Platform.resolvedExecutable;

/// Manages OS auto-start registration for desktop platforms.
///
/// On Windows this delegates to the native runner via [channel] so registry
/// changes execute in-process without spawning a shell. On Linux it manages an
/// XDG `.desktop` entry under `$XDG_CONFIG_HOME/autostart`.
class StartupService {
  StartupService._({Directory? linuxAutostartDir})
    : _linuxAutostartDirOverride = linuxAutostartDir;

  /// Creates an instance with a custom Linux autostart directory for testing.
  StartupService.forTesting({Directory? linuxAutostartDir})
    : _linuxAutostartDirOverride = linuxAutostartDir;

  static const MethodChannel channel = MethodChannel(
    'dev.choriconnect/startup',
  );

  static final StartupService instance = StartupService._();

  final Directory? _linuxAutostartDirOverride;

  Future<bool?> isEnabled() async {
    if (Platform.isWindows) {
      try {
        return await channel.invokeMethod<bool>('isEnabled');
      } on MissingPluginException {
        // Expected in unit/widget tests without the Windows runner.
        return null;
      } catch (_) {
        return null;
      }
    }
    if (Platform.isLinux) {
      try {
        return await _linuxDesktopFile().exists();
      } catch (_) {
        return null;
      }
    }
    return null;
  }

  Future<void> setEnabled(bool enabled) async {
    if (Platform.isWindows) {
      try {
        await channel.invokeMethod<bool>('setEnabled', {'enabled': enabled});
      } on MissingPluginException {
        // Expected in unit/widget tests without the Windows runner.
      }
      return;
    }
    if (Platform.isLinux) {
      await setLinuxAutostart(enabled);
    }
  }

  /// Writes or removes the XDG autostart `.desktop` file on Linux (exposed for
  /// platform-independent unit testing as well).
  Future<void> setLinuxAutostart(bool enabled, {String? executablePath}) async {
    final file = _linuxDesktopFile();
    if (!enabled) {
      if (await file.exists()) {
        await file.delete();
      }
      return;
    }
    final exe = executablePath ?? appLaunchPath;
    final escapedExe = exe.replaceAll('"', '\\"');
    await file.parent.create(recursive: true);
    await file.writeAsString(
      '[Desktop Entry]\n'
      'Type=Application\n'
      'Name=chori\n'
      'Exec="$escapedExe"\n'
      'Terminal=false\n'
      'Categories=Network;\n'
      'X-GNOME-Autostart-enabled=true\n',
      flush: true,
    );
  }

  File _linuxDesktopFile() {
    if (_linuxAutostartDirOverride != null) {
      return File(
        '${_linuxAutostartDirOverride.path}${Platform.pathSeparator}chori-connect.desktop',
      );
    }
    final xdg = Platform.environment['XDG_CONFIG_HOME'];
    final home = Platform.environment['HOME'];
    final String configBase;
    if (xdg != null && xdg.isNotEmpty) {
      configBase = xdg;
    } else if (home != null && home.isNotEmpty) {
      configBase = '$home/.config';
    } else {
      configBase = Directory.systemTemp.path;
    }
    return File('$configBase/autostart/chori-connect.desktop');
  }
}
