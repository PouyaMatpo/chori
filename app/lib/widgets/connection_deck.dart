import 'dart:async';
import 'dart:io';
import 'dart:math' as math;

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

import '../models/models.dart';
import '../theme/app_theme.dart';
import 'fragment_icon.dart';
import 'glass.dart';

class ConnectionDeck extends StatelessWidget {
  const ConnectionDeck({
    super.key,
    required this.status,
    this.statusListenable,
    required this.progress,
    this.progressListenable,
    this.cdnProgress = const ScanProgress(),
    this.cdnProgressListenable,
    this.fragmentProgress = const ScanProgress(),
    this.fragmentProgressListenable,
    required this.selectedChain,
    this.selectedCdn,
    this.selectedFragment,
    required this.selectedMode,
    this.selectedRouteMode = RouteMode.auto,
    this.effectiveIsCdn = false,
    this.effectiveIsFragment = false,
    this.isFullScanning = false,
    this.chains = const [],
    this.savedChains = const [],
    this.cdnItems = const [],
    this.savedCdnItems = const [],
    this.fragmentItems = const [],
    this.savedFragmentItems = const [],
    this.mainConfigUri = kDefaultMainConfigUri,
    this.proxyPort = 2020,
    this.allowLan = true,
    required this.busyConnecting,
    required this.connectError,
    this.busyFreeingPort = false,
    this.portConflictDetail = '',
    this.portConflictNeedsAdmin = false,
    required this.onModeChanged,
    this.onRouteModeChanged,
    required this.onToggleConnect,
    this.onFindAndKillPort,
    this.onKillPortAsAdmin,
    this.onSelectChain,
    this.onSelectCdn,
    this.onSelectFragment,
    this.onGoToScan,
    this.onGoToSettings,
    this.onOpenProxyPortSettings,
  });

  final EngineStatus status;
  final ValueListenable<EngineStatus>? statusListenable;
  final ScanProgress progress;
  final ValueListenable<ScanProgress>? progressListenable;
  final ScanProgress cdnProgress;
  final ValueListenable<ScanProgress>? cdnProgressListenable;
  final ScanProgress fragmentProgress;
  final ValueListenable<ScanProgress>? fragmentProgressListenable;
  final ProxyChainItem? selectedChain;
  final ProxyChainItem? selectedCdn;
  final ProxyChainItem? selectedFragment;
  final TunnelMode selectedMode;
  final RouteMode selectedRouteMode;
  final bool effectiveIsCdn;
  final bool effectiveIsFragment;
  final bool isFullScanning;
  final List<ProxyChainItem> chains;
  final List<ProxyChainItem> savedChains;
  final List<ProxyChainItem> cdnItems;
  final List<ProxyChainItem> savedCdnItems;
  final List<ProxyChainItem> fragmentItems;
  final List<ProxyChainItem> savedFragmentItems;
  final String mainConfigUri;
  final int proxyPort;
  final bool allowLan;
  final bool busyConnecting;
  final String connectError;
  final bool busyFreeingPort;
  final String portConflictDetail;
  final bool portConflictNeedsAdmin;
  final ValueChanged<TunnelMode> onModeChanged;
  final ValueChanged<RouteMode>? onRouteModeChanged;
  final VoidCallback onToggleConnect;
  final ValueChanged<int>? onFindAndKillPort;
  final ValueChanged<int>? onKillPortAsAdmin;
  final ValueChanged<ProxyChainItem>? onSelectChain;
  final ValueChanged<ProxyChainItem>? onSelectCdn;
  final ValueChanged<ProxyChainItem>? onSelectFragment;
  final VoidCallback? onGoToScan;
  final VoidCallback? onGoToSettings;
  final VoidCallback? onOpenProxyPortSettings;

  String _configPresetLabel() {
    return switch (MainConfigPreset.fromUri(mainConfigUri)) {
      MainConfigPreset.cloudflare => MainConfigPreset.cloudflare.label,
      MainConfigPreset.fastly => MainConfigPreset.fastly.label,
      MainConfigPreset.custom => () {
        final remark = progress.mainConfigRemark.trim();
        if (remark.isNotEmpty &&
            remark != MainConfigPreset.cloudflare.label &&
            remark != MainConfigPreset.fastly.label) {
          return remark;
        }
        final frag = Uri.tryParse(mainConfigUri.trim())?.fragment.trim() ?? '';
        if (frag.isNotEmpty) return Uri.decodeComponent(frag);
        return 'Custom Config';
      }(),
    };
  }

  List<ProxyChainItem> _mergeSavedAndScanned(
    List<ProxyChainItem> scannedList,
    List<ProxyChainItem> savedList,
    ProxyChainItem? extraSelected,
  ) {
    final Map<String, ProxyChainItem> scannedById = {};
    for (final c in scannedList) {
      scannedById[c.hop.id] = c;
    }

    final Set<String> savedIds = {};
    final List<ProxyChainItem> savedItems = [];
    for (final s in savedList) {
      if (savedIds.add(s.hop.id)) {
        savedItems.add(scannedById[s.hop.id] ?? s);
      }
    }

    final Set<String> seenOtherIds = {};
    final List<ProxyChainItem> otherItems = [];
    for (final c in scannedList) {
      if (!savedIds.contains(c.hop.id) && seenOtherIds.add(c.hop.id)) {
        otherItems.add(c);
      }
    }

    return [
      ...savedItems,
      if (extraSelected != null &&
          !savedIds.contains(extraSelected.hop.id) &&
          !seenOtherIds.contains(extraSelected.hop.id))
        extraSelected,
      ...otherItems,
    ];
  }

  ScanProgress? _runningProgressFromValues() {
    final cdn = cdnProgressListenable?.value ?? cdnProgress;
    if (cdn.running) return cdn;
    final frag = fragmentProgressListenable?.value ?? fragmentProgress;
    if (frag.running) return frag;
    final bridge = progressListenable?.value ?? progress;
    if (bridge.running) return bridge;
    return null;
  }

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final textTheme = Theme.of(context).textTheme;
    final bool isConnected = status.connected;
    final bool killSwitchLocked = !isConnected && status.killSwitchLocked;
    final bool isScanningAny =
        !isConnected &&
        (progress.running ||
            cdnProgress.running ||
            fragmentProgress.running ||
            isFullScanning);

    final effectiveChains = _mergeSavedAndScanned(
      chains,
      savedChains,
      selectedChain,
    );
    final effectiveCdns = _mergeSavedAndScanned(
      cdnItems,
      savedCdnItems,
      selectedCdn,
    );
    final effectiveFragments = _mergeSavedAndScanned(
      fragmentItems,
      savedFragmentItems,
      selectedFragment,
    );

    final Set<String> savedBridgeIds = savedChains.map((e) => e.hop.id).toSet();
    final Set<String> savedCdnIds = savedCdnItems.map((e) => e.hop.id).toSet();
    final Set<String> savedFragmentIds = savedFragmentItems
        .map((e) => e.hop.id)
        .toSet();

