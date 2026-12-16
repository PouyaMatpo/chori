import 'dart:async';
import 'dart:convert';
import 'dart:io';

import '../models/models.dart';
import 'activation.dart';

class CoreApiException implements Exception {
  const CoreApiException(this.message);
  final String message;

  @override
  String toString() => message;
}

class DaemonEndpoint {
  const DaemonEndpoint({required this.port, required this.token});
  final int port;
  final String token;
}

class CoreClient {
  CoreClient(this.endpoint)
    : _http = HttpClient()..connectionTimeout = const Duration(seconds: 5);

  final DaemonEndpoint endpoint;
  final HttpClient _http;
  HttpClient? _sseHttp;
  StreamSubscription<String>? _sseSub;
  Timer? _sseReconnectTimer;
  bool _disposed = false;
  bool _listening = false;
  int _sseRetryAttempt = 0;

  Uri _uri(String path, [Map<String, String>? query]) {
    return Uri(
      scheme: 'http',
      host: '127.0.0.1',
      port: endpoint.port,
      path: path,
      queryParameters: query,
    );
  }

  Future<Map<String, dynamic>> _request(
    String method,
    String path, {
    Map<String, dynamic>? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 15),
  }) async {
    Future<Map<String, dynamic>> exec() async {
      final req = await _http.openUrl(method, _uri(path, query));
      req.headers.set('Authorization', 'Bearer ${endpoint.token}');
      req.headers.set('Content-Type', 'application/json; charset=utf-8');
      if (body != null) {
        final bytes = utf8.encode(jsonEncode(body));
        req.contentLength = bytes.length;
        req.add(bytes);
      }
      final resp = await req.close();
      final raw = await resp.transform(utf8.decoder).join();
      final decoded = raw.isNotEmpty
          ? (jsonDecode(raw) as Map<String, dynamic>)
          : <String, dynamic>{};
      if (resp.statusCode >= 400) {
        throw CoreApiException(
          (decoded['error'] as String?) ?? 'HTTP ${resp.statusCode}',
        );
      }
      return decoded;
    }

    return exec().timeout(
      timeout,
      onTimeout: () => throw const CoreApiException('Request timed out'),
    );
  }

  Future<EngineStatus> getStatus() async {
    final json = await _request('GET', '/api/status');
    return EngineStatus.fromJson(json);
  }

  Future<ConfigNode> parseMainConfig(String uri) async {
    final json = await _request('GET', '/api/main-config', query: {'uri': ActiveConfigs.resolve(uri)});
    return ConfigNode.fromJson(json);
  }

  Future<void> startScan({
    required String sourceUrl,
    required String mainConfigUri,
    String rawContent = '',
    String bootstrapProxy = '',
    int maxWorkingChains = 0,
    int pingWorkers = 8,
    int pingConcurrency = 0,
    int tcpConcurrency = 0,
    int chainConcurrency = 0,
    int speedWorkers = 1,
    int pingTimeoutMs = 0,
    int speedTimeoutMs = 0,
    int directSpeedBytesPerSec = 0,
    List<ProxyChainItem> items = const [],
  }) async {
    await _request(
      'POST',
      '/api/scan/start',
      body: {
        'sourceUrl': sourceUrl,
        'mainConfigUri': ActiveConfigs.resolve(mainConfigUri),
        if (rawContent.trim().isNotEmpty) 'rawContent': rawContent,
        if (bootstrapProxy.trim().isNotEmpty) 'bootstrapProxy': bootstrapProxy,
        if (maxWorkingChains > 0) 'maxWorkingChains': maxWorkingChains,
        if (pingWorkers > 0) 'pingWorkers': pingWorkers,
        if (pingConcurrency > 0) 'pingConcurrency': pingConcurrency,
        if (tcpConcurrency > 0) 'tcpConcurrency': tcpConcurrency,
        if (chainConcurrency > 0) 'chainConcurrency': chainConcurrency,
        if (speedWorkers > 0) 'speedWorkers': speedWorkers,
        if (pingTimeoutMs > 0) 'pingTimeoutMs': pingTimeoutMs,
        if (speedTimeoutMs > 0) 'speedTimeoutMs': speedTimeoutMs,
        if (directSpeedBytesPerSec > 0)
          'directSpeedBytesPerSec': directSpeedBytesPerSec,
        if (items.isNotEmpty) 'items': items.map((e) => e.toJson()).toList(),
      },
    );
  }

  Future<void> stopScan() async {
    await _request('POST', '/api/scan/stop');
  }

  Future<void> startCdnScan({
    int pingWorkers = 8,
    int speedWorkers = 1,
    int pingTimeoutMs = 0,
    int speedTimeoutMs = 0,
    List<ProxyChainItem> items = const [],
  }) async {
    await _request(
      'POST',
      '/api/cdn-scan/start',
      body: {
        'cloudflareUri': ActiveConfigs.resolve(kCloudflareMainConfigUri),
        'fastlyUri': ActiveConfigs.resolve(kFastlyMainConfigUri),
        'cloudflareAddresses':
            ActiveConfigs.current?.cloudflareAddresses ?? const <String>[],
        'fastlyAddresses':
            ActiveConfigs.current?.fastlyAddresses ?? const <String>[],
        if (pingWorkers > 0) 'pingWorkers': pingWorkers,
        if (speedWorkers > 0) 'speedWorkers': speedWorkers,
        if (pingTimeoutMs > 0) 'pingTimeoutMs': pingTimeoutMs,
        if (speedTimeoutMs > 0) 'speedTimeoutMs': speedTimeoutMs,
        if (items.isNotEmpty) 'items': items.map((e) => e.toJson()).toList(),
      },
    );
  }

  Future<void> stopCdnScan() async {
    await _request('POST', '/api/cdn-scan/stop');
  }

  Future<void> startFragmentScan({
    int pingWorkers = 1,
    int speedWorkers = 1,
    int pingTimeoutMs = 0,
    int speedTimeoutMs = 0,
    String layer = '',
    List<ProxyChainItem> items = const [],
  }) async {
    await _request(
      'POST',
      '/api/fragment-scan/start',
      body: {
        'cloudflareUri': ActiveConfigs.resolve(kCloudflareMainConfigUri),
        'addresses':
            ActiveConfigs.current?.cloudflareAddresses ?? const <String>[],
        if (pingWorkers > 0) 'pingWorkers': pingWorkers,
        if (speedWorkers > 0) 'speedWorkers': speedWorkers,
        if (pingTimeoutMs > 0) 'pingTimeoutMs': pingTimeoutMs,
        if (speedTimeoutMs > 0) 'speedTimeoutMs': speedTimeoutMs,
        if (layer.trim().isNotEmpty) 'layer': layer.trim(),
        if (items.isNotEmpty) 'items': items.map((e) => e.toJson()).toList(),
      },
    );
  }

  Future<void> stopFragmentScan() async {
    await _request('POST', '/api/fragment-scan/stop');
  }

  Future<void> startDirectSpeedTest({int speedTimeoutMs = 0}) async {
    await _request(
      'POST',
      '/api/speedtest/start',
      body: {if (speedTimeoutMs > 0) 'speedTimeoutMs': speedTimeoutMs},
    );
  }

  Future<void> stopDirectSpeedTest() async {
    await _request('POST', '/api/speedtest/stop');
  }

  Future<void> startSavedRetest({
    required List<ProxyChainItem> items,
    required String mainConfigUri,
    int pingWorkers = 8,
    int speedWorkers = 1,
    int pingTimeoutMs = 0,
    int speedTimeoutMs = 0,
  }) async {
    await _request(
      'POST',
      '/api/saved-retest/start',
      body: {
        'items': items.map((e) => e.toJson()).toList(),
        'mainConfigUri': ActiveConfigs.resolve(mainConfigUri),
        if (pingWorkers > 0) 'pingWorkers': pingWorkers,
        if (speedWorkers > 0) 'speedWorkers': speedWorkers,
        if (pingTimeoutMs > 0) 'pingTimeoutMs': pingTimeoutMs,
        if (speedTimeoutMs > 0) 'speedTimeoutMs': speedTimeoutMs,
      },
    );
  }

  Future<void> stopSavedRetest() async {
    await _request('POST', '/api/saved-retest/stop');
  }

  Future<EngineStatus> connect({
    required ProxyChainItem chain,
    required TunnelMode mode,
    required String mainConfigUri,
    bool direct = false,
    int proxyPort = 2020,
    bool allowLan = true,
    String dnsServer = '1.1.1.1',
    RoutingConfig? routing,
  }) async {
    final json = await _request(
      'POST',
      '/api/connect',
      // The first VPN connection also installs the driver.
      timeout: const Duration(seconds: 90),
      body: {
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
      },
    );
    return EngineStatus.fromJson(json);
  }

  Future<EngineStatus> disconnect() async {
    final json = await _request('POST', '/api/disconnect');
    return EngineStatus.fromJson(json);
  }

  Future<void> shutdown({int? proxyPort}) async {
    await _request(
      'POST',
      '/api/shutdown',
      body: (proxyPort != null && proxyPort > 0)
          ? {'proxyPort': proxyPort}
          : null,
      timeout: const Duration(seconds: 8),
    );
  }

  Future<void> reconcileSystemProxy({
    required bool expectSystemProxy,
    required int proxyPort,
  }) async {
    await _request(
      'POST',
      '/api/sysproxy/reconcile',
      body: {
        'expectSystemProxy': expectSystemProxy,
        'proxyPort': proxyPort,
      },
    );
  }

  Future<PortFreeResult> freePort({
    required int port,
    bool allowLan = true,
    bool kill = true,
  }) async {
    final json = await _request(
      'POST',
      '/api/port/free',
      body: {'port': port, 'allowLan': allowLan, 'kill': kill},
    );
    return PortFreeResult.fromJson(json);
  }

  Future<GeoDataStatus> getGeoDataStatus() async {
    final json = await _request('GET', '/api/geodata/status');
    return GeoDataStatus.fromJson(json);
  }

  Future<GeoDataStatus> setGeoDataConfig(GeoDataConfig config) async {
    final json = await _request(
      'POST',
      '/api/geodata/config',
      body: config.toJson(),
    );
    return GeoDataStatus.fromJson(json);
  }

  Future<GeoDataStatus> updateGeoData() async {
    final json = await _request(
      'POST',
      '/api/geodata/update',
      timeout: const Duration(seconds: 120),
    );
    return GeoDataStatus.fromJson(json);
  }

  Future<List<RunningProcess>> listRunningProcesses() async {
    final json = await _request('GET', '/api/processes');
    final raw = json['processes'];
    if (raw is! List) return const [];
    return raw
        .whereType<Map<String, dynamic>>()
        .map(RunningProcess.fromJson)
        .where((p) => p.name.isNotEmpty)
        .toList();
  }

  Future<void> validateRouting({
    required RoutingConfig routing,
    required TunnelMode mode,
  }) async {
    await _request(
      'POST',
      '/api/routing/validate',
      body: {'mode': mode.wireValue, 'routing': routing.toJson()},
    );
  }

  void listenEvents({
    required void Function(ScanProgress progress) onProgress,
    required void Function(ProxyChainItem chain) onChainFound,
    required void Function(List<ProxyChainItem> snapshot) onChainsSnapshot,
    void Function(ScanProgress progress)? onCdnProgress,
    void Function(ProxyChainItem item)? onCdnFound,
    void Function(List<ProxyChainItem> snapshot)? onCdnSnapshot,
    void Function(ScanProgress progress)? onFragmentProgress,
    void Function(ProxyChainItem item)? onFragmentFound,
    void Function(List<ProxyChainItem> snapshot)? onFragmentSnapshot,
    void Function(DirectSpeedStatus status)? onDirectSpeed,
    void Function(ScanProgress progress)? onSavedProgress,
    void Function(ProxyChainItem item, bool alive)? onSavedItemTested,
    void Function(GeoDataStatus status)? onGeoDataStatus,
    required void Function(EngineStatus status) onStatus,
    required void Function(Object error) onError,
  }) async {
    await stopEvents();
    if (_disposed) return;
    _listening = true;
    _sseRetryAttempt = 0;

    late Future<void> Function() openSseStream;

    void scheduleReconnect() {
      if (!_listening || _disposed) return;
      if (_sseReconnectTimer?.isActive ?? false) return;
      final delaySec = (1 << _sseRetryAttempt).clamp(1, 10);
      if (_sseRetryAttempt < 4) _sseRetryAttempt++;
      _sseReconnectTimer = Timer(Duration(seconds: delaySec), () {
        if (!_listening || _disposed) return;
        unawaited(openSseStream());
      });
    }

    openSseStream = () async {
      await _sseSub?.cancel();
      _sseSub = null;
      _sseHttp?.close(force: true);
      _sseHttp = null;
      if (!_listening || _disposed) return;

      final httpClient = HttpClient()
        ..connectionTimeout = const Duration(seconds: 5);
      _sseHttp = httpClient;
      try {
        final req = await httpClient.getUrl(
          _uri('/api/events', {'token': endpoint.token}),
        );
        req.headers.set('Accept', 'text/event-stream');
        final resp = await req.close();
        if (!_listening || _disposed) {
          httpClient.close(force: true);
          return;
        }
        _sseRetryAttempt = 0;
        _sseSub = resp
            .transform(utf8.decoder)
            .transform(const LineSplitter())
            .listen(
              (line) {
                if (!line.startsWith('data: ')) return;
                final raw = line.substring(6).trim();
                if (raw.isEmpty) return;
                try {
                  final env = jsonDecode(raw) as Map<String, dynamic>;
                  final type = env['type'] as String?;
                  final payload = env['payload'];
                  switch (type) {
                    case 'progress':
                      if (payload is Map<String, dynamic>) {
                        onProgress(ScanProgress.fromJson(payload));
                      }
                    case 'chain_found':
                      if (payload is Map<String, dynamic>) {
                        onChainFound(ProxyChainItem.fromJson(payload));
                      }
                    case 'chains_snapshot':
                      if (payload is List) {
                        onChainsSnapshot(
                          payload
                              .whereType<Map<String, dynamic>>()
                              .map(ProxyChainItem.fromJson)
                              .toList(),
                        );
                      }
                    case 'cdn_progress':
                      if (payload is Map<String, dynamic>) {
                        onCdnProgress?.call(ScanProgress.fromJson(payload));
                      }
                    case 'cdn_found':
                      if (payload is Map<String, dynamic>) {
                        onCdnFound?.call(ProxyChainItem.fromJson(payload));
                      }
                    case 'cdn_snapshot':
                      if (payload is List) {
                        onCdnSnapshot?.call(
                          payload
                              .whereType<Map<String, dynamic>>()
                              .map(ProxyChainItem.fromJson)
                              .toList(),
                        );
                      }
                    case 'fragment_progress':
                      if (payload is Map<String, dynamic>) {
                        onFragmentProgress?.call(
                          ScanProgress.fromJson(payload),
                        );
                      }
                    case 'fragment_found':
                      if (payload is Map<String, dynamic>) {
                        onFragmentFound?.call(ProxyChainItem.fromJson(payload));
                      }
                    case 'fragment_snapshot':
                      if (payload is List) {
                        onFragmentSnapshot?.call(
                          payload
                              .whereType<Map<String, dynamic>>()
                              .map(ProxyChainItem.fromJson)
                              .toList(),
                        );
                      }
                    case 'direct_speed':
                      if (payload is Map<String, dynamic>) {
                        onDirectSpeed?.call(
                          DirectSpeedStatus.fromJson(payload),
                        );
                      }
                    case 'saved_progress':
                      if (payload is Map<String, dynamic>) {
                        onSavedProgress?.call(ScanProgress.fromJson(payload));
                      }
                    case 'saved_item_tested':
                      if (payload is Map<String, dynamic>) {
                        final rawItem = payload['item'];
                        if (rawItem is Map<String, dynamic>) {
                          onSavedItemTested?.call(
                            ProxyChainItem.fromJson(rawItem),
                            (payload['alive'] as bool?) ?? false,
                          );
                        }
                      }
                    case 'status':
                      if (payload is Map<String, dynamic>) {
                        onStatus(EngineStatus.fromJson(payload));
                      }
                    case 'geodata_status':
                      if (payload is Map<String, dynamic>) {
                        onGeoDataStatus?.call(GeoDataStatus.fromJson(payload));
                      }
                  }
                } catch (_) {
                  // Ignore malformed SSE event line
                }
              },
              onError: (err) {
                onError(err);
                scheduleReconnect();
              },
              onDone: scheduleReconnect,
              cancelOnError: true,
            );
      } catch (e) {
        onError(e);
        scheduleReconnect();
      }
    };

    await openSseStream();
  }

  Future<void> stopEvents() async {
    _listening = false;
    _sseReconnectTimer?.cancel();
    _sseReconnectTimer = null;
    await _sseSub?.cancel();
    _sseSub = null;
    _sseHttp?.close(force: true);
    _sseHttp = null;
  }

  void dispose() {
    _disposed = true;
    _listening = false;
    _sseReconnectTimer?.cancel();
    _sseReconnectTimer = null;
    _sseSub?.cancel();
    _sseHttp?.close(force: true);
    _http.close(force: true);
  }
}
