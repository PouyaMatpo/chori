import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';

import '../models/models.dart';
import 'app_storage.dart';

/// Set at build time from private/build.json.
const String kActivationUrl = String.fromEnvironment('CHORI_ACTIVATION_URL');

enum ActivationFailure { invalid, disabled, network }

class ActivationException implements Exception {
  const ActivationException(this.failure);
  final ActivationFailure failure;

  String get message => switch (failure) {
    ActivationFailure.invalid =>
      'This code is not valid. Check it and try again.',
    ActivationFailure.disabled =>
      'Your user is disabled. Message the channel admin.',
    ActivationFailure.network =>
      'Could not check the code. Check your internet and try again.',
  };

  @override
  String toString() => message;
}

class ActivationData {
  const ActivationData({
    required this.code,
    this.name = '',
    this.cloudflare = '',
    this.fastly = '',
    this.cloudflareAddresses = const [],
    this.fastlyAddresses = const [],
    this.needsScanReset = false,
  });

  final String code;
  final String name;
  final String cloudflare;
  final String fastly;
  final List<String> cloudflareAddresses;
  final List<String> fastlyAddresses;

  /// Saved scan results contain the old links and must be dropped once.
  final bool needsScanReset;

  bool sameLinks(ActivationData other) =>
      cloudflare == other.cloudflare && fastly == other.fastly;

  ActivationData withScanReset(bool value) => ActivationData(
    code: code,
    name: name,
    cloudflare: cloudflare,
    fastly: fastly,
    cloudflareAddresses: cloudflareAddresses,
    fastlyAddresses: fastlyAddresses,
    needsScanReset: value,
  );

  ActivationData withName(String value) => ActivationData(
    code: code,
    name: value,
    cloudflare: cloudflare,
    fastly: fastly,
    cloudflareAddresses: cloudflareAddresses,
    fastlyAddresses: fastlyAddresses,
    needsScanReset: needsScanReset,
  );

  factory ActivationData.fromJson(Map<String, dynamic> json) {
    List<String> strings(dynamic raw) =>
        raw is List ? raw.whereType<String>().toList() : const [];
    return ActivationData(
      code: (json['code'] as String?) ?? '',
      name: (json['name'] as String?) ?? '',
      cloudflare: (json['cloudflare'] as String?) ?? '',
      fastly: (json['fastly'] as String?) ?? '',
      cloudflareAddresses: strings(json['cloudflareAddresses']),
      fastlyAddresses: strings(json['fastlyAddresses']),
      needsScanReset: (json['needsScanReset'] as bool?) ?? false,
    );
  }

  Map<String, dynamic> toJson() => {
    'code': code,
    'name': name,
    'cloudflare': cloudflare,
    'fastly': fastly,
    'cloudflareAddresses': cloudflareAddresses,
    'fastlyAddresses': fastlyAddresses,
    'needsScanReset': needsScanReset,
  };
}

/// The links this run of the app uses. Set once by ActivationGate.
class ActiveConfigs {
  static ActivationData? _current;
  static final ValueNotifier<String> nameNotifier = ValueNotifier<String>('');

  static ActivationData? get current => _current;
  static set current(ActivationData? value) {
    _current = value;
    nameNotifier.value = value?.name.trim() ?? '';
  }

  static void updateName(String name) {
    final cur = _current;
    if (cur != null && cur.name != name) {
      _current = cur.withName(name);
    }
    nameNotifier.value = name.trim();
  }

  static bool disabled = false;

  /// Turns a preset token into the real link. Custom links pass through.
  static String resolve(String uri) => switch (uri.trim()) {
    '' || kCloudflareMainConfigUri => current?.cloudflare ?? '',
    kFastlyMainConfigUri => current?.fastly ?? '',
    final custom => custom,
  };
}

class ActivationService {
  ActivationService({this.url = kActivationUrl, File? file})
    : _fileOverride = file;

  final String url;
  final File? _fileOverride;

  Future<File> _file() async {
    final override = _fileOverride;
    if (override != null) return override;
    final dir = await resolveAppDataDir();
    return File('${dir.path}${Platform.pathSeparator}activation.json');
  }

