import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:isolate';

import 'package:flutter/services.dart';

import '../models/models.dart';

const int kDefaultMaxBridges = 10;
const int kDefaultPingWorkers = 8;
const int kDefaultTcpConcurrency = 100;
const int kDefaultChainConcurrency = 10;
const int kDefaultSpeedWorkers = 1;
const int kDefaultPingTimeoutMs = 3200;
const int kDefaultSpeedTimeoutMs = 10000;
const int kDefaultProxyPort = 2020;
const bool kDefaultAllowLan = true;
const bool kDefaultRunAtStartup = false;
const CloseButtonBehavior kDefaultCloseBehavior =
    CloseButtonBehavior.minimizeToTray;

class AppSettingsData {
  const AppSettingsData({
    this.mainConfigUri = kDefaultMainConfigUri,
    this.bootstrapProxy = '',
    this.dnsServer = '1.1.1.1',
    this.maxWorkingChains = kDefaultMaxBridges,
    this.pingWorkers = kDefaultPingWorkers,
    this.tcpConcurrency = kDefaultTcpConcurrency,
    this.chainConcurrency = kDefaultChainConcurrency,
    this.speedWorkers = kDefaultSpeedWorkers,
    this.pingTimeoutMs = kDefaultPingTimeoutMs,
    this.speedTimeoutMs = kDefaultSpeedTimeoutMs,
    this.proxyPort = kDefaultProxyPort,
    this.allowLan = kDefaultAllowLan,
    this.runAtStartup = kDefaultRunAtStartup,
    this.closeBehavior = kDefaultCloseBehavior,
    this.routing = kDefaultIranDirectRouting,
    this.geoDataConfig = const GeoDataConfig(),
  });

  final String mainConfigUri;
  final String bootstrapProxy;
  final String dnsServer;
  final int maxWorkingChains;
  final int pingWorkers;
  final int tcpConcurrency;
  final int chainConcurrency;
  final int speedWorkers;
  final int pingTimeoutMs;
  final int speedTimeoutMs;
  final int proxyPort;
  final bool allowLan;
  final bool runAtStartup;
  final CloseButtonBehavior closeBehavior;
  final RoutingConfig routing;
  final GeoDataConfig geoDataConfig;

  AppSettingsData copyWith({
    String? mainConfigUri,
    String? bootstrapProxy,
    String? dnsServer,
    int? maxWorkingChains,
    int? pingWorkers,
    int? tcpConcurrency,
    int? chainConcurrency,
    int? speedWorkers,
    int? pingTimeoutMs,
    int? speedTimeoutMs,
    int? proxyPort,
    bool? allowLan,
    bool? runAtStartup,
    CloseButtonBehavior? closeBehavior,
    RoutingConfig? routing,
    GeoDataConfig? geoDataConfig,
  }) {
    return AppSettingsData(
      mainConfigUri: mainConfigUri ?? this.mainConfigUri,
      bootstrapProxy: bootstrapProxy ?? this.bootstrapProxy,
      dnsServer: dnsServer ?? this.dnsServer,
      maxWorkingChains: maxWorkingChains ?? this.maxWorkingChains,
      pingWorkers: pingWorkers ?? this.pingWorkers,
      tcpConcurrency: tcpConcurrency ?? this.tcpConcurrency,
      chainConcurrency: chainConcurrency ?? this.chainConcurrency,
      speedWorkers: speedWorkers ?? this.speedWorkers,
      pingTimeoutMs: pingTimeoutMs ?? this.pingTimeoutMs,
      speedTimeoutMs: speedTimeoutMs ?? this.speedTimeoutMs,
      proxyPort: proxyPort ?? this.proxyPort,
      allowLan: allowLan ?? this.allowLan,
      runAtStartup: runAtStartup ?? this.runAtStartup,
      closeBehavior: closeBehavior ?? this.closeBehavior,
      routing: routing ?? this.routing,
      geoDataConfig: geoDataConfig ?? this.geoDataConfig,
    );
  }

