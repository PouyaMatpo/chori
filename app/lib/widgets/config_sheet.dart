import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../models/models.dart';
import '../services/activation.dart';
import '../services/app_storage.dart';
import '../services/update_service.dart';
import '../theme/app_theme.dart';
import 'glass.dart';

class SourceSettingsResult {
  const SourceSettingsResult({
    required this.mainConfigUri,
    required this.bootstrapProxy,
    required this.dnsServer,
    required this.maxWorkingChains,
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
}

class SettingsPage extends StatelessWidget {
  const SettingsPage({
    super.key,
    required this.settings,
    required this.onSave,
    this.onResetDefaults,
    this.focusProxyPortTrigger = 0,
    this.geoStatus,
    this.currentMode = TunnelMode.tun,
    this.onModeChanged,
    this.modeEnabled = true,
    this.showTunnelMode,
    this.onOpenRouting,
    this.onChangeCode,
    this.accountName,
  });

  final AppSettingsData settings;
  final VoidCallback? onChangeCode;
  final String? accountName;
  final void Function(SourceSettingsResult result, {bool immediate}) onSave;
  final VoidCallback? onResetDefaults;
  final int focusProxyPortTrigger;
  final GeoDataStatus? geoStatus;
  final TunnelMode currentMode;
  final ValueChanged<TunnelMode>? onModeChanged;
  final bool modeEnabled;
  final bool? showTunnelMode;
  final VoidCallback? onOpenRouting;

  @override
  Widget build(BuildContext context) {
    return _SettingsForm(
      mainConfigUri: settings.mainConfigUri,
      bootstrapProxy: settings.bootstrapProxy,
      dnsServer: settings.dnsServer,
      maxWorkingChains: settings.maxWorkingChains,
      pingWorkers: settings.pingWorkers,
      tcpConcurrency: settings.tcpConcurrency,
      chainConcurrency: settings.chainConcurrency,
      speedWorkers: settings.speedWorkers,
      pingTimeoutMs: settings.pingTimeoutMs,
      speedTimeoutMs: settings.speedTimeoutMs,
      proxyPort: settings.proxyPort,
      allowLan: settings.allowLan,
      runAtStartup: settings.runAtStartup,
      closeBehavior: settings.closeBehavior,
      focusProxyPortTrigger: focusProxyPortTrigger,
      routing: settings.routing,
      geoDataConfig: settings.geoDataConfig,
      geoStatus: geoStatus,
      currentMode: currentMode,
      onModeChanged: onModeChanged,
      modeEnabled: modeEnabled,
      showTunnelMode: showTunnelMode,
      onOpenRouting: onOpenRouting,
      onChangeCode: onChangeCode,
      accountName: accountName,
      onSubmit: onSave,
      onResetDefaults: onResetDefaults,
      showDialogHeader: false,
    );
  }
}

class ConfigSettingsDialog extends StatelessWidget {
  const ConfigSettingsDialog({
    super.key,
    required this.mainConfigUri,
    required this.bootstrapProxy,
    required this.dnsServer,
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

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    return Dialog(
      backgroundColor: p.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(12),
        side: BorderSide(color: p.border),
      ),
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 560, maxHeight: 680),
        child: _SettingsForm(
          mainConfigUri: mainConfigUri,
          bootstrapProxy: bootstrapProxy,
          dnsServer: dnsServer,
          maxWorkingChains: maxWorkingChains,
          pingWorkers: pingWorkers,
          tcpConcurrency: tcpConcurrency,
          chainConcurrency: chainConcurrency,
          speedWorkers: speedWorkers,
          pingTimeoutMs: pingTimeoutMs,
          speedTimeoutMs: speedTimeoutMs,
          proxyPort: proxyPort,
          allowLan: allowLan,
          runAtStartup: runAtStartup,
          closeBehavior: closeBehavior,
          showDialogHeader: true,
          onClose: () => Navigator.of(context).pop(),
          onSubmit: (result, {bool immediate = true}) =>
              Navigator.of(context).pop(result),
        ),
      ),
    );
  }
}

class _SettingsForm extends StatefulWidget {
  const _SettingsForm({
    required this.mainConfigUri,
    required this.bootstrapProxy,
    required this.dnsServer,
    required this.maxWorkingChains,
    required this.pingWorkers,
    required this.tcpConcurrency,
    required this.chainConcurrency,
    required this.speedWorkers,
    required this.pingTimeoutMs,
    required this.speedTimeoutMs,
    required this.proxyPort,
    required this.allowLan,
    required this.runAtStartup,
    required this.closeBehavior,
    required this.showDialogHeader,
    required this.onSubmit,
    this.focusProxyPortTrigger = 0,
    this.routing,
    this.geoDataConfig,
    this.geoStatus,
    this.currentMode = TunnelMode.tun,
    this.onModeChanged,
    this.modeEnabled = true,
    this.showTunnelMode,
    this.onOpenRouting,
    this.onResetDefaults,
    this.onChangeCode,
    this.accountName,
    this.onClose,
  });

