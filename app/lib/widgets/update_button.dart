import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

/// Stacks the update button on top of [child] once an update is downloaded.
class UpdateBar extends StatefulWidget {
  const UpdateBar({
    super.key,
    required this.ready,
    required this.onUpdate,
    required this.child,
  });

  final ValueListenable<bool> ready;
  final Future<void> Function() onUpdate;
  final Widget child;

  @override
  State<UpdateBar> createState() => _UpdateBarState();
}

class _UpdateBarState extends State<UpdateBar> {
  bool _busy = false;

  Future<void> _press() async {
    setState(() => _busy = true);
    await widget.onUpdate();
    if (mounted) setState(() => _busy = false);
  }

  @override
  Widget build(BuildContext context) {
    return Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        ValueListenableBuilder<bool>(
          valueListenable: widget.ready,
          builder: (context, ready, _) => ready
              ? Padding(
                  padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
                  child: SizedBox(
                    height: 44,
                    width: 160,
                    child: FilledButton(
                      key: const ValueKey('update_button'),
                      onPressed: _busy ? null : _press,
                      child: Text(_busy ? 'Updating...' : 'Update'),
                    ),
                  ),
                )
              : const SizedBox.shrink(),
        ),
        widget.child,
      ],
    );
  }
}
