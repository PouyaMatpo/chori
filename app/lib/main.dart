import 'dart:async';
import 'dart:io';
import 'dart:math' as math;

import 'package:flutter/material.dart';

import 'models/models.dart';
import 'services/activation.dart';
import 'services/app_storage.dart';
import 'services/core_client.dart';
import 'services/daemon_launcher.dart';
import 'services/desktop_tray.dart';
import 'services/startup_service.dart';
import 'services/update_service.dart';
import 'theme/app_theme.dart';
import 'widgets/activation_gate.dart';
import 'widgets/chain_list_panel.dart';
import 'widgets/chori_logo.dart';
import 'widgets/config_sheet.dart';
import 'widgets/connection_deck.dart';
import 'widgets/glass.dart';
import 'widgets/glass_bottom_nav.dart';
import 'widgets/routing_page.dart';
import 'widgets/update_button.dart';

void main(List<String> args) {
  WidgetsFlutterBinding.ensureInitialized();
  runApp(ChoriConnectApp(startInTray: args.contains('--startup')));
}

class ChoriConnectApp extends StatefulWidget {
  const ChoriConnectApp({
    super.key,
    this.clientOverride,
    this.storageOverride,
    this.isMobileOverride,
    this.startInTray = false,
  });

  final CoreClient? clientOverride;
  final AppStorage? storageOverride;
  final bool? isMobileOverride;
  final bool startInTray;

  @override
  State<ChoriConnectApp> createState() => _ChoriConnectAppState();
}

class _ChoriConnectAppState extends State<ChoriConnectApp> {
  late final AppStorage _storage =
      widget.storageOverride ??
      (widget.clientOverride != null ? MemoryAppStorage() : FileAppStorage());
  final ActivationService _activation = ActivationService();

  @override
  void initState() {
    super.initState();
    if (widget.clientOverride == null && kIsDevBuild) {
      unawaited(DesktopTrayService.instance.setDevMode(true));
    }
  }

  @override
  Widget build(BuildContext context) {
    final home = HomeScreen(
      clientOverride: widget.clientOverride,
      storage: _storage,
      activationService: widget.clientOverride != null ? null : _activation,
      isMobileOverride: widget.isMobileOverride,
      startInTray: widget.startInTray,
    );
    return MaterialApp(
      title: kIsDevBuild ? 'chori DEV' : 'chori',
      debugShowCheckedModeBanner: false,
      themeMode: ThemeMode.dark,
      theme: ChoriTheme.build(Brightness.dark),
      darkTheme: ChoriTheme.build(Brightness.dark),
      // Widget tests pass a fake client and skip the code screen.
      home: widget.clientOverride != null
          ? home
          : ActivationGate(
              service: _activation,
              storage: _storage,
              child: home,
            ),
    );
  }
}

class HomeScreen extends StatefulWidget {
  const HomeScreen({
    super.key,
    required this.storage,
    this.clientOverride,
    this.activationService,
    this.isMobileOverride,
    this.startInTray = false,
  });

  final AppStorage storage;
  final CoreClient? clientOverride;
  final ActivationService? activationService;
  final bool? isMobileOverride;
  final bool startInTray;

  @override
  State<HomeScreen> createState() => _HomeScreenState();
}

class _HomeScreenState extends State<HomeScreen> with WidgetsBindingObserver {
  final DaemonLauncher _launcher = DaemonLauncher();
  CoreClient? _client;
  late final UpdateService _updates = UpdateService(
    proxyPort: () => _status.connected ? _settings.proxyPort : null,
  );
  bool _updateSawConnected = false;

  // Center tab (index 1) is the main Connect page.
  int _currentTab = 1;
  bool _showingRouting = false;

  bool _initializing = true;
  bool _shuttingDown = false;
  String _shutdownStatus = 'Shutting down...';
  bool _disposed = false;
  String _initError = '';
  int _focusProxyPortTrigger = 0;

  EngineStatus _status = const EngineStatus();
  final ValueNotifier<EngineStatus> _statusNotifier =
      ValueNotifier<EngineStatus>(const EngineStatus());
  late bool _windowVisible = !widget.startInTray;
  bool _dirtyWhileHidden = false;
  ScanProgress _progress = const ScanProgress();
  final ValueNotifier<ScanProgress> _progressNotifier =
      ValueNotifier<ScanProgress>(const ScanProgress());
  ScanProgress _cdnProgress = const ScanProgress();
  final ValueNotifier<ScanProgress> _cdnProgressNotifier =
      ValueNotifier<ScanProgress>(const ScanProgress());
  ScanProgress _fragmentProgress = const ScanProgress();
  final ValueNotifier<ScanProgress> _fragmentProgressNotifier =
      ValueNotifier<ScanProgress>(const ScanProgress());
  ScanProgress _savedProgress = const ScanProgress();
  final ValueNotifier<ScanProgress> _savedProgressNotifier =
      ValueNotifier<ScanProgress>(const ScanProgress());
  DirectSpeedStatus _directSpeed = const DirectSpeedStatus();
  Timer? _persistDebounceTimer;
  Timer? _uiCoalesceTimer;
  final List<ProxyChainItem> _chains = [];
  final List<ProxyChainItem> _savedChains = [];
  final List<ProxyChainItem> _cdnItems = [];
  final List<ProxyChainItem> _savedCdnItems = [];
  final List<ProxyChainItem> _fragmentItems = [];
  final List<ProxyChainItem> _savedFragmentItems = [];
  List<ProxyChainItem>? _sortedChainsCache;
  List<ProxyChainItem>? _sortedSavedChainsCache;
  List<ProxyChainItem>? _sortedCdnCache;
  List<ProxyChainItem>? _sortedSavedCdnCache;
  List<ProxyChainItem>? _sortedFragCache;
  List<ProxyChainItem>? _sortedSavedFragCache;
  ProxyChainItem? _selectedChain;
  ProxyChainItem? _selectedCdn;
  ProxyChainItem? _selectedFragment;

  TunnelMode _selectedMode = TunnelMode.tun;
  RouteMode _routeMode = RouteMode.auto;
  String _autoPreferredKind = '';
  bool _isFullScan = false;
  bool _isRetestingAll = false;
  int _retestAllStage = 0;
  bool _autoConnectAfterFullScan = false;
  ({bool isCdn, bool isFragment, ProxyChainItem item})? _activeConnectedTarget;
  bool _wasConnected = false;
  bool _busyConnecting = false;
  bool _connectInFlight = false;
  int _inFlightTargetSpeed = 0;
  int _connectEpoch = 0;
  String _connectError = '';
  bool _busyFreeingPort = false;
  String _portConflictDetail = '';
  bool _portConflictNeedsAdmin = false;
  List<PortProcess> _portConflictAdminProcesses = const [];
  ({
    ProxyChainItem item,
    TunnelMode mode,
    bool direct,
    ProxyChainItem? rollbackChain,
    TunnelMode? rollbackMode,
  })? _lastFailedConnect;
  ProxyChainItem? _pendingConnectChain;
  TunnelMode? _pendingConnectMode;
  bool _pendingConnectDirect = false;

  String _searchQuery = '';
  ChainSortMode _sortMode = ChainSortMode.fastest;

