/// Set at build time from private/build.json.
const String kDefaultSourceUrl = String.fromEnvironment('CHORI_SOURCE_URL');

/// Enabled by local dev build scripts (not CI production builds).
const bool kIsDevBuild = bool.fromEnvironment('CHORI_DEV');

/// Preset names, not links. ActiveConfigs.resolve turns them into real links.
const String kCloudflareMainConfigUri = 'preset:cloudflare';
const String kFastlyMainConfigUri = 'preset:fastly';

const String kDefaultMainConfigUri = kCloudflareMainConfigUri;

enum MainConfigPreset {
  cloudflare(
    'PL4 - Cloudflare',
    'VLESS · WebSocket · TLS (Default)',
    kCloudflareMainConfigUri,
  ),
  fastly('PL4 - Fastly', 'VMess · WebSocket', kFastlyMainConfigUri),
  custom('Custom Config', 'Enter a custom VLESS, VMess, or Trojan URI', '');

  const MainConfigPreset(this.label, this.subtitle, this.uri);
  final String label;
  final String subtitle;
  final String uri;

  static MainConfigPreset fromUri(String uri) {
    final trimmed = uri.trim();
    if (trimmed.isEmpty || trimmed == kCloudflareMainConfigUri) {
      return MainConfigPreset.cloudflare;
    }
    if (trimmed == kFastlyMainConfigUri) {
      return MainConfigPreset.fastly;
    }
    return MainConfigPreset.custom;
  }
}

enum TunnelMode {
  localProxy(
    'local_proxy',
    'Local Proxy',
    'Local proxy only, the OS proxy stays off',
  ),
  systemProxy('system_proxy', 'System proxy', 'Sets the OS proxy to chori'),
  tun('tun', 'System VPN', 'Full-device VPN via Windows NDIS filter');

  const TunnelMode(this.wireValue, this.label, this.subtitle);
  final String wireValue;
  final String label;
  final String subtitle;

  static TunnelMode fromWire(String? value) {
    return switch (value) {
      'local_proxy' => TunnelMode.localProxy,
      'system_proxy' => TunnelMode.systemProxy,
      'tun' => TunnelMode.tun,
      _ => TunnelMode.tun,
    };
  }
}

enum RouteMode {
  auto('auto', 'Auto', 'Automatically pick fastest CDN, Fragment, or Bridge'),
  cdn('cdn', 'CDN', 'Connect directly via Cloudflare or Fastly'),
  fragment('fragment', 'Fragment', 'Bypass DPI with TCP or TLS Fragment'),
  bridge('bridge', 'Bridge', 'Chain through a Bridge hop to exit server');

  const RouteMode(this.wireValue, this.label, this.subtitle);
  final String wireValue;
  final String label;
  final String subtitle;

  static RouteMode fromWire(String? value) {
    return switch (value) {
      'cdn' => RouteMode.cdn,
      'fragment' => RouteMode.fragment,
      'bridge' => RouteMode.bridge,
      _ => RouteMode.auto,
    };
  }
}

enum CloseButtonBehavior {
  minimizeToTray(
    'minimize_to_tray',
    'Minimize to Tray',
    'Hide window and keep running in the system tray',
  ),
  exitApp(
    'exit_app',
    'Exit App',
    'Close the app completely and stop the tunnel',
  );

  const CloseButtonBehavior(this.wireValue, this.label, this.subtitle);
  final String wireValue;
  final String label;
  final String subtitle;

  static CloseButtonBehavior fromWire(String? value) {
    return switch (value) {
      'exit_app' => CloseButtonBehavior.exitApp,
      _ => CloseButtonBehavior.minimizeToTray,
    };
  }
}

class ConfigNode {
  const ConfigNode({
    required this.id,
    required this.protocol,
    required this.remark,
    required this.address,
    required this.port,
    required this.rawUri,
    this.network = '',
    this.tls = '',
    this.sni = '',
    this.host = '',
    this.path = '',
    this.rawJson = const {},
  });

  final String id;
  final String protocol;
  final String remark;
  final String address;
  final int port;
  final String rawUri;
  final String network;
  final String tls;
  final String sni;
  final String host;
  final String path;
  final Map<String, dynamic> rawJson;

  String get endpointLabel {
    final host = address.contains(':') && !address.startsWith('[')
        ? '[$address]'
        : address;
    return '$host:$port';
  }

  String get transportLabel {
    String raw = network.trim().toLowerCase();
    if (raw.isEmpty && rawUri.isNotEmpty) {
      final parsed = Uri.tryParse(rawUri.trim());
      raw = (parsed?.queryParameters['type'] ?? '').trim().toLowerCase();
    }
    if (raw.isEmpty) {
      final proto = protocol.trim().toLowerCase();
      if (proto == 'hysteria' || proto == 'hysteria2' || proto == 'hy2') {
        raw = 'hysteria';
      } else if (proto == 'vless' ||
          proto == 'vmess' ||
          proto == 'trojan' ||
          proto == 'shadowsocks' ||
          proto == 'socks' ||
          proto == 'http') {
        raw = 'tcp';
      }
    }
    return switch (raw) {
      '' => '',
      'ws' || 'websocket' => 'WS',
      'tcp' => 'TCP',
      'raw' => 'RAW',
      'grpc' => 'gRPC',
      'xhttp' => 'XHTTP',
      'splithttp' => 'SplitHTTP',
      'httpupgrade' => 'HTTPUpgrade',
      'kcp' || 'mkcp' => 'mKCP',
      'hysteria' => 'Hysteria',
      _ => raw.toUpperCase(),
    };
  }