    final ProxyChainItem? activeTarget = effectiveIsCdn
        ? (selectedCdn ??
              (effectiveCdns.isNotEmpty ? effectiveCdns.first : null))
        : (effectiveIsFragment
              ? (selectedFragment ??
                    (effectiveFragments.isNotEmpty
                        ? effectiveFragments.first
                        : null))
              : (selectedChain ??
                    (effectiveChains.isNotEmpty
                        ? effectiveChains.first
                        : null)));

    final String? selectedRouteId = activeTarget?.hop.id;
    final int readyCount =
        effectiveChains.length +
        effectiveCdns.length +
        effectiveFragments.length;

    final String statusTitle;
    if (busyConnecting) {
      statusTitle = isConnected ? 'Reconnecting' : 'Connecting';
    } else if (isScanningAny) {
      statusTitle = 'Finding a route';
    } else if (killSwitchLocked) {
      statusTitle = 'Traffic blocked';
    } else {
      statusTitle = isConnected ? 'Connected' : 'Not connected';
    }

    final TextStyle subStyle = choriMono(textTheme.bodySmall)
        .copyWith(color: p.subtleInk, fontSize: 13);

    final Widget subline;
    if (isConnected && !busyConnecting) {
      subline = _ConnectedClock(style: subStyle.copyWith(color: p.success));
    } else if (isScanningAny) {
      Widget buildScanCount() {
        final running = _runningProgressFromValues();
        final int total = running?.testedTotal ?? 0;
        return Text(
          running == null || total <= 0
              ? 'Fetching configs'
              : '${_groupDigits(running.testedCount)} of ${_groupDigits(total)} tested',
          key: const ValueKey('connect_scan_count'),
          style: subStyle.copyWith(color: p.mutedInk),
        );
      }

      final listenables = <Listenable>[
        if (cdnProgressListenable != null) cdnProgressListenable!,
        if (fragmentProgressListenable != null) fragmentProgressListenable!,
        if (progressListenable != null) progressListenable!,
      ];
      subline = listenables.isEmpty
          ? buildScanCount()
          : ListenableBuilder(
              listenable: Listenable.merge(listenables),
              builder: (context, _) => buildScanCount(),
            );
    } else if (killSwitchLocked) {
      subline = Text('Reconnect to restore traffic', style: subStyle);
    } else if (busyConnecting) {
      // The route tiles already name the target; keep the line's height.
      subline = Text(' ', style: subStyle);
    } else {
      subline = Text(
        readyCount == 0
            ? 'No routes yet'
            : (readyCount == 1 ? '1 route ready' : '$readyCount routes ready'),
        style: subStyle,
      );
    }

    final String exitLabel = (effectiveIsCdn && activeTarget != null)
        ? activeTarget.cdnProviderLabel
        : (effectiveIsFragment
              ? MainConfigPreset.cloudflare.label
              : _configPresetLabel());

    final bool showError =
        connectError.isNotEmpty &&
        (!killSwitchLocked ||
            (!connectError.contains('Kill Switch') &&
                !connectError.contains('direct leaks')));
    final int? conflictPort = showError
        ? extractPortConflict(connectError)
        : null;

