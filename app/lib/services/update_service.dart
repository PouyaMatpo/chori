import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

import 'app_storage.dart';

/// Empty in local builds, which turns updates off.
const String kAppVersion = String.fromEnvironment('CHORI_VERSION');
const String _kReleasesUrl = 'https://github.com/shayandrg/chori/releases';

/// Downloads new releases in the background and installs them on request.
class UpdateService {
  UpdateService({
    required this.proxyPort,
    this.version = kAppVersion,
    this.releasesUrl = _kReleasesUrl,
    Directory? dir,
    String? platform,
  }) : _dirOverride = dir,
       _platform = platform ?? Platform.operatingSystem;

  static const _bridge = MethodChannel('dev.choriconnect/bridge');

  /// Local proxy port while connected, otherwise null.
  final int? Function() proxyPort;
  final String version;
  final String releasesUrl;
  final Directory? _dirOverride;
  final String _platform;

  final ValueNotifier<bool> ready = ValueNotifier(false);
  String? _readyVersion;
  Timer? _timer;
  File? _file;
  bool _checking = false;
  bool _disposed = false;

  /// Version string of the downloaded update once [ready] is true.
  String? get readyVersion => _readyVersion;

  bool get _enabled =>
      version.isNotEmpty &&
      (_platform != 'linux' || Platform.environment['APPIMAGE'] != null);

  void start() {
    if (!_enabled) return;
    unawaited(check());
    _timer = Timer.periodic(const Duration(hours: 1), (_) => check());
  }

  void dispose() {
    _disposed = true;
    _timer?.cancel();
    ready.dispose();
  }

  /// Network errors are ignored; the next check resumes the download.
  Future<void> check() async {
    if (version.isEmpty || _checking || _disposed) return;
    _checking = true;
    final http = HttpClient()
      ..connectionTimeout = const Duration(seconds: 15)
      ..findProxy = (_) {
        final port = proxyPort();
        return port == null ? 'DIRECT' : 'PROXY 127.0.0.1:$port; DIRECT';
      };
    try {
      final res = await _get(
        http,
        Uri.parse('$releasesUrl/latest/download/latest.json'),
      );
      if (res.statusCode != 200) return;
      final manifest = jsonDecode(
        await res.transform(utf8.decoder).join(),
      ) as Map<String, dynamic>;
      final latest = manifest['version'] as String;
      final entry = (manifest['files'] as Map<String, dynamic>)[_platform];
      if (entry == null || !isNewer(latest, version)) return;
      final file = await _download(
        http,
        latest,
        entry['name'] as String,
        entry['sha256'] as String,
      );
      if (file == null || _disposed) return;
      _file = file;
      _readyVersion = latest;
      ready.value = true;
    } catch (_) {
    } finally {
      http.close(force: true);
      _checking = false;
    }
  }

  Future<HttpClientResponse> _get(HttpClient http, Uri uri, [int from = 0]) async {
    final req = await http.getUrl(uri);
    if (from > 0) req.headers.set(HttpHeaders.rangeHeader, 'bytes=$from-');
    return req.close().timeout(const Duration(seconds: 30));
  }

  Future<File?> _download(
    HttpClient http,
    String latest,
    String name,
    String hash,
  ) async {
    final base = _dirOverride ?? await resolveAppDataDir();
    final dir = Directory('${base.path}${Platform.pathSeparator}updates');
    await dir.create(recursive: true);
    final file = File('${dir.path}${Platform.pathSeparator}$latest-$name');
    final part = File('${file.path}.part');
    await for (final old in dir.list()) {
      if (old.path != file.path && old.path != part.path) {
        try {
          await old.delete(recursive: true);
        } catch (_) {}
      }
    }
    if (await file.exists()) {
      if (await _hashOf(file) == hash) return file;
      await file.delete();
    }

    final have = await part.exists() ? await part.length() : 0;
    final res = await _get(
      http,
      Uri.parse('$releasesUrl/download/v$latest/$name'),
      have,
    );
    if (res.statusCode == 200 || res.statusCode == 206) {
      final sink = part.openWrite(
        mode: res.statusCode == 206 ? FileMode.append : FileMode.write,
      );
      try {
        await sink.addStream(res.timeout(const Duration(seconds: 60)));
      } finally {
        await sink.close();
      }
    } else if (res.statusCode != HttpStatus.requestedRangeNotSatisfiable) {
      return null;
    }
    if (await _hashOf(part) != hash) {
      await part.delete();
      return null;
    }
    return part.rename(file.path);
  }

  Future<String> _hashOf(File file) async =>
      (await sha256.bind(file.openRead()).first).toString();

  /// Installs the downloaded update. On desktop [quit] stops the app first and
  /// this call never returns.
  Future<void> install({required Future<void> Function() quit}) async {
    final file = _file!;
    if (Platform.isAndroid) {
      await _bridge.invokeMethod<bool>('installApk', {'path': file.path});
      return;
    }
    if (Platform.isWindows) {
      // The installer waits for this process to exit, then reopens the app.
      await Process.start(file.path, [
        '/VERYSILENT',
        '/SUPPRESSMSGBOXES',
        '/NORESTART',
        '/DIR=${File(Platform.resolvedExecutable).parent.path}',
      ], mode: ProcessStartMode.detached);
      await quit();
      exit(0);
    }
    final image = Platform.environment['APPIMAGE']!;
    final next = await file.copy('$image.new');
    final chmod = await Process.run('chmod', ['755', next.path]);
    if (chmod.exitCode != 0) throw const FileSystemException('chmod failed');
    await next.rename(image);
    await quit();
    await Process.start(image, const [], mode: ProcessStartMode.detached);
    exit(0);
  }

  static bool isNewer(String a, String b) {
    final x = a.split('.').map(int.parse).toList();
    final y = b.split('.').map(int.parse).toList();
    for (var i = 0; i < 3; i++) {
      if (x[i] != y[i]) return x[i] > y[i];
    }
    return false;
  }
}