  Future<ActivationData?> load() async {
    try {
      final file = await _file();
      if (!await file.exists()) return null;
      final data = ActivationData.fromJson(
        jsonDecode(await file.readAsString()) as Map<String, dynamic>,
      );
      final hasLink = data.cloudflare.isNotEmpty || data.fastly.isNotEmpty;
      return data.code.isNotEmpty && hasLink ? data : null;
    } catch (_) {
      return null;
    }
  }

  Future<void> save(ActivationData data) async {
    final file = await _file();
    await file.parent.create(recursive: true);
    final tmp = File('${file.path}.tmp');
    await tmp.writeAsString(jsonEncode(data.toJson()), flush: true);
    await tmp.rename(file.path);
  }

  Future<void> clear() async {
    final file = await _file();
    if (await file.exists()) await file.delete();
  }

  /// Asks the server for the links. Throws [ActivationException].
  Future<ActivationData> fetch(String rawCode) => _fetch(
    rawCode,
    maxAttempts: 3,
    timeout: const Duration(seconds: 30),
  );

  /// Fast single-attempt check used before connecting. Throws [ActivationException].
  Future<ActivationData> checkStatus(String rawCode) => _fetch(
    rawCode,
    maxAttempts: 1,
    timeout: const Duration(seconds: 5),
  );

  /// Normalizes an 8-character readable code or legacy 32-character hex code.
  /// Returns null if the format is invalid.
  static String? normalizeCode(String rawCode) {
    final compact = rawCode.replaceAll(RegExp(r'[\s-]+'), '');
    if (RegExp(r'^[2-9A-HJ-NP-Za-hj-np-z]{8}$').hasMatch(compact)) {
      return compact.toUpperCase();
    }
    if (RegExp(r'^[0-9a-fA-F]{32}$').hasMatch(compact)) {
      return compact.toLowerCase();
    }
    return null;
  }

  Future<ActivationData> _fetch(
    String rawCode, {
    required int maxAttempts,
    required Duration timeout,
  }) async {
    final code = normalizeCode(rawCode);
    if (code == null) {
      throw const ActivationException(ActivationFailure.invalid);
    }
    for (var attempt = 0; attempt < maxAttempts; attempt++) {
      if (attempt > 0) await Future<void>.delayed(const Duration(seconds: 1));
      Map<String, dynamic> json;
      try {
        json = await _post(code).timeout(timeout);
      } catch (_) {
        continue;
      }
      if (json['ok'] == true) {
        return ActivationData.fromJson({...json, 'code': code});
      }
      if (json['error'] == 'invalid') {
        throw const ActivationException(ActivationFailure.invalid);
      }
      if (json['error'] == 'disabled') {
        throw const ActivationException(ActivationFailure.disabled);
      }
    }
    throw const ActivationException(ActivationFailure.network);
  }

  /// Apps Script answers a POST with a 302 that must be followed with a GET.
  Future<Map<String, dynamic>> _post(String code) async {
    final http = HttpClient()..connectionTimeout = const Duration(seconds: 12);
    try {
      var uri = Uri.parse(url);
      var request = await http.postUrl(uri);
      request.followRedirects = false;
      request.headers.contentType = ContentType.json;
      request.write(jsonEncode({'code': code}));
      var response = await request.close();
      // response.isRedirect is false for a POST answered with 302.
      const redirects = {301, 302, 303, 307, 308};
      for (
        var hop = 0;
        hop < 5 && redirects.contains(response.statusCode);
        hop++
      ) {
        final location = response.headers.value(HttpHeaders.locationHeader);
        await response.drain<void>();
        if (location == null) throw const HttpException('missing location');
        uri = uri.resolve(location);
        request = await http.getUrl(uri);
        request.followRedirects = false;
        response = await request.close();
      }
      final body = await response.transform(utf8.decoder).join();
      if (response.statusCode != 200) {
        throw HttpException('HTTP ${response.statusCode}');
      }
      return jsonDecode(body) as Map<String, dynamic>;
    } finally {
      http.close(force: true);
    }
  }
}
