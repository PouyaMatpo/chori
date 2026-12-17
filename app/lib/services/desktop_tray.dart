import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';

import '../models/models.dart';

/// The status dot on the taskbar button and tray icon. Names match
/// `StatusBadgeFromName` in the Windows runner.
enum TrayBadge { off, finding, vpn, proxy, blocked }

/// Bridges the Windows system tray icon, context menu, and close-button
/// behavior with the Flutter UI via a MethodChannel.
class DesktopTrayService {
  DesktopTrayService._() {
    _channel.setMethodCallHandler(_handleMethodCall);
  }

  static const MethodChannel channel = MethodChannel(
    'dev.choriconnect/desktop_tray',
  );
  static const MethodChannel _channel = channel;

  static final DesktopTrayService instance = DesktopTrayService._();

  void Function(TunnelMode mode)? _onTunnelModeSelected;
  Future<void> Function()? _onQuitRequested;
  void Function(bool visible)? _onWindowVisibilityChanged;

  String? _lastTunnelMode;
  bool? _lastBusyConnecting;
  String? _lastCloseBehavior;
  bool? _lastConnected;
  bool? _lastKillSwitchLocked;
  bool? _lastIsDev;
  TrayBadge? _lastBadge;
  String? _lastHoverText;

  void setHandlers({
    void Function(TunnelMode mode)? onTunnelModeSelected,
    Future<void> Function()? onQuitRequested,
    void Function(bool visible)? onWindowVisibilityChanged,
  }) {
    _onTunnelModeSelected = onTunnelModeSelected;
    _onQuitRequested = onQuitRequested;
    _onWindowVisibilityChanged = onWindowVisibilityChanged;
  }

  Future<void> setDevMode(bool isDev) async {
    if (!Platform.isWindows) return;
    if (_lastIsDev == isDev) return;
    _lastIsDev = isDev;
    try {
      await _channel.invokeMethod<void>('setDevMode', {'isDev': isDev});
    } on MissingPluginException {
    } catch (_) {}
  }

  Future<void> syncState({
    required TunnelMode tunnelMode,
    required bool busyConnecting,
    required CloseButtonBehavior closeBehavior,
    required bool connected,
    bool killSwitchLocked = false,
    bool isDev = false,
    TrayBadge badge = TrayBadge.off,
  }) async {
    if (!Platform.isWindows) return;
    final modeWire = tunnelMode.wireValue;
    final closeWire = closeBehavior.wireValue;
    if (_lastTunnelMode == modeWire &&
        _lastBusyConnecting == busyConnecting &&
        _lastCloseBehavior == closeWire &&
        _lastConnected == connected &&
        _lastKillSwitchLocked == killSwitchLocked &&
        _lastIsDev == isDev &&
        _lastBadge == badge) {
      return;
    }
    _lastTunnelMode = modeWire;
    _lastBusyConnecting = busyConnecting;
    _lastCloseBehavior = closeWire;
    _lastConnected = connected;
    _lastKillSwitchLocked = killSwitchLocked;
    _lastIsDev = isDev;
    _lastBadge = badge;
    try {
      await _channel.invokeMethod<void>('syncState', {
        'tunnelMode': modeWire,
        'busyConnecting': busyConnecting,
        'closeBehavior': closeWire,
        'connected': connected,
        'killSwitchLocked': killSwitchLocked,
        'isDev': isDev,
        'badge': badge.name,
      });
    } on MissingPluginException {
      // Expected in unit/widget tests or environments without the Windows runner.
    } catch (_) {}
  }

  /// Sets what hovering shows: [title] on the taskbar button, [tooltip] on the
  /// tray icon. Kept apart from [syncState] because speeds change every second.
  Future<void> setHoverText({
    required String title,
    required String tooltip,
  }) async {
    if (!Platform.isWindows) return;
    final text = '$title\n$tooltip';
    if (_lastHoverText == text) return;
    _lastHoverText = text;
    try {
      await _channel.invokeMethod<void>('setHoverText', {
        'title': title,
        'tooltip': tooltip,
      });
    } on MissingPluginException {
    } catch (_) {}
  }

  Future<void> removeTrayIcon() async {
    if (!Platform.isWindows) return;
    _lastTunnelMode = null;
    _lastBusyConnecting = null;
    _lastCloseBehavior = null;
    _lastConnected = null;
    _lastKillSwitchLocked = null;
    _lastIsDev = null;
    _lastBadge = null;
    _lastHoverText = null;
    try {
      await _channel.invokeMethod<void>('removeTrayIcon');
    } on MissingPluginException {
    } catch (_) {}
  }

  Future<dynamic> _handleMethodCall(MethodCall call) async {
    switch (call.method) {
      case 'onTunnelModeSelected':
        final raw = call.arguments as String?;
        _onTunnelModeSelected?.call(TunnelMode.fromWire(raw));
        return null;
      case 'onWindowVisibilityChanged':
        final visible = call.arguments as bool?;
        if (visible != null) {
          _onWindowVisibilityChanged?.call(visible);
        }
        return null;
      case 'onQuitRequested':
        if (_onQuitRequested != null) {
          await _onQuitRequested!();
        }
        return true;
      default:
        throw MissingPluginException('Unknown tray method: ${call.method}');
    }
  }
}