    return LayoutBuilder(
      builder: (context, constraints) {
        final double maxH = constraints.maxHeight.isFinite
            ? constraints.maxHeight
            : 720.0;
        final double maxW = constraints.maxWidth.isFinite
            ? constraints.maxWidth
            : 420.0;

        final double verticalPadding = maxH < 460 ? 12.0 : 24.0;
        final double innerW = math.max(1.0, maxW - 48.0);
        final double innerH = math.max(1.0, maxH - verticalPadding * 2);
        final double layoutW = math.min(math.max(innerW, 310.0), 520.0);
        final double layoutMinH = layoutW > innerW
            ? innerH * (layoutW / innerW)
            : innerH;

        return Padding(
          padding: EdgeInsets.fromLTRB(
            24,
            verticalPadding,
            24,
            verticalPadding,
          ),
          child: FittedBox(
            fit: BoxFit.scaleDown,
            alignment: Alignment.center,
            child: ConstrainedBox(
              constraints: BoxConstraints(
                minWidth: layoutW,
                maxWidth: layoutW,
                minHeight: layoutMinH,
              ),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                mainAxisAlignment: MainAxisAlignment.spaceBetween,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  const SizedBox.shrink(),
                  Column(
                    mainAxisSize: MainAxisSize.min,
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      Text(
                        statusTitle,
                        key: const ValueKey('connect_status_title'),
                        textAlign: TextAlign.center,
                        style: textTheme.headlineSmall?.copyWith(
                          fontSize: 28,
                          fontWeight: FontWeight.w500,
                          letterSpacing: -0.2,
                          color: p.ink,
                        ),
                      ),
                      const SizedBox(height: 8),
                      Center(child: subline),
                      const SizedBox(height: 36),
                      _SchemaRoutePath(
                        isConnected: isConnected,
                        busyConnecting: busyConnecting,
                        selectedRouteMode: selectedRouteMode,
                        effectiveIsCdn: effectiveIsCdn,
                        effectiveIsFragment: effectiveIsFragment,
                        activeTarget: activeTarget,
                        effectiveChains: effectiveChains,
                        effectiveCdns: effectiveCdns,
                        effectiveFragments: effectiveFragments,
                        savedBridgeIds: savedBridgeIds,
                        savedCdnIds: savedCdnIds,
                        savedFragmentIds: savedFragmentIds,
                        selectedRouteId: selectedRouteId,
                        configLabel: exitLabel,
                        onSelectChain: onSelectChain,
                        onSelectCdn: onSelectCdn,
                        onSelectFragment: onSelectFragment,
                        onGoToScan: onGoToScan,
                      ),
                      if (isScanningAny) ...[
                        const SizedBox(height: 28),
                        Center(
                          child: SizedBox(
                            width: 200,
                            child: ClipRRect(
                              borderRadius: BorderRadius.circular(2),
                              child: const LinearProgressIndicator(
                                key: ValueKey('connect_scan_progress'),
                                minHeight: 3,
                              ),
                            ),
                          ),
                        ),
                      ],
                      if (isConnected) ...[
                        const SizedBox(height: 28),
                        RepaintBoundary(
                          child: statusListenable != null
                              ? ValueListenableBuilder<EngineStatus>(
                                  valueListenable: statusListenable!,
                                  builder: (context, liveStatus, _) {
                                    return _BandwidthRow(
                                      downloadBytesPerSec:
                                          liveStatus.downlinkBytesPerSec,
                                      uploadBytesPerSec:
                                          liveStatus.uplinkBytesPerSec,
                                    );
                                  },
                                )
                              : _BandwidthRow(
                                  downloadBytesPerSec:
                                      status.downlinkBytesPerSec,
                                  uploadBytesPerSec: status.uplinkBytesPerSec,
                                ),
                        ),
                      ],
                      if (killSwitchLocked) ...[
                        const SizedBox(height: 24),
                        _Notice(
                          key: const ValueKey('kill_switch_locked_banner'),
                          color: p.danger,
                          title: 'Proxy traffic blocked',
                          message:
                              'The tunnel dropped, so traffic through chori is blocked instead of going direct.',
                        ),
                      ],
                      if (showError) ...[
                        const SizedBox(height: 16),
                        if (conflictPort != null && onFindAndKillPort != null)
                          _Notice(
                            key: const ValueKey('connect_error_notice'),
                            color: p.danger,
                            title: connectError,
                            message: portConflictDetail.isNotEmpty
                                ? portConflictDetail
                                : null,
                            action: Padding(
                              padding: const EdgeInsets.only(top: 8),
                              child: Wrap(
                                spacing: 8,
                                runSpacing: 6,
                                crossAxisAlignment: WrapCrossAlignment.center,
                                children: [
                                  if (portConflictNeedsAdmin &&
                                      onKillPortAsAdmin != null)
                                    OutlinedButton.icon(
                                      key: const ValueKey(
                                        'kill_port_admin_button',
                                      ),
                                      onPressed:
                                          (busyConnecting || busyFreeingPort)
                                          ? null
                                          : () => onKillPortAsAdmin!(
                                              conflictPort,
                                            ),
                                      style: OutlinedButton.styleFrom(
                                        minimumSize: const Size(0, 34),
                                        padding: const EdgeInsets.symmetric(
                                          horizontal: 12,
                                          vertical: 6,
                                        ),
                                      ),
                                      icon: busyFreeingPort
                                          ? const SizedBox(
                                              width: 14,
                                              height: 14,
                                              child: CircularProgressIndicator(
                                                strokeWidth: 1.8,
                                              ),
                                            )
                                          : const Icon(
                                              Icons
                                                  .admin_panel_settings_outlined,
                                              size: 16,
                                            ),
                                      label: Text(
                                        busyFreeingPort
                                            ? 'Stopping & connecting...'
                                            : 'Stop as admin & connect',
                                      ),
                                    )
                                  else
                                    OutlinedButton.icon(
                                      key: const ValueKey(
                                        'find_kill_port_button',
                                      ),
                                      onPressed:
                                          (busyConnecting || busyFreeingPort)
                                          ? null
                                          : () => onFindAndKillPort!(
                                              conflictPort,
                                            ),
                                      style: OutlinedButton.styleFrom(
                                        minimumSize: const Size(0, 34),
                                        padding: const EdgeInsets.symmetric(
                                          horizontal: 12,
                                          vertical: 6,
                                        ),
                                      ),
                                      icon: busyFreeingPort
                                          ? const SizedBox(
                                              width: 14,
                                              height: 14,
                                              child: CircularProgressIndicator(
                                                strokeWidth: 1.8,
                                              ),
                                            )
                                          : const Icon(
                                              Icons.cleaning_services_outlined,
                                              size: 16,
                                            ),
                                      label: Text(
                                        busyFreeingPort
                                            ? 'Finding & stopping...'
                                            : 'Find & kill process',
                                      ),
                                    ),
                                  if (onGoToSettings != null &&
                                      !busyFreeingPort &&
                                      !busyConnecting)
                                    TextButton(
                                      key: const ValueKey(
                                        'port_error_settings_button',
                                      ),
                                      onPressed: onGoToSettings,
                                      style: TextButton.styleFrom(
                                        minimumSize: const Size(0, 34),
                                        padding: const EdgeInsets.symmetric(
                                          horizontal: 10,
                                          vertical: 6,
                                        ),
                                      ),
                                      child: const Text('Change port'),
                                    ),
                                ],
                              ),
                            ),
                          )
                        else
                          _Notice(
                            key: const ValueKey('connect_error_notice'),
                            color: p.danger,
                            title: connectError,
                          ),
                      ],
                    ],
                  ),
                  Padding(
                    padding: const EdgeInsets.only(top: 24),
                    child: Glass(
                      key: const ValueKey('connect_dock'),
                      radius: 24,
                      padding: const EdgeInsets.all(8),
                      child: Column(
                        mainAxisSize: MainAxisSize.min,
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: [
                          Row(
                            children: [
                              Expanded(
                                flex: 10,
                                child: _ModePicker<RouteMode>(
                                  pickerKey: const ValueKey(
                                    'route_mode_dropdown',
                                  ),
                                  caption: 'Route',
                                  value: selectedRouteMode,
                                  values: RouteMode.values,
                                  labelOf: (m) => m.label,
                                  iconOf: (m) => switch (m) {
                                    RouteMode.auto => Icons.speed_rounded,
                                    RouteMode.cdn => Icons.cloud_outlined,
                                    RouteMode.fragment =>
                                      Icons.call_split_rounded,
                                    RouteMode.bridge => Icons.link_rounded,
                                  },
                                  hintOf: (m) => m == RouteMode.auto
                                      ? 'Recommended'
                                      : null,
                                  enabled: !busyConnecting,
                                  onSelected: onRouteModeChanged,
                                ),
                              ),
                              const SizedBox(width: 8),
                              Expanded(
                                flex: 13,
                                child: _ModePicker<TunnelMode>(
                                  pickerKey: const ValueKey(
                                    'tunnel_mode_dropdown',
                                  ),
                                  caption: 'Mode',
                                  value: selectedMode,
                                  values: TunnelMode.values,
                                  labelOf: (m) => m.label,
                                  iconOf: (m) => switch (m) {
                                    TunnelMode.localProxy => Icons.apps_rounded,
                                    TunnelMode.systemProxy =>
                                      Icons.settings_ethernet_rounded,
                                    TunnelMode.tun => Icons.vpn_lock_rounded,
                                  },
                                  enabled: !busyConnecting,
                                  onSelected: onModeChanged,
                                  footerLabel: 'Proxy Port',
                                  footerHint: '$proxyPort',
                                  footerIcon: Icons.tune_rounded,
                                  onFooterSelected:
                                      onOpenProxyPortSettings ?? onGoToSettings,
                                ),
                              ),
                            ],
                          ),
                          const SizedBox(height: 8),
                          _MainActionButton(
                            busy: busyConnecting,
                            connected: isConnected,
                            scanning: isScanningAny,
                            scanAndConnect: activeTarget == null,
                            onPressed: busyConnecting ? null : onToggleConnect,
                          ),
                        ],
                      ),
                    ),
                  ),
                ],
              ),
            ),
          ),
        );
      },
    );
  }
}

String _groupDigits(int n) {
  final s = n.abs().toString();
  final b = StringBuffer();
  for (int i = 0; i < s.length; i++) {
    if (i > 0 && (s.length - i) % 3 == 0) b.write(',');
    b.write(s[i]);
  }
  return n < 0 ? '-$b' : b.toString();
}

/// Elapsed time since this widget appeared, as 00:42:18.
class _ConnectedClock extends StatefulWidget {
  const _ConnectedClock({required this.style});

  final TextStyle style;

  @override
  State<_ConnectedClock> createState() => _ConnectedClockState();
}