  factory ConfigNode.fromJson(Map<String, dynamic> json) {
    return ConfigNode(
      id: (json['id'] as String?) ?? '',
      protocol: (json['protocol'] as String?) ?? '',
      remark: (json['remark'] as String?) ?? '',
      address: (json['address'] as String?) ?? '',
      port: (json['port'] as num?)?.toInt() ?? 0,
      rawUri: (json['rawUri'] as String?) ?? '',
      network: (json['network'] as String?) ?? '',
      tls: (json['tls'] as String?) ?? '',
      sni: (json['sni'] as String?) ?? '',
      host: (json['host'] as String?) ?? '',
      path: (json['path'] as String?) ?? '',
      rawJson: json,
    );
  }

  Map<String, dynamic> toJson() {
    return {
      ...rawJson,
      'id': id,
      'protocol': protocol,
      'remark': remark,
      'address': address,
      'port': port,
      'rawUri': rawUri,
      if (network.isNotEmpty) 'network': network,
      if (tls.isNotEmpty) 'tls': tls,
      if (sni.isNotEmpty) 'sni': sni,
      if (host.isNotEmpty) 'host': host,
      if (path.isNotEmpty) 'path': path,
    };
  }
}

class ProxyChainItem {
  const ProxyChainItem({
    required this.index,
    required this.label,
    required this.hop,
    required this.hopDelayMs,
    required this.chainDelayMs,
    this.speedBytesPerSec = 0,
    required this.testedAt,
  });

  final int index;
  final String label;
  final ConfigNode hop;
  final int hopDelayMs;
  final int chainDelayMs;
  final int speedBytesPerSec;
  final int testedAt;

  bool get isCdn => hop.id.startsWith('cdn-');

  bool get isFragment => hop.id.startsWith('frag-');

  bool get isTcpFragment => hop.id.startsWith('frag-tcp-');

  bool get isTlsFragment => hop.id.startsWith('frag-tls-');

  String get fragmentLayerLabel {
    if (isTlsFragment) return 'TLS-Layer';
    if (isTcpFragment) return 'TCP-Layer';
    return 'Fragment';
  }

  String get fragmentSpecSummary {
    final frag = hop.rawJson['fragment'];
    if (frag is! Map<String, dynamic>) return '';
    final layer = (frag['layer'] as String?)?.toLowerCase() ?? '';
    if (layer == 'tls') {
      final mode = (frag['tlsMode'] as String?) ?? '';
      return switch (mode) {
        'sni_split' => 'SNI Split',
        'sni_before' => 'Before SNI',
        'record_16' => '16B Records',
        'record_24' => '24B Records',
        'record_48' => '48B Records',
        'record_128' => '128B Records',
        _ => mode,
      };
    }
    if (layer == 'tcp') {
      final packets = (frag['packets'] as String?) ?? '';
      final length = (frag['length'] as String?) ?? '';
      final interval = (frag['interval'] as String?) ?? '';
      final parts = [
        if (packets.isNotEmpty) packets,
        if (length.isNotEmpty) '${length}B',
        if (interval.isNotEmpty) '${interval}ms',
      ];
      return parts.join(' · ');
    }
    return '';
  }

  String get cdnProviderLabel {
    final lowerLabel = label.toLowerCase();
    final lowerRemark = hop.remark.toLowerCase();
    if (lowerLabel.contains('fastly') || lowerRemark.contains('fastly')) {
      return 'Fastly';
    }
    return 'Cloudflare';
  }

  factory ProxyChainItem.fromJson(Map<String, dynamic> json) {
    return ProxyChainItem(
      index: (json['index'] as num?)?.toInt() ?? 0,
      label: (json['label'] as String?) ?? 'Bridge',
      hop: ConfigNode.fromJson(
        (json['hop'] as Map<String, dynamic>?) ?? const {},
      ),
      hopDelayMs: (json['hopDelayMs'] as num?)?.toInt() ?? -1,
      chainDelayMs: (json['chainDelayMs'] as num?)?.toInt() ?? -1,
      speedBytesPerSec: (json['speedBytesPerSec'] as num?)?.toInt() ?? 0,
      testedAt: (json['testedAt'] as num?)?.toInt() ?? 0,
    );
  }

