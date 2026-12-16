import 'package:flutter/material.dart';

import '../theme/app_theme.dart';
import 'glass.dart';
import 'route_icons.dart';

/// Bottom navigation: Routes, Connect, Settings.
///
/// A floating glass bar. The selected tab sits under a brighter lens that
/// slides between tabs.
class ChoriGlassBottomNav extends StatelessWidget {
  const ChoriGlassBottomNav({
    super.key,
    required this.currentIndex,
    required this.isConnected,
    this.isConnecting = false,
    this.isBlocked = false,
    required this.isScanning,
    required this.onChanged,
  });

  final int currentIndex;
  final bool isConnected;
  final bool isConnecting;
  final bool isBlocked;
  final bool isScanning;
  final ValueChanged<int> onChanged;

  static const double _gap = 4;

  _ConnectNavStatus get _connectStatus {
    if (isConnecting) return _ConnectNavStatus.connecting;
    if (isConnected) return _ConnectNavStatus.connected;
    if (isBlocked) return _ConnectNavStatus.blocked;
    return _ConnectNavStatus.disconnected;
  }

  @override
  Widget build(BuildContext context) {
    final ink2 = glassSecondaryInk(context);
    final bool still = MediaQuery.disableAnimationsOf(context);
    final connectStatus = _connectStatus;
    final String connectStatusLabel = switch (connectStatus) {
      _ConnectNavStatus.connecting => 'connecting',
      _ConnectNavStatus.connected => 'connected',
      _ConnectNavStatus.blocked => 'blocked',
      _ConnectNavStatus.disconnected => '',
    };
    return SafeArea(
      top: false,
      minimum: const EdgeInsets.fromLTRB(16, 0, 16, 16),
      child: Center(
        heightFactor: 1,
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 520),
          child: SizedBox(
            height: 60,
            child: Glass(
              radius: 30,
              padding: const EdgeInsets.all(6),
              child: LayoutBuilder(
                builder: (context, constraints) {
                  final double tabW = (constraints.maxWidth - _gap * 2) / 3;
                  return Stack(
                    children: [
                      AnimatedPositioned(
                        duration: still
                            ? Duration.zero
                            : const Duration(milliseconds: 420),
                        curve: Curves.easeInOutCubic,
                        left: currentIndex * (tabW + _gap),
                        top: 0,
                        bottom: 0,
                        width: tabW,
                        child: const GlassLens(radius: 24),
                      ),
                      Positioned.fill(
                        // Stretch so each tab, selected or not, is clickable
                        // across its whole slot, not just its label.
                        child: Row(
                          crossAxisAlignment: CrossAxisAlignment.stretch,
                          children: [
                            _NavItem(
                              key: const ValueKey('nav_scan'),
                              label: 'Routes',
                              iconBuilder: (color) =>
                                  AutoRouteIcon(size: 18, color: color),
                              selected: currentIndex == 0,
                              idleColor: ink2,
                              isScanning: isScanning,
                              showScanningOverlay: true,
                              statusLabel: isScanning ? 'scanning' : '',
                              onTap: () => onChanged(0),
                            ),
                            const SizedBox(width: _gap),
                            _NavItem(
                              key: const ValueKey('nav_connect'),
                              label: 'Connect',
                              iconBuilder: (color) => _ConnectStatusIcon(
                                status: connectStatus,
                                defaultColor: color,
                              ),
                              selected: currentIndex == 1,
                              idleColor: ink2,
                              statusLabel: connectStatusLabel,
                              onTap: () => onChanged(1),
                            ),
                            const SizedBox(width: _gap),
                            _NavItem(
                              key: const ValueKey('nav_settings'),
                              label: 'Settings',
                              icon: Icons.tune_rounded,
                              selected: currentIndex == 2,
                              idleColor: ink2,
                              onTap: () => onChanged(2),
                            ),
                          ],
                        ),
                      ),
                    ],
                  );
                },
              ),
            ),
          ),
        ),
      ),
    );
  }
}

enum _ConnectNavStatus { disconnected, connecting, connected, blocked }

class _ConnectStatusIcon extends StatefulWidget {
  const _ConnectStatusIcon({
    required this.status,
    required this.defaultColor,
  });

  final _ConnectNavStatus status;
  final Color defaultColor;

  @override
  State<_ConnectStatusIcon> createState() => _ConnectStatusIconState();
}

class _ConnectStatusIconState extends State<_ConnectStatusIcon>
    with SingleTickerProviderStateMixin {
  late final AnimationController _pulseController = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 950),
  );
  late final Animation<double> _pulseOpacity = Tween<double>(
    begin: 0.45,
    end: 1.0,
  ).animate(CurvedAnimation(parent: _pulseController, curve: Curves.easeInOut));

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _syncPulse();
  }

  @override
  void didUpdateWidget(_ConnectStatusIcon oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.status != widget.status) {
      _syncPulse();
    }
  }

  void _syncPulse() {
    final bool still = MediaQuery.disableAnimationsOf(context);
    if (widget.status == _ConnectNavStatus.connecting && !still) {
      if (!_pulseController.isAnimating) {
        _pulseController.repeat(reverse: true);
      }
    } else {
      if (_pulseController.isAnimating) {
        _pulseController.stop();
      }
      _pulseController.value = 1.0;
    }
  }

  @override
  void dispose() {
    _pulseController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final bool still = MediaQuery.disableAnimationsOf(context);
    final (IconData iconData, Color targetColor) = switch (widget.status) {
      _ConnectNavStatus.connecting => (
        Icons.power_settings_new_rounded,
        p.warning,
      ),
      _ConnectNavStatus.connected => (
        Icons.power_settings_new_rounded,
        p.success,
      ),
      _ConnectNavStatus.blocked => (Icons.block_rounded, p.danger),
      _ConnectNavStatus.disconnected => (
        Icons.power_settings_new_rounded,
        widget.defaultColor,
      ),
    };

    final icon = TweenAnimationBuilder<Color?>(
      tween: ColorTween(end: targetColor),
      duration: still ? Duration.zero : const Duration(milliseconds: 220),
      builder: (context, color, _) =>
          Icon(iconData, size: 18, color: color ?? targetColor),
    );

    if (widget.status == _ConnectNavStatus.connecting && !still) {
      return FadeTransition(opacity: _pulseOpacity, child: icon);
    }
    return icon;
  }
}

