import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

import '../models/models.dart';
import '../theme/app_theme.dart';
import 'glass.dart';

enum ChainSortMode { fastest, orderFound }

enum ScanMethodSection { cdn, fragment, bridges, saved }

class ChainListPanel extends StatefulWidget {
  const ChainListPanel({
    super.key,
    required this.chains,
    this.savedChains = const [],
    this.cdnItems = const [],
    this.savedCdnItems = const [],
    this.fragmentItems = const [],
    this.savedFragmentItems = const [],
    required this.progress,
    this.progressListenable,
    this.cdnProgress = const ScanProgress(),
    this.cdnProgressListenable,
    this.fragmentProgress = const ScanProgress(),
    this.fragmentProgressListenable,
    this.savedProgress = const ScanProgress(),
    this.savedProgressListenable,
    this.directSpeed = const DirectSpeedStatus(),
    required this.selectedChain,
    this.selectedCdn,
    this.selectedFragment,
    required this.activeChainId,
    this.activeIsCdn = false,
    this.activeIsFragment = false,
    this.selectedRouteMode,
    this.isFullScanning = false,
    this.isRetestingAll = false,
    this.isVisible = true,
    this.searchQuery = '',
    required this.sortMode,
    this.onSearchChanged,
    required this.onSortChanged,
    required this.onSelectChain,
    this.onSelectCdn,
    this.onSelectFragment,
    this.onToggleSaveChain,
    this.onToggleSaveCdn,
    this.onToggleSaveFragment,
    required this.onStartScan,
    this.onStartCdnScan,
    this.onStartFragmentScan,
    this.onStartFullScan,
    this.onRetestCdn,
    this.onRetestFragment,
    this.onRetestBridges,
    this.onRetestSaved,
    this.onRetestAll,
    this.onClearCdn,
    this.onClearFragment,
    this.onClearBridges,
    this.onClearSaved,
    this.onClearAll,
    this.onTestDirectSpeed,
    required this.onOpenImport,
    this.onStopScan,
    this.onStopCdnScan,
    this.onStopFragmentScan,
    this.onStopSavedRetest,
    this.onStopDirectSpeed,
  });

  final List<ProxyChainItem> chains;
  final List<ProxyChainItem> savedChains;
  final List<ProxyChainItem> cdnItems;
  final List<ProxyChainItem> savedCdnItems;
  final List<ProxyChainItem> fragmentItems;
  final List<ProxyChainItem> savedFragmentItems;
  final ScanProgress progress;
  final ValueListenable<ScanProgress>? progressListenable;
  final ScanProgress cdnProgress;
  final ValueListenable<ScanProgress>? cdnProgressListenable;
  final ScanProgress fragmentProgress;
  final ValueListenable<ScanProgress>? fragmentProgressListenable;
  final ScanProgress savedProgress;
  final ValueListenable<ScanProgress>? savedProgressListenable;
  final DirectSpeedStatus directSpeed;
  final ProxyChainItem? selectedChain;
  final ProxyChainItem? selectedCdn;
  final ProxyChainItem? selectedFragment;
  final String activeChainId;
  final bool activeIsCdn;

  /// When set, only the selection that Connect would use is highlighted
  /// (none on Auto). When null, each kind's selection is highlighted.
  final RouteMode? selectedRouteMode;
  final bool activeIsFragment;
  final bool isFullScanning;
  final bool isRetestingAll;
  final bool isVisible;
  final String searchQuery;
  final ChainSortMode sortMode;
  final ValueChanged<String>? onSearchChanged;
  final ValueChanged<ChainSortMode> onSortChanged;
  final ValueChanged<ProxyChainItem> onSelectChain;
  final ValueChanged<ProxyChainItem>? onSelectCdn;
  final ValueChanged<ProxyChainItem>? onSelectFragment;
  final ValueChanged<ProxyChainItem>? onToggleSaveChain;
  final ValueChanged<ProxyChainItem>? onToggleSaveCdn;
  final ValueChanged<ProxyChainItem>? onToggleSaveFragment;
  final VoidCallback onStartScan;
  final VoidCallback? onStartCdnScan;
  final VoidCallback? onStartFragmentScan;
  final VoidCallback? onStartFullScan;
  final VoidCallback? onRetestCdn;
  final VoidCallback? onRetestFragment;
  final VoidCallback? onRetestBridges;
  final VoidCallback? onRetestSaved;
  final VoidCallback? onRetestAll;
  final VoidCallback? onClearCdn;
  final VoidCallback? onClearFragment;
  final VoidCallback? onClearBridges;
  final VoidCallback? onClearSaved;
  final VoidCallback? onClearAll;
  final VoidCallback? onTestDirectSpeed;
  final VoidCallback onOpenImport;
  final VoidCallback? onStopScan;
  final VoidCallback? onStopCdnScan;
  final VoidCallback? onStopFragmentScan;
  final VoidCallback? onStopSavedRetest;
  final VoidCallback? onStopDirectSpeed;