  final VoidCallback? onChangeCode;
  final String? accountName;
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
  final bool showDialogHeader;
  final int focusProxyPortTrigger;
  final RoutingConfig? routing;
  final GeoDataConfig? geoDataConfig;
  final GeoDataStatus? geoStatus;
  final TunnelMode currentMode;
  final ValueChanged<TunnelMode>? onModeChanged;
  final bool modeEnabled;
  final bool? showTunnelMode;
  final VoidCallback? onOpenRouting;
  final void Function(SourceSettingsResult result, {bool immediate}) onSubmit;
  final VoidCallback? onResetDefaults;
  final VoidCallback? onClose;

  @override
  State<_SettingsForm> createState() => _SettingsFormState();
}

class _SettingsFormState extends State<_SettingsForm> {
  late MainConfigPreset _selectedPreset;
  late final TextEditingController _customMainCtrl;
  late final TextEditingController _bootstrapCtrl;
  late final TextEditingController _dnsCtrl;
  late final TextEditingController _maxBridgesCtrl;
  late final TextEditingController _pingWorkersCtrl;
  late final TextEditingController _tcpConcCtrl;
  late final TextEditingController _chainConcCtrl;
  late final TextEditingController _speedWorkersCtrl;
  late final TextEditingController _pingTimeoutCtrl;
  late final TextEditingController _speedTimeoutCtrl;
  late final TextEditingController _proxyPortCtrl;
  late bool _allowLan;
  late bool _runAtStartup;
  late CloseButtonBehavior _closeBehavior;
  SourceSettingsResult? _lastSubmitted;
  final ScrollController _scrollCtrl = ScrollController();
  final GlobalKey _proxyPortRowKey = GlobalKey();
  final FocusNode _proxyPortFocusNode = FocusNode();

  bool get _isAutoSave => !widget.showDialogHeader;

  @override
  void initState() {
    super.initState();
    _selectedPreset = MainConfigPreset.fromUri(widget.mainConfigUri);
    _customMainCtrl = TextEditingController(
      text: _selectedPreset == MainConfigPreset.custom
          ? widget.mainConfigUri
          : '',
    );
    _bootstrapCtrl = TextEditingController(text: widget.bootstrapProxy);
    _dnsCtrl = TextEditingController(text: widget.dnsServer);
    _maxBridgesCtrl = TextEditingController(
      text:
          '${widget.maxWorkingChains > 0 ? widget.maxWorkingChains : kDefaultMaxBridges}',
    );
    _pingWorkersCtrl = TextEditingController(text: '${widget.pingWorkers}');
    _tcpConcCtrl = TextEditingController(text: '${widget.tcpConcurrency}');
    _chainConcCtrl = TextEditingController(text: '${widget.chainConcurrency}');
    _speedWorkersCtrl = TextEditingController(text: '${widget.speedWorkers}');
    _pingTimeoutCtrl = TextEditingController(text: '${widget.pingTimeoutMs}');
    _speedTimeoutCtrl = TextEditingController(text: '${widget.speedTimeoutMs}');
    _proxyPortCtrl = TextEditingController(text: '${widget.proxyPort}');
    _allowLan = widget.allowLan;
    _runAtStartup = widget.runAtStartup;
    _closeBehavior = widget.closeBehavior;
  }