class _ConnectedClockState extends State<_ConnectedClock> {
  final DateTime _since = DateTime.now();
  Timer? _timer;

  @override
  void initState() {
    super.initState();
    _timer = Timer.periodic(const Duration(seconds: 1), (_) {
      if (mounted) setState(() {});
    });
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final d = DateTime.now().difference(_since);
    String two(int v) => v.toString().padLeft(2, '0');
    final text =
        '${two(d.inHours)}:${two(d.inMinutes.remainder(60))}:${two(d.inSeconds.remainder(60))}';
    return Text(
      text,
      key: const ValueKey('connected_clock'),
      semanticsLabel: 'Connected for $text',
      style: widget.style,
    );
  }
}

class _MainActionButton extends StatelessWidget {
  const _MainActionButton({
    required this.busy,
    required this.connected,
    required this.scanning,
    this.scanAndConnect = false,
    required this.onPressed,
  });

  final bool busy;
  final bool connected;
  final bool scanning;
  final bool scanAndConnect;
  final VoidCallback? onPressed;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final bool primary = !connected && !scanning && !busy;
    final String label = busy
        ? (connected ? 'Reconnecting' : 'Connecting')
        : (connected
              ? 'Disconnect'
              : (scanning
                    ? 'Cancel'
                    : (scanAndConnect ? 'Scan and Connect' : 'Connect')));
    final String semantics = connected
        ? 'Turn Off Tunnel'
        : (scanning
              ? 'Stop Full Scan'
              : (scanAndConnect ? 'Scan and Connect' : 'Turn On Tunnel'));

    final Color bg = primary ? p.accent : glassFillColor(context);
    final Color fg = primary ? p.onAccent : p.ink;