  Map<String, dynamic> toJson() => {
    'index': index,
    'label': label,
    'hop': hop.toJson(),
    'hopDelayMs': hopDelayMs,
    'chainDelayMs': chainDelayMs,
    'speedBytesPerSec': speedBytesPerSec,
    'testedAt': testedAt,
  };
}

class DirectSpeedStatus {
  const DirectSpeedStatus({
    this.running = false,
    this.speedBytesPerSec = 0,
    this.testedAt = 0,
    this.error = '',
  });

  final bool running;
  final int speedBytesPerSec;
  final int testedAt;
  final String error;

  factory DirectSpeedStatus.fromJson(Map<String, dynamic> json) {
    return DirectSpeedStatus(
      running: (json['running'] as bool?) ?? false,
      speedBytesPerSec: (json['speedBytesPerSec'] as num?)?.toInt() ?? 0,
      testedAt: (json['testedAt'] as num?)?.toInt() ?? 0,
      error: (json['error'] as String?) ?? '',
    );
  }
}

class ScanProgress {
  const ScanProgress({
    this.phase = 'idle',
    this.message = '',
    this.error = '',
    this.totalRaw = 0,
    this.totalParsed = 0,
    this.totalUnique = 0,
    this.tcpChecked = 0,
    this.tcpAlive = 0,
    this.pingChecked = 0,
    this.pingHealthy = 0,
    this.chainChecked = 0,
    this.chainHealthy = 0,
    this.speedChecked = 0,
    this.speedHealthy = 0,
    this.directSpeedBytesPerSec = 0,
    this.elapsedMs = 0,
    this.running = false,
    this.mainConfigRemark = 'PL4 - Cloudflare',
  });

  final String phase;
  final String message;
  final String error;
  final int totalRaw;
  final int totalParsed;
  final int totalUnique;
  final int tcpChecked;
  final int tcpAlive;
  final int pingChecked;
  final int pingHealthy;
  final int chainChecked;
  final int chainHealthy;
  final int speedChecked;
  final int speedHealthy;
  final int directSpeedBytesPerSec;
  final int elapsedMs;
  final bool running;
  final String mainConfigRemark;

  /// True once the bridge TCP pre-filter pass has checked every unique config.
  bool get pastTcpPrefilter => totalUnique > 0 && tcpChecked >= totalUnique;

  /// Progress count for the active stage of the current scan.
  int get testedCount {
    if (tcpChecked > 0) {
      if (!pastTcpPrefilter) return tcpChecked;
      if (phase == 'real_ping' && tcpAlive > 0) return pingChecked;
      if (phase == 'chain_test' && pingHealthy > 0) return chainChecked;
      if (phase == 'speed_test') {
        if (chainHealthy > 0) return speedChecked;
        if (pingHealthy > 0) return chainChecked;
      }
      return tcpChecked;
    }
    if (phase == 'speed_test' && pingHealthy > 0) return speedChecked;
    return pingChecked;
  }

  /// Total items for the active stage corresponding to [testedCount].
  int get testedTotal {
    if (tcpChecked > 0) {
      if (!pastTcpPrefilter) return totalUnique;
      if (phase == 'real_ping' && tcpAlive > 0) return tcpAlive;
      if (phase == 'chain_test' && pingHealthy > 0) return pingHealthy;
      if (phase == 'speed_test') {
        if (chainHealthy > 0) return chainHealthy;
        if (pingHealthy > 0) return pingHealthy;
      }
      return totalUnique;
    }
    if (phase == 'speed_test' && pingHealthy > 0) return pingHealthy;
    return totalUnique;
  }

  factory ScanProgress.fromJson(Map<String, dynamic> json) {
    return ScanProgress(
      phase: (json['phase'] as String?) ?? 'idle',
      message: (json['message'] as String?) ?? '',
      error: (json['error'] as String?) ?? '',
      totalRaw: (json['totalRaw'] as num?)?.toInt() ?? 0,
      totalParsed: (json['totalParsed'] as num?)?.toInt() ?? 0,
      totalUnique: (json['totalUnique'] as num?)?.toInt() ?? 0,
      tcpChecked: (json['tcpChecked'] as num?)?.toInt() ?? 0,
      tcpAlive: (json['tcpAlive'] as num?)?.toInt() ?? 0,
      pingChecked: (json['pingChecked'] as num?)?.toInt() ?? 0,
      pingHealthy: (json['pingHealthy'] as num?)?.toInt() ?? 0,
      chainChecked: (json['chainChecked'] as num?)?.toInt() ?? 0,
      chainHealthy: (json['chainHealthy'] as num?)?.toInt() ?? 0,
      speedChecked: (json['speedChecked'] as num?)?.toInt() ?? 0,
      speedHealthy: (json['speedHealthy'] as num?)?.toInt() ?? 0,
      directSpeedBytesPerSec:
          (json['directSpeedBytesPerSec'] as num?)?.toInt() ?? 0,
      elapsedMs: (json['elapsedMs'] as num?)?.toInt() ?? 0,
      running: (json['running'] as bool?) ?? false,
      mainConfigRemark:
          (json['mainConfigRemark'] as String?) ?? 'PL4 - Cloudflare',
    );
  }
}