  @override
  State<ChainListPanel> createState() => _ChainListPanelState();
}

class _ChainListPanelState extends State<ChainListPanel> {
  _RouteFilter _filter = _RouteFilter.all;

  /// Measured height of the glass header; rows start below it.
  double _headerHeight = 132;
  Timer? _relativeTimeTimer;
  final ValueNotifier<int> _relativeTimeTick = ValueNotifier<int>(0);

  bool _hasMemoized = false;
  String _memoQuery = '';
  ChainSortMode? _memoSortMode;
  List<ProxyChainItem> _memoCdns = const [];
  List<ProxyChainItem> _memoSavedCdns = const [];
  List<ProxyChainItem> _memoFrags = const [];
  List<ProxyChainItem> _memoSavedFrags = const [];
  List<ProxyChainItem> _memoBridges = const [];
  List<ProxyChainItem> _memoSavedBridges = const [];

  List<ProxyChainItem> _cdnList = const [];
  List<ProxyChainItem> _fragList = const [];
  List<ProxyChainItem> _bridgeFastest = const [];
  List<ProxyChainItem> _bridgeSorted = const [];
  List<ProxyChainItem> _savedList = const [];
  Set<String> _savedCdnIds = const {};
  Set<String> _savedFragIds = const {};
  Set<String> _savedBridgeIds = const {};

  @override
  void initState() {
    super.initState();
    _relativeTimeTimer = Timer.periodic(const Duration(seconds: 30), (_) {
      if (mounted && widget.isVisible && widget.directSpeed.testedAt > 0) {
        _relativeTimeTick.value++;
      }
    });
  }