    return Semantics(
      label: semantics,
      button: true,
      excludeSemantics: true,
      child: SizedBox(
        height: 52,
        child: ElevatedButton(
          key: const ValueKey('power_connect_button'),
          style: ElevatedButton.styleFrom(
            backgroundColor: bg,
            foregroundColor: fg,
            disabledBackgroundColor: bg,
            disabledForegroundColor: fg.withValues(alpha: 0.7),
            elevation: 0,
            shadowColor: Colors.transparent,
            shape: RoundedRectangleBorder(
              borderRadius: BorderRadius.circular(16),
              side: primary
                  ? BorderSide.none
                  : BorderSide(color: glassFillEdge(context)),
            ),
            textStyle: Theme.of(context).textTheme.titleMedium
                ?.copyWith(fontWeight: FontWeight.w600),
          ),
          onPressed: onPressed,
          child: Row(
            mainAxisAlignment: MainAxisAlignment.center,
            children: [
              if (busy) ...[
                SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2, color: fg),
                ),
                const SizedBox(width: 10),
              ],
              Flexible(
                child: FittedBox(
                  fit: BoxFit.scaleDown,
                  child: Text(label, maxLines: 1, softWrap: false),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _ModePickerFooterValue {
  const _ModePickerFooterValue();
}

class _ModePicker<T extends Object> extends StatelessWidget {
  const _ModePicker({
    required this.pickerKey,
    required this.caption,
    required this.value,
    required this.values,
    required this.labelOf,
    required this.enabled,
    required this.onSelected,
    this.hintOf,
    this.iconOf,
    this.footerLabel,
    this.footerHint,
    this.footerIcon,
    this.onFooterSelected,
  });

  final Key pickerKey;
  final String caption;
  final T value;
  final List<T> values;
  final String Function(T) labelOf;
  final bool enabled;
  final ValueChanged<T>? onSelected;

  /// Optional quiet note shown after an option in the open menu.
  final String? Function(T)? hintOf;
  final IconData? Function(T)? iconOf;
  final String? footerLabel;
  final String? footerHint;
  final IconData? footerIcon;
  final VoidCallback? onFooterSelected;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final textTheme = Theme.of(context).textTheme;
    final ink2 = glassSecondaryInk(context);
    final bool hasFooter = footerLabel != null;
    final menuItems = <GlassMenuItem<Object>>[
      for (final v in values)
        GlassMenuOption<Object>(
          value: v,
          label: labelOf(v),
          hint: hintOf?.call(v),
          icon: iconOf?.call(v),
          selected: v == value,
        ),
      if (hasFooter) ...[
        const GlassMenuGap<Object>(),
        GlassMenuOption<Object>(
          value: const _ModePickerFooterValue(),
          label: footerLabel!,
          hint: footerHint,
          icon: footerIcon,
          enabled: onFooterSelected != null,
        ),
      ],
    ];
    final menu = GlassMenu<Object>(items: menuItems);
    return Material(
      color: glassFillColor(context),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(16),
        side: BorderSide(color: glassFillEdge(context)),
      ),
      clipBehavior: Clip.antiAlias,
      child: PopupMenuButton<Object>(
        key: pickerKey,
        enabled: enabled,
        tooltip: '',
        initialValue: value,
        position: PopupMenuPosition.over,
        // Open upward so the menu rises above the dock instead of covering
        // it and the tab bar: its full height plus an 8px gap.
        offset: Offset(0, -(menu.height + 8)),
        constraints: const BoxConstraints(minWidth: 220, maxWidth: 280),
        color: Colors.transparent,
        surfaceTintColor: Colors.transparent,
        shadowColor: Colors.transparent,
        elevation: 0,
        menuPadding: EdgeInsets.zero,
        shape: kGlassMenuShape,
        onSelected: (selected) {
          if (selected is _ModePickerFooterValue) {
            onFooterSelected?.call();
          } else if (selected is T) {
            onSelected?.call(selected);
          }
        },
        itemBuilder: (context) => [menu],
        child: MouseRegion(
          cursor: enabled ? SystemMouseCursors.click : SystemMouseCursors.basic,
          child: SizedBox(
            height: 44,
            child: Padding(
              padding: const EdgeInsets.only(left: 12, right: 10),
              child: Row(
                children: [
                  Text(
                    caption,
                    style: textTheme.bodyMedium?.copyWith(color: ink2),
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      labelOf(value),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: textTheme.bodyMedium?.copyWith(color: p.ink),
                    ),
                  ),
                  Icon(Icons.keyboard_arrow_down_rounded, size: 18, color: ink2),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _Notice extends StatelessWidget {
  const _Notice({
    super.key,
    required this.color,
    required this.title,
    this.message,
    this.action,
  });

  final Color color;
  final String title;
  final String? message;
  final Widget? action;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final textTheme = Theme.of(context).textTheme;
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 12, 12, 12),
      decoration: BoxDecoration(
        color: p.surface,
        borderRadius: BorderRadius.circular(12),
        border: Border.all(color: p.border),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: Container(
              width: 8,
              height: 8,
              decoration: BoxDecoration(color: color, shape: BoxShape.circle),
            ),
          ),
          const SizedBox(width: 10),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                Text(
                  title,
                  style: textTheme.bodyMedium?.copyWith(
                    color: p.ink,
                    fontWeight: FontWeight.w500,
                  ),
                ),
                if (message != null) ...[
                  const SizedBox(height: 2),
                  Text(
                    message!,
                    style: textTheme.bodySmall?.copyWith(color: p.mutedInk),
                  ),
                ],
                if (action != null)
                  Align(alignment: Alignment.centerLeft, child: action),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _SchemaRoutePath extends StatelessWidget {
  const _SchemaRoutePath({
    required this.isConnected,
    required this.busyConnecting,
    required this.selectedRouteMode,
    required this.effectiveIsCdn,
    this.effectiveIsFragment = false,
    required this.activeTarget,
    required this.effectiveChains,
    required this.effectiveCdns,
    this.effectiveFragments = const [],
    required this.savedBridgeIds,
    required this.savedCdnIds,
    this.savedFragmentIds = const {},
    required this.selectedRouteId,
    required this.configLabel,
    required this.onSelectChain,
    required this.onSelectCdn,
    this.onSelectFragment,
    required this.onGoToScan,
  });

  final bool isConnected;
  final bool busyConnecting;
  final RouteMode selectedRouteMode;
  final bool effectiveIsCdn;
  final bool effectiveIsFragment;
  final ProxyChainItem? activeTarget;
  final List<ProxyChainItem> effectiveChains;
  final List<ProxyChainItem> effectiveCdns;
  final List<ProxyChainItem> effectiveFragments;
  final Set<String> savedBridgeIds;
  final Set<String> savedCdnIds;
  final Set<String> savedFragmentIds;
  final String? selectedRouteId;
  final String configLabel;
  final ValueChanged<ProxyChainItem>? onSelectChain;
  final ValueChanged<ProxyChainItem>? onSelectCdn;
  final ValueChanged<ProxyChainItem>? onSelectFragment;
  final VoidCallback? onGoToScan;

  List<ProxyChainItem> get _dropdownItems => switch (selectedRouteMode) {
    RouteMode.cdn => effectiveCdns,
    RouteMode.fragment => effectiveFragments,
    RouteMode.bridge => effectiveChains,
    RouteMode.auto => [
      ...effectiveCdns,
      ...effectiveFragments,
      ...effectiveChains,
    ],
  };

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final bool isMobileDevice = Platform.isAndroid || Platform.isIOS;

    final Color lineColor = isConnected ? p.success : p.border;
    final Color nodeIconColor = p.ink;
    final items = _dropdownItems;
    final bool hasItems = items.isNotEmpty && activeTarget != null;
    final bool showCdnIcon =
        (activeTarget != null && effectiveIsCdn) ||
        (activeTarget == null && selectedRouteMode == RouteMode.cdn);
    final bool showFragmentIcon =
        (activeTarget != null && effectiveIsFragment) ||
        (activeTarget == null && selectedRouteMode == RouteMode.fragment);
    final String emptyLabel = switch (selectedRouteMode) {
      RouteMode.cdn => 'No CDN',
      RouteMode.fragment => 'No Fragment',
      RouteMode.bridge => 'No Bridge',
      RouteMode.auto => 'No Bridge',
    };
    final String activeLabel = activeTarget == null
        ? emptyLabel
        : (effectiveIsCdn ? activeTarget!.hop.address : activeTarget!.label);

    return Stack(
      children: [
        Positioned(
          top: 0,
          left: 0,
          right: 0,
          height: 52,
          child: RepaintBoundary(
            child: CustomPaint(
              painter: _SchemaPathsPainter(
                color: lineColor,
                dashed: !isConnected,
              ),
            ),
          ),
        ),
        Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            // 1. User device (mobile or monitor)
            Expanded(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  _SchemaIconBox(
                    iconColor: nodeIconColor,
                    child: isMobileDevice
                        ? Icon(
                            Icons.smartphone_rounded,
                            size: 28,
                            color: nodeIconColor,
                          )
                        : _DesktopPcIcon(
                            key: const ValueKey('desktop_pc_icon'),
                            size: 28,
                            color: nodeIconColor,
                          ),
                  ),
                  const SizedBox(height: 6),
                  Text(
                    'You',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    textAlign: TextAlign.center,
                    style: Theme.of(context).textTheme.labelMedium
                        ?.copyWith(color: p.ink, fontWeight: FontWeight.w600),
                  ),
                ],
              ),
            ),

            // 2. Network bridge or CDN address (locked with tooltip on Auto; dropdown otherwise)
            Expanded(
              child: () {
                final bool isAutoLocked = selectedRouteMode == RouteMode.auto;
                final Widget iconBox = _SchemaIconBox(
                  iconColor: !hasItems ? p.mutedInk : nodeIconColor,
                  child: showCdnIcon
                      ? Icon(
                          Icons.cloud_outlined,
                          key: const ValueKey('cdn_cloud_icon'),
                          size: 28,
                          color: !hasItems ? p.mutedInk : nodeIconColor,
                        )
                      : (showFragmentIcon
                            ? FragmentSplitIcon(
                                key: const ValueKey('fragment_split_icon'),
                                size: 28,
                                color: !hasItems ? p.mutedInk : nodeIconColor,
                              )
                            : _BridgeRoadIcon(
                                key: const ValueKey('bridge_road_icon'),
                                size: 30,
                                color: !hasItems ? p.mutedInk : nodeIconColor,
                              )),
                );

                if (isAutoLocked) {
                  return Tooltip(
                    key: const ValueKey('auto_route_locked_tooltip'),
                    message: 'Switch Route from Auto to pick one yourself',
                    waitDuration: const Duration(milliseconds: 250),
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        iconBox,
                        const SizedBox(height: 6),
                        Padding(
                          padding: const EdgeInsets.symmetric(
                            horizontal: 6,
                            vertical: 1,
                          ),
                          child: Text(
                            activeLabel,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            textAlign: TextAlign.center,
                            style: Theme.of(context).textTheme.labelMedium
                                ?.copyWith(
                                  color: !hasItems ? p.mutedInk : p.ink,
                                  fontWeight: hasItems
                                      ? FontWeight.w700
                                      : FontWeight.w600,
                                ),
                          ),
                        ),
                      ],
                    ),
                  );
                }

                return Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    InkWell(
                      borderRadius: BorderRadius.circular(12),
                      mouseCursor: (!hasItems && onGoToScan != null)
                          ? SystemMouseCursors.click
                          : MouseCursor.defer,
                      onTap: !hasItems ? onGoToScan : null,
                      child: iconBox,
                    ),
                    const SizedBox(height: 4),
                    if (!hasItems)
                      InkWell(
                        borderRadius: BorderRadius.circular(14),
                        mouseCursor: onGoToScan != null
                            ? SystemMouseCursors.click
                            : SystemMouseCursors.basic,
                        onTap: onGoToScan,
                        child: Padding(
                          padding: const EdgeInsets.symmetric(
                            horizontal: 6,
                            vertical: 3,
                          ),
                          child: Row(
                            mainAxisAlignment: MainAxisAlignment.center,
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              Flexible(
                                child: Text(
                                  emptyLabel,
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  style: Theme.of(context).textTheme.labelMedium
                                      ?.copyWith(
                                        color: p.mutedInk,
                                        fontWeight: FontWeight.w600,
                                      ),
                                ),
                              ),
                              const SizedBox(width: 2),
                              Icon(
                                Icons.arrow_drop_down,
                                size: 18,
                                color: p.mutedInk,
                              ),
                            ],
                          ),
                        ),
                      )
                    else
                      Material(
                        color: Colors.transparent,
                        borderRadius: BorderRadius.circular(14),
                        clipBehavior: Clip.antiAlias,
                        child: PopupMenuButton<String>(
                          key: const ValueKey('bridge_route_dropdown'),
                          enabled: !busyConnecting,
                          tooltip: '',
                          borderRadius: BorderRadius.circular(14),
                          initialValue: selectedRouteId,
                          constraints: const BoxConstraints(
                            minWidth: 240,
                            maxWidth: 340,
                          ),
                          color: Colors.transparent,
                          surfaceTintColor: Colors.transparent,
                          shadowColor: Colors.transparent,
                          elevation: 0,
                          menuPadding: EdgeInsets.zero,
                          shape: kGlassMenuShape,
                          onSelected: (id) {
                            final cdnIdx = effectiveCdns.indexWhere(
                              (c) => c.hop.id == id,
                            );
                            if (cdnIdx >= 0 &&
                                selectedRouteMode == RouteMode.cdn) {
                              onSelectCdn?.call(effectiveCdns[cdnIdx]);
                              return;
                            }
                            final fragIdx = effectiveFragments.indexWhere(
                              (c) => c.hop.id == id,
                            );
                            if (fragIdx >= 0 &&
                                selectedRouteMode == RouteMode.fragment) {
                              onSelectFragment?.call(
                                effectiveFragments[fragIdx],
                              );
                              return;
                            }
                            final bridgeIdx = effectiveChains.indexWhere(
                              (c) => c.hop.id == id,
                            );
                            if (bridgeIdx >= 0) {
                              onSelectChain?.call(effectiveChains[bridgeIdx]);
                            }
                          },
                          itemBuilder: (context) {
                            GlassMenuOption<String> buildMenuItem(
                              ProxyChainItem c, {
                              required bool isCdn,
                              required bool isSaved,
                            }) {
                              final String primaryTitle = isCdn
                                  ? c.hop.address
                                  : c.label;
                              final String titleText = c.speedBytesPerSec > 0
                                  ? '$primaryTitle (${formatBandwidth(c.speedBytesPerSec)} · ${c.chainDelayMs} ms)'
                                  : '$primaryTitle (${c.chainDelayMs} ms)';
                              final String subtitleText = isCdn
                                  ? c.label
                                  : c.hop.remark;
                              return GlassMenuOption<String>(
                                value: c.hop.id,
                                label: titleText,
                                subtitle: subtitleText.isEmpty
                                    ? null
                                    : subtitleText,
                                selected: c.hop.id == selectedRouteId,
                                mono: true,
                                icon: isCdn
                                    ? Icons.cloud_outlined
                                    : (c.label.toLowerCase().startsWith(
                                            'bridge',
                                          )
                                          ? Icons.link_rounded
                                          : Icons.call_split_rounded),
                                trailing: isSaved
                                    ? Icon(
                                        Icons.bookmark_rounded,
                                        size: 16,
                                        color: p.accent,
                                      )
                                    : null,
                              );
                            }

                            final List<GlassMenuItem<String>> entries = [];
                            if (selectedRouteMode == RouteMode.cdn &&
                                effectiveCdns.isNotEmpty) {
                              final savedCdns = effectiveCdns
                                  .where((c) => savedCdnIds.contains(c.hop.id))
                                  .toList();
                              final otherCdns = effectiveCdns
                                  .where((c) => !savedCdnIds.contains(c.hop.id))
                                  .toList();
                              entries.addAll(
                                savedCdns.map(
                                  (c) => buildMenuItem(
                                    c,
                                    isCdn: true,
                                    isSaved: true,
                                  ),
                                ),
                              );
                              if (savedCdns.isNotEmpty &&
                                  otherCdns.isNotEmpty) {
                                entries.add(const GlassMenuGap<String>());
                              }
                              entries.addAll(
                                otherCdns.map(
                                  (c) => buildMenuItem(
                                    c,
                                    isCdn: true,
                                    isSaved: false,
                                  ),
                                ),
                              );
                            }

                            if (selectedRouteMode == RouteMode.fragment &&
                                effectiveFragments.isNotEmpty) {
                              final savedFrags = effectiveFragments
                                  .where(
                                    (c) => savedFragmentIds.contains(c.hop.id),
                                  )
                                  .toList();
                              final otherFrags = effectiveFragments
                                  .where(
                                    (c) => !savedFragmentIds.contains(c.hop.id),
                                  )
                                  .toList();
                              entries.addAll(
                                savedFrags.map(
                                  (c) => buildMenuItem(
                                    c,
                                    isCdn: false,
                                    isSaved: true,
                                  ),
                                ),
                              );
                              if (savedFrags.isNotEmpty &&
                                  otherFrags.isNotEmpty) {
                                entries.add(const GlassMenuGap<String>());
                              }
                              entries.addAll(
                                otherFrags.map(
                                  (c) => buildMenuItem(
                                    c,
                                    isCdn: false,
                                    isSaved: false,
                                  ),
                                ),
                              );
                            }

                            if (selectedRouteMode == RouteMode.bridge &&
                                effectiveChains.isNotEmpty) {
                              final savedBridges = effectiveChains
                                  .where(
                                    (c) => savedBridgeIds.contains(c.hop.id),
                                  )
                                  .toList();
                              final otherBridges = effectiveChains
                                  .where(
                                    (c) => !savedBridgeIds.contains(c.hop.id),
                                  )
                                  .toList();
                              entries.addAll(
                                savedBridges.map(
                                  (c) => buildMenuItem(
                                    c,
                                    isCdn: false,
                                    isSaved: true,
                                  ),
                                ),
                              );
                              if (savedBridges.isNotEmpty &&
                                  otherBridges.isNotEmpty) {
                                entries.add(const GlassMenuGap<String>());
                              }
                              entries.addAll(
                                otherBridges.map(
                                  (c) => buildMenuItem(
                                    c,
                                    isCdn: false,
                                    isSaved: false,
                                  ),
                                ),
                              );
                            }

                            return [GlassMenu<String>(items: entries)];
                          },
                          child: MouseRegion(
                            cursor: !busyConnecting
                                ? SystemMouseCursors.click
                                : SystemMouseCursors.basic,
                            child: Padding(
                              padding: const EdgeInsets.symmetric(
                                horizontal: 6,
                                vertical: 3,
                              ),
                              child: Row(
                                mainAxisAlignment: MainAxisAlignment.center,
                                mainAxisSize: MainAxisSize.min,
                                children: [
                                  Flexible(
                                    child: Text(
                                      activeLabel,
                                      maxLines: 1,
                                      overflow: TextOverflow.ellipsis,
                                      style: Theme.of(context)
                                          .textTheme
                                          .labelMedium
                                          ?.copyWith(
                                            color: p.ink,
                                            fontWeight: FontWeight.w700,
                                          ),
                                    ),
                                  ),
                                  const SizedBox(width: 2),
                                  Icon(
                                    Icons.arrow_drop_down,
                                    size: 18,
                                    color: p.ink,
                                  ),
                                ],
                              ),
                            ),
                          ),
                        ),
                      ),
                  ],
                );
              }(),
            ),

            // 3. Exit server config (full name e.g. PL4 - Cloudflare)
            Expanded(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  _SchemaIconBox(
                    iconColor: nodeIconColor,
                    child: _InternetServerIcon(
                      key: const ValueKey('server_internet_icon'),
                      size: 28,
                      color: nodeIconColor,
                    ),
                  ),
                  const SizedBox(height: 6),
                  Text(
                    configLabel,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    textAlign: TextAlign.center,
                    style: Theme.of(context).textTheme.labelMedium
                        ?.copyWith(color: p.ink, fontWeight: FontWeight.w600),
                  ),
                ],
              ),
            ),
          ],
        ),
      ],
    );
  }
}