  factory AppSettingsData.fromJson(Map<String, dynamic> json) {
    final rawMax = (json['maxWorkingChains'] as num?)?.toInt();
    final rawTcp = (json['tcpConcurrency'] as num?)?.toInt();
    final rawChain = (json['chainConcurrency'] as num?)?.toInt();
    final rawWorkers = (json['pingWorkers'] as num?)?.toInt();
    final rawSpeedWorkers = (json['speedWorkers'] as num?)?.toInt();
    final rawTimeout = (json['pingTimeoutMs'] as num?)?.toInt();
    final rawSpeedTimeout = (json['speedTimeoutMs'] as num?)?.toInt();
    final rawPort = (json['proxyPort'] as num?)?.toInt();

    return AppSettingsData(
      mainConfigUri: _nonEmptyOr(
        json['mainConfigUri'] as String?,
        kDefaultMainConfigUri,
      ),
      bootstrapProxy: (json['bootstrapProxy'] as String?) ?? '',
      dnsServer: _nonEmptyOr(json['dnsServer'] as String?, '1.1.1.1'),
      maxWorkingChains: (rawMax != null && rawMax > 0)
          ? rawMax
          : kDefaultMaxBridges,
      pingWorkers: (rawWorkers != null && rawWorkers > 0)
          ? rawWorkers
          : kDefaultPingWorkers,
      tcpConcurrency: (rawTcp != null && rawTcp > 0)
          ? rawTcp
          : kDefaultTcpConcurrency,
      chainConcurrency: (rawChain != null && rawChain > 0)
          ? rawChain
          : kDefaultChainConcurrency,
      speedWorkers: (rawSpeedWorkers != null && rawSpeedWorkers > 0)
          ? rawSpeedWorkers
          : kDefaultSpeedWorkers,
      pingTimeoutMs: (rawTimeout != null && rawTimeout > 0)
          ? rawTimeout
          : kDefaultPingTimeoutMs,
      speedTimeoutMs: (rawSpeedTimeout != null && rawSpeedTimeout > 0)
          ? rawSpeedTimeout
          : kDefaultSpeedTimeoutMs,
      proxyPort: (rawPort != null && rawPort >= 1 && rawPort <= 65535)
          ? rawPort
          : kDefaultProxyPort,
      allowLan: (json['allowLan'] as bool?) ?? kDefaultAllowLan,
      runAtStartup: (json['runAtStartup'] as bool?) ?? kDefaultRunAtStartup,
      closeBehavior: CloseButtonBehavior.fromWire(
        json['closeBehavior'] as String?,
      ),
      routing: json['routing'] is Map<String, dynamic>
          ? RoutingConfig.fromJson(json['routing'] as Map<String, dynamic>)
          : RoutingConfig.defaultIranDirect(),
      geoDataConfig: json['geoDataConfig'] is Map<String, dynamic>
          ? GeoDataConfig.fromJson(
              json['geoDataConfig'] as Map<String, dynamic>,
            )
          : const GeoDataConfig(),
    );
  }

  Map<String, dynamic> toJson() => {
    'mainConfigUri': mainConfigUri,
    'bootstrapProxy': bootstrapProxy,
    'dnsServer': dnsServer,
    'maxWorkingChains': maxWorkingChains,
    'pingWorkers': pingWorkers,
    'tcpConcurrency': tcpConcurrency,
    'chainConcurrency': chainConcurrency,
    'speedWorkers': speedWorkers,
    'pingTimeoutMs': pingTimeoutMs,
    'speedTimeoutMs': speedTimeoutMs,
    'proxyPort': proxyPort,
    'allowLan': allowLan,
    'runAtStartup': runAtStartup,
    'closeBehavior': closeBehavior.wireValue,
    'routing': routing.toJson(),
    'geoDataConfig': geoDataConfig.toJson(),
  };

  static String _nonEmptyOr(String? v, String fallback) {
    final trimmed = v?.trim() ?? '';
    return trimmed.isEmpty ? fallback : trimmed;
  }
}

class AppStateData {
  const AppStateData({
    this.settings = const AppSettingsData(),
    this.bridges = const [],
    this.savedBridges = const [],
    this.cdnItems = const [],
    this.savedCdnItems = const [],
    this.fragmentItems = const [],
    this.savedFragmentItems = const [],
    this.selectedBridgeId = '',
    this.selectedCdnId = '',
    this.selectedFragmentId = '',
    this.selectedMode = TunnelMode.localProxy,
    this.selectedRouteMode = RouteMode.auto,
    this.autoPreferredKind = '',
    this.wasConnected = false,
    this.sortOrderFound = false,
    this.directSpeedBytesPerSec = 0,
    this.directSpeedTestedAt = 0,
  });

  final AppSettingsData settings;
  final List<ProxyChainItem> bridges;
  final List<ProxyChainItem> savedBridges;
  final List<ProxyChainItem> cdnItems;
  final List<ProxyChainItem> savedCdnItems;
  final List<ProxyChainItem> fragmentItems;
  final List<ProxyChainItem> savedFragmentItems;
  final String selectedBridgeId;
  final String selectedCdnId;
  final String selectedFragmentId;
  final TunnelMode selectedMode;
  final RouteMode selectedRouteMode;
  final String autoPreferredKind;
  final bool wasConnected;
  final bool sortOrderFound;
  final int directSpeedBytesPerSec;
  final int directSpeedTestedAt;