  @override
  void didUpdateWidget(covariant ChainListPanel oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!oldWidget.isVisible &&
        widget.isVisible &&
        widget.directSpeed.testedAt > 0) {
      _relativeTimeTick.value++;
    }
  }

  @override
  void dispose() {
    _relativeTimeTimer?.cancel();
    _relativeTimeTick.dispose();
    super.dispose();
  }

  bool _matchesQuery(ProxyChainItem c, String q) {
    if (q.isEmpty) return true;
    return c.label.toLowerCase().contains(q) ||
        c.hop.address.toLowerCase().contains(q) ||
        c.hop.protocol.toLowerCase().contains(q) ||
        c.hop.transportLabel.toLowerCase().contains(q);
  }

  List<ProxyChainItem> _dedupeAndSort(
    List<ProxyChainItem> raw,
    String q, {
    required bool useSortMode,
  }) {
    final Set<String> seen = {};
    final List<ProxyChainItem> out = [];
    for (final c in raw) {
      if (seen.add(c.hop.id) && _matchesQuery(c, q)) {
        out.add(c);
      }
    }
    if (!useSortMode || widget.sortMode == ChainSortMode.fastest) {
      out.sort(compareBridgesFastest);
    } else {
      out.sort((a, b) => a.index.compareTo(b.index));
    }
    return out;
  }

  List<ProxyChainItem> _prepareSaved(String q) {
    final Map<String, ProxyChainItem> latestById = {};
    for (final c in widget.cdnItems) {
      latestById[c.hop.id] = c;
    }
    for (final f in widget.fragmentItems) {
      latestById[f.hop.id] = f;
    }
    for (final b in widget.chains) {
      latestById[b.hop.id] = b;
    }

    final Set<String> seen = {};
    final List<ProxyChainItem> out = [];
    for (final s in [
      ...widget.savedCdnItems,
      ...widget.savedFragmentItems,
      ...widget.savedChains,
    ]) {
      if (seen.add(s.hop.id)) {
        final item = latestById[s.hop.id] ?? s;
        if (_matchesQuery(item, q)) {
          out.add(item);
        }
      }
    }
    out.sort(compareBridgesFastest);
    return out;
  }

  bool _isSavedItem(
    ProxyChainItem item,
    Set<String> savedCdnIds,
    Set<String> savedFragIds,
    Set<String> savedBridgeIds,
  ) {
    if (item.isCdn) return savedCdnIds.contains(item.hop.id);
    if (item.isFragment) return savedFragIds.contains(item.hop.id);
    return savedBridgeIds.contains(item.hop.id);
  }

  bool _isSelectedItem(ProxyChainItem item) {
    final mode = widget.selectedRouteMode;
    if (mode != null) {
      final RouteMode kind = item.isCdn
          ? RouteMode.cdn
          : (item.isFragment ? RouteMode.fragment : RouteMode.bridge);
      if (mode != kind) return false;
    }
    if (item.isCdn) return widget.selectedCdn?.hop.id == item.hop.id;
    if (item.isFragment) {
      return widget.selectedFragment?.hop.id == item.hop.id;
    }
    return widget.selectedChain?.hop.id == item.hop.id;
  }

  bool _isActiveItem(ProxyChainItem item) {
    if (widget.activeChainId.isEmpty || widget.activeChainId != item.hop.id) {
      return false;
    }
    if (item.isCdn) return widget.activeIsCdn;
    if (item.isFragment) return widget.activeIsFragment;
    return !widget.activeIsCdn && !widget.activeIsFragment;
  }

  void _selectAnyItem(ProxyChainItem item) {
    if (item.isCdn) {
      widget.onSelectCdn?.call(item);
    } else if (item.isFragment) {
      widget.onSelectFragment?.call(item);
    } else {
      widget.onSelectChain(item);
    }
  }

  void _toggleSaveAnyItem(ProxyChainItem item) {
    if (item.isCdn) {
      widget.onToggleSaveCdn?.call(item);
    } else if (item.isFragment) {
      widget.onToggleSaveFragment?.call(item);
    } else {
      widget.onToggleSaveChain?.call(item);
    }
  }

  void _refreshMemoizedLists(String q) {
    if (_hasMemoized && !widget.isVisible) {
      return;
    }
    final bool firstBuild = !_hasMemoized;
    final bool queryChanged = firstBuild || q != _memoQuery;
    final bool sortChanged = firstBuild || widget.sortMode != _memoSortMode;
    final bool cdnsChanged =
        firstBuild || !listEquals(_memoCdns, widget.cdnItems);
    final bool savedCdnsChanged =
        firstBuild || !listEquals(_memoSavedCdns, widget.savedCdnItems);
    final bool fragsChanged =
        firstBuild || !listEquals(_memoFrags, widget.fragmentItems);
    final bool savedFragsChanged =
        firstBuild || !listEquals(_memoSavedFrags, widget.savedFragmentItems);
    final bool bridgesChanged =
        firstBuild || !listEquals(_memoBridges, widget.chains);
    final bool savedBridgesChanged =
        firstBuild || !listEquals(_memoSavedBridges, widget.savedChains);

    if (!queryChanged &&
        !sortChanged &&
        !cdnsChanged &&
        !savedCdnsChanged &&
        !fragsChanged &&
        !savedFragsChanged &&
        !bridgesChanged &&
        !savedBridgesChanged) {
      return;
    }

    if (queryChanged || cdnsChanged) {
      _cdnList = _dedupeAndSort(widget.cdnItems, q, useSortMode: false);
    }
    if (queryChanged || fragsChanged) {
      _fragList = _dedupeAndSort(widget.fragmentItems, q, useSortMode: false);
    }
    if (queryChanged || bridgesChanged) {
      _bridgeFastest = _dedupeAndSort(widget.chains, q, useSortMode: false);
    }
    if (queryChanged || bridgesChanged || sortChanged) {
      _bridgeSorted = _dedupeAndSort(widget.chains, q, useSortMode: true);
    }
    if (queryChanged ||
        cdnsChanged ||
        fragsChanged ||
        bridgesChanged ||
        savedCdnsChanged ||
        savedFragsChanged ||
        savedBridgesChanged) {
      _savedList = _prepareSaved(q);
    }
    if (savedCdnsChanged) {
      _savedCdnIds = widget.savedCdnItems.map((e) => e.hop.id).toSet();
    }
    if (savedFragsChanged) {
      _savedFragIds = widget.savedFragmentItems.map((e) => e.hop.id).toSet();
    }
    if (savedBridgesChanged) {
      _savedBridgeIds = widget.savedChains.map((e) => e.hop.id).toSet();
    }

    _hasMemoized = true;
    _memoQuery = q;
    _memoSortMode = widget.sortMode;
    if (cdnsChanged) _memoCdns = List<ProxyChainItem>.of(widget.cdnItems);
    if (savedCdnsChanged) {
      _memoSavedCdns = List<ProxyChainItem>.of(widget.savedCdnItems);
    }
    if (fragsChanged)
      _memoFrags = List<ProxyChainItem>.of(widget.fragmentItems);
    if (savedFragsChanged) {
      _memoSavedFrags = List<ProxyChainItem>.of(widget.savedFragmentItems);
    }
    if (bridgesChanged) _memoBridges = List<ProxyChainItem>.of(widget.chains);
    if (savedBridgesChanged) {
      _memoSavedBridges = List<ProxyChainItem>.of(widget.savedChains);
    }
  }

  @override
  Widget build(BuildContext context) {
    final q = widget.searchQuery.trim().toLowerCase();
    _refreshMemoizedLists(q);
    final p = ChoriTheme.paletteOf(context);
    final textTheme = Theme.of(context).textTheme;

    final bridges = widget.sortMode == ChainSortMode.fastest
        ? _bridgeFastest
        : _bridgeSorted;
    final List<ProxyChainItem> scanned = switch (_filter) {
      _RouteFilter.all => [
        ..._cdnList,
        ..._fragList,
        ..._bridgeFastest,
      ]..sort(compareBridgesFastest),
      _RouteFilter.fragment => _fragList,
      _RouteFilter.cdn => _cdnList,
      _RouteFilter.bridge => bridges,
    };
    bool inFilter(ProxyChainItem c) => switch (_filter) {
      _RouteFilter.all => true,
      _RouteFilter.fragment => c.isFragment,
      _RouteFilter.cdn => c.isCdn,
      _RouteFilter.bridge => !c.isCdn && !c.isFragment,
    };
    bool isSaved(ProxyChainItem c) =>
        _isSavedItem(c, _savedCdnIds, _savedFragIds, _savedBridgeIds);

    final pinned = _savedList.where(inFilter).toList();
    final rest = scanned.where((c) => !isSaved(c)).toList();
    final int workingCount =
        _cdnList.length + _fragList.length + _bridgeFastest.length;
    final bool anyRunning = _anyRunning;

    final List<Widget> entries = [];
    void addSection(_SectionLabel label, List<ProxyChainItem> items) {
      if (items.isEmpty) return;
      entries.add(label);
      for (final item in items) {
        entries.add(
          _RouteRow(
            key: ValueKey('route_row_${item.hop.id}'),
            item: item,
            active: _isActiveItem(item),
            selected: _isSelectedItem(item),
            saved: isSaved(item),
            onTap: () => _selectAnyItem(item),
            onTogglePin: () => _toggleSaveAnyItem(item),
          ),
        );
      }
    }

    addSection(const _SectionLabel('Pinned'), pinned);
    final bool byOrderFound =
        _filter == _RouteFilter.bridge &&
        widget.sortMode == ChainSortMode.orderFound;
    addSection(
      _SectionLabel(
        byOrderFound ? 'In order found' : 'Fastest',
        toggleKey: const ValueKey('bridge_sort_toggle'),
        onTap: _filter == _RouteFilter.bridge
            ? () => widget.onSortChanged(
                byOrderFound ? ChainSortMode.fastest : ChainSortMode.orderFound,
              )
            : null,
      ),
      rest,
    );

    final String directText = widget.directSpeed.speedBytesPerSec > 0
        ? ' · direct ${formatBandwidth(widget.directSpeed.speedBytesPerSec)}'
        : '';

    final ButtonStyle buttonStyle = OutlinedButton.styleFrom(
      minimumSize: const Size(0, 36),
      padding: const EdgeInsets.symmetric(horizontal: 14),
      backgroundColor: glassFillColor(context),
      side: BorderSide(color: glassFillEdge(context)),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
    );

    // Header floats as glass; the rows start below it and scroll under it.
    final double headerSpace = 8 + _headerHeight + 8;

    return Stack(
      children: [
        Positioned.fill(
          child: entries.isEmpty
              ? Padding(
                  padding: EdgeInsets.only(top: headerSpace),
                  child: _EmptyRoutes(
                    filter: _filter,
                    running: anyRunning,
                    onScan: switch (_filter) {
                      _RouteFilter.all =>
                        widget.onStartFullScan ?? widget.onStartScan,
                      _RouteFilter.fragment => widget.onStartFragmentScan,
                      _RouteFilter.cdn => widget.onStartCdnScan,
                      _RouteFilter.bridge => widget.onStartScan,
                    },
                  ),
                )
              : ListView.builder(
                  // The last row still clears the floating tab bar.
                  padding: EdgeInsets.fromLTRB(
                    16,
                    headerSpace,
                    16,
                    24 + MediaQuery.paddingOf(context).bottom,
                  ),
                  itemCount: entries.length,
                  itemBuilder: (context, i) => entries[i],
                ),
        ),
        Positioned(
          left: 12,
          right: 12,
          top: 8,
          child: Glass(
            key: const ValueKey('routes_header'),
            radius: 22,
            child: MeasureSize(
              onChange: (size) {
                {
                  if (size.height != _headerHeight) {
                    {
                      setState(() => _headerHeight = size.height);
                    }
                  }
                }
              },
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 14, 6, 10),
                    child: Row(
                      children: [
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              Text(
                                'Routes',
                                style: textTheme.headlineSmall?.copyWith(
                                  fontSize: 24,
                                  fontWeight: FontWeight.w500,
                                  color: p.ink,
                                ),
                              ),
                              const SizedBox(height: 2),
                              Text(
                                workingCount == 1
                                    ? '1 working$directText'
                                    : '$workingCount working$directText',
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: choriMono(
                                  textTheme.bodySmall,
                                ).copyWith(color: glassSecondaryInk(context)),
                              ),
                            ],
                          ),
                        ),
                        if (anyRunning)
                          OutlinedButton(
                            key: const ValueKey('full_scan_stop_button'),
                            style: buttonStyle,
                            onPressed: _stopAll,
                            child: const Text('Stop'),
                          )
                        else
                          OutlinedButton.icon(
                            key: const ValueKey('full_scan_button'),
                            style: buttonStyle,
                            onPressed:
                                widget.onStartFullScan ?? widget.onStartScan,
                            icon: const Icon(Icons.refresh_rounded, size: 16),
                            label: const Text('Rescan'),
                          ),
                        const SizedBox(width: 4),
                        _MoreMenu(
                          running: anyRunning,
                          hasItems: scanned.isNotEmpty || pinned.isNotEmpty,
                          hasPinned: _savedList.isNotEmpty,
                          scope: switch (_filter) {
                            _RouteFilter.all => 'all',
                            _RouteFilter.fragment => 'Fragment',
                            _RouteFilter.cdn => 'CDN',
                            _RouteFilter.bridge => 'bridges',
                          },
                          onScanCdn: widget.onStartCdnScan,
                          onScanFragment: widget.onStartFragmentScan,
                          onScanBridges: widget.onStartScan,
                          onRetest: switch (_filter) {
                            _RouteFilter.all => widget.onRetestAll,
                            _RouteFilter.fragment => widget.onRetestFragment,
                            _RouteFilter.cdn => widget.onRetestCdn,
                            _RouteFilter.bridge => widget.onRetestBridges,
                          },
                          onRetestPinned: widget.onRetestSaved,
                          onTestDirectSpeed: widget.onTestDirectSpeed,
                          onClear: switch (_filter) {
                            _RouteFilter.all => widget.onClearAll,
                            _RouteFilter.fragment => widget.onClearFragment,
                            _RouteFilter.cdn => widget.onClearCdn,
                            _RouteFilter.bridge => widget.onClearBridges,
                          },
                        ),
                      ],
                    ),
                  ),
                  Padding(
                    padding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
                    child: _FilterTabs(
                      value: _filter,
                      counts: {
                        _RouteFilter.all: workingCount,
                        _RouteFilter.fragment: _fragList.length,
                        _RouteFilter.cdn: _cdnList.length,
                        _RouteFilter.bridge: _bridgeFastest.length,
                      },
                      onChanged: (f) => setState(() => _filter = f),
                    ),
                  ),
                  if (anyRunning)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
                      child: _ScanStatusLine(widget: widget),
                    ),
                ],
              ),
            ),
          ),
        ),
      ],
    );
  }

  bool get _anyRunning =>
      widget.progress.running ||
      widget.cdnProgress.running ||
      widget.fragmentProgress.running ||
      widget.savedProgress.running ||
      widget.directSpeed.running ||
      widget.isFullScanning ||
      widget.isRetestingAll;

  void _stopAll() {
    widget.onStopDirectSpeed?.call();
    widget.onStopCdnScan?.call();
    widget.onStopFragmentScan?.call();
    widget.onStopSavedRetest?.call();
    widget.onStopScan?.call();
  }
}