class _SchemaIconBox extends StatelessWidget {
  const _SchemaIconBox({this.icon, this.child, required this.iconColor})
    : assert(icon != null || child != null);

  final IconData? icon;
  final Widget? child;
  final Color iconColor;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: 52,
      height: 52,
      child: Glass(
        radius: 16,
        shadow: false,
        child: Center(child: child ?? Icon(icon, size: 28, color: iconColor)),
      ),
    );
  }
}

/// Vector icon matching Iconify `at-icons:desktop`.
class _DesktopPcIcon extends StatelessWidget {
  const _DesktopPcIcon({super.key, required this.size, required this.color});

  final double size;
  final Color color;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: size,
      height: size,
      child: CustomPaint(painter: _DesktopPcPainter(color: color)),
    );
  }
}

class _DesktopPcPainter extends CustomPainter {
  const _DesktopPcPainter({required this.color});

  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    canvas.save();
    canvas.scale(size.width / 16.0, size.height / 16.0);

    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.fill
      ..isAntiAlias = true;

    final path = Path()
      ..fillType = PathFillType.evenOdd
      // Monitor body (1,3 -> 10,11) with 1px radius and screen cutout (2,4 -> 9,10)
      ..addRRect(
        RRect.fromRectAndRadius(
          const Rect.fromLTWH(1, 3, 9, 8),
          const Radius.circular(1),
        ),
      )
      ..addRect(const Rect.fromLTWH(2, 4, 7, 6))
      // Stand neck (5,11 -> 6,12) and rounded base (3,12 -> 8,13)
      ..addRect(const Rect.fromLTWH(5, 11, 1, 1))
      ..addRRect(
        RRect.fromRectAndRadius(
          const Rect.fromLTWH(3, 12, 5, 1),
          const Radius.circular(0.5),
        ),
      )
      // PC tower (11,3 -> 15,13) with top slot cutout (12,4 -> 14,5)
      ..addRRect(
        RRect.fromRectAndRadius(
          const Rect.fromLTWH(11, 3, 4, 10),
          const Radius.circular(1),
        ),
      )
      ..addRRect(
        RRect.fromRectAndRadius(
          const Rect.fromLTWH(12, 4, 2, 1),
          const Radius.circular(0.5),
        ),
      );