  AppStateData copyWith({
    AppSettingsData? settings,
    List<ProxyChainItem>? bridges,
    List<ProxyChainItem>? savedBridges,
    List<ProxyChainItem>? cdnItems,
    List<ProxyChainItem>? savedCdnItems,
    List<ProxyChainItem>? fragmentItems,
    List<ProxyChainItem>? savedFragmentItems,
    String? selectedBridgeId,
    String? selectedCdnId,
    String? selectedFragmentId,
    TunnelMode? selectedMode,
    RouteMode? selectedRouteMode,
    String? autoPreferredKind,
    bool? wasConnected,
    bool? sortOrderFound,
    int? directSpeedBytesPerSec,
    int? directSpeedTestedAt,
  }) {
    return AppStateData(
      settings: settings ?? this.settings,
      bridges: bridges ?? this.bridges,
      savedBridges: savedBridges ?? this.savedBridges,
      cdnItems: cdnItems ?? this.cdnItems,
      savedCdnItems: savedCdnItems ?? this.savedCdnItems,
      fragmentItems: fragmentItems ?? this.fragmentItems,
      savedFragmentItems: savedFragmentItems ?? this.savedFragmentItems,
      selectedBridgeId: selectedBridgeId ?? this.selectedBridgeId,
      selectedCdnId: selectedCdnId ?? this.selectedCdnId,
      selectedFragmentId: selectedFragmentId ?? this.selectedFragmentId,
      selectedMode: selectedMode ?? this.selectedMode,
      selectedRouteMode: selectedRouteMode ?? this.selectedRouteMode,
      autoPreferredKind: autoPreferredKind ?? this.autoPreferredKind,
      wasConnected: wasConnected ?? this.wasConnected,
      sortOrderFound: sortOrderFound ?? this.sortOrderFound,
      directSpeedBytesPerSec:
          directSpeedBytesPerSec ?? this.directSpeedBytesPerSec,
      directSpeedTestedAt: directSpeedTestedAt ?? this.directSpeedTestedAt,
    );
  }

  factory AppStateData.fromJson(Map<String, dynamic> json) {
    List<ProxyChainItem> parseItems(dynamic raw) {
      return raw is List
          ? raw
                .whereType<Map<String, dynamic>>()
                .map(ProxyChainItem.fromJson)
                .toList()
          : <ProxyChainItem>[];
    }

    final rawSettings = json['settings'];
    final settings = rawSettings is Map<String, dynamic>
        ? AppSettingsData.fromJson(rawSettings)
        : const AppSettingsData();
    // Version 1 files contain the old shared links. Drop them.
    final isOld = ((json['version'] as num?)?.toInt() ?? 1) < 2;
    return AppStateData(
      settings: isOld
          ? settings.copyWith(mainConfigUri: kDefaultMainConfigUri)
          : settings,
      bridges: parseItems(json['bridges']),
      savedBridges: parseItems(json['savedBridges']),
      cdnItems: isOld ? const [] : parseItems(json['cdnItems']),
      savedCdnItems: isOld ? const [] : parseItems(json['savedCdnItems']),
      fragmentItems: isOld ? const [] : parseItems(json['fragmentItems']),
      savedFragmentItems: isOld ? const [] : parseItems(json['savedFragmentItems']),
      selectedBridgeId: (json['selectedBridgeId'] as String?) ?? '',
      selectedCdnId: (json['selectedCdnId'] as String?) ?? '',
      selectedFragmentId: (json['selectedFragmentId'] as String?) ?? '',
      selectedMode: TunnelMode.fromWire(json['selectedMode'] as String?),
      selectedRouteMode: RouteMode.fromWire(
        json['selectedRouteMode'] as String?,
      ),
      autoPreferredKind: (json['autoPreferredKind'] as String?) ?? '',
      wasConnected: (json['wasConnected'] as bool?) ?? false,
      sortOrderFound: (json['sortOrderFound'] as bool?) ?? false,
      directSpeedBytesPerSec:
          (json['directSpeedBytesPerSec'] as num?)?.toInt() ?? 0,
      directSpeedTestedAt: (json['directSpeedTestedAt'] as num?)?.toInt() ?? 0,
    );
  }

  Map<String, dynamic> toJson() => {
    'version': 2,
    'settings': settings.toJson(),
    'bridges': bridges.map((b) => b.toJson()).toList(),
    'savedBridges': savedBridges.map((b) => b.toJson()).toList(),
    'cdnItems': cdnItems.map((c) => c.toJson()).toList(),
    'savedCdnItems': savedCdnItems.map((c) => c.toJson()).toList(),
    'fragmentItems': fragmentItems.map((f) => f.toJson()).toList(),
    'savedFragmentItems': savedFragmentItems.map((f) => f.toJson()).toList(),
    'selectedBridgeId': selectedBridgeId,
    'selectedCdnId': selectedCdnId,
    'selectedFragmentId': selectedFragmentId,
    'selectedMode': selectedMode.wireValue,
    'selectedRouteMode': selectedRouteMode.wireValue,
    'autoPreferredKind': autoPreferredKind,
    'wasConnected': wasConnected,
    'sortOrderFound': sortOrderFound,
    'directSpeedBytesPerSec': directSpeedBytesPerSec,
    'directSpeedTestedAt': directSpeedTestedAt,
  };
}