enum _RouteFilter { all, fragment, cdn, bridge }

String _groupDigits(int n) {
  final s = n.abs().toString();
  final b = StringBuffer();
  for (int i = 0; i < s.length; i++) {
    if (i > 0 && (s.length - i) % 3 == 0) b.write(',');
    b.write(s[i]);
  }
  return n < 0 ? '-$b' : b.toString();
}

class _FilterTabs extends StatelessWidget {
  const _FilterTabs({
    required this.value,
    required this.counts,
    required this.onChanged,
  });

  final _RouteFilter value;
  final Map<_RouteFilter, int> counts;
  final ValueChanged<_RouteFilter> onChanged;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final textTheme = Theme.of(context).textTheme;
    String label(_RouteFilter f) => switch (f) {
      _RouteFilter.all => 'All',
      _RouteFilter.fragment => 'Fragment',
      _RouteFilter.cdn => 'CDN',
      _RouteFilter.bridge => 'Bridge',
    };
    final ink2 = glassSecondaryInk(context);
    return Container(
      height: 36,
      padding: const EdgeInsets.all(3),
      decoration: glassFillDecoration(context, radius: 12),
      child: Row(
        children: [
          for (final f in _RouteFilter.values)
            Expanded(
              child: Semantics(
                selected: f == value,
                button: true,
                child: Material(
                  color: f == value
                      ? glassSelectedColor(context)
                      : Colors.transparent,
                  borderRadius: BorderRadius.circular(9),
                  child: InkWell(
                    key: ValueKey('route_filter_${f.name}'),
                    borderRadius: BorderRadius.circular(9),
                    mouseCursor: SystemMouseCursors.click,
                    onTap: () => onChanged(f),
                    child: Center(
                      child: Builder(
                        builder: (context) {
                          final style = textTheme.bodySmall?.copyWith(
                            fontSize: 13,
                            color: f == value ? p.ink : ink2,
                            fontWeight: f == value
                                ? FontWeight.w600
                                : FontWeight.w400,
                          );
                          final int count = counts[f] ?? 0;
                          return Row(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              Flexible(
                                child: Text(
                                  label(f),
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  softWrap: false,
                                  style: style,
                                ),
                              ),
                              if (count > 0) ...[
                                const SizedBox(width: 4),
                                Text(
                                  '$count',
                                  style: style?.copyWith(color: ink2),
                                ),
                              ],
                            ],
                          );
                        },
                      ),
                    ),
                  ),
                ),
              ),
            ),
        ],
      ),
    );
  }
}