  @override
  void didUpdateWidget(covariant _SettingsForm oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.mainConfigUri != widget.mainConfigUri ||
        oldWidget.bootstrapProxy != widget.bootstrapProxy ||
        oldWidget.dnsServer != widget.dnsServer ||
        oldWidget.maxWorkingChains != widget.maxWorkingChains ||
        oldWidget.pingWorkers != widget.pingWorkers ||
        oldWidget.tcpConcurrency != widget.tcpConcurrency ||
        oldWidget.chainConcurrency != widget.chainConcurrency ||
        oldWidget.speedWorkers != widget.speedWorkers ||
        oldWidget.pingTimeoutMs != widget.pingTimeoutMs ||
        oldWidget.speedTimeoutMs != widget.speedTimeoutMs ||
        oldWidget.proxyPort != widget.proxyPort ||
        oldWidget.allowLan != widget.allowLan ||
        oldWidget.runAtStartup != widget.runAtStartup ||
        oldWidget.closeBehavior != widget.closeBehavior) {
      if (_lastSubmitted != null && _matchesWidget(_lastSubmitted!)) {
        return;
      }
      _selectedPreset = MainConfigPreset.fromUri(widget.mainConfigUri);
      _customMainCtrl.text = _selectedPreset == MainConfigPreset.custom
          ? widget.mainConfigUri
          : '';
      _bootstrapCtrl.text = widget.bootstrapProxy;
      _dnsCtrl.text = widget.dnsServer;
      _maxBridgesCtrl.text =
          '${widget.maxWorkingChains > 0 ? widget.maxWorkingChains : kDefaultMaxBridges}';
      _pingWorkersCtrl.text = '${widget.pingWorkers}';
      _tcpConcCtrl.text = '${widget.tcpConcurrency}';
      _chainConcCtrl.text = '${widget.chainConcurrency}';
      _speedWorkersCtrl.text = '${widget.speedWorkers}';
      _pingTimeoutCtrl.text = '${widget.pingTimeoutMs}';
      _speedTimeoutCtrl.text = '${widget.speedTimeoutMs}';
      _proxyPortCtrl.text = '${widget.proxyPort}';
      _allowLan = widget.allowLan;
      _runAtStartup = widget.runAtStartup;
      _closeBehavior = widget.closeBehavior;
    }
    if (widget.focusProxyPortTrigger != oldWidget.focusProxyPortTrigger &&
        widget.focusProxyPortTrigger > 0) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (!mounted) return;
        final ctx = _proxyPortRowKey.currentContext;
        if (ctx != null) {
          Scrollable.ensureVisible(
            ctx,
            duration: const Duration(milliseconds: 220),
            curve: Curves.easeOutCubic,
            alignment: 0.2,
          );
        }
        _proxyPortFocusNode.requestFocus();
        _proxyPortCtrl.selection = TextSelection(
          baseOffset: 0,
          extentOffset: _proxyPortCtrl.text.length,
        );
      });
    }
  }

  bool _matchesWidget(SourceSettingsResult r) {
    return r.mainConfigUri == widget.mainConfigUri &&
        r.bootstrapProxy == widget.bootstrapProxy &&
        r.dnsServer == widget.dnsServer &&
        r.maxWorkingChains == widget.maxWorkingChains &&
        r.pingWorkers == widget.pingWorkers &&
        r.tcpConcurrency == widget.tcpConcurrency &&
        r.chainConcurrency == widget.chainConcurrency &&
        r.speedWorkers == widget.speedWorkers &&
        r.pingTimeoutMs == widget.pingTimeoutMs &&
        r.speedTimeoutMs == widget.speedTimeoutMs &&
        r.proxyPort == widget.proxyPort &&
        r.allowLan == widget.allowLan &&
        r.runAtStartup == widget.runAtStartup &&
        r.closeBehavior == widget.closeBehavior;
  }

  @override
  void dispose() {
    _scrollCtrl.dispose();
    _proxyPortFocusNode.dispose();
    _customMainCtrl.dispose();
    _bootstrapCtrl.dispose();
    _dnsCtrl.dispose();
    _maxBridgesCtrl.dispose();
    _pingWorkersCtrl.dispose();
    _tcpConcCtrl.dispose();
    _chainConcCtrl.dispose();
    _speedWorkersCtrl.dispose();
    _pingTimeoutCtrl.dispose();
    _speedTimeoutCtrl.dispose();
    _proxyPortCtrl.dispose();
    super.dispose();
  }

  int _parseClamped(String raw, int minV, int maxV, int fallback) {
    final parsed = int.tryParse(raw.trim());
    if (parsed == null || parsed <= 0) return fallback;
    if (parsed < minV) return minV;
    if (parsed > maxV) return maxV;
    return parsed;
  }

  void _resetDefaults() {
    setState(() {
      _selectedPreset = MainConfigPreset.cloudflare;
      _customMainCtrl.clear();
      _allowLan = kDefaultAllowLan;
      _runAtStartup = kDefaultRunAtStartup;
      _closeBehavior = kDefaultCloseBehavior;
    });
    _proxyPortCtrl.text = '$kDefaultProxyPort';
    _dnsCtrl.text = '1.1.1.1';
    _bootstrapCtrl.clear();
    _maxBridgesCtrl.text = '$kDefaultMaxBridges';
    _pingWorkersCtrl.text = '$kDefaultPingWorkers';
    _tcpConcCtrl.text = '$kDefaultTcpConcurrency';
    _chainConcCtrl.text = '$kDefaultChainConcurrency';
    _speedWorkersCtrl.text = '$kDefaultSpeedWorkers';
    _pingTimeoutCtrl.text = '$kDefaultPingTimeoutMs';
    _speedTimeoutCtrl.text = '$kDefaultSpeedTimeoutMs';
    if (_isAutoSave) {
      if (widget.onResetDefaults != null) {
        _lastSubmitted = null;
        widget.onResetDefaults!();
      } else {
        _submit(immediate: true);
      }
    }
  }

  void _onTextChanged() {
    if (_isAutoSave) {
      _submit(immediate: false);
    }
  }

  void _setAllowLan(bool value) {
    setState(() => _allowLan = value);
    if (_isAutoSave) {
      _submit(immediate: true);
    }
  }

  void _setRunAtStartup(bool value) {
    setState(() => _runAtStartup = value);
    if (_isAutoSave) {
      _submit(immediate: true);
    }
  }

  void _submit({bool immediate = true}) {
    final maxBridges = _parseClamped(
      _maxBridgesCtrl.text,
      1,
      500,
      kDefaultMaxBridges,
    );
    final pingWorkers = _parseClamped(
      _pingWorkersCtrl.text,
      1,
      64,
      kDefaultPingWorkers,
    );
    final tcpConc = _parseClamped(
      _tcpConcCtrl.text,
      16,
      512,
      kDefaultTcpConcurrency,
    );
    final chainConc = _parseClamped(
      _chainConcCtrl.text,
      1,
      96,
      kDefaultChainConcurrency,
    );
    final speedWorkers = _parseClamped(
      _speedWorkersCtrl.text,
      1,
      16,
      kDefaultSpeedWorkers,
    );
    final pingTimeoutMs = _parseClamped(
      _pingTimeoutCtrl.text,
      1000,
      10000,
      kDefaultPingTimeoutMs,
    );
    final speedTimeoutMs = _parseClamped(
      _speedTimeoutCtrl.text,
      1500,
      30000,
      kDefaultSpeedTimeoutMs,
    );
    final proxyPort = _parseClamped(
      _proxyPortCtrl.text,
      1,
      65535,
      kDefaultProxyPort,
    );
    final resolvedMainUri = switch (_selectedPreset) {
      MainConfigPreset.cloudflare => kCloudflareMainConfigUri,
      MainConfigPreset.fastly => kFastlyMainConfigUri,
      MainConfigPreset.custom =>
        _customMainCtrl.text.trim().isEmpty
            ? kDefaultMainConfigUri
            : _customMainCtrl.text.trim(),
    };
    final result = SourceSettingsResult(
      mainConfigUri: resolvedMainUri,
      bootstrapProxy: _bootstrapCtrl.text.trim(),
      dnsServer: _dnsCtrl.text.trim().isEmpty
          ? '1.1.1.1'
          : _dnsCtrl.text.trim(),
      maxWorkingChains: maxBridges,
      pingWorkers: pingWorkers,
      tcpConcurrency: tcpConc,
      chainConcurrency: chainConc,
      speedWorkers: speedWorkers,
      pingTimeoutMs: pingTimeoutMs,
      speedTimeoutMs: speedTimeoutMs,
      proxyPort: proxyPort,
      allowLan: _allowLan,
      runAtStartup: _runAtStartup,
      closeBehavior: _closeBehavior,
    );
    _lastSubmitted = result;
    widget.onSubmit(result, immediate: immediate);
  }

  late bool _advancedOpen = widget.showDialogHeader;

  Widget _buildAccountCard(BuildContext context, String rawName) {
    final accountName = rawName.trim();
    if (widget.onChangeCode == null && accountName.isEmpty) {
      return const SizedBox.shrink();
    }
    final p = ChoriTheme.paletteOf(context);
    return Padding(
      padding: const EdgeInsets.only(bottom: 20),
      child: _Group(
        title: 'Account',
        children: [
          _PlainRow(
            key: const ValueKey('account_logout_row'),
            label: accountName.isNotEmpty ? accountName : 'Account',
            trailing: Padding(
              padding: const EdgeInsets.only(right: 8),
              child: Icon(
                Icons.logout_rounded,
                size: 18,
                color: p.subtleInk,
              ),
            ),
            onTap: widget.onChangeCode,
          ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final textTheme = Theme.of(context).textTheme;

    final bool isMobile = Platform.isAndroid || Platform.isIOS;
    final bool showCloseBehavior = !isMobile;
    final bool showTunnelMode = widget.showTunnelMode ?? isMobile;
    ValueChanged<String>? onText() =>
        _isAutoSave ? (_) => _onTextChanged() : null;

    final fieldsList = Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (_isAutoSave) ...[
          Text(
            'Settings',
            style: textTheme.headlineSmall?.copyWith(
              fontSize: 24,
              fontWeight: FontWeight.w500,
              color: p.ink,
            ),
          ),
          const SizedBox(height: 20),
        ],
        if (widget.showDialogHeader) ...[
          _Group(
            title: 'Exit server',
            children: [
              for (final preset in MainConfigPreset.values)
                _RadioRow(
                  label: preset.label,
                  active: _selectedPreset == preset,
                  onTap: () {
                    if (_selectedPreset == preset) return;
                    setState(() => _selectedPreset = preset);
                  },
                ),
              if (_selectedPreset == MainConfigPreset.custom)
                Padding(
                  padding: const EdgeInsets.fromLTRB(12, 4, 12, 12),
                  child: TextField(
                    controller: _customMainCtrl,
                    maxLines: 3,
                    minLines: 2,
                    onChanged: onText(),
                    style: choriMono(textTheme.bodySmall),
                    decoration: const InputDecoration(
                      hintText: 'vless://, vmess:// or trojan:// link',
                    ),
                  ),
                ),
            ],
          ),
          const SizedBox(height: 20),
        ],
        if (widget.accountName != null)
          _buildAccountCard(context, widget.accountName!)
        else
          ValueListenableBuilder<String>(
            valueListenable: ActiveConfigs.nameNotifier,
            builder: (context, name, _) => _buildAccountCard(context, name),
          ),
        _Group(
          title: 'Connection',
          children: [
            if (showTunnelMode)
              _PlainRow(
                label: 'Mode',
                trailing: PopupMenuButton<TunnelMode>(
                  key: const ValueKey('settings_tunnel_mode_dropdown'),
                  enabled: widget.modeEnabled && widget.onModeChanged != null,
                  tooltip: '',
                  initialValue: widget.currentMode,
                  position: PopupMenuPosition.under,
                  constraints: const BoxConstraints(
                    minWidth: 200,
                    maxWidth: 260,
                  ),
                  color: Colors.transparent,
                  surfaceTintColor: Colors.transparent,
                  shadowColor: Colors.transparent,
                  elevation: 0,
                  menuPadding: EdgeInsets.zero,
                  shape: kGlassMenuShape,
                  onSelected: (mode) => widget.onModeChanged?.call(mode),
                  itemBuilder: (context) => [
                    GlassMenu<TunnelMode>(
                      items: [
                        for (final m in TunnelMode.values)
                          GlassMenuOption<TunnelMode>(
                            value: m,
                            label: m.label,
                            icon: _tunnelModeIcon(m),
                            selected: m == widget.currentMode,
                          ),
                      ],
                    ),
                  ],
                  child: MouseRegion(
                    cursor: (widget.modeEnabled && widget.onModeChanged != null)
                        ? SystemMouseCursors.click
                        : SystemMouseCursors.basic,
                    child: Padding(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 8,
                        vertical: 8,
                      ),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(
                            widget.currentMode.label,
                            style: textTheme.bodyMedium?.copyWith(
                              color: widget.modeEnabled
                                  ? p.mutedInk
                                  : p.subtleInk,
                            ),
                          ),
                          const SizedBox(width: 4),
                          Icon(
                            Icons.keyboard_arrow_down_rounded,
                            size: 18,
                            color: p.subtleInk,
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
              ),
            _InputRow(
              key: _proxyPortRowKey,
              label: 'Proxy port',
              controller: _proxyPortCtrl,
              focusNode: _proxyPortFocusNode,
              hint: '$kDefaultProxyPort',
              digitsOnly: true,
              onChanged: onText(),
            ),
            _InputRow(
              label: 'DNS',
              controller: _dnsCtrl,
              hint: '1.1.1.1',
              onChanged: onText(),
            ),
            _SwitchRow(
              switchKey: const ValueKey('allow_lan_switch'),
              label: 'Allow LAN devices',
              value: _allowLan,
              onChanged: _setAllowLan,
            ),
          ],
        ),
        if (widget.routing != null) ...[
          const SizedBox(height: 20),
          _Group(
            title: 'Routing',
            children: [
              _PlainRow(
                label: 'Rules & Geo Databases',
                onTap: widget.onOpenRouting,
                trailing: Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Text(
                        '${widget.routing!.enabledRuleCount} active',
                        style: textTheme.bodySmall?.copyWith(
                          color: p.subtleInk,
                        ),
                      ),
                      const SizedBox(width: 4),
                      Icon(
                        Icons.chevron_right_rounded,
                        size: 18,
                        color: p.subtleInk,
                      ),
                    ],
                  ),
                ),
              ),
            ],
          ),
        ],
        if (showCloseBehavior) ...[
          const SizedBox(height: 20),
          _Group(
            title: 'App',
            children: [
              _SwitchRow(
                switchKey: const ValueKey('run_at_startup_switch'),
                label: 'Run at startup',
                value: _runAtStartup,
                onChanged: _setRunAtStartup,
              ),
              _PlainRow(
                label: 'Close button',
                trailing: PopupMenuButton<CloseButtonBehavior>(
                  key: const ValueKey('close_behavior_dropdown'),
                  tooltip: '',
                  initialValue: _closeBehavior,
                  position: PopupMenuPosition.under,
                  constraints: const BoxConstraints(
                    minWidth: 200,
                    maxWidth: 260,
                  ),
                  color: Colors.transparent,
                  surfaceTintColor: Colors.transparent,
                  shadowColor: Colors.transparent,
                  elevation: 0,
                  menuPadding: EdgeInsets.zero,
                  shape: kGlassMenuShape,
                  onSelected: (behavior) {
                    setState(() => _closeBehavior = behavior);
                    if (_isAutoSave) {
                      _submit(immediate: true);
                    }
                  },
                  itemBuilder: (context) => [
                    GlassMenu<CloseButtonBehavior>(
                      items: [
                        for (final b in CloseButtonBehavior.values)
                          GlassMenuOption<CloseButtonBehavior>(
                            value: b,
                            label: _closeLabel(b),
                            icon: b == CloseButtonBehavior.exitApp
                                ? Icons.power_settings_new_rounded
                                : Icons.south_rounded,
                            selected: b == _closeBehavior,
                          ),
                      ],
                    ),
                  ],
                  child: MouseRegion(
                    cursor: SystemMouseCursors.click,
                    child: Padding(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 8,
                        vertical: 8,
                      ),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(
                            _closeLabel(_closeBehavior),
                            style: textTheme.bodyMedium?.copyWith(
                              color: p.mutedInk,
                            ),
                          ),
                          const SizedBox(width: 4),
                          Icon(
                            Icons.keyboard_arrow_down_rounded,
                            size: 18,
                            color: p.subtleInk,
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
              ),
            ],
          ),
        ],
        const SizedBox(height: 20),
        Glass(
          radius: 20,
          shadow: false,
          child: GlassInputTheme(
            child: Material(
              type: MaterialType.transparency,
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  InkWell(
                    key: const ValueKey('advanced_settings_toggle'),
                    mouseCursor: SystemMouseCursors.click,
                    onTap: () => setState(() => _advancedOpen = !_advancedOpen),
                    child: SizedBox(
                      height: 52,
                      child: Padding(
                        padding: const EdgeInsets.symmetric(horizontal: 16),
                        child: Row(
                          children: [
                            Expanded(
                              child: Text(
                                'Advanced',
                                style: textTheme.bodyMedium?.copyWith(
                                  color: p.ink,
                                ),
                              ),
                            ),
                            Icon(
                              _advancedOpen
                                  ? Icons.keyboard_arrow_up_rounded
                                  : Icons.keyboard_arrow_down_rounded,
                              size: 18,
                              color: p.subtleInk,
                            ),
                          ],
                        ),
                      ),
                    ),
                  ),
                  if (_advancedOpen)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 4, 16, 16),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: [
                          _FieldPair(
                            left: _NumberField(
                              label: 'Max bridges',
                              hint: '$kDefaultMaxBridges',
                              controller: _maxBridgesCtrl,
                              onChanged: onText(),
                            ),
                            right: _NumberField(
                              label: 'Real Ping Workers (1-64)',
                              hint: '$kDefaultPingWorkers',
                              controller: _pingWorkersCtrl,
                              onChanged: onText(),
                            ),
                          ),
                          _FieldPair(
                            left: _NumberField(
                              label: 'TCP Concurrency',
                              hint: '$kDefaultTcpConcurrency',
                              controller: _tcpConcCtrl,
                              onChanged: onText(),
                            ),
                            right: _NumberField(
                              label: 'Chain Concurrency',
                              hint: '$kDefaultChainConcurrency',
                              controller: _chainConcCtrl,
                              onChanged: onText(),
                            ),
                          ),
                          _FieldPair(
                            left: _NumberField(
                              label: 'Speedtest Workers (1-16)',
                              hint: '$kDefaultSpeedWorkers',
                              controller: _speedWorkersCtrl,
                              onChanged: onText(),
                            ),
                            right: _NumberField(
                              label: 'Speedtest Timeout (ms)',
                              hint: '$kDefaultSpeedTimeoutMs',
                              controller: _speedTimeoutCtrl,
                              onChanged: onText(),
                            ),
                          ),
                          _FieldPair(
                            left: _NumberField(
                              label: 'Real Ping Timeout (ms)',
                              hint: '$kDefaultPingTimeoutMs',
                              controller: _pingTimeoutCtrl,
                              onChanged: onText(),
                            ),
                            right: Column(
                              crossAxisAlignment: CrossAxisAlignment.stretch,
                              children: [
                                const _FieldLabel('Bootstrap proxy'),
                                const SizedBox(height: 6),
                                TextField(
                                  controller: _bootstrapCtrl,
                                  onChanged: onText(),
                                  style: choriMono(textTheme.bodySmall),
                                  decoration: const InputDecoration(
                                    hintText: 'http://127.0.0.1:2020',
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ],
                      ),
                    ),
                ],
              ),
            ),
          ),
        ),
        if (_isAutoSave) ...[
          const SizedBox(height: 12),
          Align(
            alignment: Alignment.centerLeft,
            child: TextButton(
              key: const ValueKey('reset_default_settings_button'),
              style: TextButton.styleFrom(foregroundColor: p.mutedInk),
              onPressed: _resetDefaults,
              child: const Text('Reset to defaults'),
            ),
          ),
          const SizedBox(height: 12),
          Center(
            child: Text(
              _appVersionLabel(),
              key: const ValueKey('settings_app_version'),
              style: choriMono(textTheme.bodySmall).copyWith(color: p.subtleInk),
            ),
          ),
        ],
      ],
    );

    if (widget.showDialogHeader) {
      return Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Expanded(
                  child: Text(
                    'Settings',
                    style: textTheme.titleLarge?.copyWith(
                      fontWeight: FontWeight.w500,
                    ),
                  ),
                ),
                IconButton(
                  tooltip: 'Close',
                  onPressed: widget.onClose,
                  icon: const Icon(Icons.close),
                ),
              ],
            ),
            const SizedBox(height: 12),
            Flexible(child: SingleChildScrollView(child: fieldsList)),
            const SizedBox(height: 16),
            Wrap(
              alignment: WrapAlignment.end,
              spacing: 8,
              runSpacing: 8,
              children: [
                TextButton(
                  onPressed: _resetDefaults,
                  child: const Text('Reset Defaults'),
                ),
                ElevatedButton(
                  onPressed: _submit,
                  child: const Text('Save Settings'),
                ),
              ],
            ),
          ],
        ),
      );
    }

    return Align(
      alignment: Alignment.topCenter,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 560),
        child: SingleChildScrollView(
          controller: _scrollCtrl,
          padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
          child: fieldsList,
        ),
      ),
    );
  }
}