    canvas.drawPath(path, paint);
    canvas.restore();
  }

  @override
  bool shouldRepaint(covariant _DesktopPcPainter oldDelegate) {
    return oldDelegate.color != color;
  }
}

/// Vector icon matching Iconify `iconoven:bridge-road`.
class _BridgeRoadIcon extends StatelessWidget {
  const _BridgeRoadIcon({super.key, required this.size, required this.color});

  final double size;
  final Color color;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: size,
      height: size,
      child: CustomPaint(painter: _BridgeRoadPainter(color: color)),
    );
  }
}

class _BridgeRoadPainter extends CustomPainter {
  const _BridgeRoadPainter({required this.color});

  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    canvas.save();
    canvas.scale(size.width / 24.0, size.height / 24.0);
    // Center the bridge artwork (y: 9.25..18.0 -> center 13.625) vertically in 24x24.
    canvas.translate(0, -1.625);

    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.5
      ..strokeCap = StrokeCap.round
      ..strokeJoin = StrokeJoin.round
      ..isAntiAlias = true;

    // Road deck: <rect width="18.5" height="2.5" x="2.75" y="9.25" rx=".75"/>
    canvas.drawRRect(
      RRect.fromRectAndRadius(
        const Rect.fromLTWH(2.75, 9.25, 18.5, 2.5),
        const Radius.circular(0.75),
      ),
      paint,
    );

    final path = Path()
      // Arch: M5 18a9 9 0 0 1 14 0
      ..moveTo(5, 18)
      ..arcToPoint(
        const Offset(19, 18),
        radius: const Radius.circular(9),
        largeArc: false,
        clockwise: true,
      )
      // Pillars: M5 11.75V18 m14-6.25V18 M9 11.75v3.4 m3-3.4v2.9 m3-2.9v3.4
      ..moveTo(5, 11.75)
      ..lineTo(5, 18)
      ..moveTo(19, 11.75)
      ..lineTo(19, 18)
      ..moveTo(9, 11.75)
      ..lineTo(9, 15.15)
      ..moveTo(12, 11.75)
      ..lineTo(12, 14.65)
      ..moveTo(15, 11.75)
      ..lineTo(15, 15.15);

    canvas.drawPath(path, paint);
    canvas.restore();
  }

  @override
  bool shouldRepaint(covariant _BridgeRoadPainter oldDelegate) {
    return oldDelegate.color != color;
  }
}

/// Vector icon matching Iconify `tdesign:internet`.
class _InternetServerIcon extends StatelessWidget {
  const _InternetServerIcon({
    super.key,
    required this.size,
    required this.color,
  });

  final double size;
  final Color color;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: size,
      height: size,
      child: CustomPaint(painter: _InternetServerPainter(color: color)),
    );
  }
}

class _InternetServerPainter extends CustomPainter {
  const _InternetServerPainter({required this.color});

  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    canvas.save();
    canvas.scale(size.width / 24.0, size.height / 24.0);

    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = 2.0
      ..strokeCap = StrokeCap.square
      ..isAntiAlias = true;

    // Outer circle + horizontal equator: M3 12h18 + circle r=10 at (12,12)
    canvas.drawCircle(const Offset(12, 12), 10, paint);
    canvas.drawLine(const Offset(3, 12), const Offset(21, 12), paint);

