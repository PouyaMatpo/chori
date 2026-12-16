import 'dart:async';

import 'package:flutter/material.dart';

import '../services/activation.dart';
import '../services/app_storage.dart';
import '../theme/app_theme.dart';
import 'chori_logo.dart';

/// Shows the code screen until the app is activated, then shows [child].
class ActivationGate extends StatefulWidget {
  const ActivationGate({
    super.key,
    required this.service,
    required this.storage,
    required this.child,
  });

  final ActivationService service;
  final AppStorage storage;
  final Widget child;

  static bool logout(BuildContext context) {
    final state = context.findAncestorStateOfType<_ActivationGateState>();
    if (state == null) return false;
    state.logout();
    return true;
  }

  @override
  State<ActivationGate> createState() => _ActivationGateState();
}

class _ActivationGateState extends State<ActivationGate> {
  final TextEditingController _code = TextEditingController();
  bool _loading = true;
  bool _ready = false;
  bool _busy = false;
  String _error = '';
  int _sessionEpoch = 0;

  void logout() {
    _sessionEpoch++;
    ActiveConfigs.current = null;
    ActiveConfigs.disabled = false;
    _code.clear();
    if (!mounted) return;
    setState(() {
      _loading = false;
      _ready = false;
      _busy = false;
      _error = '';
    });
  }

  @override
  void initState() {
    super.initState();
    unawaited(_start());
  }

  @override
  void dispose() {
    _code.dispose();
    super.dispose();
  }

  Future<void> _start() async {
    final saved = await widget.service.load();
    if (saved == null) {
      if (mounted) setState(() => _loading = false);
      return;
    }
    await _enter(saved);
    unawaited(_refresh(saved));
  }

  Future<void> _enter(ActivationData data) async {
    var active = data;
    if (data.needsScanReset) {
      final state = await widget.storage.load();
      await widget.storage.save(
        state.copyWith(
          cdnItems: const [],
          savedCdnItems: const [],
          fragmentItems: const [],
          savedFragmentItems: const [],
          selectedCdnId: '',
          selectedFragmentId: '',
        ),
      );
      active = data.withScanReset(false);
      try {
        await widget.service.save(active);
      } catch (_) {}
    }
    ActiveConfigs.current = active;
    ActiveConfigs.disabled = false;
    if (!mounted) return;
    setState(() {
      _loading = false;
      _ready = true;
    });
  }

  /// Never locks the user out. New links are used from the next launch.
  Future<void> _refresh(ActivationData saved) async {
    final epoch = _sessionEpoch;
    try {
      final fresh = await widget.service.fetch(saved.code);
      if (epoch != _sessionEpoch) return;
      ActiveConfigs.disabled = false;
      ActiveConfigs.updateName(fresh.name);
      await widget.service.save(fresh.withScanReset(!fresh.sameLinks(saved)));
    } on ActivationException catch (e) {
      if (epoch != _sessionEpoch) return;
      if (e.failure == ActivationFailure.network) return;
      ActiveConfigs.disabled = true;
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          duration: const Duration(seconds: 8),
          content: Text(e.message),
        ),
      );
    } catch (_) {}
  }

  Future<void> _submit() async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = '';
    });
    try {
      final fresh = (await widget.service.fetch(_code.text))
          .withScanReset(true);
      await widget.service.save(fresh);
      await _enter(fresh);
    } on ActivationException catch (e) {
      if (mounted) setState(() => _error = e.message);
    } catch (_) {
      if (mounted) {
        setState(() => _error = 'Could not save the code on this device.');
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_ready) return widget.child;
    final p = ChoriTheme.paletteOf(context);
    final text = Theme.of(context).textTheme;
    if (_loading) return Scaffold(backgroundColor: p.canvas);
    return Scaffold(
      backgroundColor: p.canvas,
      body: SafeArea(
        child: Center(
          child: SingleChildScrollView(
            padding: const EdgeInsets.all(24),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 360),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  const Align(
                    alignment: Alignment.centerLeft,
                    child: ChoriLogo(size: 48),
                  ),
                  const SizedBox(height: 24),
                  Text(
                    'Enter your code',
                    style: text.headlineSmall?.copyWith(color: p.ink),
                  ),
                  const SizedBox(height: 8),
                  Text(
                    'Get it from the bot in the chori Telegram channel.',
                    style: text.bodyMedium?.copyWith(color: p.mutedInk),
                  ),
                  const SizedBox(height: 24),
                  TextField(
                    controller: _code,
                    enabled: !_busy,
                    autofocus: true,
                    autocorrect: false,
                    enableSuggestions: false,
                    textCapitalization: TextCapitalization.characters,
                    onSubmitted: (_) => _submit(),
                    decoration: InputDecoration(
                      labelText: 'Code',
                      errorText: _error.isEmpty ? null : _error,
                      errorMaxLines: 3,
                    ),
                  ),
                  const SizedBox(height: 16),
                  FilledButton(
                    onPressed: _busy ? null : _submit,
                    child: Text(_busy ? 'Checking...' : 'Continue'),
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
