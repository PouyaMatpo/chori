import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

import '../theme/app_theme.dart';
import 'glass.dart';

/// Floating glass update banner shown at the top once an update is downloaded.
class UpdateBar extends StatefulWidget {
  const UpdateBar({
    super.key,
    required this.ready,
    required this.onUpdate,
    this.version,
    this.child,
  });

  final ValueListenable<bool> ready;
  final Future<void> Function() onUpdate;
  final String? Function()? version;
  final Widget? child;

  @override
  State<UpdateBar> createState() => _UpdateBarState();
}

class _UpdateBarState extends State<UpdateBar> {
  bool _busy = false;

  Future<void> _press() async {
    setState(() => _busy = true);
    try {
      await widget.onUpdate();
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final textTheme = Theme.of(context).textTheme;
    final ink2 = glassSecondaryInk(context);
    final bool still = MediaQuery.disableAnimationsOf(context);

    final banner = ValueListenableBuilder<bool>(
      valueListenable: widget.ready,
      builder: (context, ready, _) {
        final String? rawVersion = widget.version?.call()?.trim();
        final String subtitle = _busy
            ? 'Restarting chori...'
            : (rawVersion != null && rawVersion.isNotEmpty
                  ? 'v$rawVersion · Restart to apply'
                  : 'Restart to install');

        return AnimatedSwitcher(
          duration: still ? Duration.zero : const Duration(milliseconds: 240),
          switchInCurve: Curves.easeOutCubic,
          switchOutCurve: Curves.easeInCubic,
          child: ready
              ? Padding(
                  key: const ValueKey('update_bar_visible'),
                  padding: const EdgeInsets.fromLTRB(16, 10, 16, 0),
                  child: Center(
                    heightFactor: 1,
                    child: ConstrainedBox(
                      constraints: const BoxConstraints(maxWidth: 520),
                      child: Glass(
                        key: const ValueKey('update_bar'),
                        radius: 24,
                        padding: const EdgeInsets.all(6),
                        child: Row(
                          children: [
                            Container(
                              width: 36,
                              height: 36,
                              decoration: glassFillDecoration(
                                context,
                                radius: 18,
                              ),
                              alignment: Alignment.center,
                              child: _busy
                                  ? SizedBox(
                                      width: 16,
                                      height: 16,
                                      child: CircularProgressIndicator(
                                        strokeWidth: 2,
                                        color: p.ink,
                                      ),
                                    )
                                  : Icon(
                                      Icons.upgrade_rounded,
                                      size: 18,
                                      color: p.ink,
                                    ),
                            ),
                            const SizedBox(width: 10),
                            Expanded(
                              child: Column(
                                mainAxisSize: MainAxisSize.min,
                                crossAxisAlignment: CrossAxisAlignment.start,
                                children: [
                                  Text(
                                    _busy
                                        ? 'Installing update'
                                        : 'Update ready',
                                    maxLines: 1,
                                    overflow: TextOverflow.ellipsis,
                                    style: textTheme.bodyMedium?.copyWith(
                                      color: p.ink,
                                      fontWeight: FontWeight.w600,
                                      height: 1.15,
                                    ),
                                  ),
                                  const SizedBox(height: 1),
                                  Text(
                                    subtitle,
                                    maxLines: 1,
                                    overflow: TextOverflow.ellipsis,
                                    style: choriMono(textTheme.bodySmall)
                                        .copyWith(
                                          color: ink2,
                                          fontSize: 12,
                                          height: 1.2,
                                        ),
                                  ),
                                ],
                              ),
                            ),
                            const SizedBox(width: 10),
                            ElevatedButton(
                              key: const ValueKey('update_button'),
                              onPressed: _busy ? null : _press,
                              style: ElevatedButton.styleFrom(
                                minimumSize: const Size(0, 38),
                                padding: const EdgeInsets.symmetric(
                                  horizontal: 16,
                                ),
                                backgroundColor: _busy
                                    ? glassFillColor(context)
                                    : p.accent,
                                foregroundColor: _busy ? p.ink : p.onAccent,
                                disabledBackgroundColor: glassFillColor(
                                  context,
                                ),
                                disabledForegroundColor: p.ink.withValues(
                                  alpha: 0.72,
                                ),
                                elevation: 0,
                                shadowColor: Colors.transparent,
                                enabledMouseCursor: SystemMouseCursors.click,
                                disabledMouseCursor: SystemMouseCursors.basic,
                                shape: RoundedRectangleBorder(
                                  borderRadius: BorderRadius.circular(18),
                                  side: _busy
                                      ? BorderSide(
                                          color: glassFillEdge(context),
                                        )
                                      : BorderSide.none,
                                ),
                                textStyle: textTheme.labelLarge?.copyWith(
                                  fontWeight: FontWeight.w600,
                                ),
                              ),
                              child: Text(_busy ? 'Updating...' : 'Update'),
                            ),
                          ],
                        ),
                      ),
                    ),
                  ),
                )
              : const SizedBox.shrink(key: ValueKey('update_bar_hidden')),
        );
      },
    );

    if (widget.child == null) return banner;
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [banner, widget.child!],
    );
  }
}