class EngineStatus {
  const EngineStatus({
    this.connected = false,
    this.connecting = false,
    this.mode = TunnelMode.tun,
    this.activeChainId = '',
    this.activeLabel = '',
    this.activeHopAddr = '',
    this.socksPort = 2020,
    this.httpPort = 2020,
    this.allowLan = true,
    this.dnsThroughProxy = false,
    this.killSwitchActive = false,
    this.killSwitchLocked = false,
    this.isElevated = false,
    this.platform = '',
    this.uplinkBytes = 0,
    this.downlinkBytes = 0,
    this.uplinkBytesPerSec = 0,
    this.downlinkBytesPerSec = 0,
    this.error = '',
  });

  final bool connected;
  final bool connecting;
  final TunnelMode mode;
  final String activeChainId;
  final String activeLabel;
  final String activeHopAddr;
  final int socksPort;
  final int httpPort;
  final bool allowLan;
  final bool dnsThroughProxy;
  final bool killSwitchActive;
  final bool killSwitchLocked;
  final bool isElevated;
  final String platform;
  final int uplinkBytes;
  final int downlinkBytes;
  final int uplinkBytesPerSec;
  final int downlinkBytesPerSec;
  final String error;

  factory EngineStatus.fromJson(Map<String, dynamic> json) {
    return EngineStatus(
      connected: (json['connected'] as bool?) ?? false,
      connecting: (json['connecting'] as bool?) ?? false,
      mode: TunnelMode.fromWire(json['mode'] as String?),
      activeChainId: (json['activeChainId'] as String?) ?? '',
      activeLabel: (json['activeLabel'] as String?) ?? '',
      activeHopAddr: (json['activeHopAddr'] as String?) ?? '',
      socksPort: (json['socksPort'] as num?)?.toInt() ?? 2020,
      httpPort: (json['httpPort'] as num?)?.toInt() ?? 2020,
      allowLan: (json['allowLan'] as bool?) ?? true,
      dnsThroughProxy: (json['dnsThroughProxy'] as bool?) ?? false,
      killSwitchActive: (json['killSwitchActive'] as bool?) ?? false,
      killSwitchLocked: (json['killSwitchLocked'] as bool?) ?? false,
      isElevated: (json['isElevated'] as bool?) ?? false,
      platform: (json['platform'] as String?) ?? '',
      uplinkBytes: (json['uplinkBytes'] as num?)?.toInt() ?? 0,
      downlinkBytes: (json['downlinkBytes'] as num?)?.toInt() ?? 0,
      uplinkBytesPerSec: (json['uplinkBytesPerSec'] as num?)?.toInt() ?? 0,
      downlinkBytesPerSec: (json['downlinkBytesPerSec'] as num?)?.toInt() ?? 0,
      error: (json['error'] as String?) ?? '',
    );
  }
}

class PortProcess {
  const PortProcess({
    required this.pid,
    required this.name,
    this.exePath = '',
    this.protocol = '',
    this.localAddr = '',
    this.protected = false,
    this.self = false,
  });

  final int pid;
  final String name;
  final String exePath;
  final String protocol;
  final String localAddr;
  final bool protected;
  final bool self;

  String get displayLabel => name.isNotEmpty ? '$name (PID $pid)' : 'PID $pid';

  factory PortProcess.fromJson(Map<String, dynamic> json) {
    return PortProcess(
      pid: (json['pid'] as num?)?.toInt() ?? 0,
      name: (json['name'] as String?) ?? '',
      exePath: (json['exePath'] as String?) ?? '',
      protocol: (json['protocol'] as String?) ?? '',
      localAddr: (json['localAddr'] as String?) ?? '',
      protected: (json['protected'] as bool?) ?? false,
      self: (json['self'] as bool?) ?? false,
    );
  }
}

class PortFreeResult {
  const PortFreeResult({
    required this.port,
    this.processes = const [],
    this.killed = const [],
    this.accessDenied = const [],
    this.blocked = const [],
    this.portFree = false,
    this.error = '',
  });

  final int port;
  final List<PortProcess> processes;
  final List<PortProcess> killed;
  final List<PortProcess> accessDenied;
  final List<PortProcess> blocked;
  final bool portFree;
  final String error;

  factory PortFreeResult.fromJson(Map<String, dynamic> json) {
    List<PortProcess> parseList(String key) {
      final raw = json[key] as List<dynamic>?;
      if (raw == null) return const [];
      return raw
          .whereType<Map<String, dynamic>>()
          .map(PortProcess.fromJson)
          .toList();
    }

    return PortFreeResult(
      port: (json['port'] as num?)?.toInt() ?? 0,
      processes: parseList('processes'),
      killed: parseList('killed'),
      accessDenied: parseList('accessDenied'),
      blocked: parseList('blocked'),
      portFree: (json['portFree'] as bool?) ?? false,
      error: (json['error'] as String?) ?? '',
    );
  }
}

