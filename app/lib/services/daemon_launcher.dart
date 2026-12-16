import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';

import '../models/models.dart';
import 'activation.dart';
import 'core_client.dart';
import 'desktop_tray.dart';
import 'startup_service.dart';

class DaemonLauncher {
  static const MethodChannel _androidChannel = MethodChannel(
    'dev.choriconnect/bridge',
  );

  Process? _process;
  StreamSubscription<String>? _stdoutSub;
  StreamSubscription<String>? _stderrSub;

  bool get isAndroid => Platform.isAndroid;

  Future<DaemonEndpoint> start() async {
    if (Platform.isAndroid) {
      final raw = await _androidChannel.invokeMethod<String>('startDaemon');
      if (raw == null || raw.isEmpty) {
        throw StateError('Android bridge returned empty daemon metadata');
      }
      final map = jsonDecode(raw) as Map<String, dynamic>;
      return DaemonEndpoint(
        port: (map['port'] as num).toInt(),
        token: map['token'] as String,
      );
    }

    await stop();

    final exePath = _findCoreExecutable();
    if (exePath == null) {
      throw StateError(
        'Could not locate core daemon executable (chori-core.exe / chori-core).',
      );
    }

    final proc = await Process.start(exePath, const [
      '--addr',
      '127.0.0.1:0',
      '--watch-stdin',
    ], workingDirectory: File(exePath).parent.path);
    _process = proc;

    final ready = Completer<DaemonEndpoint>();
    final stderrLines = <String>[];

    _stdoutSub = proc.stdout
        .transform(utf8.decoder)
        .transform(const LineSplitter())
        .listen(
          (line) {
            if (!ready.isCompleted && line.startsWith('CHORI_READY ')) {
              try {
                final map = jsonDecode(
                  line.substring('CHORI_READY '.length),
                ) as Map<String, dynamic>;
                ready.complete(
                  DaemonEndpoint(
                    port: (map['port'] as num).toInt(),
                    token: map['token'] as String,
                  ),
                );
              } catch (e) {
                ready.completeError(
                  StateError('Invalid chori-core handshake: $e'),
                );
              }
            }
          },
          onError: (Object err) {
            if (!ready.isCompleted) {
              ready.completeError(err);
            }
          },
        );

    _stderrSub = proc.stderr
        .transform(utf8.decoder)
        .transform(const LineSplitter())
        .listen((line) {
          if (stderrLines.length < 20) {
            stderrLines.add(line);
          }
        });

    unawaited(
      proc.exitCode.then((code) {
        if (!ready.isCompleted) {
          final details = stderrLines.isEmpty
              ? ''
              : ': ${stderrLines.join(' | ')}';
          ready.completeError(
            StateError('chori-core exited early with code $code$details'),
          );
        }
        if (identical(_process, proc)) {
          _process = null;
        }
      }),
    );

    try {
      return await ready.future.timeout(
        const Duration(seconds: 12),
        onTimeout: () {
          throw TimeoutException('Timed out waiting for chori-core startup');
        },
      );
    } catch (_) {
      await stop();
      rethrow;
    }
  }

  Future<EngineStatus> connectAndroidVpn({
    required ProxyChainItem chain,
    required TunnelMode mode,
    required String mainConfigUri,
    bool direct = false,
    int proxyPort = 2020,
    bool allowLan = true,
    String dnsServer = '1.1.1.1',
    RoutingConfig? routing,
  }) async {
    final reqJson = jsonEncode({
      'chainId': chain.hop.id,
      'hop': chain.hop.toJson(),
      'mainConfigUri': ActiveConfigs.resolve(mainConfigUri),
      'mode': mode.wireValue,
      'direct': direct,
      'socksPort': proxyPort,
      'httpPort': proxyPort,
      'allowLan': allowLan,
      'tunName': 'chori0',
      'dnsServer': dnsServer,
      if (routing != null) 'routing': routing.toJson(),
    });
    final raw = await _androidChannel.invokeMethod<String>('connectVpn', {
      'requestJson': reqJson,
    });
    if (raw == null || raw.isEmpty) {
      throw StateError('Android VPN start returned empty status');
    }
    return EngineStatus.fromJson(jsonDecode(raw) as Map<String, dynamic>);
  }

  Future<void> disconnectAndroidVpn() async {
    await _androidChannel.invokeMethod('disconnectVpn');
  }

  Future<bool> relaunchElevated() async {
    final exe = appLaunchPath;
    if (Platform.isWindows) {
      await stop();
      final res = await Process.run('powershell', [
        '-NoProfile',
        '-Command',
        'Start-Process -FilePath "${exe.replaceAll('"', '`"')}" -ArgumentList "--relaunch" -Verb RunAs',
      ]);
      if (res.exitCode == 0) {
        await DesktopTrayService.instance.removeTrayIcon();
        exit(0);
      }
      return false;
    }
    if (Platform.isLinux) {
      await stop();
      await Process.start('pkexec', [exe], mode: ProcessStartMode.detached);
      exit(0);
    }
    return false;
  }

  Future<void> stop() async {
    final proc = _process;
    _process = null;
    await _stdoutSub?.cancel();
    _stdoutSub = null;
    await _stderrSub?.cancel();
    _stderrSub = null;
    if (proc == null) return;

    try {
      await proc.stdin.close();
    } catch (_) {}

    try {
      await proc.exitCode.timeout(const Duration(seconds: 2));
    } catch (_) {
      proc.kill(ProcessSignal.sigterm);
      try {
        await proc.exitCode.timeout(const Duration(seconds: 1));
      } catch (_) {
        proc.kill(ProcessSignal.sigkill);
      }
    }
  }

  String? _findCoreExecutable() {
    final exeName = Platform.isWindows ? 'chori-core.exe' : 'chori-core';
    final exeDir = File(Platform.resolvedExecutable).parent.path;
    final candidates = [
      '$exeDir${Platform.pathSeparator}$exeName',
      '$exeDir${Platform.pathSeparator}bin${Platform.pathSeparator}$exeName',
      '${Directory.current.path}${Platform.pathSeparator}core${Platform.pathSeparator}build${Platform.pathSeparator}$exeName',
      '${Directory.current.parent.path}${Platform.pathSeparator}core${Platform.pathSeparator}build${Platform.pathSeparator}$exeName',
    ];
    for (final path in candidates) {
      if (File(path).existsSync()) {
        return path;
      }
    }
    return null;
  }
}