String _appVersionLabel() {
  if (kAppVersion.isNotEmpty) {
    return kIsDevBuild ? 'chori v$kAppVersion · dev' : 'chori v$kAppVersion';
  }
  return kIsDevBuild ? 'chori · dev build' : 'chori · local build';
}

String _closeLabel(CloseButtonBehavior b) => switch (b) {
  CloseButtonBehavior.minimizeToTray => 'Hide to tray',
  CloseButtonBehavior.exitApp => 'Quit',
};

IconData _tunnelModeIcon(TunnelMode m) => switch (m) {
  TunnelMode.localProxy => Icons.apps_rounded,
  TunnelMode.systemProxy => Icons.settings_ethernet_rounded,
  TunnelMode.tun => Icons.vpn_lock_rounded,
};

/// A titled card whose rows are split by hairlines.
class _Group extends StatelessWidget {
  const _Group({required this.title, required this.children});

  final String title;
  final List<Widget> children;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final rows = <Widget>[];
    for (int i = 0; i < children.length; i++) {
      if (i > 0) {
        rows.add(
          Divider(height: 1, thickness: 1, color: glassFillEdge(context)),
        );
      }
      rows.add(children[i]);
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.only(left: 4, bottom: 8),
          child: Text(
            title,
            style: Theme.of(context).textTheme.bodySmall
                ?.copyWith(fontSize: 13, color: p.subtleInk),
          ),
        ),
        Glass(
          radius: 20,
          shadow: false,
          child: GlassInputTheme(
            child: Material(
              type: MaterialType.transparency,
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: rows,
              ),
            ),
          ),
        ),
      ],
    );
  }
}