class _ScanStatusLine extends StatelessWidget {
  const _ScanStatusLine({required this.widget});

  final ChainListPanel widget;

  @override
  Widget build(BuildContext context) {
    final w = widget;
    final String what;
    final ScanProgress fallback;
    final ValueListenable<ScanProgress>? listenable;
    if (w.directSpeed.running) {
      what = 'Testing your internet speed';
      fallback = const ScanProgress();
      listenable = null;
    } else if (w.cdnProgress.running) {
      what = 'Scanning CDN';
      fallback = w.cdnProgress;
      listenable = w.cdnProgressListenable;
    } else if (w.fragmentProgress.running) {
      what = 'Scanning Fragment';
      fallback = w.fragmentProgress;
      listenable = w.fragmentProgressListenable;
    } else if (w.savedProgress.running) {
      what = 'Re-testing pinned';
      fallback = w.savedProgress;
      listenable = w.savedProgressListenable;
    } else if (w.progress.running) {
      what = 'Scanning bridges';
      fallback = w.progress;
      listenable = w.progressListenable;
    } else {
      what = w.isRetestingAll ? 'Re-testing' : 'Scanning';
      fallback = const ScanProgress();
      listenable = null;
    }

    final bool isBridgeScan =
        !w.directSpeed.running &&
        !w.cdnProgress.running &&
        !w.fragmentProgress.running &&
        !w.savedProgress.running &&
        w.progress.running;

    String statusLabel(ScanProgress sp) {
      if (!isBridgeScan || !sp.pastTcpPrefilter) return what;
      if (sp.phase == 'real_ping' && sp.tcpAlive > 0) {
        return 'Testing bridges';
      }
      if (sp.phase == 'chain_test' && sp.pingHealthy > 0) {
        return 'Testing chains';
      }
      if (sp.phase == 'speed_test' && sp.chainHealthy > 0) {
        return 'Speedtesting bridges';
      }
      return what;
    }

    Widget line(ScanProgress sp) {
      final p = ChoriTheme.paletteOf(context);
      final int done = sp.testedCount;
      final int total = sp.testedTotal;
      final double? fraction = total > 0
          ? (done / total).clamp(0.0, 1.0)
          : null;
      final String count = total > 0
          ? ' · ${_groupDigits(done)} of ${_groupDigits(total)}'
          : '';
      return Column(
        key: const ValueKey('routes_scan_status'),
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(
            '${statusLabel(sp)}$count',
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: choriMono(Theme.of(context).textTheme.bodySmall)
                .copyWith(color: p.mutedInk),
          ),
          const SizedBox(height: 6),
          ClipRRect(
            borderRadius: BorderRadius.circular(2),
            child: LinearProgressIndicator(value: fraction, minHeight: 3),
          ),
        ],
      );
    }