class _NavItem extends StatelessWidget {
  const _NavItem({
    super.key,
    required this.label,
    this.icon,
    this.iconBuilder,
    required this.selected,
    required this.idleColor,
    required this.onTap,
    this.statusLabel = '',
    this.isScanning = false,
    this.showScanningOverlay = false,
  }) : assert(icon != null || iconBuilder != null);

  final String label;
  final IconData? icon;
  final Widget Function(Color color)? iconBuilder;
  final bool selected;
  final Color idleColor;
  final VoidCallback onTap;
  final String statusLabel;
  final bool isScanning;
  final bool showScanningOverlay;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final color = selected ? p.ink : idleColor;
    final bool still = MediaQuery.disableAnimationsOf(context);
    final Duration animDuration = still
        ? Duration.zero
        : const Duration(milliseconds: 260);

    final Widget iconWidget = iconBuilder != null
        ? iconBuilder!(color)
        : Icon(icon, size: 18, color: color);

    final Widget labelWidget = Flexible(
      child: Padding(
        padding: const EdgeInsets.only(bottom: 1.5),
        child: AnimatedDefaultTextStyle(
          duration: still ? Duration.zero : const Duration(milliseconds: 200),
          style: (Theme.of(context).textTheme.bodyMedium ?? const TextStyle())
              .copyWith(
                height: 1.0,
                leadingDistribution: TextLeadingDistribution.even,
                color: color,
                fontWeight: selected ? FontWeight.w600 : FontWeight.w400,
              ),
          child: Text(
            label,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            softWrap: false,
          ),
        ),
      ),
    );

    final Widget primaryRow = Row(
      key: showScanningOverlay ? const ValueKey('nav_scan_routes_row') : null,
      mainAxisSize: MainAxisSize.min,
      mainAxisAlignment: MainAxisAlignment.center,
      crossAxisAlignment: CrossAxisAlignment.center,
      children: [iconWidget, const SizedBox(width: 8), labelWidget],
    );

    final Widget content = !showScanningOverlay
        ? Center(child: primaryRow)
        : Stack(
            fit: StackFit.expand,
            clipBehavior: Clip.none,
            children: [
              Align(
                alignment: const Alignment(0, -0.22),
                child: AnimatedSwitcher(
                  duration: animDuration,
                  switchInCurve: Curves.easeOutCubic,
                  switchOutCurve: Curves.easeInCubic,
                  transitionBuilder: (child, anim) => FadeTransition(
                    opacity: anim,
                    child: ScaleTransition(
                      scale: Tween<double>(begin: 0.9, end: 1.0).animate(anim),
                      child: child,
                    ),
                  ),
                  child: isScanning
                      ? Row(
                          key: const ValueKey('nav_scan_scanning_row'),
                          mainAxisSize: MainAxisSize.min,
                          mainAxisAlignment: MainAxisAlignment.center,
                          crossAxisAlignment: CrossAxisAlignment.center,
                          children: [
                            ScanningRadarIcon(
                              size: 16,
                              color: color,
                              animate: isScanning,
                            ),
                            const SizedBox(width: 6),
                            Flexible(
                              child: Padding(
                                padding: const EdgeInsets.only(bottom: 1.5),
                                child: Text(
                                  'Scanning',
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  softWrap: false,
                                  style:
                                      (Theme.of(context).textTheme.bodyMedium ??
                                              const TextStyle())
                                          .copyWith(
                                            fontSize: 13,
                                            height: 1.0,
                                            leadingDistribution:
                                                TextLeadingDistribution.even,
                                            color: color,
                                            fontWeight: selected
                                                ? FontWeight.w600
                                                : FontWeight.w500,
                                          ),
                                ),
                              ),
                            ),
                          ],
                        )
                      : const SizedBox.shrink(),
                ),
              ),
              AnimatedAlign(
                duration: animDuration,
                curve: Curves.easeOutCubic,
                alignment: isScanning
                    ? const Alignment(0, 0.78)
                    : Alignment.center,
                child: AnimatedScale(
                  duration: animDuration,
                  curve: Curves.easeOutCubic,
                  scale: isScanning ? 0.62 : 1.0,
                  alignment: Alignment.bottomCenter,
                  child: AnimatedOpacity(
                    duration: animDuration,
                    opacity: isScanning ? 0.72 : 1.0,
                    child: primaryRow,
                  ),
                ),
              ),
            ],
          );

    return Expanded(
      child: Semantics(
        button: true,
        selected: selected,
        label: statusLabel.isNotEmpty ? '$label, $statusLabel' : label,
        excludeSemantics: true,
        child: Material(
          type: MaterialType.transparency,
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(24),
          ),
          clipBehavior: Clip.antiAlias,
          child: InkWell(
            onTap: onTap,
            mouseCursor: SystemMouseCursors.click,
            // The sliding lens is the only feedback; no hover or press fill.
            overlayColor: const WidgetStatePropertyAll(Colors.transparent),
            splashFactory: NoSplash.splashFactory,
            child: content,
          ),
        ),
      ),
    );
  }
}