class _PlainRow extends StatelessWidget {
  const _PlainRow({
    super.key,
    required this.label,
    required this.trailing,
    this.onTap,
  });

  final String label;
  final Widget trailing;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    return InkWell(
      mouseCursor: onTap != null
          ? SystemMouseCursors.click
          : MouseCursor.defer,
      onTap: onTap,
      child: Container(
        constraints: const BoxConstraints(minHeight: 52),
        padding: const EdgeInsets.only(left: 16, right: 8),
        child: Row(
          children: [
            Expanded(
              child: Text(
                label,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: Theme.of(context).textTheme.bodyMedium
                    ?.copyWith(color: p.ink),
              ),
            ),
            trailing,
          ],
        ),
      ),
    );
  }
}

class _SwitchRow extends StatelessWidget {
  const _SwitchRow({
    this.switchKey,
    required this.label,
    required this.value,
    required this.onChanged,
  });

  final Key? switchKey;
  final String label;
  final bool value;
  final ValueChanged<bool> onChanged;

  @override
  Widget build(BuildContext context) {
    return _PlainRow(
      label: label,
      onTap: () => onChanged(!value),
      trailing: Switch(key: switchKey, value: value, onChanged: onChanged),
    );
  }
}

class _RadioRow extends StatelessWidget {
  const _RadioRow({
    required this.label,
    required this.active,
    required this.onTap,
  });