  AppSettingsData _settings = const AppSettingsData();
  GeoDataStatus _geoStatus = const GeoDataStatus();
  final ValueNotifier<GeoDataStatus> _geoStatusNotifier =
      ValueNotifier<GeoDataStatus>(const GeoDataStatus());
  final ValueNotifier<int> _routingUiTick = ValueNotifier<int>(0);
  Timer? _settingsEffectTimer;
  bool _pendingParseMainConfig = false;
  bool _pendingReconnectOnSettings = false;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    DesktopTrayService.instance.setHandlers(
      onTunnelModeSelected: (mode) {
        if (!mounted || _disposed || _initializing || _shuttingDown) return;
        unawaited(_onModeChanged(mode));
      },
      onQuitRequested: _handleQuitRequested,
      onWindowVisibilityChanged: _onWindowVisibilityChanged,
    );
    _boot();
    if (widget.clientOverride == null) {
      _updates.start();
      _statusNotifier.addListener(_checkUpdateOnConnect);
    }
  }

  bool get _isMobile =>
      widget.isMobileOverride ?? (Platform.isAndroid || Platform.isIOS);

  // GitHub may only be reachable once the tunnel is up.
  void _checkUpdateOnConnect() {
    final connected = _statusNotifier.value.connected;
    if (connected && !_updateSawConnected) unawaited(_updates.check());
    _updateSawConnected = connected;
  }

  Future<void> _installUpdate() async {
    try {
      await _updates.install(quit: _handleQuitRequested);
    } catch (_) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(content: Text('Could not install the update. Try again.')),
      );
    }
  }

  void _onWindowVisibilityChanged(bool visible) {
    if (_windowVisible == visible) return;
    _windowVisible = visible;
    if (!visible || !mounted || _disposed) return;
    _uiCoalesceTimer?.cancel();
    _uiCoalesceTimer = null;
    _statusNotifier.value = _status;
    _progressNotifier.value = _progress;
    _cdnProgressNotifier.value = _cdnProgress;
    _fragmentProgressNotifier.value = _fragmentProgress;
    _savedProgressNotifier.value = _savedProgress;
    if (_dirtyWhileHidden) {
      _dirtyWhileHidden = false;
      setState(() {});
    } else {
      // Refresh Scan panel offstage state if needed without rebuilding when unchanged.
      setState(() {});
    }
  }

  // The status light reads many fields, so keep the Windows icon in step with
  // every change instead of at each place that could move it.
  @override
  void setState(VoidCallback fn) {
    super.setState(fn);
    _syncTrayState();
  }

  void _scheduleUiRefresh({bool coalesce = false}) {
    if (!_windowVisible) {
      _dirtyWhileHidden = true;
      _syncTrayState();
      return;
    }
    if (coalesce) {
      if (_uiCoalesceTimer?.isActive ?? false) return;
      _uiCoalesceTimer = Timer(const Duration(milliseconds: 120), () {
        _uiCoalesceTimer = null;
        if (mounted && !_disposed && _windowVisible) {
          setState(() {});
        } else if (!_windowVisible) {
          _dirtyWhileHidden = true;
        }
      });
      return;
    }
    _uiCoalesceTimer?.cancel();
    _uiCoalesceTimer = null;
    setState(() {});
  }

  void _invalidateBridgeCaches() {
    _sortedChainsCache = null;
    _sortedSavedChainsCache = null;
  }

  void _invalidateCdnCaches() {
    _sortedCdnCache = null;
    _sortedSavedCdnCache = null;
  }

  void _invalidateFragCaches() {
    _sortedFragCache = null;
    _sortedSavedFragCache = null;
  }

  void _invalidateAllListCaches() {
    _invalidateBridgeCaches();
    _invalidateCdnCaches();
    _invalidateFragCaches();
  }

  List<ProxyChainItem> get _cachedSortedChains =>
      _sortedChainsCache ??= List<ProxyChainItem>.unmodifiable(
        _sortedChains(_chains, sortByIndexWhenOrderFound: true),
      );

  List<ProxyChainItem> get _cachedSortedSavedChains =>
      _sortedSavedChainsCache ??= List<ProxyChainItem>.unmodifiable(
        _sortedChains(_savedChains, sortByIndexWhenOrderFound: false),
      );

  List<ProxyChainItem> get _cachedSortedCdns =>
      _sortedCdnCache ??= List<ProxyChainItem>.unmodifiable(
        List<ProxyChainItem>.of(_cdnItems)..sort(compareBridgesFastest),
      );

  List<ProxyChainItem> get _cachedSortedSavedCdns =>
      _sortedSavedCdnCache ??= List<ProxyChainItem>.unmodifiable(
        List<ProxyChainItem>.of(_savedCdnItems)..sort(compareBridgesFastest),
      );

  List<ProxyChainItem> get _cachedSortedFrags =>
      _sortedFragCache ??= List<ProxyChainItem>.unmodifiable(
        List<ProxyChainItem>.of(_fragmentItems)..sort(compareBridgesFastest),
      );

  List<ProxyChainItem> get _cachedSortedSavedFrags =>
      _sortedSavedFragCache ??= List<ProxyChainItem>.unmodifiable(
        List<ProxyChainItem>.of(_savedFragmentItems)
          ..sort(compareBridgesFastest),
      );

  @override
  void dispose() {
    _disposed = true;
    _settingsEffectTimer?.cancel();
    _persistDebounceTimer?.cancel();
    _uiCoalesceTimer?.cancel();
    _updates.dispose();
    _statusNotifier.dispose();
    _progressNotifier.dispose();
    _cdnProgressNotifier.dispose();
    _fragmentProgressNotifier.dispose();
    _savedProgressNotifier.dispose();
    _geoStatusNotifier.dispose();
    _routingUiTick.dispose();
    DesktopTrayService.instance.setHandlers();
    WidgetsBinding.instance.removeObserver(this);
    _client?.dispose();
    _launcher.stop();
    super.dispose();
  }

  Future<void> _cleanupCoreAndTray() async {
    if (_client != null) {
      if (Platform.isAndroid && _status.mode != TunnelMode.localProxy) {
        try {
          await _launcher.disconnectAndroidVpn().timeout(
            const Duration(seconds: 2),
          );
        } catch (_) {}
      }
      try {
        await _client!.shutdown(proxyPort: _settings.proxyPort);
      } catch (_) {
        try {
          await _client!
              .reconcileSystemProxy(
                expectSystemProxy: false,
                proxyPort: _settings.proxyPort,
              )
              .timeout(const Duration(seconds: 2));
        } catch (_) {}
        try {
          await _client!.disconnect().timeout(const Duration(seconds: 3));
        } catch (_) {}
      }
    }

    try {
      await DesktopTrayService.instance.removeTrayIcon();
    } catch (_) {}
  }

  Future<void> _handleQuitRequested() async {
    if (_shuttingDown || _disposed) return;
    _pendingConnectChain = null;
    _pendingConnectMode = null;
    _pendingConnectDirect = false;
    _settingsEffectTimer?.cancel();
    _persistDebounceTimer?.cancel();
    _uiCoalesceTimer?.cancel();

    if (mounted) {
      setState(() {
        _shuttingDown = true;
        _shutdownStatus = 'Shutting down...';
      });
    }
    // Yield briefly so the UI paints the shutdown screen before blocking cleanups.
    await Future<void>.delayed(const Duration(milliseconds: 50));

    try {
      await _saveStateNow().timeout(const Duration(seconds: 2));
    } catch (_) {}

    if (_client != null && mounted) {
      setState(() {
        _shutdownStatus = 'Cleaning up network & proxy...';
      });
    }
    await _cleanupCoreAndTray();

    _disposed = true;
    _client?.dispose();
    await _launcher.stop();
  }

  void _syncTrayState() {
    if (_shuttingDown) return;
    unawaited(
      DesktopTrayService.instance.syncState(
        tunnelMode: _selectedMode,
        busyConnecting: _busyConnecting,
        closeBehavior: _settings.closeBehavior,
        connected: _status.connected,
        killSwitchLocked: _status.killSwitchLocked,
        isDev: kIsDevBuild,
        badge: _trayBadge,
      ),
    );
    _syncTrayHoverText();
  }

  TrayBadge get _trayBadge => switch (_lightStatus) {
    LightStatus.off => TrayBadge.off,
    LightStatus.finding => TrayBadge.finding,
    LightStatus.blocked => TrayBadge.blocked,
    LightStatus.on =>
      _status.mode == TunnelMode.tun ? TrayBadge.vpn : TrayBadge.proxy,
  };

  void _syncTrayHoverText() {
    const name = kIsDevBuild ? 'chori DEV' : 'chori';
    final light = _lightStatus;
    final speeds =
        '↓ ${formatBandwidth(_status.downlinkBytesPerSec)}  '
        '↑ ${formatBandwidth(_status.uplinkBytesPerSec)}';
    final state = switch (light) {
      LightStatus.off => 'Not connected',
      LightStatus.finding =>
        _busyConnecting ? 'Connecting' : 'Finding a route',
      LightStatus.blocked => 'Traffic blocked',
      LightStatus.on => '${_status.mode.label}\n$speeds',
    };
    unawaited(
      DesktopTrayService.instance.setHoverText(
        // Speeds first: Windows cuts long titles at the end.
        title: light == LightStatus.on ? '$speeds - $name' : name,
        tooltip: '$name - $state',
      ),
    );
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.detached) {
      unawaited(_handleQuitRequested());
    }
  }

  AppStateData _snapshotState() {
    return AppStateData(
      settings: _settings,
      bridges: List<ProxyChainItem>.of(_chains),
      savedBridges: List<ProxyChainItem>.of(_savedChains),
      cdnItems: List<ProxyChainItem>.of(_cdnItems),
      savedCdnItems: List<ProxyChainItem>.of(_savedCdnItems),
      fragmentItems: List<ProxyChainItem>.of(_fragmentItems),
      savedFragmentItems: List<ProxyChainItem>.of(_savedFragmentItems),
      selectedBridgeId: _selectedChain?.hop.id ?? '',
      selectedCdnId: _selectedCdn?.hop.id ?? '',
      selectedFragmentId: _selectedFragment?.hop.id ?? '',
      selectedMode: _selectedMode,
      selectedRouteMode: _routeMode,
      autoPreferredKind: _autoPreferredKind,
      wasConnected: _wasConnected,
      sortOrderFound: _sortMode == ChainSortMode.orderFound,
      directSpeedBytesPerSec: _directSpeed.speedBytesPerSec,
      directSpeedTestedAt: _directSpeed.testedAt,
    );
  }

  Future<void> _saveStateNow() {
    _persistDebounceTimer?.cancel();
    _persistDebounceTimer = null;
    return widget.storage.save(_snapshotState());
  }

  void _persistState() {
    unawaited(_saveStateNow());
  }

  void _schedulePersistState() {
    if (_persistDebounceTimer?.isActive ?? false) return;
    _persistDebounceTimer = Timer(const Duration(milliseconds: 1500), () {
      if (_disposed) return;
      _persistState();
    });
  }

  bool _isChainSaved(String hopId) {
    return hopId.isNotEmpty && _savedChains.any((c) => c.hop.id == hopId);
  }

  bool _isCdnSaved(String hopId) {
    return hopId.isNotEmpty && _savedCdnItems.any((c) => c.hop.id == hopId);
  }

  bool _isFragmentSaved(String hopId) {
    return hopId.isNotEmpty &&
        _savedFragmentItems.any((c) => c.hop.id == hopId);
  }

  ProxyChainItem? _firstAvailableBridge() {
    if (_savedChains.isNotEmpty) return _savedChains.first;
    final sorted = _sortedChains(_chains, sortByIndexWhenOrderFound: true);
    return sorted.isNotEmpty ? sorted.first : null;
  }

  ProxyChainItem? _firstAvailableCdn() {
    if (_savedCdnItems.isNotEmpty) return _savedCdnItems.first;
    final sorted = List<ProxyChainItem>.of(_cdnItems)
      ..sort(compareBridgesFastest);
    return sorted.isNotEmpty ? sorted.first : null;
  }

  ProxyChainItem? _fastestAvailableBridge() {
    final all = [..._savedChains, ..._chains];
    if (all.isEmpty) return null;
    all.sort(compareBridgesFastest);
    return all.first;
  }

  ProxyChainItem? _fastestAvailableCdn() {
    final all = [..._savedCdnItems, ..._cdnItems];
    if (all.isEmpty) return null;
    all.sort(compareBridgesFastest);
    return all.first;
  }

  ProxyChainItem? _firstAvailableFragment() {
    if (_savedFragmentItems.isNotEmpty) return _savedFragmentItems.first;
    final sorted = List<ProxyChainItem>.of(_fragmentItems)
      ..sort(compareBridgesFastest);
    return sorted.isNotEmpty ? sorted.first : null;
  }

  ProxyChainItem? _fastestAvailableFragment() {
    final all = [..._savedFragmentItems, ..._fragmentItems];
    if (all.isEmpty) return null;
    all.sort(compareBridgesFastest);
    return all.first;
  }

  ({bool isCdn, bool isFragment, ProxyChainItem item})?
  _fastestOverallTarget() {
    final cdn = _fastestAvailableCdn();
    final frag = _fastestAvailableFragment();
    final bridge = _fastestAvailableBridge();
    final candidates = <({bool isCdn, bool isFragment, ProxyChainItem item})>[
      if (cdn != null) (isCdn: true, isFragment: false, item: cdn),
      if (frag != null) (isCdn: false, isFragment: true, item: frag),
      if (bridge != null) (isCdn: false, isFragment: false, item: bridge),
    ];
    if (candidates.isEmpty) return null;
    candidates.sort((a, b) => compareBridgesFastest(a.item, b.item));
    return candidates.first;
  }

  ({bool isCdn, bool isFragment, ProxyChainItem item})?
  _fastestTargetForRouteMode() {
    final item = switch (_routeMode) {
      RouteMode.auto => null,
      RouteMode.cdn => _fastestAvailableCdn(),
      RouteMode.fragment => _fastestAvailableFragment(),
      RouteMode.bridge => _fastestAvailableBridge(),
    };
    if (_routeMode == RouteMode.auto) return _fastestOverallTarget();
    if (item == null) return null;
    return (
      isCdn: _routeMode == RouteMode.cdn,
      isFragment: _routeMode == RouteMode.fragment,
      item: item,
    );
  }

  /// A route above this is worth connecting to before the scan ends: 1 MB/s,
  /// or half the direct speed on slower lines. Zero when direct is blocked.
  int get _goodRouteSpeed =>
      math.max(0, math.min(_directSpeed.speedBytesPerSec ~/ 2, 1024 * 1024));

  ({bool isCdn, bool isFragment, ProxyChainItem item})?
  _targetForActiveStatus() {
    if (!_status.connected || _status.activeChainId.isEmpty) return null;
    final activeId = _status.activeChainId;
    if (_activeStatusIsFragment) {
      final frag =
          _findFragmentById(activeId) ??
          (_activeConnectedTarget?.item.hop.id == activeId
              ? _activeConnectedTarget!.item
              : null);
      if (frag != null) {
        return (isCdn: false, isFragment: true, item: frag);
      }
    }
    if (_activeStatusIsCdn) {
      final cdn =
          _findCdnById(activeId) ??
          (_activeConnectedTarget?.item.hop.id == activeId
              ? _activeConnectedTarget!.item
              : null);
      if (cdn != null) {
        return (isCdn: true, isFragment: false, item: cdn);
      }
    }
    final bridge =
        _findChainById(activeId) ??
        (_activeConnectedTarget?.item.hop.id == activeId
            ? _activeConnectedTarget!.item
            : null);
    if (bridge != null) {
      return (isCdn: false, isFragment: false, item: bridge);
    }
    return _activeConnectedTarget;
  }

  ({bool isCdn, bool isFragment, ProxyChainItem item})? get _effectiveTarget {
    switch (_routeMode) {
      case RouteMode.cdn:
        final cdn = _selectedCdn ?? _firstAvailableCdn();
        if (cdn == null) return null;
        return (isCdn: true, isFragment: false, item: cdn);
      case RouteMode.fragment:
        final frag = _selectedFragment ?? _firstAvailableFragment();
        if (frag == null) return null;
        return (isCdn: false, isFragment: true, item: frag);
      case RouteMode.bridge:
        final bridge = _selectedChain ?? _firstAvailableBridge();
        if (bridge == null) return null;
        return (isCdn: false, isFragment: false, item: bridge);
      case RouteMode.auto:
        if (_status.connected) {
          return _targetForActiveStatus() ?? _fastestOverallTarget();
        }
        return _fastestOverallTarget();
    }
  }

  bool get _activeStatusIsCdn {
    final activeId = _status.activeChainId;
    if (activeId.isEmpty) return false;
    return activeId.startsWith('cdn-') ||
        _cdnItems.any((c) => c.hop.id == activeId) ||
        _savedCdnItems.any((c) => c.hop.id == activeId);
  }

  bool get _activeStatusIsFragment {
    final activeId = _status.activeChainId;
    if (activeId.isEmpty) return false;
    return activeId.startsWith('frag-') ||
        _fragmentItems.any((c) => c.hop.id == activeId) ||
        _savedFragmentItems.any((c) => c.hop.id == activeId);
  }

  bool get _activeStatusIsDirect =>
      _activeStatusIsCdn || _activeStatusIsFragment;

  void _toggleSaveFragment(ProxyChainItem item) {
    final id = item.hop.id;
    if (id.isEmpty) return;
    setState(() {
      final existingIdx = _savedFragmentItems.indexWhere((c) => c.hop.id == id);
      if (existingIdx >= 0) {
        _savedFragmentItems.removeAt(existingIdx);
        if (!_status.connected &&
            _selectedFragment?.hop.id == id &&
            !_fragmentItems.any((c) => c.hop.id == id)) {
          _selectedFragment = _savedFragmentItems.isNotEmpty
              ? _savedFragmentItems.first
              : (_fragmentItems.isNotEmpty ? _fragmentItems.first : null);
        }
      } else {
        _savedFragmentItems.add(item);
      }
      _invalidateFragCaches();
    });
    _persistState();
  }

  void _toggleSaveCdn(ProxyChainItem item) {
    final id = item.hop.id;
    if (id.isEmpty) return;
    setState(() {
      final existingIdx = _savedCdnItems.indexWhere((c) => c.hop.id == id);
      if (existingIdx >= 0) {
        _savedCdnItems.removeAt(existingIdx);
        if (!_status.connected &&
            _selectedCdn?.hop.id == id &&
            !_cdnItems.any((c) => c.hop.id == id)) {
          _selectedCdn = _savedCdnItems.isNotEmpty
              ? _savedCdnItems.first
              : (_cdnItems.isNotEmpty ? _cdnItems.first : null);
        }
      } else {
        _savedCdnItems.add(item);
      }
      _invalidateCdnCaches();
    });
    _persistState();
  }

  List<ProxyChainItem> _sortedChains(
    List<ProxyChainItem> items, {
    required bool sortByIndexWhenOrderFound,
  }) {
    final list = List<ProxyChainItem>.of(items);
    if (_sortMode == ChainSortMode.fastest) {
      list.sort(compareBridgesFastest);
    } else if (sortByIndexWhenOrderFound) {
      list.sort((a, b) => a.index.compareTo(b.index));
    }
    return list;
  }

  void _toggleSaveChain(ProxyChainItem item) {
    final id = item.hop.id;
    if (id.isEmpty) return;
    setState(() {
      final existingIdx = _savedChains.indexWhere((c) => c.hop.id == id);
      if (existingIdx >= 0) {
        _savedChains.removeAt(existingIdx);
        if (!_status.connected &&
            _selectedChain?.hop.id == id &&
            !_chains.any((c) => c.hop.id == id)) {
          _selectedChain = _savedChains.isNotEmpty
              ? _savedChains.first
              : (_chains.isNotEmpty ? _chains.first : null);
        }
      } else {
        _savedChains.add(item);
      }
      _invalidateBridgeCaches();
    });
    _persistState();
  }

  Future<void> _boot() async {
    setState(() {
      _initializing = true;
      _initError = '';
    });

    final saved = await widget.storage.load();
    final osStartupEnabled = await StartupService.instance.isEnabled();
    if (!mounted) return;

    final effectiveSettings =
        (osStartupEnabled != null &&
            osStartupEnabled != saved.settings.runAtStartup)
        ? saved.settings.copyWith(runAtStartup: osStartupEnabled)
        : saved.settings;

    final allRestored = [...saved.savedBridges, ...saved.bridges];
    ProxyChainItem? restoredChain;
    if (allRestored.isNotEmpty) {
      restoredChain = allRestored.cast<ProxyChainItem?>().firstWhere(
        (b) => b?.hop.id == saved.selectedBridgeId,
        orElse: () => allRestored.first,
      );
    }

    final allRestoredCdn = [...saved.savedCdnItems, ...saved.cdnItems];
    ProxyChainItem? restoredCdn;
    if (allRestoredCdn.isNotEmpty) {
      restoredCdn = allRestoredCdn.cast<ProxyChainItem?>().firstWhere(
        (c) => c?.hop.id == saved.selectedCdnId,
        orElse: () => allRestoredCdn.first,
      );
    }

    final allRestoredFragments = [
      ...saved.savedFragmentItems,
      ...saved.fragmentItems,
    ];
    ProxyChainItem? restoredFragment;
    if (allRestoredFragments.isNotEmpty) {
      restoredFragment = allRestoredFragments
          .cast<ProxyChainItem?>()
          .firstWhere(
            (c) => c?.hop.id == saved.selectedFragmentId,
            orElse: () => allRestoredFragments.first,
          );
    }

    setState(() {
      _settings = effectiveSettings;
      _savedChains
        ..clear()
        ..addAll(saved.savedBridges);
      _chains
        ..clear()
        ..addAll(saved.bridges);
      _savedCdnItems
        ..clear()
        ..addAll(saved.savedCdnItems);
      _cdnItems
        ..clear()
        ..addAll(saved.cdnItems);
      _savedFragmentItems
        ..clear()
        ..addAll(saved.savedFragmentItems);
      _fragmentItems
        ..clear()
        ..addAll(saved.fragmentItems);
      _invalidateAllListCaches();
      _selectedChain = restoredChain;
      _selectedCdn = restoredCdn;
      _selectedFragment = restoredFragment;
      _selectedMode = saved.selectedMode;
      _routeMode = saved.selectedRouteMode;
      _autoPreferredKind = saved.autoPreferredKind;
      _wasConnected = saved.wasConnected;
      _sortMode = saved.sortOrderFound
          ? ChainSortMode.orderFound
          : ChainSortMode.fastest;
      if (saved.directSpeedTestedAt > 0 || saved.directSpeedBytesPerSec != 0) {
        _directSpeed = DirectSpeedStatus(
          running: false,
          speedBytesPerSec: saved.directSpeedBytesPerSec,
          testedAt: saved.directSpeedTestedAt,
        );
      }
    });
    if (effectiveSettings.runAtStartup != saved.settings.runAtStartup) {
      _persistState();
    }
    if (effectiveSettings.runAtStartup) {
      unawaited(StartupService.instance.setEnabled(true).catchError((_) {}));
    }
    _syncTrayState();

    try {
      if (widget.clientOverride != null) {
        _client = widget.clientOverride;
      } else {
        final endpoint = await _launcher.start();
        if (_disposed) {
          await _launcher.stop();
          return;
        }
        _client = CoreClient(endpoint);
      }

      final st = await _client!.getStatus();
      _client!.listenEvents(
        onProgress: (p) {
          if (!mounted) return;
          final bool wasRunning = _progress.running;
          final bool hasAnyBridges =
              _chains.isNotEmpty || _savedChains.isNotEmpty;
          final bool structuralChange =
              _progress.running != p.running ||
              (_progress.phase == 'idle') != (p.phase == 'idle') ||
              (_progress.phase == 'error') != (p.phase == 'error') ||
              _progress.mainConfigRemark != p.mainConfigRemark ||
              (!hasAnyBridges && _progress.message != p.message) ||
              (p.phase == 'error' && _progress.error != p.error);
          _progress = p;
          if (_windowVisible) {
            _progressNotifier.value = p;
          }
          if (structuralChange) {
            _scheduleUiRefresh();
          }
          if (wasRunning &&
              !p.running &&
              (_chains.isNotEmpty || _persistDebounceTimer != null)) {
            _persistState();
          }
          if (!p.running && _isFullScan) {
            final bool shouldAutoConnect = _autoConnectAfterFullScan;
            _isFullScan = false;
            _autoConnectAfterFullScan = false;
            _scheduleUiRefresh();
            if (shouldAutoConnect &&
                p.phase != 'stopped' &&
                !_status.connected &&
                !_connectInFlight) {
              final target = _effectiveTarget;
              if (target != null) {
                unawaited(
                  _connectBridge(
                    target.item,
                    _selectedMode,
                    direct: target.isCdn || target.isFragment,
                  ),
                );
              } else {
                _connectError =
                    'No working CDN, Fragment, or Bridge endpoints found during scan.';
                _scheduleUiRefresh();
              }
            } else if (p.phase != 'stopped') {
              _maybeSwitchAutoToFasterAfterScan();
            }
          } else if (!p.running && _isRetestingAll && _retestAllStage == 2) {
            if (p.phase == 'stopped') {
              _isRetestingAll = false;
              _scheduleUiRefresh();
            } else {
              unawaited(_advanceRetestAll(3));
            }
          } else if (wasRunning &&
              !p.running &&
              !_isFullScan &&
              !_isRetestingAll &&
              p.phase != 'stopped') {
            _maybeSwitchAutoToFasterAfterScan();
          }
        },
        onChainFound: (item) {
          if (!mounted) return;
          final existingIdx = _chains.indexWhere(
            (c) => c.hop.id == item.hop.id,
          );
          if (existingIdx >= 0) {
            _chains[existingIdx] = item;
          } else {
            _chains.add(item);
          }
          final savedIdx = _savedChains.indexWhere(
            (c) => c.hop.id == item.hop.id,
          );
          if (savedIdx >= 0) {
            _savedChains[savedIdx] = item;
          }
          if (_status.connected && _status.activeChainId == item.hop.id) {
            _selectedChain = item;
            if (!_activeStatusIsDirect) {
              _activeConnectedTarget = (
                isCdn: false,
                isFragment: false,
                item: item,
              );
            }
          } else {
            _selectedChain ??= item;
          }
          _invalidateBridgeCaches();
          _scheduleUiRefresh(coalesce: _chains.length > 1);
          _schedulePersistState();
          _maybeAutoConnectOrSwitchDuringScan();
        },
        onChainsSnapshot: (list) {
          if (!mounted || list.isEmpty) return;
          _chains
            ..clear()
            ..addAll(list);
          for (final item in list) {
            final savedIdx = _savedChains.indexWhere(
              (c) => c.hop.id == item.hop.id,
            );
            if (savedIdx >= 0) {
              _savedChains[savedIdx] = item;
            }
          }
          if (_status.connected && _status.activeChainId.isNotEmpty) {
            final active = _findChainById(_status.activeChainId);
            if (active != null) {
              _selectedChain = active;
              if (!_activeStatusIsDirect) {
                _activeConnectedTarget = (
                  isCdn: false,
                  isFragment: false,
                  item: active,
                );
              }
            }
          }
          _selectedChain ??= _savedChains.isNotEmpty
              ? _savedChains.first
              : _chains.first;
          _invalidateBridgeCaches();
          _scheduleUiRefresh(coalesce: _chains.length > 1);
          _schedulePersistState();
          _maybeAutoConnectOrSwitchDuringScan();
        },
        onCdnProgress: (p) {
          if (!mounted) return;
          final bool wasRunning = _cdnProgress.running;
          final bool structuralChange =
              _cdnProgress.running != p.running ||
              (_cdnProgress.phase == 'idle') != (p.phase == 'idle') ||
              (_cdnProgress.phase == 'error') != (p.phase == 'error') ||
              (_cdnItems.isEmpty && _cdnProgress.message != p.message) ||
              (p.phase == 'error' && _cdnProgress.error != p.error);
          _cdnProgress = p;
          if (_windowVisible) {
            _cdnProgressNotifier.value = p;
          }
          if (structuralChange) {
            _scheduleUiRefresh();
          }
          if (wasRunning &&
              !p.running &&
              (_cdnItems.isNotEmpty || _persistDebounceTimer != null)) {
            _persistState();
          }
          if (!p.running && _isFullScan) {
            if (p.phase == 'stopped') {
              _isFullScan = false;
              _autoConnectAfterFullScan = false;
              _scheduleUiRefresh();
            } else {
              unawaited(_startFragmentScan());
            }
          } else if (!p.running && _isRetestingAll && _retestAllStage == 0) {
            if (p.phase == 'stopped') {
              _isRetestingAll = false;
              _scheduleUiRefresh();
            } else {
              unawaited(_advanceRetestAll(1));
            }
          } else if (wasRunning &&
              !p.running &&
              !_isFullScan &&
              !_isRetestingAll &&
              p.phase != 'stopped') {
            _maybeSwitchAutoToFasterAfterScan();
          }
        },
        onCdnFound: (item) {
          if (!mounted) return;
          final existingIdx = _cdnItems.indexWhere(
            (c) => c.hop.id == item.hop.id,
          );
          if (existingIdx >= 0) {
            _cdnItems[existingIdx] = item;
          } else {
            _cdnItems.add(item);
          }
          _cdnItems.sort(compareBridgesFastest);
          final savedIdx = _savedCdnItems.indexWhere(
            (c) => c.hop.id == item.hop.id,
          );
          if (savedIdx >= 0) {
            _savedCdnItems[savedIdx] = item;
          }
          if (_status.connected && _status.activeChainId == item.hop.id) {
            _selectedCdn = item;
            if (_activeStatusIsCdn) {
              _activeConnectedTarget = (
                isCdn: true,
                isFragment: false,
                item: item,
              );
            }
          } else if (!(_status.connected && _activeStatusIsCdn) &&
              (_selectedCdn == null || !_isCdnSaved(_selectedCdn!.hop.id))) {
            _selectedCdn = _cdnItems.first;
          } else {
            _selectedCdn ??= item;
          }
          _invalidateCdnCaches();
          _scheduleUiRefresh(coalesce: _cdnItems.length > 1);
          _schedulePersistState();
          _maybeAutoConnectOrSwitchDuringScan();
        },
        onCdnSnapshot: (list) {
          if (!mounted || list.isEmpty) return;
          _cdnItems
            ..clear()
            ..addAll(list);
          for (final item in list) {
            final savedIdx = _savedCdnItems.indexWhere(
              (c) => c.hop.id == item.hop.id,
            );
            if (savedIdx >= 0) {
              _savedCdnItems[savedIdx] = item;
            }
          }
          if (_status.connected && _status.activeChainId.isNotEmpty) {
            final active = _findCdnById(_status.activeChainId);
            if (active != null) {
              _selectedCdn = active;
              if (_activeStatusIsCdn) {
                _activeConnectedTarget = (
                  isCdn: true,
                  isFragment: false,
                  item: active,
                );
              }
            }
          }
          _selectedCdn ??= _savedCdnItems.isNotEmpty
              ? _savedCdnItems.first
              : _cdnItems.first;
          _invalidateCdnCaches();
          _scheduleUiRefresh(coalesce: _cdnItems.length > 1);
          _schedulePersistState();
          _maybeAutoConnectOrSwitchDuringScan();
        },
        onFragmentProgress: (p) {
          if (!mounted) return;
          final bool wasRunning = _fragmentProgress.running;
          final bool structuralChange =
              _fragmentProgress.running != p.running ||
              (_fragmentProgress.phase == 'idle') != (p.phase == 'idle') ||
              (_fragmentProgress.phase == 'error') != (p.phase == 'error') ||
              (_fragmentItems.isEmpty &&
                  _fragmentProgress.message != p.message) ||
              (p.phase == 'error' && _fragmentProgress.error != p.error);
          _fragmentProgress = p;
          if (_windowVisible) {
            _fragmentProgressNotifier.value = p;
          }
          if (structuralChange) {
            _scheduleUiRefresh();
          }
          if (wasRunning &&
              !p.running &&
              (_fragmentItems.isNotEmpty || _persistDebounceTimer != null)) {
            _persistState();
          }
          if (!p.running && _isFullScan) {
            if (p.phase == 'stopped') {
              _isFullScan = false;
              _autoConnectAfterFullScan = false;
              _scheduleUiRefresh();
            } else {
              unawaited(_startScan());
            }
          } else if (!p.running && _isRetestingAll && _retestAllStage == 1) {
            if (p.phase == 'stopped') {
              _isRetestingAll = false;
              _scheduleUiRefresh();
            } else {
              unawaited(_advanceRetestAll(2));
            }
          } else if (wasRunning &&
              !p.running &&
              !_isFullScan &&
              !_isRetestingAll &&
              p.phase != 'stopped') {
            _maybeSwitchAutoToFasterAfterScan();
          }
        },
        onFragmentFound: (item) {
          if (!mounted) return;
          final existingIdx = _fragmentItems.indexWhere(
            (c) => c.hop.id == item.hop.id,
          );
          if (existingIdx >= 0) {
            _fragmentItems[existingIdx] = item;
          } else {
            _fragmentItems.add(item);
          }
          _fragmentItems.sort(compareBridgesFastest);
          final savedIdx = _savedFragmentItems.indexWhere(
            (c) => c.hop.id == item.hop.id,
          );
          if (savedIdx >= 0) {
            _savedFragmentItems[savedIdx] = item;
          }
          if (_status.connected && _status.activeChainId == item.hop.id) {
            _selectedFragment = item;
            if (_activeStatusIsFragment) {
              _activeConnectedTarget = (
                isCdn: false,
                isFragment: true,
                item: item,
              );
            }
          } else if (!(_status.connected && _activeStatusIsFragment) &&
              (_selectedFragment == null ||
                  !_isFragmentSaved(_selectedFragment!.hop.id))) {
            _selectedFragment = _fragmentItems.first;
          } else {
            _selectedFragment ??= item;
          }
          _invalidateFragCaches();
          _scheduleUiRefresh(coalesce: _fragmentItems.length > 1);
          _schedulePersistState();
          _maybeAutoConnectOrSwitchDuringScan();
        },
        onFragmentSnapshot: (list) {
          if (!mounted || list.isEmpty) return;
          _fragmentItems
            ..clear()
            ..addAll(list);
          for (final item in list) {
            final savedIdx = _savedFragmentItems.indexWhere(
              (c) => c.hop.id == item.hop.id,
            );
            if (savedIdx >= 0) {
              _savedFragmentItems[savedIdx] = item;
            }
          }
          if (_status.connected && _status.activeChainId.isNotEmpty) {
            final active = _findFragmentById(_status.activeChainId);
            if (active != null) {
              _selectedFragment = active;
              if (_activeStatusIsFragment) {
                _activeConnectedTarget = (
                  isCdn: false,
                  isFragment: true,
                  item: active,
                );
              }
            }
          }
          _selectedFragment ??= _savedFragmentItems.isNotEmpty
              ? _savedFragmentItems.first
              : _fragmentItems.first;
          _invalidateFragCaches();
          _scheduleUiRefresh(coalesce: _fragmentItems.length > 1);
          _schedulePersistState();
          _maybeAutoConnectOrSwitchDuringScan();
        },
        onDirectSpeed: (ds) {
          if (!mounted) return;
          final bool wasRunning = _directSpeed.running;
          _directSpeed = ds;
          _scheduleUiRefresh();
          if (!ds.running && wasRunning && ds.testedAt > 0) {
            _persistState();
          }
          if (!ds.running && wasRunning && _isFullScan) {
            if (ds.error == 'stopped') {
              _isFullScan = false;
              _autoConnectAfterFullScan = false;
              _scheduleUiRefresh();
            } else {
              unawaited(_startCdnScan());
            }
          }
        },
        onSavedProgress: (p) {
          if (!mounted) return;
          final bool wasRunning = _savedProgress.running;
          final bool structuralChange =
              _savedProgress.running != p.running ||
              (_savedProgress.phase == 'idle') != (p.phase == 'idle') ||
              (_savedProgress.phase == 'error') != (p.phase == 'error') ||
              (p.phase == 'error' && _savedProgress.error != p.error);
          _savedProgress = p;
          if (_windowVisible) {
            _savedProgressNotifier.value = p;
          }
          if (structuralChange) {
            _scheduleUiRefresh();
          }
          if (wasRunning && !p.running) {
            _persistState();
            if (_isRetestingAll && _retestAllStage == 3) {
              _isRetestingAll = false;
              _scheduleUiRefresh();
              if (p.phase != 'stopped') {
                _maybeSwitchAutoToFasterAfterScan();
              }
            }
          }
        },
        onSavedItemTested: (item, alive) {
          if (!mounted) return;
          if (item.isCdn) {
            final idx = _savedCdnItems.indexWhere(
              (c) => c.hop.id == item.hop.id,
            );
            if (idx >= 0) _savedCdnItems[idx] = item;
            final scanIdx = _cdnItems.indexWhere(
              (c) => c.hop.id == item.hop.id,
            );
            if (scanIdx >= 0 && alive) _cdnItems[scanIdx] = item;
            if (_selectedCdn?.hop.id == item.hop.id) _selectedCdn = item;
            if (_status.connected &&
                _status.activeChainId == item.hop.id &&
                _activeStatusIsCdn) {
              _activeConnectedTarget = (
                isCdn: true,
                isFragment: false,
                item: item,
              );
            }
            _invalidateCdnCaches();
          } else if (item.isFragment) {
            final idx = _savedFragmentItems.indexWhere(
              (c) => c.hop.id == item.hop.id,
            );
            if (idx >= 0) _savedFragmentItems[idx] = item;
            final scanIdx = _fragmentItems.indexWhere(
              (c) => c.hop.id == item.hop.id,
            );
            if (scanIdx >= 0 && alive) _fragmentItems[scanIdx] = item;
            if (_selectedFragment?.hop.id == item.hop.id) {
              _selectedFragment = item;
            }
            if (_status.connected &&
                _status.activeChainId == item.hop.id &&
                _activeStatusIsFragment) {
              _activeConnectedTarget = (
                isCdn: false,
                isFragment: true,
                item: item,
              );
            }
            _invalidateFragCaches();
          } else {
            final idx = _savedChains.indexWhere((c) => c.hop.id == item.hop.id);
            if (idx >= 0) _savedChains[idx] = item;
            final scanIdx = _chains.indexWhere((c) => c.hop.id == item.hop.id);
            if (scanIdx >= 0 && alive) _chains[scanIdx] = item;
            if (_selectedChain?.hop.id == item.hop.id) _selectedChain = item;
            if (_status.connected &&
                _status.activeChainId == item.hop.id &&
                !_activeStatusIsDirect) {
              _activeConnectedTarget = (
                isCdn: false,
                isFragment: false,
                item: item,
              );
            }
            _invalidateBridgeCaches();
          }
          _scheduleUiRefresh();
          _schedulePersistState();
          if (alive) {
            _maybeAutoConnectOrSwitchDuringScan();
          }
        },
        onStatus: (st) {
          if (!mounted) return;
          final bool droppedToLock = !st.connected && st.killSwitchLocked;
          final bool structuralChange =
              _status.connected != st.connected ||
              _status.connecting != st.connecting ||
              _status.mode != st.mode ||
              _status.activeChainId != st.activeChainId ||
              _status.activeLabel != st.activeLabel ||
              _status.activeHopAddr != st.activeHopAddr ||
              _status.socksPort != st.socksPort ||
              _status.httpPort != st.httpPort ||
              _status.allowLan != st.allowLan ||
              _status.killSwitchActive != st.killSwitchActive ||
              _status.killSwitchLocked != st.killSwitchLocked ||
              _status.isElevated != st.isElevated ||
              _status.error != st.error;
          _status = st;
          if (!st.connected) {
            _activeConnectedTarget = null;
          }
          if (droppedToLock) {
            _wasConnected = false;
            if (st.error.isNotEmpty) {
              _connectError = st.error;
            }
          }
          if (_windowVisible) {
            _statusNotifier.value = st;
          }
          if (structuralChange || droppedToLock) {
            _scheduleUiRefresh();
          }
          if (droppedToLock) {
            _persistState();
          }
          _syncTrayState();
        },
        onGeoDataStatus: (geo) {
          if (!mounted) return;
          _geoStatus = geo;
          _geoStatusNotifier.value = geo;
          _scheduleUiRefresh(coalesce: true);
        },
        onError: (err) {
          if (!mounted) return;
          _connectError = 'Event stream error: $err';
          _scheduleUiRefresh();
        },
      );

      try {
        final syncedGeo = await _client!.setGeoDataConfig(
          _settings.geoDataConfig,
        );
        if (mounted) {
          _geoStatus = syncedGeo;
          _geoStatusNotifier.value = syncedGeo;
        }
      } catch (_) {
        try {
          final fallbackGeo = await _client!.getGeoDataStatus();
          if (mounted) {
            _geoStatus = fallbackGeo;
            _geoStatusNotifier.value = fallbackGeo;
          }
        } catch (_) {}
      }

      try {
        final mainInfo = await _client!.parseMainConfig(
          _settings.mainConfigUri,
        );
        if (mounted) {
          setState(() {
            _progress = ScanProgress(
              phase: _progress.phase,
              message: _progress.message,
              error: _progress.error,
              totalRaw: _progress.totalRaw,
              totalParsed: _progress.totalParsed,
              totalUnique: _progress.totalUnique,
              tcpChecked: _progress.tcpChecked,
              tcpAlive: _progress.tcpAlive,
              pingChecked: _progress.pingChecked,
              pingHealthy: _progress.pingHealthy,
              chainChecked: _progress.chainChecked,
              chainHealthy: _progress.chainHealthy,
              speedChecked: _progress.speedChecked,
              speedHealthy: _progress.speedHealthy,
              directSpeedBytesPerSec: _progress.directSpeedBytesPerSec,
              elapsedMs: _progress.elapsedMs,
              running: _progress.running,
              mainConfigRemark: mainInfo.remark,
            );
            _progressNotifier.value = _progress;
          });
        }
      } catch (_) {}

      if (!mounted) return;
      _status = st;
      _statusNotifier.value = st;
      setState(() {
        _initializing = false;
      });
      _syncTrayState();

      if (saved.wasConnected && !st.connected) {
        final target = _effectiveTarget;
        if (target != null) {
          try {
            await _client!.reconcileSystemProxy(
              expectSystemProxy: saved.selectedMode == TunnelMode.systemProxy,
              proxyPort: _settings.proxyPort,
            );
          } catch (_) {}
          await _connectBridge(
            target.item,
            saved.selectedMode,
            direct: target.isCdn || target.isFragment,
          );
          if (!_status.connected || _status.mode != TunnelMode.systemProxy) {
            try {
              await _client!.reconcileSystemProxy(
                expectSystemProxy: false,
                proxyPort: _settings.proxyPort,
              );
            } catch (_) {}
          }
        } else {
          try {
            await _client!.reconcileSystemProxy(
              expectSystemProxy: false,
              proxyPort: _settings.proxyPort,
            );
          } catch (_) {}
        }
      } else {
        try {
          await _client!.reconcileSystemProxy(
            expectSystemProxy: st.connected && st.mode == TunnelMode.systemProxy,
            proxyPort: _settings.proxyPort,
          );
        } catch (_) {}
      }
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _initializing = false;
        _initError = e.toString();
      });
    }
  }

  Future<void> _startScan({List<ProxyChainItem> items = const []}) async {
    if (_client == null) return;
    final bool isRetest = items.isNotEmpty;
    setState(() {
      _chains.clear();
      _invalidateBridgeCaches();
      if (!_status.connected) {
        final selected = _selectedChain;
        if (selected == null || !_isChainSaved(selected.hop.id)) {
          _selectedChain = _savedChains.isNotEmpty ? _savedChains.first : null;
        }
      }
      _connectError = '';
      _progress = ScanProgress(
        phase: isRetest ? 'real_ping' : 'fetching',
        running: true,
        message: isRetest
            ? 'Re-testing ${items.length} bridges...'
            : 'Downloading configs...',
        mainConfigRemark: _progress.mainConfigRemark,
      );
      _progressNotifier.value = _progress;
    });
    _persistState();
    try {
      await _client!.startScan(
        sourceUrl: kDefaultSourceUrl,
        mainConfigUri: _settings.mainConfigUri,
        bootstrapProxy: _settings.bootstrapProxy,
        maxWorkingChains: _settings.maxWorkingChains,
        pingWorkers: _settings.pingWorkers,
        tcpConcurrency: _settings.tcpConcurrency,
        chainConcurrency: _settings.chainConcurrency,
        speedWorkers: _settings.speedWorkers,
        pingTimeoutMs: _settings.pingTimeoutMs,
        speedTimeoutMs: _settings.speedTimeoutMs,
        directSpeedBytesPerSec: _directSpeed.speedBytesPerSec > 0
            ? _directSpeed.speedBytesPerSec
            : 0,
        items: items,
      );
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _progress = ScanProgress(
          phase: 'error',
          error: e.toString(),
          mainConfigRemark: _progress.mainConfigRemark,
        );
        _progressNotifier.value = _progress;
      });
      if (_isRetestingAll && _retestAllStage == 2) {
        unawaited(_advanceRetestAll(3));
      }
    }
  }

  Future<void> _startCdnScan({List<ProxyChainItem> items = const []}) async {
    if (_client == null) return;
    final bool isRetest = items.isNotEmpty;
    setState(() {
      _cdnItems.clear();
      _invalidateCdnCaches();
      if (!_status.connected) {
        final selected = _selectedCdn;
        if (selected == null || !_isCdnSaved(selected.hop.id)) {
          _selectedCdn = _savedCdnItems.isNotEmpty
              ? _savedCdnItems.first
              : null;
        }
      }
      _connectError = '';
      _cdnProgress = ScanProgress(
        phase: 'real_ping',
        running: true,
        message: isRetest
            ? 'Re-testing ${items.length} CDN endpoints...'
            : 'Testing CDN endpoints...',
      );
      _cdnProgressNotifier.value = _cdnProgress;
    });
    _persistState();
    try {
      await _client!.startCdnScan(
        pingWorkers: _settings.pingWorkers,
        speedWorkers: _settings.speedWorkers,
        pingTimeoutMs: _settings.pingTimeoutMs,
        speedTimeoutMs: _settings.speedTimeoutMs,
        items: items,
      );
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _cdnProgress = ScanProgress(phase: 'error', error: e.toString());
        _cdnProgressNotifier.value = _cdnProgress;
      });
      if (_isFullScan) {
        unawaited(_startFragmentScan());
      } else if (_isRetestingAll && _retestAllStage == 0) {
        unawaited(_advanceRetestAll(1));
      }
    }
  }

  Future<void> _stopCdnScan() async {
    _isFullScan = false;
    _isRetestingAll = false;
    _autoConnectAfterFullScan = false;
    try {
      await _client?.stopCdnScan();
    } catch (_) {}
  }

  Future<void> _startFragmentScan({
    List<ProxyChainItem> items = const [],
  }) async {
    if (_client == null) return;
    final bool isRetest = items.isNotEmpty;
    setState(() {
      _fragmentItems.clear();
      _invalidateFragCaches();
      if (!_status.connected) {
        final selected = _selectedFragment;
        if (selected == null || !_isFragmentSaved(selected.hop.id)) {
          _selectedFragment = _savedFragmentItems.isNotEmpty
              ? _savedFragmentItems.first
              : null;
        }
      }
      _connectError = '';
      _fragmentProgress = ScanProgress(
        phase: 'real_ping',
        running: true,
        message: isRetest
            ? 'Re-testing ${items.length} fragment modes...'
            : 'Testing TCP & TLS fragment modes...',
      );
      _fragmentProgressNotifier.value = _fragmentProgress;
    });
    _persistState();
    try {
      await _client!.startFragmentScan(
        pingWorkers: _settings.pingWorkers,
        speedWorkers: _settings.speedWorkers,
        pingTimeoutMs: _settings.pingTimeoutMs,
        speedTimeoutMs: _settings.speedTimeoutMs,
        items: items,
      );
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _fragmentProgress = ScanProgress(phase: 'error', error: e.toString());
        _fragmentProgressNotifier.value = _fragmentProgress;
      });
      if (_isFullScan) {
        unawaited(_startScan());
      } else if (_isRetestingAll && _retestAllStage == 1) {
        unawaited(_advanceRetestAll(2));
      }
    }
  }

  Future<void> _stopFragmentScan() async {
    _isFullScan = false;
    _isRetestingAll = false;
    _autoConnectAfterFullScan = false;
    try {
      await _client?.stopFragmentScan();
    } catch (_) {}
  }

  Future<void> _startDirectSpeedTest() async {
    if (_client == null) return;
    setState(() {
      _directSpeed = DirectSpeedStatus(
        running: true,
        speedBytesPerSec: 0,
        testedAt: _directSpeed.testedAt,
      );
    });
    try {
      await _client!.startDirectSpeedTest(
        speedTimeoutMs: _settings.speedTimeoutMs,
      );
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _directSpeed = DirectSpeedStatus(
          running: false,
          speedBytesPerSec: -1,
          testedAt: DateTime.now().millisecondsSinceEpoch,
          error: e.toString(),
        );
      });
      _persistState();
      if (_isFullScan) {
        unawaited(_startCdnScan());
      }
    }
  }

  Future<void> _stopDirectSpeedTest() async {
    _isFullScan = false;
    _autoConnectAfterFullScan = false;
    try {
      await _client?.stopDirectSpeedTest();
    } catch (_) {}
  }

  Future<void> _startSavedRetest({List<ProxyChainItem>? itemsOverride}) async {
    if (_client == null) return;
    final items =
        itemsOverride ??
        <ProxyChainItem>[
          ..._savedCdnItems,
          ..._savedFragmentItems,
          ..._savedChains,
        ];
    if (items.isEmpty) {
      if (_isRetestingAll && _retestAllStage == 3) {
        setState(() => _isRetestingAll = false);
      }
      return;
    }
    setState(() {
      _savedProgress = ScanProgress(
        phase: 'real_ping',
        running: true,
        totalUnique: items.length,
        message: 'Re-testing ${items.length} saved items...',
      );
      _savedProgressNotifier.value = _savedProgress;
    });
    try {
      await _client!.startSavedRetest(
        items: items,
        mainConfigUri: _settings.mainConfigUri,
        pingWorkers: _settings.pingWorkers,
        speedWorkers: _settings.speedWorkers,
        pingTimeoutMs: _settings.pingTimeoutMs,
        speedTimeoutMs: _settings.speedTimeoutMs,
      );
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _savedProgress = ScanProgress(phase: 'error', error: e.toString());
        _savedProgressNotifier.value = _savedProgress;
        if (_isRetestingAll && _retestAllStage == 3) {
          _isRetestingAll = false;
        }
      });
    }
  }

  Future<void> _stopSavedRetest() async {
    _isRetestingAll = false;
    try {
      await _client?.stopSavedRetest();
    } catch (_) {}
  }

  Future<void> _retestCdn() async {
    if (_cdnItems.isEmpty) return;
    await _startCdnScan(items: List<ProxyChainItem>.of(_cdnItems));
  }

  Future<void> _retestFragment() async {
    if (_fragmentItems.isEmpty) return;
    await _startFragmentScan(items: List<ProxyChainItem>.of(_fragmentItems));
  }

  Future<void> _retestBridges() async {
    if (_chains.isEmpty) return;
    await _startScan(items: List<ProxyChainItem>.of(_chains));
  }

  Future<void> _retestAll() async {
    if (_client == null) return;
    setState(() {
      _isFullScan = false;
      _isRetestingAll = true;
      _autoConnectAfterFullScan = false;
      _connectError = '';
    });
    await _advanceRetestAll(0);
  }

  Future<void> _advanceRetestAll(int stage) async {
    if (!mounted || !_isRetestingAll) return;
    if (stage <= 0 && _cdnItems.isNotEmpty) {
      _retestAllStage = 0;
      await _retestCdn();
      return;
    }
    if (stage <= 1 && _fragmentItems.isNotEmpty) {
      _retestAllStage = 1;
      await _retestFragment();
      return;
    }
    if (stage <= 2 && _chains.isNotEmpty) {
      _retestAllStage = 2;
      await _retestBridges();
      return;
    }
    if (stage <= 3) {
      final scannedIds = {
        ..._cdnItems.map((e) => e.hop.id),
        ..._fragmentItems.map((e) => e.hop.id),
        ..._chains.map((e) => e.hop.id),
      };
      final extraSaved = [
        ..._savedCdnItems,
        ..._savedFragmentItems,
        ..._savedChains,
      ].where((s) => !scannedIds.contains(s.hop.id)).toList();
      if (extraSaved.isNotEmpty) {
        _retestAllStage = 3;
        await _startSavedRetest(itemsOverride: extraSaved);
        return;
      }
    }
    if (mounted) {
      setState(() => _isRetestingAll = false);
      _maybeSwitchAutoToFasterAfterScan();
    }
  }

  void _clearCdn() => _clearScanned(cdn: true);
  void _clearFragment() => _clearScanned(fragment: true);
  void _clearBridges() => _clearScanned(bridge: true);

  /// Pinned routes survive. If the connected route is cleared, disconnects.
  void _clearScanned({
    bool cdn = false,
    bool fragment = false,
    bool bridge = false,
  }) {
    final activeId = _status.activeChainId;
    final bool activeCleared =
        _status.connected &&
        (_activeStatusIsFragment
            ? fragment && !_isFragmentSaved(activeId)
            : _activeStatusIsCdn
            ? cdn && !_isCdnSaved(activeId)
            : bridge && !_isChainSaved(activeId));
    setState(() {
      if (cdn) {
        _cdnItems.clear();
        _cdnProgress = const ScanProgress();
        _cdnProgressNotifier.value = _cdnProgress;
        if (!_isCdnSaved(_selectedCdn?.hop.id ?? '')) {
          _selectedCdn = _savedCdnItems.firstOrNull;
        }
      }
      if (fragment) {
        _fragmentItems.clear();
        _fragmentProgress = const ScanProgress();
        _fragmentProgressNotifier.value = _fragmentProgress;
        if (!_isFragmentSaved(_selectedFragment?.hop.id ?? '')) {
          _selectedFragment = _savedFragmentItems.firstOrNull;
        }
      }
      if (bridge) {
        _chains.clear();
        _progress = ScanProgress(mainConfigRemark: _progress.mainConfigRemark);
        _progressNotifier.value = _progress;
        if (!_isChainSaved(_selectedChain?.hop.id ?? '')) {
          _selectedChain = _savedChains.firstOrNull;
        }
      }
      _invalidateAllListCaches();
    });
    _persistState();
    if (activeCleared) unawaited(_disconnect());
  }

  void _clearSaved() {
    setState(() {
      _savedCdnItems.clear();
      _savedFragmentItems.clear();
      _savedChains.clear();
      _invalidateAllListCaches();
      _savedProgress = const ScanProgress();
      _savedProgressNotifier.value = _savedProgress;
      if (!_status.connected) {
        if (_selectedCdn != null &&
            !_cdnItems.any((c) => c.hop.id == _selectedCdn!.hop.id)) {
          _selectedCdn = _cdnItems.isNotEmpty ? _cdnItems.first : null;
        }
        if (_selectedFragment != null &&
            !_fragmentItems.any((f) => f.hop.id == _selectedFragment!.hop.id)) {
          _selectedFragment = _fragmentItems.isNotEmpty
              ? _fragmentItems.first
              : null;
        }
        if (_selectedChain != null &&
            !_chains.any((b) => b.hop.id == _selectedChain!.hop.id)) {
          _selectedChain = _chains.isNotEmpty ? _chains.first : null;
        }
      }
    });
    _persistState();
  }

  void _clearAll() {
    _directSpeed = const DirectSpeedStatus();
    _clearScanned(cdn: true, fragment: true, bridge: true);
  }

  Future<void> _startFullScan({bool autoConnect = false}) async {
    if (_client == null) return;
    setState(() {
      _isFullScan = true;
      _isRetestingAll = false;
      _autoConnectAfterFullScan = autoConnect;
      _autoPreferredKind = '';
      _connectError = '';
    });
    await _startDirectSpeedTest();
  }

  Future<void> _stopScan() async {
    _isFullScan = false;
    _isRetestingAll = false;
    _autoConnectAfterFullScan = false;
    try {
      await _client?.stopDirectSpeedTest();
    } catch (_) {}
    try {
      await _client?.stopCdnScan();
    } catch (_) {}
    try {
      await _client?.stopFragmentScan();
    } catch (_) {}
    try {
      await _client?.stopSavedRetest();
    } catch (_) {}
    try {
      await _client?.stopScan();
    } catch (_) {}
  }

  bool get _anyRouteScanRunning =>
      _progress.running ||
      _cdnProgress.running ||
      _fragmentProgress.running ||
      _savedProgress.running ||
      _isFullScan ||
      _isRetestingAll;

  void _maybeAutoConnectOrSwitchDuringScan() {
    if (!mounted || _disposed) return;
    if (!_anyRouteScanRunning) return;
    if (_routeMode != RouteMode.auto && _status.connected) return;

    final fastest = _fastestTargetForRouteMode();
    if (fastest == null || fastest.item.speedBytesPerSec <= 0) return;

    if (!_status.connected) {
      if (!_autoConnectAfterFullScan) return;
      if (fastest.item.speedBytesPerSec <= _goodRouteSpeed) return;
      if (_connectInFlight &&
          fastest.item.speedBytesPerSec <= _inFlightTargetSpeed) {
        return;
      }
      unawaited(
        _connectBridge(
          fastest.item,
          _selectedMode,
          direct: fastest.isCdn || fastest.isFragment,
        ),
      );
      return;
    }

    final current = _targetForActiveStatus();
    final int currentSpeed = current?.item.speedBytesPerSec ?? 0;
    final int thresholdSpeed = math.max(
      currentSpeed,
      _connectInFlight ? _inFlightTargetSpeed : 0,
    );
    if (fastest.item.speedBytesPerSec <= thresholdSpeed) return;

    final bool sameItem =
        fastest.item.hop.id == _status.activeChainId &&
        fastest.isCdn == _activeStatusIsCdn &&
        fastest.isFragment == _activeStatusIsFragment;
    if (sameItem) return;

    unawaited(
      _connectBridge(
        fastest.item,
        _selectedMode,
        direct: fastest.isCdn || fastest.isFragment,
        rollbackChain: current?.item,
        rollbackMode: _selectedMode,
      ),
    );
  }

  void _maybeSwitchAutoToFasterAfterScan() {
    if (!mounted || _disposed) return;
    if (_routeMode != RouteMode.auto || !_status.connected) return;
    final fastest = _fastestOverallTarget();
    if (fastest == null) return;

    final current = _targetForActiveStatus();
    final int currentSpeed = current?.item.speedBytesPerSec ?? 0;
    final int thresholdSpeed = math.max(
      currentSpeed,
      _connectInFlight ? _inFlightTargetSpeed : 0,
    );
    if (fastest.item.speedBytesPerSec <= thresholdSpeed) return;

    final bool sameItem =
        fastest.item.hop.id == _status.activeChainId &&
        fastest.isCdn == _activeStatusIsCdn &&
        fastest.isFragment == _activeStatusIsFragment;
    if (sameItem) return;

    unawaited(
      _connectBridge(
        fastest.item,
        _selectedMode,
        direct: fastest.isCdn || fastest.isFragment,
        rollbackChain: current?.item,
        rollbackMode: _selectedMode,
      ),
    );
  }

  ProxyChainItem? _findChainById(String id) {
    if (id.isEmpty) return null;
    for (final c in _savedChains) {
      if (c.hop.id == id) return c;
    }
    for (final c in _chains) {
      if (c.hop.id == id) return c;
    }
    return null;
  }

  ProxyChainItem? _findCdnById(String id) {
    if (id.isEmpty) return null;
    for (final c in _savedCdnItems) {
      if (c.hop.id == id) return c;
    }
    for (final c in _cdnItems) {
      if (c.hop.id == id) return c;
    }
    return null;
  }

  ProxyChainItem? _findFragmentById(String id) {
    if (id.isEmpty) return null;
    for (final c in _savedFragmentItems) {
      if (c.hop.id == id) return c;
    }
    for (final c in _fragmentItems) {
      if (c.hop.id == id) return c;
    }
    return null;
  }

  /// Verifies activation before connecting when Google is reachable.
  /// Network failures are ignored unless this session already saw a disabled response.
  Future<String?> _checkActivationForConnect() async {
    final service = widget.activationService;
    final current = ActiveConfigs.current;
    if (service == null || current == null) return null;
    try {
      final fresh = await service.checkStatus(current.code);
      ActiveConfigs.disabled = false;
      final linksChanged = !fresh.sameLinks(current);
      final nameChanged = fresh.name != current.name;
      if (nameChanged) {
        ActiveConfigs.updateName(fresh.name);
      }
      if (linksChanged || nameChanged) {
        try {
          await service.save(
            fresh.withScanReset(linksChanged || current.needsScanReset),
          );
        } catch (_) {}
      }
      return null;
    } on ActivationException catch (e) {
      if (e.failure == ActivationFailure.network) {
        return ActiveConfigs.disabled
            ? const ActivationException(ActivationFailure.disabled).message
            : null;
      }
      ActiveConfigs.disabled = true;
      return e.message;
    } catch (_) {
      return ActiveConfigs.disabled
          ? const ActivationException(ActivationFailure.disabled).message
          : null;
    }
  }

  void _showDisabledConnectError(String message) {
    setState(() {
      _connectError = message;
      _busyConnecting = false;
    });
    _routingUiTick.value++;
    _syncTrayState();
    if (_currentTab != 1) {
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(duration: const Duration(seconds: 6), content: Text(message)),
      );
    }
  }

  Future<void> _connectBridge(
    ProxyChainItem target,
    TunnelMode mode, {
    bool direct = false,
    ProxyChainItem? rollbackChain,
    TunnelMode? rollbackMode,
  }) async {
    if (_client == null) return;
    if (_connectInFlight) {
      _pendingConnectChain = target;
      _pendingConnectMode = mode;
      _pendingConnectDirect = direct;
      _inFlightTargetSpeed = math.max(
        _inFlightTargetSpeed,
        target.speedBytesPerSec,
      );
      return;
    }

    ProxyChainItem nextTarget = target;
    TunnelMode nextMode = mode;
    bool nextDirect = direct;
    ProxyChainItem? prevChain = rollbackChain;
    TunnelMode? prevMode = rollbackMode;
    final int startEpoch = _connectEpoch;

    while (true) {
      final bool isHotSwap =
          _status.connected &&
          !(Platform.isAndroid &&
              nextMode != TunnelMode.localProxy &&
              _status.mode != nextMode);
      _connectInFlight = true;
      _inFlightTargetSpeed = nextTarget.speedBytesPerSec;
      if (!isHotSwap) {
        setState(() {
          _busyConnecting = true;
          _clearConnectErrorLocked();
        });
        _routingUiTick.value++;
        _syncTrayState();
      } else if (_connectError.isNotEmpty) {
        setState(() {
          _clearConnectErrorLocked();
        });
      }

      try {
        if (!isHotSwap) {
          final disabledMsg = await _checkActivationForConnect();
          if (!mounted || _disposed) return;
          if (_connectEpoch != startEpoch) {
            _connectInFlight = false;
            _inFlightTargetSpeed = 0;
            if (_busyConnecting) {
              setState(() => _busyConnecting = false);
              _routingUiTick.value++;
              _syncTrayState();
            }
            return;
          }
          if (disabledMsg != null) {
            _pendingConnectChain = null;
            _pendingConnectMode = null;
            _pendingConnectDirect = false;
            _connectInFlight = false;
            _inFlightTargetSpeed = 0;
            _showDisabledConnectError(disabledMsg);
            return;
          }
        } else if (ActiveConfigs.disabled) {
          _pendingConnectChain = null;
          _pendingConnectMode = null;
          _pendingConnectDirect = false;
          _connectInFlight = false;
          _inFlightTargetSpeed = 0;
          _showDisabledConnectError(
            const ActivationException(ActivationFailure.disabled).message,
          );
          return;
        }
        EngineStatus st;
        if (Platform.isAndroid &&
            nextMode != TunnelMode.localProxy &&
            !(_status.connected && _status.mode == nextMode)) {
          st = await _launcher.connectAndroidVpn(
            chain: nextTarget,
            mode: nextMode,
            mainConfigUri: _settings.mainConfigUri,
            direct: nextDirect,
            proxyPort: _settings.proxyPort,
            allowLan: _settings.allowLan,
            dnsServer: _settings.dnsServer,
            routing: _settings.routing,
          );
        } else {
          st = await _client!.connect(
            chain: nextTarget,
            mode: nextMode,
            mainConfigUri: _settings.mainConfigUri,
            direct: nextDirect,
            proxyPort: _settings.proxyPort,
            allowLan: _settings.allowLan,
            dnsServer: _settings.dnsServer,
            routing: _settings.routing,
          );
        }
        if (!mounted || _disposed) return;
        if (_connectEpoch != startEpoch) {
          _pendingConnectChain = null;
          _pendingConnectMode = null;
          _pendingConnectDirect = false;
          _connectInFlight = false;
          _inFlightTargetSpeed = 0;
          if (_busyConnecting) {
            setState(() => _busyConnecting = false);
            _routingUiTick.value++;
            _syncTrayState();
          }
          return;
        }
        _statusNotifier.value = st;
        setState(() {
          _status = st;
          if (st.connected) {
            _activeConnectedTarget = (
              isCdn: nextDirect && !nextTarget.isFragment,
              isFragment: nextDirect && nextTarget.isFragment,
              item: nextTarget,
            );
          } else {
            _activeConnectedTarget = null;
          }
          if (nextDirect) {
            if (nextTarget.isFragment) {
              _selectedFragment = nextTarget;
            } else {
              _selectedCdn = nextTarget;
            }
          } else {
            _selectedChain = nextTarget;
          }
          _selectedMode = nextMode;
          _wasConnected = st.connected;
          _lastFailedConnect = null;
        });
        _persistState();
        _syncTrayState();
      } catch (e) {
        if (!mounted || _disposed) return;
        if (_connectEpoch != startEpoch) {
          _pendingConnectChain = null;
          _pendingConnectMode = null;
          _pendingConnectDirect = false;
          _connectInFlight = false;
          _inFlightTargetSpeed = 0;
          if (_busyConnecting) {
            setState(() => _busyConnecting = false);
            _routingUiTick.value++;
            _syncTrayState();
          }
          return;
        }
        setState(() {
          _connectError = e.toString();
          _portConflictDetail = '';
          _portConflictNeedsAdmin = false;
          _portConflictAdminProcesses = const [];
          _lastFailedConnect = extractPortConflict(_connectError) != null
              ? (
                  item: nextTarget,
                  mode: nextMode,
                  direct: nextDirect,
                  rollbackChain: prevChain,
                  rollbackMode: prevMode,
                )
              : null;
          _wasConnected = _status.connected;
          if (_status.connected) {
            final activeBridge = _findChainById(_status.activeChainId);
            final activeCdn = _findCdnById(_status.activeChainId);
            final activeFragment = _findFragmentById(_status.activeChainId);
            if (activeFragment != null) {
              _selectedFragment = activeFragment;
            } else if (activeCdn != null) {
              _selectedCdn = activeCdn;
            } else if (activeBridge != null) {
              _selectedChain = activeBridge;
            } else if (prevChain != null &&
                (_status.activeChainId.isEmpty ||
                    prevChain.hop.id == _status.activeChainId)) {
              if (prevChain.isFragment) {
                _selectedFragment = prevChain;
              } else if (prevChain.isCdn) {
                _selectedCdn = prevChain;
              } else {
                _selectedChain = prevChain;
              }
            }
            if (prevMode != null) {
              _selectedMode = _status.mode;
            }
          }
        });
        _persistState();
        _syncTrayState();
      }

      final queuedChain = _pendingConnectChain;
      final queuedMode = _pendingConnectMode;
      final queuedDirect = _pendingConnectDirect;
      _pendingConnectChain = null;
      _pendingConnectMode = null;
      _pendingConnectDirect = false;

      if (queuedChain != null &&
          queuedMode != null &&
          mounted &&
          !_disposed &&
          _connectEpoch == startEpoch) {
        final cur = _effectiveTarget;
        prevChain = cur?.item ?? _selectedChain;
        prevMode = _selectedMode;
        nextTarget = queuedChain;
        nextMode = queuedMode;
        nextDirect = queuedDirect;
        continue;
      }

      _connectInFlight = false;
      _inFlightTargetSpeed = 0;
      if (mounted && !_disposed) {
        if (_busyConnecting) {
          setState(() => _busyConnecting = false);
        }
        _routingUiTick.value++;
        _syncTrayState();
      }
      break;
    }
  }

  void _clearConnectErrorLocked() {
    _connectError = '';
    _portConflictDetail = '';
    _portConflictNeedsAdmin = false;
    _portConflictAdminProcesses = const [];
    _lastFailedConnect = null;
  }

  Future<void> _retryConnectionAfterPortFreed(
    ({
      ProxyChainItem item,
      TunnelMode mode,
      bool direct,
      ProxyChainItem? rollbackChain,
      TunnelMode? rollbackMode,
    })? failedConnect,
  ) async {
    if (!mounted || _disposed) return;
    if (failedConnect != null) {
      await _connectBridge(
        failedConnect.item,
        failedConnect.mode,
        direct: failedConnect.direct,
        rollbackChain: failedConnect.rollbackChain,
        rollbackMode: failedConnect.rollbackMode,
      );
      return;
    }
    final target = _effectiveTarget;
    if (target != null) {
      await _connectBridge(
        target.item,
        _selectedMode,
        direct: target.isCdn || target.isFragment,
      );
    }
  }

  Future<void> _findAndKillPortProcess(int port) async {
    if (_client == null || _busyConnecting || _busyFreeingPort) return;
    setState(() {
      _busyFreeingPort = true;
      _portConflictDetail = 'Looking up process on port $port...';
      _portConflictNeedsAdmin = false;
      _portConflictAdminProcesses = const [];
    });

    try {
      final res = await _client!.freePort(
        port: port,
        allowLan: _settings.allowLan,
        kill: true,
      );
      if (!mounted || _disposed) return;

      if (res.portFree) {
        final failedConnect = _lastFailedConnect;
        setState(() {
          _busyFreeingPort = false;
          _clearConnectErrorLocked();
        });
        if (res.killed.isNotEmpty) {
          final stopped = res.killed.map((p) => p.displayLabel).join(', ');
          ScaffoldMessenger.of(context)
            ..clearSnackBars()
            ..showSnackBar(
              SnackBar(
                content: Text('Stopped $stopped on port $port'),
                duration: const Duration(seconds: 3),
              ),
            );
        }
        await _retryConnectionAfterPortFreed(failedConnect);
        return;
      }

      if (res.accessDenied.isNotEmpty) {
        final names = res.accessDenied.map((p) => p.displayLabel).join(', ');
        setState(() {
          _busyFreeingPort = false;
          _portConflictNeedsAdmin = Platform.isWindows;
          _portConflictAdminProcesses = res.accessDenied;
          _portConflictDetail = Platform.isWindows
              ? 'Found $names using port $port, which needs administrator rights to stop.'
              : 'Found $names using port $port, but permission was denied.';
        });
        return;
      }

      if (res.blocked.isNotEmpty) {
        final hasSelf = res.blocked.any((p) => p.self);
        final names = res.blocked.map((p) => p.displayLabel).join(', ');
        setState(() {
          _busyFreeingPort = false;
          _portConflictNeedsAdmin = false;
          _portConflictDetail = hasSelf
              ? 'Port $port is held by Chori itself ($names). Disconnect first or change the port in Settings.'
              : 'Port $port is held by a protected system process ($names). Change the port in Settings.';
        });
        return;
      }

      if (res.processes.isEmpty) {
        setState(() {
          _busyFreeingPort = false;
          _portConflictNeedsAdmin = false;
          _portConflictDetail = Platform.isWindows
              ? 'No process found on port $port — Windows may be reserving this port range (WinNAT/Hyper-V). Try changing the port in Settings.'
              : 'No owning process was found on port $port, but the port is still unavailable.';
        });
        return;
      }

      final names = res.processes.map((p) => p.displayLabel).join(', ');
      setState(() {
        _busyFreeingPort = false;
        _portConflictNeedsAdmin = false;
        _portConflictDetail = res.error.isNotEmpty
            ? res.error
            : 'Found $names on port $port, but the port is still in use.';
      });
    } catch (e) {
      if (!mounted || _disposed) return;
      setState(() {
        _busyFreeingPort = false;
        _portConflictDetail = 'Failed to inspect port $port: $e';
      });
    }
  }

  Future<void> _killPortProcessAsAdmin(int port) async {
    if (_client == null || _busyConnecting || _busyFreeingPort) return;
    if (!Platform.isWindows || _portConflictAdminProcesses.isEmpty) return;

    final pids = _portConflictAdminProcesses
        .map((p) => p.pid)
        .where((pid) => pid > 4)
        .toList();
    if (pids.isEmpty) return;

    setState(() {
      _busyFreeingPort = true;
      _portConflictDetail = 'Stopping the app that uses this port...';
    });

    try {
      final res = await Process.run('taskkill', [
        '/F',
        for (final pid in pids) ...['/PID', '$pid'],
      ]);

      if (!mounted || _disposed) return;

      if (res.exitCode != 0) {
        setState(() {
          _busyFreeingPort = false;
          _portConflictDetail =
              'Could not stop ${_portConflictAdminProcesses.map((p) => p.displayLabel).join(', ')}.';
        });
        return;
      }

      PortFreeResult check = await _client!.freePort(
        port: port,
        allowLan: _settings.allowLan,
        kill: false,
      );
      for (var i = 0; i < 10 && !check.portFree; i++) {
        await Future<void>.delayed(const Duration(milliseconds: 100));
        if (!mounted || _disposed) return;
        check = await _client!.freePort(
          port: port,
          allowLan: _settings.allowLan,
          kill: false,
        );
      }
      if (!mounted || _disposed) return;

      if (check.portFree) {
        final stopped = _portConflictAdminProcesses
            .map((p) => p.displayLabel)
            .join(', ');
        final failedConnect = _lastFailedConnect;
        setState(() {
          _busyFreeingPort = false;
          _clearConnectErrorLocked();
        });
        ScaffoldMessenger.of(context)
          ..clearSnackBars()
          ..showSnackBar(
            SnackBar(
              content: Text('Stopped $stopped on port $port'),
              duration: const Duration(seconds: 3),
            ),
          );
        await _retryConnectionAfterPortFreed(failedConnect);
        return;
      }

      setState(() {
        _busyFreeingPort = false;
        _portConflictDetail =
            'Port $port is still in use after stopping the process.';
      });
    } catch (e) {
      if (!mounted || _disposed) return;
      setState(() {
        _busyFreeingPort = false;
        _portConflictDetail = 'Failed to stop process as admin: $e';
      });
    }
  }

  void _goToProxyPortSettings() {
    setState(() {
      _currentTab = 2;
      _showingRouting = false;
      _focusProxyPortTrigger++;
    });
  }

  Future<void> _disconnect() async {
    _connectEpoch++;
    _autoConnectAfterFullScan = false;
    _pendingConnectChain = null;
    _pendingConnectMode = null;
    _pendingConnectDirect = false;
    setState(() {
      _busyConnecting = true;
      _clearConnectErrorLocked();
    });
    _routingUiTick.value++;
    _syncTrayState();
    try {
      if (Platform.isAndroid && _status.mode != TunnelMode.localProxy) {
        await _launcher.disconnectAndroidVpn();
      }
      final st = await _client!.disconnect();
      if (!mounted) return;
      _statusNotifier.value = st;
      setState(() {
        _status = st;
        _activeConnectedTarget = null;
        _wasConnected = false;
        _busyConnecting = false;
      });
      _persistState();
      _syncTrayState();
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _busyConnecting = false;
        _connectError = e.toString();
      });
      _syncTrayState();
    }
  }

  Future<void> _toggleConnect() async {
    if (_client == null) return;
    if (_status.connected) {
      await _disconnect();
    } else if (_progress.running ||
        _cdnProgress.running ||
        _fragmentProgress.running ||
        _directSpeed.running ||
        _savedProgress.running ||
        _isFullScan ||
        _isRetestingAll) {
      await _stopScan();
      if (mounted) setState(() {});
    } else {
      final target = _effectiveTarget;
      if (target == null) {
        setState(() {
          _busyConnecting = true;
          _clearConnectErrorLocked();
        });
        final disabledMsg = await _checkActivationForConnect();
        if (!mounted || _disposed) return;
        if (disabledMsg != null) {
          _showDisabledConnectError(disabledMsg);
          return;
        }
        setState(() => _busyConnecting = false);
        await _startFullScan(autoConnect: true);
        return;
      }
      await _connectBridge(
        target.item,
        _selectedMode,
        direct: target.isCdn || target.isFragment,
      );
    }
  }

  Future<void> _selectChain(ProxyChainItem item) async {
    final prevTarget = _effectiveTarget;
    setState(() {
      _selectedChain = item;
      if (_routeMode != RouteMode.bridge) {
        _routeMode = RouteMode.bridge;
        _autoPreferredKind = '';
      }
      _clearConnectErrorLocked();
    });
    _persistState();

    final String activeId = _status.activeChainId.isNotEmpty
        ? _status.activeChainId
        : (prevTarget?.item.hop.id ?? '');
    if (_status.connected &&
        (activeId != item.hop.id || _activeStatusIsDirect)) {
      await _connectBridge(
        item,
        _selectedMode,
        direct: false,
        rollbackChain: prevTarget?.item,
        rollbackMode: _selectedMode,
      );
    }
  }

  Future<void> _selectCdn(ProxyChainItem item) async {
    final prevTarget = _effectiveTarget;
    setState(() {
      _selectedCdn = item;
      if (_routeMode != RouteMode.cdn) {
        _routeMode = RouteMode.cdn;
        _autoPreferredKind = '';
      }
      _clearConnectErrorLocked();
    });
    _persistState();

    final String activeId = _status.activeChainId.isNotEmpty
        ? _status.activeChainId
        : (prevTarget?.item.hop.id ?? '');
    if (_status.connected && (activeId != item.hop.id || !_activeStatusIsCdn)) {
      await _connectBridge(
        item,
        _selectedMode,
        direct: true,
        rollbackChain: prevTarget?.item,
        rollbackMode: _selectedMode,
      );
    }
  }

  Future<void> _selectFragment(ProxyChainItem item) async {
    final prevTarget = _effectiveTarget;
    setState(() {
      _selectedFragment = item;
      if (_routeMode != RouteMode.fragment) {
        _routeMode = RouteMode.fragment;
        _autoPreferredKind = '';
      }
      _clearConnectErrorLocked();
    });
    _persistState();

    final String activeId = _status.activeChainId.isNotEmpty
        ? _status.activeChainId
        : (prevTarget?.item.hop.id ?? '');
    if (_status.connected &&
        (activeId != item.hop.id || !_activeStatusIsFragment)) {
      await _connectBridge(
        item,
        _selectedMode,
        direct: true,
        rollbackChain: prevTarget?.item,
        rollbackMode: _selectedMode,
      );
    }
  }

  Future<void> _onRouteModeChanged(RouteMode mode) async {
    final prevTarget = _effectiveTarget;
    setState(() {
      _routeMode = mode;
      _autoPreferredKind = '';
      _clearConnectErrorLocked();
    });
    _persistState();

    final nextTarget = mode == RouteMode.auto
        ? _fastestOverallTarget()
        : _effectiveTarget;
    if (_status.connected && nextTarget != null) {
      final bool nextDirect = nextTarget.isCdn || nextTarget.isFragment;
      if (nextTarget.item.hop.id != _status.activeChainId ||
          nextTarget.isCdn != _activeStatusIsCdn ||
          nextTarget.isFragment != _activeStatusIsFragment) {
        await _connectBridge(
          nextTarget.item,
          _selectedMode,
          direct: nextDirect,
          rollbackChain: prevTarget?.item,
          rollbackMode: _selectedMode,
        );
      }
    }
  }

  Future<void> _onModeChanged(TunnelMode mode) async {
    final prevMode = _selectedMode;
    setState(() {
      _selectedMode = mode;
      _clearConnectErrorLocked();
    });
    _routingUiTick.value++;
    _persistState();
    _syncTrayState();

    final target = _effectiveTarget;
    if (_status.connected && _status.mode != mode && target != null) {
      await _connectBridge(
        target.item,
        mode,
        direct: target.isCdn || target.isFragment,
        rollbackChain: target.item,
        rollbackMode: prevMode,
      );
      if (mounted &&
          !_disposed &&
          mode != TunnelMode.systemProxy &&
          (!_status.connected || _status.mode != TunnelMode.systemProxy) &&
          _client != null) {
        try {
          await _client!.reconcileSystemProxy(
            expectSystemProxy: false,
            proxyPort: _settings.proxyPort,
          );
        } catch (_) {}
      }
    } else if (mode != TunnelMode.systemProxy && _client != null) {
      try {
        await _client!.reconcileSystemProxy(
          expectSystemProxy: false,
          proxyPort: _settings.proxyPort,
        );
      } catch (_) {}
    }
  }

  Future<void> _applySettings(
    SourceSettingsResult result, {
    bool immediate = false,
  }) async {
    final prevSettings = _settings;
    setState(() {
      _settings = _settings.copyWith(
        mainConfigUri: result.mainConfigUri,
        bootstrapProxy: result.bootstrapProxy,
        dnsServer: result.dnsServer,
        maxWorkingChains: result.maxWorkingChains,
        pingWorkers: result.pingWorkers,
        tcpConcurrency: result.tcpConcurrency,
        chainConcurrency: result.chainConcurrency,
        speedWorkers: result.speedWorkers,
        pingTimeoutMs: result.pingTimeoutMs,
        speedTimeoutMs: result.speedTimeoutMs,
        proxyPort: result.proxyPort,
        allowLan: result.allowLan,
        runAtStartup: result.runAtStartup,
        closeBehavior: result.closeBehavior,
      );
      if (prevSettings.proxyPort != _settings.proxyPort &&
          extractPortConflict(_connectError) != null) {
        _clearConnectErrorLocked();
      }
    });
    _persistState();
    _syncTrayState();

    if (prevSettings.runAtStartup != _settings.runAtStartup) {
      unawaited(_syncStartupSetting(_settings.runAtStartup));
    }

    final mainConfigChanged =
        prevSettings.mainConfigUri != _settings.mainConfigUri;
    final connectionSettingChanged =
        prevSettings.proxyPort != _settings.proxyPort ||
        prevSettings.allowLan != _settings.allowLan ||
        prevSettings.dnsServer != _settings.dnsServer ||
        mainConfigChanged;

    _pendingParseMainConfig = _pendingParseMainConfig || mainConfigChanged;
    _pendingReconnectOnSettings =
        _pendingReconnectOnSettings ||
        ((_status.connected || _connectInFlight) && connectionSettingChanged);

    if (!_pendingParseMainConfig && !_pendingReconnectOnSettings) {
      return;
    }

    _settingsEffectTimer?.cancel();
    if (immediate) {
      await _flushSettingsEffects();
    } else {
      _settingsEffectTimer = Timer(
        const Duration(milliseconds: 450),
        () => unawaited(_flushSettingsEffects()),
      );
    }
  }

  Future<void> _logout() async {
    if (_shuttingDown || _disposed) return;
    final confirmed = await showDialog<bool>(
      context: context,
      barrierColor: Colors.black.withValues(alpha: 0.45),
      builder: (context) {
        final p = ChoriTheme.paletteOf(context);
        final textTheme = Theme.of(context).textTheme;
        return Dialog(
          backgroundColor: Colors.transparent,
          surfaceTintColor: Colors.transparent,
          shadowColor: Colors.transparent,
          elevation: 0,
          insetPadding: const EdgeInsets.symmetric(
            horizontal: 24,
            vertical: 24,
          ),
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 360),
            child: Glass(
              radius: 22,
              padding: const EdgeInsets.all(20),
              child: Material(
                type: MaterialType.transparency,
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Text(
                      'Log out?',
                      style: textTheme.titleMedium?.copyWith(
                        fontWeight: FontWeight.w600,
                        color: p.ink,
                      ),
                    ),
                    const SizedBox(height: 8),
                    Text(
                      'Your account will be removed from this device.',
                      style: textTheme.bodyMedium?.copyWith(
                        color: glassSecondaryInk(context),
                      ),
                    ),
                    const SizedBox(height: 20),
                    Row(
                      children: [
                        Expanded(
                          child: OutlinedButton(
                            style: OutlinedButton.styleFrom(
                              backgroundColor: glassFillColor(context),
                              foregroundColor: p.ink,
                              side: BorderSide(color: glassFillEdge(context)),
                              shape: RoundedRectangleBorder(
                                borderRadius: BorderRadius.circular(14),
                              ),
                            ).copyWith(
                              overlayColor: glassOverlay(context),
                            ),
                            onPressed: () => Navigator.pop(context, false),
                            child: const Text('Cancel'),
                          ),
                        ),
                        const SizedBox(width: 10),
                        Expanded(
                          child: ElevatedButton(
                            style: ElevatedButton.styleFrom(
                              backgroundColor: p.danger,
                              foregroundColor: p.onAccent,
                              elevation: 0,
                              shadowColor: Colors.transparent,
                              shape: RoundedRectangleBorder(
                                borderRadius: BorderRadius.circular(14),
                              ),
                            ),
                            onPressed: () => Navigator.pop(context, true),
                            child: const Text('Log out'),
                          ),
                        ),
                      ],
                    ),
                  ],
                ),
              ),
            ),
          ),
        );
      },
    );
    if (confirmed != true || !mounted || _shuttingDown || _disposed) return;

    _connectEpoch++;
    _autoConnectAfterFullScan = false;
    _pendingConnectChain = null;
    _pendingConnectMode = null;
    _pendingConnectDirect = false;
    _settingsEffectTimer?.cancel();
    _persistDebounceTimer?.cancel();
    _uiCoalesceTimer?.cancel();

    setState(() {
      _shuttingDown = true;
      _shutdownStatus = 'Logging out...';
      _wasConnected = false;
    });
    await Future<void>.delayed(const Duration(milliseconds: 50));

    try {
      await _saveStateNow().timeout(const Duration(seconds: 2));
    } catch (_) {}

    await _cleanupCoreAndTray();

    try {
      await (widget.activationService ?? ActivationService()).clear();
    } catch (_) {}
    ActiveConfigs.current = null;
    ActiveConfigs.disabled = false;

    _disposed = true;
    _client?.dispose();
    await _launcher.stop();

    if (!mounted) return;
    if (!ActivationGate.logout(context)) {
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(content: Text('Logged out. Reopen chori to log in.')),
      );
    }
  }

  Future<void> _resetSettingsToDefaults() async {
    _settingsEffectTimer?.cancel();
    final prevSettings = _settings;
    final prevMode = _selectedMode;
    final bool resetMode = _isMobile && prevMode != TunnelMode.tun;
    setState(() {
      _settings = const AppSettingsData();
      if (resetMode) {
        _selectedMode = TunnelMode.tun;
      }
      _clearConnectErrorLocked();
    });
    if (resetMode) {
      _routingUiTick.value++;
    }
    _persistState();
    _syncTrayState();

    if (prevSettings.runAtStartup != _settings.runAtStartup) {
      unawaited(_syncStartupSetting(_settings.runAtStartup));
    }

    if (mounted) {
      ScaffoldMessenger.of(context)
        ..clearSnackBars()
        ..showSnackBar(
          const SnackBar(
            content: Text('Settings reset to defaults'),
            duration: Duration(seconds: 2),
          ),
        );
    }

    final mainConfigChanged =
        prevSettings.mainConfigUri != _settings.mainConfigUri;
    final connectionSettingChanged =
        prevSettings.proxyPort != _settings.proxyPort ||
        prevSettings.allowLan != _settings.allowLan ||
        prevSettings.dnsServer != _settings.dnsServer ||
        resetMode ||
        mainConfigChanged;

    _pendingParseMainConfig = _pendingParseMainConfig || mainConfigChanged;
    _pendingReconnectOnSettings =
        _pendingReconnectOnSettings ||
        ((_status.connected || _connectInFlight) && connectionSettingChanged);

    if (resetMode && !_status.connected && _client != null) {
      unawaited(
        _client!
            .reconcileSystemProxy(
              expectSystemProxy: false,
              proxyPort: _settings.proxyPort,
            )
            .catchError((_) {}),
      );
    }

    if (_client != null &&
        prevSettings.geoDataConfig.toJson().toString() !=
            _settings.geoDataConfig.toJson().toString()) {
      unawaited(
        _client!.setGeoDataConfig(_settings.geoDataConfig).then((st) {
          if (mounted && !_disposed) {
            _geoStatus = st;
            _geoStatusNotifier.value = st;
          }
        }).catchError((_) {}),
      );
    }

    await _flushSettingsEffects();
  }

  Future<void> _applyRoutingConfig(RoutingConfig next) async {
    setState(() {
      _settings = _settings.copyWith(routing: next);
    });
    _routingUiTick.value++;
    _persistState();
    final bool shouldReapply =
        _status.connected ||
        _busyConnecting ||
        _status.connecting ||
        _status.killSwitchLocked;
    if (shouldReapply && mounted && !_disposed) {
      final target = _effectiveTarget;
      if (target != null) {
        await _connectBridge(
          target.item,
          _selectedMode,
          direct: target.isCdn || target.isFragment,
        );
      }
    }
  }

  Future<void> _applyGeoDataConfig(GeoDataConfig next) async {
    setState(() {
      _settings = _settings.copyWith(geoDataConfig: next);
    });
    _routingUiTick.value++;
    _persistState();
    if (_client != null) {
      try {
        final st = await _client!.setGeoDataConfig(next);
        if (mounted && !_disposed) {
          setState(() {
            _geoStatus = st;
            _geoStatusNotifier.value = st;
          });
        }
      } catch (_) {}
    }
  }

  Future<void> _updateGeoDataNow() async {
    if (_client == null) return;
    final st = await _client!.updateGeoData();
    if (!mounted || _disposed) return;
    setState(() {
      _geoStatus = st;
      _geoStatusNotifier.value = st;
    });
    if (_status.connected) {
      final target = _effectiveTarget;
      if (target != null) {
        await _connectBridge(
          target.item,
          _selectedMode,
          direct: target.isCdn || target.isFragment,
        );
      }
    }
  }

  void _openRoutingPage() {
    if (!mounted) return;
    setState(() {
      _currentTab = 2;
      _showingRouting = true;
    });
  }

  Future<void> _syncStartupSetting(bool enabled) async {
    try {
      await StartupService.instance.setEnabled(enabled);
    } catch (e) {
      if (!mounted || _disposed) return;
      setState(() {
        _settings = _settings.copyWith(runAtStartup: !enabled);
      });
      _persistState();
      ScaffoldMessenger.of(context)
        ..clearSnackBars()
        ..showSnackBar(
          SnackBar(
            content: Text('Failed to update Run at Startup: $e'),
            duration: const Duration(seconds: 3),
          ),
        );
    }
  }

  Future<void> _flushSettingsEffects() async {
    final shouldParse = _pendingParseMainConfig;
    final shouldReconnect = _pendingReconnectOnSettings;
    _pendingParseMainConfig = false;
    _pendingReconnectOnSettings = false;

    if (shouldParse) {
      try {
        final mainInfo = await _client?.parseMainConfig(
          _settings.mainConfigUri,
        );
        if (mainInfo != null && mounted && !_disposed) {
          setState(() {
            if (_connectError.startsWith('Main config error:')) {
              _connectError = '';
            }
            _progress = ScanProgress(
              phase: _progress.phase,
              message: _progress.message,
              error: _progress.error,
              totalRaw: _progress.totalRaw,
              totalParsed: _progress.totalParsed,
              totalUnique: _progress.totalUnique,
              tcpChecked: _progress.tcpChecked,
              tcpAlive: _progress.tcpAlive,
              pingChecked: _progress.pingChecked,
              pingHealthy: _progress.pingHealthy,
              chainChecked: _progress.chainChecked,
              chainHealthy: _progress.chainHealthy,
              speedChecked: _progress.speedChecked,
              speedHealthy: _progress.speedHealthy,
              directSpeedBytesPerSec: _progress.directSpeedBytesPerSec,
              elapsedMs: _progress.elapsedMs,
              running: _progress.running,
              mainConfigRemark: mainInfo.remark,
            );
            _progressNotifier.value = _progress;
          });
        }
      } catch (e) {
        if (mounted && !_disposed) {
          setState(() => _connectError = 'Main config error: $e');
        }
      }
    }

    if (shouldReconnect &&
        mounted &&
        !_disposed &&
        (_status.connected || _connectInFlight)) {
      final target = _effectiveTarget;
      if (target != null) {
        await _connectBridge(
          target.item,
          _selectedMode,
          direct: target.isCdn || target.isFragment,
        );
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final bool ready = !_initializing && !_shuttingDown && _initError.isEmpty;

    return Stack(
      children: [
        Positioned.fill(child: StatusLight(status: _lightStatus)),
        Scaffold(
          backgroundColor: Colors.transparent,
          extendBody: true,
          body: SafeArea(
            bottom: false,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                if (ready)
                  RepaintBoundary(
                    child: UpdateBar(
                      ready: _updates.ready,
                      version: () => _updates.readyVersion,
                      onUpdate: _installUpdate,
                    ),
                  ),
                Expanded(child: _buildBody(context)),
              ],
            ),
          ),
          bottomNavigationBar: ready
              ? RepaintBoundary(
                  child: ChoriGlassBottomNav(
                    currentIndex: _currentTab,
                    isConnected: _status.connected,
                    isConnecting: _busyConnecting || _status.connecting,
                    isBlocked:
                        !_status.connected &&
                        _status.killSwitchLocked &&
                        !_busyConnecting &&
                        !_status.connecting,
                    isScanning:
                        _progress.running ||
                        _cdnProgress.running ||
                        _fragmentProgress.running ||
                        _directSpeed.running ||
                        _savedProgress.running ||
                        _isFullScan ||
                        _isRetestingAll,
                    onChanged: (idx) {
                      final leavingSettings = _currentTab == 2 && idx != 2;
                      setState(() {
                        if (idx == 2 && _currentTab == 2 && _showingRouting) {
                          _showingRouting = false;
                        }
                        _currentTab = idx;
                      });
                      if (leavingSettings &&
                          (_settingsEffectTimer?.isActive ?? false)) {
                        _settingsEffectTimer?.cancel();
                        unawaited(_flushSettingsEffects());
                      }
                    },
                  ),
                )
              : null,
        ),
      ],
    );
  }

  /// One status for the window's light, from the same facts the Connect
  /// title uses.
  LightStatus get _lightStatus {
    if (_status.connected && !_busyConnecting) return LightStatus.on;
    if (!_status.connected && _status.killSwitchLocked && !_busyConnecting) {
      return LightStatus.blocked;
    }
    if (_busyConnecting ||
        (!_status.connected &&
            (_progress.running ||
                _cdnProgress.running ||
                _fragmentProgress.running ||
                _isFullScan))) {
      return LightStatus.finding;
    }
    return LightStatus.off;
  }

  Widget _buildBody(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);

    if (_shuttingDown) {
      return Center(
        key: const ValueKey('shutting_down_view'),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const ChoriLogo(size: 56),
            const SizedBox(height: 18),
            CircularProgressIndicator(color: p.accent),
            const SizedBox(height: 14),
            Text(
              _shutdownStatus,
              style: Theme.of(context).textTheme.bodyMedium
                  ?.copyWith(color: p.ink),
            ),
          ],
        ),
      );
    }

    if (_initializing) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const ChoriLogo(size: 56),
            const SizedBox(height: 18),
            CircularProgressIndicator(color: p.accent),
            const SizedBox(height: 14),
            Text(
              'Starting chori',
              style: Theme.of(context).textTheme.bodyMedium
                  ?.copyWith(color: p.ink),
            ),
          ],
        ),
      );
    }

    if (_initError.isNotEmpty) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 380),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(Icons.error_outline, size: 34, color: p.danger),
                const SizedBox(height: 10),
                Text(
                  'Failed to start Go Xray core',
                  style: Theme.of(context).textTheme.titleMedium
                      ?.copyWith(fontWeight: FontWeight.w700),
                ),
                const SizedBox(height: 6),
                Text(
                  _initError,
                  textAlign: TextAlign.center,
                  style: Theme.of(context).textTheme.bodySmall
                      ?.copyWith(color: p.mutedInk),
                ),
                const SizedBox(height: 16),
                ElevatedButton(
                  style: ElevatedButton.styleFrom(
                    backgroundColor: p.accent,
                    foregroundColor: p.onAccent,
                  ),
                  onPressed: _boot,
                  child: const Text('Retry Startup'),
                ),
              ],
            ),
          ),
        ),
      );
    }

    final effective = _effectiveTarget;

    return IndexedStack(
      index: _currentTab,
      children: [
        // 0: Scan (Left)
        RepaintBoundary(
          child: ChainListPanel(
            chains: _cachedSortedChains,
            savedChains: _cachedSortedSavedChains,
            cdnItems: _cachedSortedCdns,
            savedCdnItems: _cachedSortedSavedCdns,
            fragmentItems: _cachedSortedFrags,
            savedFragmentItems: _cachedSortedSavedFrags,
            progress: _progress,
            progressListenable: _progressNotifier,
            cdnProgress: _cdnProgress,
            cdnProgressListenable: _cdnProgressNotifier,
            fragmentProgress: _fragmentProgress,
            fragmentProgressListenable: _fragmentProgressNotifier,
            savedProgress: _savedProgress,
            savedProgressListenable: _savedProgressNotifier,
            directSpeed: _directSpeed,
            selectedChain: _selectedChain,
            selectedCdn: _selectedCdn,
            selectedFragment: _selectedFragment,
            activeChainId: _status.connected ? _status.activeChainId : '',
            activeIsCdn: _status.connected && _activeStatusIsCdn,
            activeIsFragment: _status.connected && _activeStatusIsFragment,
            isFullScanning: _isFullScan,
            isRetestingAll: _isRetestingAll,
            isVisible: _windowVisible && _currentTab == 0,
            searchQuery: _searchQuery,
            sortMode: _sortMode,
            onSearchChanged: (v) => setState(() => _searchQuery = v),
            onSortChanged: (m) {
              setState(() {
                _sortMode = m;
                _invalidateBridgeCaches();
              });
              _persistState();
            },
            selectedRouteMode: _routeMode,
            onSelectChain: _selectChain,
            onSelectCdn: _selectCdn,
            onSelectFragment: _selectFragment,
            onToggleSaveChain: _toggleSaveChain,
            onToggleSaveCdn: _toggleSaveCdn,
            onToggleSaveFragment: _toggleSaveFragment,
            onStartScan: _startScan,
            onStartCdnScan: _startCdnScan,
            onStartFragmentScan: _startFragmentScan,
            onStartFullScan: () => _startFullScan(autoConnect: false),
            onRetestCdn: _retestCdn,
            onRetestFragment: _retestFragment,
            onRetestBridges: _retestBridges,
            onRetestSaved: _startSavedRetest,
            onRetestAll: _retestAll,
            onClearCdn: _clearCdn,
            onClearFragment: _clearFragment,
            onClearBridges: _clearBridges,
            onClearSaved: _clearSaved,
            onClearAll: _clearAll,
            onTestDirectSpeed: _startDirectSpeedTest,
            onStopScan: _stopScan,
            onStopCdnScan: _stopCdnScan,
            onStopFragmentScan: _stopFragmentScan,
            onStopSavedRetest: _stopSavedRetest,
            onStopDirectSpeed: _stopDirectSpeedTest,
            onOpenImport: () => setState(() {
              _currentTab = 2;
              _showingRouting = false;
            }),
          ),
        ),
        // 1: Connect (Center / Main Page)
        RepaintBoundary(
          child: SafeArea(
            top: false,
            left: false,
            right: false,
            child: ConnectionDeck(
              status: _status,
              statusListenable: _statusNotifier,
              progress: _progress,
              progressListenable: _progressNotifier,
              cdnProgress: _cdnProgress,
              cdnProgressListenable: _cdnProgressNotifier,
              fragmentProgress: _fragmentProgress,
              fragmentProgressListenable: _fragmentProgressNotifier,
              selectedChain:
                  effective != null && !effective.isCdn && !effective.isFragment
                  ? effective.item
                  : _selectedChain,
              selectedCdn: effective != null && effective.isCdn
                  ? effective.item
                  : _selectedCdn,
              selectedFragment: effective != null && effective.isFragment
                  ? effective.item
                  : _selectedFragment,
              selectedMode: _selectedMode,
              selectedRouteMode: _routeMode,
              effectiveIsCdn: effective?.isCdn ?? (_routeMode == RouteMode.cdn),
              effectiveIsFragment:
                  effective?.isFragment ?? (_routeMode == RouteMode.fragment),
              isFullScanning: _isFullScan,
              chains: _cachedSortedChains,
              savedChains: _cachedSortedSavedChains,
              cdnItems: _cachedSortedCdns,
              savedCdnItems: _cachedSortedSavedCdns,
              fragmentItems: _cachedSortedFrags,
              savedFragmentItems: _cachedSortedSavedFrags,
              mainConfigUri: _settings.mainConfigUri,
              proxyPort: _settings.proxyPort,
              allowLan: _settings.allowLan,
              busyConnecting: _busyConnecting,
              connectError: _connectError,
              busyFreeingPort: _busyFreeingPort,
              portConflictDetail: _portConflictDetail,
              portConflictNeedsAdmin: _portConflictNeedsAdmin,
              onModeChanged: _onModeChanged,
              onRouteModeChanged: _onRouteModeChanged,
              onToggleConnect: _toggleConnect,
              onFindAndKillPort: Platform.isAndroid
                  ? null
                  : _findAndKillPortProcess,
              onKillPortAsAdmin: Platform.isWindows
                  ? _killPortProcessAsAdmin
                  : null,
              onSelectChain: _selectChain,
              onSelectCdn: _selectCdn,
              onSelectFragment: _selectFragment,
              onGoToScan: () => setState(() => _currentTab = 0),
              onGoToSettings: () => setState(() {
                _currentTab = 2;
                _showingRouting = false;
              }),
              onOpenProxyPortSettings: _goToProxyPortSettings,
              showModePicker: !_isMobile,
            ),
          ),
        ),
        // 2: Settings (Right) & Routing subpage
        RepaintBoundary(
          child: _showingRouting
              ? PopScope(
                  canPop: false,
                  onPopInvokedWithResult: (didPop, _) {
                    if (!didPop && mounted) {
                      setState(() => _showingRouting = false);
                    }
                  },
                  child: ListenableBuilder(
                    listenable: Listenable.merge([
                      _geoStatusNotifier,
                      _routingUiTick,
                      _statusNotifier,
                    ]),
                    builder: (context, _) => RoutingPage(
                      routing: _settings.routing,
                      geoDataConfig: _settings.geoDataConfig,
                      geoStatus: _geoStatusNotifier.value,
                      currentMode: _selectedMode,
                      lightStatus: _lightStatus,
                      onBack: () => setState(() => _showingRouting = false),
                      onRoutingChanged: (next) =>
                          unawaited(_applyRoutingConfig(next)),
                      onGeoConfigChanged: (next) =>
                          unawaited(_applyGeoDataConfig(next)),
                      onUpdateGeoNow: _updateGeoDataNow,
                      onFetchProcesses: () async {
                        if (_client == null) return const [];
                        return _client!.listRunningProcesses();
                      },
                      onSwitchToVpnMode: () async {
                        await _onModeChanged(TunnelMode.tun);
                      },
                      onValidateRouting: (cfg) async {
                        if (_client == null) return;
                        await _client!.validateRouting(
                          routing: cfg,
                          mode: _selectedMode,
                        );
                      },
                    ),
                  ),
                )
              : SafeArea(
                  top: false,
                  left: false,
                  right: false,
                  child: SettingsPage(
                    settings: _settings,
                    focusProxyPortTrigger: _focusProxyPortTrigger,
                    geoStatus: _geoStatus,
                    currentMode: _selectedMode,
                    onModeChanged: _onModeChanged,
                    modeEnabled: !_busyConnecting,
                    showTunnelMode: _isMobile,
                    onOpenRouting: _openRoutingPage,
                    onSave: _applySettings,
                    onResetDefaults: _resetSettingsToDefaults,
                    onChangeCode:
                        (widget.clientOverride == null ||
                            widget.activationService != null)
                        ? _logout
                        : null,
                  ),
                ),
        ),
      ],
    );
  }
}