/// Extracts the conflicting local port from a bind / port-in-use error message,
/// or returns `null` if [error] does not describe a local port bind failure.
int? extractPortConflict(String error) {
  final trimmed = error.trim();
  if (trimmed.isEmpty) return null;
  final lower = trimmed.toLowerCase();
  if (lower.contains('out of range')) return null;

  final bool looksLikeBindFailure =
      lower.contains('already in use') ||
      lower.contains('only one usage of each socket address') ||
      lower.contains('forbidden by its access permissions') ||
      lower.contains('failed to listen') ||
      (lower.contains('bind:') && lower.contains('permission denied'));
  if (!looksLikeBindFailure) return null;

  final patterns = <RegExp>[
    RegExp(r'\bport\s+(\d{1,5})\b', caseSensitive: false),
    RegExp(
      r'failed to listen\s+(?:tcp|udp)\s+on\s+(\d{1,5})\b',
      caseSensitive: false,
    ),
    RegExp(r':(\d{1,5})\s*(?::\s*bind:|>|\s|$)', caseSensitive: false),
  ];

  for (final re in patterns) {
    final m = re.firstMatch(trimmed);
    if (m != null) {
      final parsed = int.tryParse(m.group(1) ?? '');
      if (parsed != null && parsed >= 1 && parsed <= 65535) {
        return parsed;
      }
    }
  }
  return null;
}

int compareBridgesFastest(ProxyChainItem a, ProxyChainItem b) {
  if (a.speedBytesPerSec != b.speedBytesPerSec) {
    return b.speedBytesPerSec.compareTo(a.speedBytesPerSec);
  }
  return a.chainDelayMs.compareTo(b.chainDelayMs);
}

String formatBytes(int bytes) {
  if (bytes < 1024) return '$bytes B';
  if (bytes < 1024 * 1024) return '${(bytes / 1024).toStringAsFixed(1)} KB';
  if (bytes < 1024 * 1024 * 1024) {
    return '${(bytes / (1024 * 1024)).toStringAsFixed(2)} MB';
  }
  return '${(bytes / (1024 * 1024 * 1024)).toStringAsFixed(2)} GB';
}

String formatBandwidth(int bytesPerSec) {
  final safe = bytesPerSec < 0 ? 0 : bytesPerSec;
  return '${formatBytes(safe)}/s';
}

String formatRelativeTime(int timestampMs, {DateTime? now}) {
  if (timestampMs <= 0) return '';
  final current = now ?? DateTime.now();
  final then = DateTime.fromMillisecondsSinceEpoch(timestampMs);
  final diff = current.difference(then);
  if (diff.isNegative || diff.inSeconds < 60) {
    return 'Just now';
  }
  if (diff.inMinutes < 60) {
    final m = diff.inMinutes;
    return m == 1 ? '1 minute ago' : '$m minutes ago';
  }
  if (diff.inHours < 24) {
    final h = diff.inHours;
    return h == 1 ? '1 hour ago' : '$h hours ago';
  }
  final d = diff.inDays;
  return d == 1 ? '1 day ago' : '$d days ago';
}


enum RoutingAction {
  proxy('proxy', 'Proxy', 'Send through proxy'),
  direct('direct', 'Direct', 'Bypass proxy'),
  block('block', 'Block', 'Drop connection');

  const RoutingAction(this.wireValue, this.label, this.subtitle);
  final String wireValue;
  final String label;
  final String subtitle;

  static RoutingAction fromWire(String? value) {
    return switch (value?.toLowerCase().trim()) {
      'direct' => RoutingAction.direct,
      'block' => RoutingAction.block,
      _ => RoutingAction.proxy,
    };
  }
}

enum RoutingPreset {
  iranDirect(
    'iran_direct',
    'Iran Direct',
    'Iranian sites & IPs go direct, ads blocked, everything else proxied',
  ),
  globalProxy(
    'global_proxy',
    'Global Proxy',
    'Route all internet traffic through proxy (LAN stays direct)',
  ),
  directDefault(
    'direct_default',
    'Direct (Whitelist)',
    'Everything goes direct unless matched by a Proxy rule',
  ),
  custom('custom', 'Custom', 'Customized rule set');

  const RoutingPreset(this.id, this.label, this.subtitle);
  final String id;
  final String label;
  final String subtitle;

  static RoutingPreset fromId(String? id) {
    return switch (id?.trim()) {
      'iran_direct' => RoutingPreset.iranDirect,
      'global_proxy' => RoutingPreset.globalProxy,
      'direct_default' => RoutingPreset.directDefault,
      _ => RoutingPreset.custom,
    };
  }
}

int _nextRoutingRuleSeq = 0;

class RoutingRule {
  const RoutingRule({
    required this.id,
    required this.name,
    this.enabled = true,
    this.action = RoutingAction.proxy,
    this.domains = const [],
    this.ips = const [],
    this.processes = const [],
    this.ports = '',
    this.network = '',
    this.protocols = const [],
    this.systemPreset = false,
  });