  final String label;
  final bool active;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    return Semantics(
      button: true,
      selected: active,
      inMutuallyExclusiveGroup: true,
      label: label,
      excludeSemantics: true,
      child: InkWell(
        mouseCursor: SystemMouseCursors.click,
        onTap: onTap,
        child: SizedBox(
          height: 52,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 16),
            child: Row(
              children: [
                Container(
                  width: 16,
                  height: 16,
                  alignment: Alignment.center,
                  decoration: BoxDecoration(
                    shape: BoxShape.circle,
                    border: Border.all(
                      color: active ? p.ink : p.subtleInk,
                      width: 1.5,
                    ),
                  ),
                  child: active
                      ? Container(
                          width: 8,
                          height: 8,
                          decoration: BoxDecoration(
                            color: p.ink,
                            shape: BoxShape.circle,
                          ),
                        )
                      : null,
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: Text(
                    label,
                    style: Theme.of(context).textTheme.bodyMedium
                        ?.copyWith(color: p.ink),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _InputRow extends StatelessWidget {
  const _InputRow({
    super.key,
    required this.label,
    required this.controller,
    required this.hint,
    this.focusNode,
    this.digitsOnly = false,
    this.onChanged,
  });

  final String label;
  final TextEditingController controller;
  final String hint;
  final FocusNode? focusNode;
  final bool digitsOnly;
  final ValueChanged<String>? onChanged;

  @override
  Widget build(BuildContext context) {
    final textTheme = Theme.of(context).textTheme;
    return _PlainRow(
      label: label,
      trailing: Padding(
        padding: const EdgeInsets.only(right: 4),
        child: SizedBox(
          width: 120,
          child: TextField(
            controller: controller,
            focusNode: focusNode,
            onChanged: onChanged,
            textAlign: TextAlign.right,
            keyboardType: digitsOnly ? TextInputType.number : null,
            inputFormatters: digitsOnly
                ? [FilteringTextInputFormatter.digitsOnly]
                : null,
            style: choriMono(textTheme.bodyMedium),
            decoration: InputDecoration(
              hintText: hint,
              semanticCounterText: label,
              contentPadding: const EdgeInsets.symmetric(
                horizontal: 10,
                vertical: 8,
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _FieldPair extends StatelessWidget {
  const _FieldPair({required this.left, required this.right});

  final Widget left;
  final Widget right;

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.only(top: 12),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.end,
        children: [
          Expanded(child: left),
          const SizedBox(width: 12),
          Expanded(child: right),
        ],
      ),
    );
  }
}

class _NumberField extends StatelessWidget {
  const _NumberField({
    required this.label,
    required this.hint,
    required this.controller,
    this.onChanged,
  });

  final String label;
  final String hint;
  final TextEditingController controller;
  final ValueChanged<String>? onChanged;

  @override
  Widget build(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _FieldLabel(label),
        const SizedBox(height: 6),
        TextField(
          controller: controller,
          onChanged: onChanged,
          keyboardType: TextInputType.number,
          inputFormatters: [FilteringTextInputFormatter.digitsOnly],
          style: choriMono(Theme.of(context).textTheme.bodyMedium),
          decoration: InputDecoration(hintText: hint),
        ),
      ],
    );
  }
}

class _FieldLabel extends StatelessWidget {
  const _FieldLabel(this.text);
  final String text;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    return Text(
      text,
      maxLines: 2,
      overflow: TextOverflow.ellipsis,
      style: Theme.of(context).textTheme.bodySmall?.copyWith(color: p.mutedInk),
    );
  }
}