    if (listenable == null) return line(fallback);
    return ValueListenableBuilder<ScanProgress>(
      valueListenable: listenable,
      builder: (context, sp, _) => line(sp),
    );
  }
}

class _SectionLabel extends StatelessWidget {
  const _SectionLabel(this.text, {this.onTap, this.toggleKey});

  final String text;

  /// When set, tapping the label switches the bridge sort order.
  final VoidCallback? onTap;
  final Key? toggleKey;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final style = Theme.of(context).textTheme.bodySmall
        ?.copyWith(fontSize: 13, color: p.subtleInk);
    if (onTap == null) {
      return Padding(
        padding: const EdgeInsets.fromLTRB(8, 16, 8, 6),
        child: Text(text, style: style),
      );
    }
    return Padding(
      padding: const EdgeInsets.only(top: 8),
      child: Align(
        alignment: Alignment.centerLeft,
        child: TextButton.icon(
          key: toggleKey,
          style: TextButton.styleFrom(
            minimumSize: const Size(0, 36),
            padding: const EdgeInsets.symmetric(horizontal: 8),
            foregroundColor: p.subtleInk,
          ),
          onPressed: onTap,
          icon: const Icon(Icons.swap_vert_rounded, size: 16),
          label: Text(text, style: style),
        ),
      ),
    );
  }
}