  final String id;
  final String name;
  final bool enabled;
  final RoutingAction action;
  final List<String> domains;
  final List<String> ips;
  final List<String> processes;
  final String ports;
  final String network;
  final List<String> protocols;
  final bool systemPreset;

  /// Built-in `"iran"` rule can be toggled on/off but cannot be edited or deleted.
  bool get isLockedBuiltin => id == kDefaultIranRuleId;

  bool get hasProcessRule => processes.isNotEmpty;

  String get summary {
    final parts = <String>[];
    if (processes.isNotEmpty) {
      parts.add('App: ${processes.join(', ')}');
    }
    if (domains.isNotEmpty) {
      parts.add(
        'Domain: ${domains.take(2).join(', ')}${domains.length > 2 ? ' +${domains.length - 2}' : ''}',
      );
    }
    if (ips.isNotEmpty) {
      parts.add(
        'IP: ${ips.take(2).join(', ')}${ips.length > 2 ? ' +${ips.length - 2}' : ''}',
      );
    }
    if (ports.trim().isNotEmpty) {
      parts.add('Port: ${ports.trim()}');
    }
    if (network.trim().isNotEmpty) {
      parts.add(network.trim().toUpperCase());
    }
    if (protocols.isNotEmpty) {
      parts.add(protocols.join(', '));
    }
    return parts.isEmpty ? 'Empty rule' : parts.join(' · ');
  }

  RoutingRule copyWith({
    String? id,
    String? name,
    bool? enabled,
    RoutingAction? action,
    List<String>? domains,
    List<String>? ips,
    List<String>? processes,
    String? ports,
    String? network,
    List<String>? protocols,
    bool? systemPreset,
  }) {
    return RoutingRule(
      id: id ?? this.id,
      name: name ?? this.name,
      enabled: enabled ?? this.enabled,
      action: action ?? this.action,
      domains: domains ?? this.domains,
      ips: ips ?? this.ips,
      processes: processes ?? this.processes,
      ports: ports ?? this.ports,
      network: network ?? this.network,
      protocols: protocols ?? this.protocols,
      systemPreset: systemPreset ?? this.systemPreset,
    );
  }

  factory RoutingRule.fromJson(Map<String, dynamic> json) {
    List<String> strList(dynamic raw) {
      if (raw is! List) return const [];
      return raw
          .map((e) => e.toString().trim())
          .where((e) => e.isNotEmpty)
          .toList();
    }

    final domains = strList(json['domains'] ?? json['domain']);
    final ips = strList(json['ips'] ?? json['ip']);
    final processes = strList(json['processes'] ?? json['process']);
    final protocols = strList(json['protocols'] ?? json['protocol']);

    final rawId = (json['id'] as String?)?.trim() ?? '';
    return RoutingRule(
      id: rawId.isNotEmpty
          ? rawId
          : 'rule-${DateTime.now().microsecondsSinceEpoch}-${_nextRoutingRuleSeq++}',
      name:
          (json['name'] as String?) ?? (json['remarks'] as String?) ?? 'Rule',
      enabled: (json['enabled'] as bool?) ?? true,
      action: RoutingAction.fromWire(
        (json['action'] as String?) ?? (json['outboundTag'] as String?),
      ),
      domains: domains,
      ips: ips,
      processes: processes,
      ports: ((json['ports'] ?? json['port']) as String?) ?? '',
      network: (json['network'] as String?) ?? '',
      protocols: protocols,
      systemPreset: (json['systemPreset'] as bool?) ?? false,
    );
  }

  Map<String, dynamic> toJson() => {
    'id': id,
    'name': name,
    'enabled': enabled,
    'action': action.wireValue,
    if (domains.isNotEmpty) 'domains': domains,
    if (ips.isNotEmpty) 'ips': ips,
    if (processes.isNotEmpty) 'processes': processes,
    if (ports.trim().isNotEmpty) 'ports': ports.trim(),
    if (network.trim().isNotEmpty) 'network': network.trim(),
    if (protocols.isNotEmpty) 'protocols': protocols,
    if (systemPreset) 'systemPreset': true,
  };

  Map<String, dynamic> toV2rayNJson() => {
    'remarks': name,
    'enabled': enabled,
    'outboundTag': action.wireValue,
    if (domains.isNotEmpty) 'domain': domains,
    if (ips.isNotEmpty) 'ip': ips,
    if (processes.isNotEmpty) 'process': processes,
    if (ports.trim().isNotEmpty) 'port': ports.trim(),
    if (network.trim().isNotEmpty) 'network': network.trim(),
    if (protocols.isNotEmpty) 'protocol': protocols,
  };
}

class RoutingConfig {
  const RoutingConfig({
    this.presetId = 'custom',
    this.domainStrategy = 'IPIfNonMatch',
    this.finalAction = RoutingAction.proxy,
    this.rules = const [],
  });

  final String presetId;
  final String domainStrategy;
  final RoutingAction finalAction;
  final List<RoutingRule> rules;