    // Meridian curves
    final meridian = Path()
      ..moveTo(11.499, 21.988)
      ..arcToPoint(
        const Offset(12.5, 21.988),
        radius: const Radius.circular(10),
        largeArc: false,
        clockwise: false,
      )
      ..relativeCubicTo(4.613, -5.766, 4.613, -14.21, 0, -19.976)
      ..arcToPoint(
        const Offset(11.499, 2.012),
        radius: const Radius.circular(10),
        largeArc: false,
        clockwise: false,
      )
      ..relativeCubicTo(-4.613, 5.766, -4.613, 14.21, 0, 19.976)
      ..close();

    canvas.drawPath(meridian, paint);
    canvas.restore();
  }

  @override
  bool shouldRepaint(covariant _InternetServerPainter oldDelegate) {
    return oldDelegate.color != color;
  }
}

class _SchemaPathsPainter extends CustomPainter {
  const _SchemaPathsPainter({required this.color, required this.dashed});

  final Color color;
  final bool dashed;

  static const double _boxHalfWidth = 26.0;

  @override
  void paint(Canvas canvas, Size size) {
    final double y = size.height / 2;
    final double colW = size.width / 3;
    final paint = Paint()
      ..color = color
      ..strokeWidth = 1.6
      ..strokeCap = StrokeCap.round
      ..style = PaintingStyle.stroke;

    _drawSegment(
      canvas,
      paint,
      startX: colW * 0.5 + _boxHalfWidth,
      endX: colW * 1.5 - _boxHalfWidth,
      y: y,
    );
    _drawSegment(
      canvas,
      paint,
      startX: colW * 1.5 + _boxHalfWidth,
      endX: colW * 2.5 - _boxHalfWidth,
      y: y,
    );
  }

  void _drawSegment(
    Canvas canvas,
    Paint paint, {
    required double startX,
    required double endX,
    required double y,
  }) {
    if (endX <= startX + 6) return;
    if (dashed) {
      const double dashLen = 4.5;
      const double gapLen = 3.5;
      double x = startX;
      while (x < endX) {
        final double next = (x + dashLen).clamp(startX, endX);
        canvas.drawLine(Offset(x, y), Offset(next, y), paint);
        x += dashLen + gapLen;
      }
    } else {
      canvas.drawLine(Offset(startX, y), Offset(endX, y), paint);
    }

    final arrow = Path()
      ..moveTo(endX - 5.5, y - 3.5)
      ..lineTo(endX - 0.5, y)
      ..lineTo(endX - 5.5, y + 3.5);
    canvas.drawPath(arrow, paint);
  }

  @override
  bool shouldRepaint(covariant _SchemaPathsPainter oldDelegate) {
    return oldDelegate.color != color || oldDelegate.dashed != dashed;
  }
}

class _BandwidthRow extends StatelessWidget {
  const _BandwidthRow({
    required this.downloadBytesPerSec,
    required this.uploadBytesPerSec,
  });

  final int downloadBytesPerSec;
  final int uploadBytesPerSec;

  double _measureMaxBandwidthWidth(BuildContext context, TextStyle? textStyle) {
    final textDirection = Directionality.of(context);
    final textScaler = MediaQuery.textScalerOf(context);
    double maxWidth = 0;
    for (final sample in const ['1023.99 MB/s', '1023.99 GB/s']) {
      final painter = TextPainter(
        text: TextSpan(text: sample, style: textStyle),
        textDirection: textDirection,
        textScaler: textScaler,
        maxLines: 1,
      )..layout();
      if (painter.width > maxWidth) {
        maxWidth = painter.width;
      }
    }
    return maxWidth.ceilToDouble() + 2;
  }

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final textStyle = Theme.of(context).textTheme.bodySmall?.copyWith(
      fontWeight: FontWeight.w500,
      color: p.ink,
      fontFeatures: const [FontFeature.tabularFigures()],
    );
    final double valueWidth = _measureMaxBandwidthWidth(context, textStyle);
    final double slotWidth = 14.0 + 5.0 + valueWidth;

    return Row(
      mainAxisAlignment: MainAxisAlignment.center,
      children: [
        _BandwidthItem(
          key: const ValueKey('download_bandwidth_item'),
          direction: AxisDirection.down,
          iconColor: p.success,
          semanticPrefix: 'Download',
          value: formatBandwidth(downloadBytesPerSec),
          textStyle: textStyle,
          slotWidth: slotWidth,
          alignment: Alignment.centerRight,
        ),
        const SizedBox(width: 16),
        _BandwidthItem(
          key: const ValueKey('upload_bandwidth_item'),
          direction: AxisDirection.up,
          iconColor: p.accent,
          semanticPrefix: 'Upload',
          value: formatBandwidth(uploadBytesPerSec),
          textStyle: textStyle,
          slotWidth: slotWidth,
          alignment: Alignment.centerLeft,
        ),
      ],
    );
  }
}

class _BandwidthItem extends StatelessWidget {
  const _BandwidthItem({
    super.key,
    required this.direction,
    required this.iconColor,
    required this.semanticPrefix,
    required this.value,
    required this.textStyle,
    required this.slotWidth,
    required this.alignment,
  });

  final AxisDirection direction;
  final Color iconColor;
  final String semanticPrefix;
  final String value;
  final TextStyle? textStyle;
  final double slotWidth;
  final AlignmentGeometry alignment;

  @override
  Widget build(BuildContext context) {
    return Semantics(
      label: '$semanticPrefix $value',
      child: SizedBox(
        width: slotWidth,
        child: Align(
          alignment: alignment,
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              _ThinArrowIcon(direction: direction, size: 14, color: iconColor),
              const SizedBox(width: 5),
              Text(value, maxLines: 1, softWrap: false, style: textStyle),
            ],
          ),
        ),
      ),
    );
  }
}

class _ThinArrowIcon extends StatelessWidget {
  const _ThinArrowIcon({
    required this.direction,
    required this.size,
    required this.color,
  });

  final AxisDirection direction;
  final double size;
  final Color color;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: size,
      height: size,
      child: CustomPaint(
        painter: _ThinArrowPainter(direction: direction, color: color),
      ),
    );
  }
}

class _ThinArrowPainter extends CustomPainter {
  const _ThinArrowPainter({required this.direction, required this.color});

  final AxisDirection direction;
  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    canvas.save();
    canvas.scale(size.width / 14.0, size.height / 14.0);

    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.4
      ..strokeCap = StrokeCap.round
      ..strokeJoin = StrokeJoin.round
      ..isAntiAlias = true;

    final path = Path();
    if (direction == AxisDirection.down) {
      path
        ..moveTo(7, 2.5)
        ..lineTo(7, 11.5)
        ..moveTo(3.75, 8.25)
        ..lineTo(7, 11.5)
        ..lineTo(10.25, 8.25);
    } else {
      path
        ..moveTo(7, 11.5)
        ..lineTo(7, 2.5)
        ..moveTo(3.75, 5.75)
        ..lineTo(7, 2.5)
        ..lineTo(10.25, 5.75);
    }
    canvas.drawPath(path, paint);
    canvas.restore();
  }

  @override
  bool shouldRepaint(covariant _ThinArrowPainter oldDelegate) {
    return oldDelegate.direction != direction || oldDelegate.color != color;
  }
}