class _RouteRow extends StatelessWidget {
  const _RouteRow({
    super.key,
    required this.item,
    required this.active,
    required this.selected,
    required this.saved,
    required this.onTap,
    required this.onTogglePin,
  });

  final ProxyChainItem item;
  final bool active;
  final bool selected;
  final bool saved;
  final VoidCallback onTap;
  final VoidCallback onTogglePin;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final textTheme = Theme.of(context).textTheme;
    final mono = choriMono(textTheme.bodySmall).copyWith(fontSize: 13);
    final String speed = item.speedBytesPerSec > 0
        ? formatBandwidth(item.speedBytesPerSec)
        : '—';
    return Semantics(
      selected: selected,
      child: Material(
        color: selected ? p.recessed : Colors.transparent,
        borderRadius: BorderRadius.circular(10),
        child: InkWell(
          borderRadius: BorderRadius.circular(10),
          mouseCursor: SystemMouseCursors.click,
          onTap: onTap,
          child: Container(
            height: 52,
            padding: const EdgeInsets.only(left: 12, right: 2),
            decoration: BoxDecoration(
              border: selected
                  ? null
                  : Border(bottom: BorderSide(color: p.border)),
            ),
            child: Row(
              children: [
                Container(
                  width: 8,
                  height: 8,
                  decoration: BoxDecoration(
                    color: active ? p.success : Colors.transparent,
                    shape: BoxShape.circle,
                  ),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: Text.rich(
                    TextSpan(
                      text: item.label,
                      children: [
                        if (active)
                          TextSpan(
                            text: '  In use',
                            style: textTheme.bodySmall?.copyWith(
                              color: p.success,
                              fontWeight: FontWeight.w400,
                            ),
                          ),
                      ],
                    ),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: textTheme.bodyMedium?.copyWith(
                      color: p.ink,
                      fontWeight: FontWeight.w500,
                    ),
                  ),
                ),
                const SizedBox(width: 8),
                Text(speed, style: mono.copyWith(color: p.ink)),
                const SizedBox(width: 4),
                IconButton(
                  key: ValueKey('pin_${item.hop.id}'),
                  tooltip: saved ? 'Unpin' : 'Pin',
                  onPressed: onTogglePin,
                  iconSize: 18,
                  color: saved ? p.ink : p.subtleInk,
                  icon: Icon(
                    saved
                        ? Icons.bookmark_rounded
                        : Icons.bookmark_border_rounded,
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

class _EmptyRoutes extends StatelessWidget {
  const _EmptyRoutes({
    required this.filter,
    required this.running,
    required this.onScan,
  });

  final _RouteFilter filter;
  final bool running;
  final VoidCallback? onScan;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final String what = switch (filter) {
      _RouteFilter.all => 'routes',
      _RouteFilter.fragment => 'Fragment routes',
      _RouteFilter.cdn => 'CDN routes',
      _RouteFilter.bridge => 'bridges',
    };
    final String scanLabel = switch (filter) {
      _RouteFilter.all => 'Scan',
      _RouteFilter.fragment => 'Scan Fragment',
      _RouteFilter.cdn => 'Scan CDN',
      _RouteFilter.bridge => 'Scan Bridges',
    };
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(
            running ? 'Looking for $what' : 'No $what yet',
            style: Theme.of(context).textTheme.titleMedium
                ?.copyWith(color: p.ink),
          ),
          if (!running && onScan != null) ...[
            const SizedBox(height: 16),
            OutlinedButton(
              key: ValueKey('empty_scan_${filter.name}'),
              onPressed: onScan,
              child: Text(scanLabel),
            ),
          ],
        ],
      ),
    );
  }
}

class _MoreMenu extends StatelessWidget {
  const _MoreMenu({
    required this.running,
    required this.hasItems,
    required this.hasPinned,
    required this.scope,
    this.onScanCdn,
    this.onScanFragment,
    this.onScanBridges,
    this.onRetest,
    this.onRetestPinned,
    this.onTestDirectSpeed,
    this.onClear,
  });

  final bool running;
  final bool hasItems;
  final bool hasPinned;

  /// What Re-test and Clear act on, as shown in their labels.
  final String scope;
  final VoidCallback? onScanCdn;
  final VoidCallback? onScanFragment;
  final VoidCallback? onScanBridges;
  final VoidCallback? onRetest;
  final VoidCallback? onRetestPinned;
  final VoidCallback? onTestDirectSpeed;
  final VoidCallback? onClear;

  @override
  Widget build(BuildContext context) {
    GlassMenuOption<VoidCallback> item(
      IconData icon,
      String label,
      VoidCallback? cb, {
      bool enabled = true,
    }) {
      return GlassMenuOption<VoidCallback>(
        value: cb ?? _noop,
        icon: icon,
        label: label,
        enabled: enabled && cb != null,
      );
    }

    return PopupMenuButton<VoidCallback>(
      key: const ValueKey('routes_more_menu'),
      tooltip: 'More',
      icon: Icon(Icons.more_horiz_rounded, color: glassSecondaryInk(context)),
      constraints: const BoxConstraints(minWidth: 220, maxWidth: 280),
      color: Colors.transparent,
      surfaceTintColor: Colors.transparent,
      shadowColor: Colors.transparent,
      elevation: 0,
      menuPadding: EdgeInsets.zero,
      shape: kGlassMenuShape,
      onSelected: (cb) => cb(),
      itemBuilder: (context) => [
        GlassMenu<VoidCallback>(
          items: [
            item(
              Icons.cloud_outlined,
              'Scan CDN',
              onScanCdn,
              enabled: !running,
            ),
            item(
              Icons.call_split_rounded,
              'Scan Fragment',
              onScanFragment,
              enabled: !running,
            ),
            item(
              Icons.link_rounded,
              'Scan Bridges',
              onScanBridges,
              enabled: !running,
            ),
            const GlassMenuGap<VoidCallback>(),
            item(
              Icons.refresh_rounded,
              'Re-test $scope',
              onRetest,
              enabled: !running && hasItems,
            ),
            if (hasPinned && onRetestPinned != null)
              item(
                Icons.bookmark_border_rounded,
                'Re-test pinned',
                onRetestPinned,
                enabled: !running,
              ),
            item(
              Icons.speed_rounded,
              'Test internet speed',
              onTestDirectSpeed,
              enabled: !running,
            ),
            const GlassMenuGap<VoidCallback>(),
            item(
              Icons.delete_outline_rounded,
              'Clear $scope',
              onClear,
              enabled: !running && hasItems,
            ),
          ],
        ),
      ],
    );
  }

  static void _noop() {}
}