abstract class AppStorage {
  Future<AppStateData> load();
  Future<void> save(AppStateData state);
}

class MemoryAppStorage implements AppStorage {
  MemoryAppStorage([AppStateData? initial])
    : _state = initial ?? const AppStateData();

  AppStateData _state;

  @override
  Future<AppStateData> load() async => _state;

  @override
  Future<void> save(AppStateData state) async {
    _state = state;
  }
}

const MethodChannel _bridgeChannel = MethodChannel('dev.choriconnect/bridge');

/// The folder that holds state.json and activation.json.
Future<Directory> resolveAppDataDir() async {
  final sep = Platform.pathSeparator;
  final env = Platform.environment;
  String? nonEmpty(String? v) => (v == null || v.isEmpty) ? null : v;

  if (Platform.isWindows) {
    final appData = nonEmpty(env['APPDATA']);
    if (appData != null) return Directory('$appData${sep}ChoriConnect');
    final profile = nonEmpty(env['USERPROFILE']);
    if (profile != null) {
      return Directory('$profile${sep}AppData${sep}Roaming${sep}ChoriConnect');
    }
    return Directory(
      '${File(Platform.resolvedExecutable).parent.path}${sep}data',
    );
  }
  if (Platform.isLinux) {
    final xdg = nonEmpty(env['XDG_CONFIG_HOME']);
    if (xdg != null) return Directory('$xdg/chori-connect');
    final home = nonEmpty(env['HOME']);
    if (home != null) return Directory('$home/.config/chori-connect');
  }
  final temp = Directory('${Directory.systemTemp.path}${sep}chori-connect');
  if (!Platform.isAndroid) return temp;

  // The temp folder is a cache Android may wipe, so use the files folder.
  final filesDir = await _bridgeChannel.invokeMethod<String>('getFilesDir');
  final dir = Directory('$filesDir/chori-connect');
  final oldState = File('${temp.path}/state.json');
  final newState = File('${dir.path}/state.json');
  if (!await newState.exists() && await oldState.exists()) {
    await dir.create(recursive: true);
    await oldState.copy(newState.path);
    await oldState.delete();
  }
  return dir;
}

class FileAppStorage implements AppStorage {
  FileAppStorage({File? file}) : _fileOverride = file;

  final File? _fileOverride;
  AppStateData? _pendingState;
  Completer<void>? _drainCompleter;
  bool _draining = false;

  Future<File> _resolveStateFile() async {
    final override = _fileOverride;
    if (override != null) return override;
    final dir = await resolveAppDataDir();
    return File('${dir.path}${Platform.pathSeparator}state.json');
  }

  @override
  Future<AppStateData> load() async {
    try {
      final file = await _resolveStateFile();
      if (!await file.exists()) {
        return const AppStateData();
      }
      final raw = await file.readAsString();
      if (raw.trim().isEmpty) {
        return const AppStateData();
      }
      final decoded = jsonDecode(raw);
      if (decoded is! Map<String, dynamic>) {
        return const AppStateData();
      }
      return AppStateData.fromJson(decoded);
    } catch (_) {
      return const AppStateData();
    }
  }

  @override
  Future<void> save(AppStateData state) {
    // Coalesce rapid updates so only the latest state is serialized and flushed.
    _pendingState = state;
    final completer = _drainCompleter ??= Completer<void>();
    if (!_draining) {
      _draining = true;
      unawaited(_drainWrites());
    }
    return completer.future;
  }

  Future<void> _drainWrites() async {
    try {
      while (_pendingState != null) {
        final next = _pendingState!;
        _pendingState = null;
        try {
          await _writeNow(next);
        } catch (_) {}
      }
    } finally {
      _draining = false;
      final c = _drainCompleter;
      _drainCompleter = null;
      if (c != null && !c.isCompleted) {
        c.complete();
      }
      if (_pendingState != null && !_draining) {
        _draining = true;
        _drainCompleter = Completer<void>();
        unawaited(_drainWrites());
      }
    }
  }

  Future<void> _writeNow(AppStateData state) async {
    final file = await _resolveStateFile();
    final path = file.path;
    final payload = state.toJson();
    await Isolate.run(() async {
      final target = File(path);
      await target.parent.create(recursive: true);
      final tmp = File('$path.tmp');
      final encoded = jsonEncode(payload);
      await tmp.writeAsString(encoded, flush: true);
      await tmp.rename(path);
    });
  }
}