  RoutingPreset get preset => RoutingPreset.fromId(presetId);

  bool get hasEnabledProcessRules =>
      rules.any((r) => r.enabled && r.processes.isNotEmpty);

  int get enabledRuleCount => rules.where((r) => r.enabled).length;

  static RoutingConfig defaultIranDirect() => kDefaultIranDirectRouting;

  static RoutingConfig forPreset(RoutingPreset preset) {
    switch (preset) {
      case RoutingPreset.iranDirect:
      case RoutingPreset.custom:
        return defaultIranDirect();
      case RoutingPreset.globalProxy:
        return const RoutingConfig(
          presetId: 'custom',
          domainStrategy: 'AsIs',
          finalAction: RoutingAction.proxy,
          rules: [],
        );
      case RoutingPreset.directDefault:
        return const RoutingConfig(
          presetId: 'custom',
          domainStrategy: 'IPIfNonMatch',
          finalAction: RoutingAction.direct,
          rules: [],
        );
    }
  }

  RoutingConfig copyWith({
    String? presetId,
    String? domainStrategy,
    RoutingAction? finalAction,
    List<RoutingRule>? rules,
  }) {
    return RoutingConfig(
      presetId: presetId ?? this.presetId,
      domainStrategy: domainStrategy ?? this.domainStrategy,
      finalAction: finalAction ?? this.finalAction,
      rules: rules ?? this.rules,
    );
  }

  factory RoutingConfig.fromJson(Map<String, dynamic> json) {
    final rawRules = json['rules'];
    var parsedRules = rawRules is List
        ? rawRules
              .whereType<Map<String, dynamic>>()
              .map(RoutingRule.fromJson)
              .toList()
        : <RoutingRule>[];
    parsedRules = _migrateLegacyPresetRules(parsedRules);
    if (!parsedRules.any((r) => r.id == kDefaultIranRuleId)) {
      parsedRules = [
        ...parsedRules,
        kDefaultIranRule.copyWith(enabled: rawRules is! List),
      ];
    }
    final rawPresetId = (json['presetId'] as String?) ?? 'custom';
    final normalizedPresetId =
        rawPresetId == 'iran_direct' || rawPresetId.isEmpty
        ? 'custom'
        : rawPresetId;
    final finalRaw = RoutingAction.fromWire(json['finalAction'] as String?);
    return RoutingConfig(
      presetId: normalizedPresetId,
      domainStrategy: (json['domainStrategy'] as String?) ?? 'IPIfNonMatch',
      finalAction: finalRaw == RoutingAction.block
          ? RoutingAction.proxy
          : finalRaw,
      rules: parsedRules,
    );
  }

  /// Migrates v1 preset rules persisted in older state.json files
  /// (`preset-block-ads`, split `preset-iran-domains` / `preset-iran-ips`)
  /// into the single unified `"iran"` rule while preserving user-added rules.
  static List<RoutingRule> _migrateLegacyPresetRules(List<RoutingRule> rules) {
    final hasLegacyPreset = rules.any(
      (r) =>
          r.id == 'preset-block-ads' ||
          r.id == 'preset-iran-domains' ||
          r.id == 'preset-iran-ips',
    );
    if (!hasLegacyPreset) {
      return rules;
    }

    RoutingRule? oldIranDom;
    RoutingRule? oldIranIp;
    RoutingRule? existingUnifiedIran;
    for (final r in rules) {
      if (r.id == 'preset-iran-domains') oldIranDom = r;
      if (r.id == 'preset-iran-ips') oldIranIp = r;
      if (r.id == 'default-iran') existingUnifiedIran = r;
    }

    final merged = <RoutingRule>[];
    var insertedIran = existingUnifiedIran != null;
    for (final r in rules) {
      if (r.id == 'preset-block-ads') {
        continue;
      }
      if (r.id == 'preset-iran-domains' || r.id == 'preset-iran-ips') {
        if (!insertedIran) {
          insertedIran = true;
          merged.add(
            kDefaultIranRule.copyWith(
              enabled:
                  (oldIranDom?.enabled ?? false) ||
                  (oldIranIp?.enabled ?? false),
            ),
          );
        }
        continue;
      }
      merged.add(r);
    }
    return merged;
  }

  Map<String, dynamic> toJson() => {
    'presetId': presetId,
    'domainStrategy': domainStrategy,
    'finalAction': finalAction == RoutingAction.direct ? 'direct' : 'proxy',
    'rules': rules.map((r) => r.toJson()).toList(),
  };
}

class GeoSourceOption {
  const GeoSourceOption({
    required this.id,
    required this.name,
    required this.description,
    this.urlTemplate = '',
  });

  final String id;
  final String name;
  final String description;
  final String urlTemplate;

  factory GeoSourceOption.fromJson(Map<String, dynamic> json) {
    return GeoSourceOption(
      id: (json['id'] as String?) ?? '',
      name: (json['name'] as String?) ?? '',
      description: (json['description'] as String?) ?? '',
      urlTemplate: (json['urlTemplate'] as String?) ?? '',
    );
  }
}

