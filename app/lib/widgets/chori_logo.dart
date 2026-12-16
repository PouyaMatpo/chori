import 'package:flutter/material.dart';

/// Brand mark rendered from `assets/chori-logo.png`.
class ChoriLogo extends StatelessWidget {
  const ChoriLogo({
    super.key,
    this.size = 28,
    this.borderRadius,
    this.borderColor,
  });

  final double size;
  final double? borderRadius;
  final Color? borderColor;

  @override
  Widget build(BuildContext context) {
    Widget logo = Image.asset(
      'assets/chori-logo.png',
      width: size,
      height: size,
      fit: BoxFit.contain,
      filterQuality: FilterQuality.high,
      isAntiAlias: true,
    );
    if (borderRadius != null) {
      logo = ClipRRect(
        borderRadius: BorderRadius.circular(borderRadius!),
        child: logo,
      );
    }
    if (borderColor == null) return logo;
    final radius = borderRadius ?? size * 0.25;
    return Container(
      decoration: BoxDecoration(
        borderRadius: BorderRadius.circular(radius),
        border: Border.all(color: borderColor!, width: 1),
      ),
      child: borderRadius == null
          ? ClipRRect(
              borderRadius: BorderRadius.circular(radius),
              child: logo,
            )
          : logo,
    );
  }
}