class GeoDataConfig {
  const GeoDataConfig({
    this.providerId = 'chocolate4u',
    this.customUrl = '',
    this.autoUpdateHours = 24,
  });

  final String providerId;
  final String customUrl;
  final int autoUpdateHours;

  GeoDataConfig copyWith({
    String? providerId,
    String? customUrl,
    int? autoUpdateHours,
  }) {
    return GeoDataConfig(
      providerId: providerId ?? this.providerId,
      customUrl: customUrl ?? this.customUrl,
      autoUpdateHours: autoUpdateHours ?? this.autoUpdateHours,
    );
  }

  factory GeoDataConfig.fromJson(Map<String, dynamic> json) {
    final hours = (json['autoUpdateHours'] as num?)?.toInt();
    final rawPid = ((json['providerId'] as String?) ?? 'chocolate4u').trim();
    return GeoDataConfig(
      providerId: rawPid.isEmpty ? 'chocolate4u' : rawPid,
      customUrl: (json['customUrl'] as String?) ?? '',
      autoUpdateHours: (hours != null && hours >= 0) ? hours : 24,
    );
  }

  Map<String, dynamic> toJson() => {
    'providerId': providerId,
    'customUrl': customUrl,
    'autoUpdateHours': autoUpdateHours,
  };
}

class GeoDataStatus {
  const GeoDataStatus({
    this.providerId = 'chocolate4u',
    this.customUrl = '',
    this.autoUpdateHours = 24,
    this.dataDir = '',
    this.hasGeoip = false,
    this.hasGeosite = false,
    this.geoipSize = 0,
    this.geositeSize = 0,
    this.isSeededLite = true,
    this.lastUpdatedAt = 0,
    this.updating = false,
    this.lastError = '',
    this.geoipCodes = const [],
    this.geositeCodes = const [],
    this.providers = const [],
  });

  final String providerId;
  final String customUrl;
  final int autoUpdateHours;
  final String dataDir;
  final bool hasGeoip;
  final bool hasGeosite;
  final int geoipSize;
  final int geositeSize;
  final bool isSeededLite;
  final int lastUpdatedAt;
  final bool updating;
  final String lastError;
  final List<String> geoipCodes;
  final List<String> geositeCodes;
  final List<GeoSourceOption> providers;

  factory GeoDataStatus.fromJson(Map<String, dynamic> json) {
    List<String> strList(dynamic raw) {
      if (raw is! List) return const [];
      return raw.map((e) => e.toString()).toList();
    }

    final rawProviders = json['providers'];
    final parsedProviders = rawProviders is List
        ? rawProviders
              .whereType<Map<String, dynamic>>()
              .map(GeoSourceOption.fromJson)
              .toList()
        : <GeoSourceOption>[];

    return GeoDataStatus(
      providerId: (json['providerId'] as String?) ?? 'chocolate4u',
      customUrl: (json['customUrl'] as String?) ?? '',
      autoUpdateHours: (json['autoUpdateHours'] as num?)?.toInt() ?? 24,
      dataDir: (json['dataDir'] as String?) ?? '',
      hasGeoip: (json['hasGeoip'] as bool?) ?? false,
      hasGeosite: (json['hasGeosite'] as bool?) ?? false,
      geoipSize: (json['geoipSize'] as num?)?.toInt() ?? 0,
      geositeSize: (json['geositeSize'] as num?)?.toInt() ?? 0,
      isSeededLite: (json['isSeededLite'] as bool?) ?? true,
      lastUpdatedAt: (json['lastUpdatedAt'] as num?)?.toInt() ?? 0,
      updating: (json['updating'] as bool?) ?? false,
      lastError: (json['lastError'] as String?) ?? '',
      geoipCodes: strList(json['geoipCodes']),
      geositeCodes: strList(json['geositeCodes']),
      providers: parsedProviders,
    );
  }
}

class RunningProcess {
  const RunningProcess({
    required this.name,
    this.exePath = '',
    this.count = 1,
  });

  final String name;
  final String exePath;
  final int count;

  factory RunningProcess.fromJson(Map<String, dynamic> json) {
    return RunningProcess(
      name: (json['name'] as String?) ?? '',
      exePath: (json['exePath'] as String?) ?? '',
      count: (json['count'] as num?)?.toInt() ?? 1,
    );
  }
}


const String kDefaultIranRuleId = 'default-iran';

const RoutingRule kDefaultIranRule = RoutingRule(
  id: kDefaultIranRuleId,
  name: 'iran',
  enabled: true,
  action: RoutingAction.direct,
  domains: ['geosite:ir'],
  ips: ['geoip:ir'],
);

const RoutingConfig kDefaultIranDirectRouting = RoutingConfig(
  presetId: 'custom',
  domainStrategy: 'IPIfNonMatch',
  finalAction: RoutingAction.proxy,
  rules: [kDefaultIranRule],
);
