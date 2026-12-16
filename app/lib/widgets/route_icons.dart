import 'dart:math' as math;
import 'dart:ui' as ui;

import 'package:flutter/material.dart';

/// Vector icon matching Iconify `uix-sharp:auto-route`.
class AutoRouteIcon extends StatelessWidget {
  const AutoRouteIcon({super.key, required this.size, required this.color});

  final double size;
  final Color color;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: size,
      height: size,
      child: CustomPaint(painter: _AutoRoutePainter(color: color)),
    );
  }
}

class _AutoRoutePainter extends CustomPainter {
  const _AutoRoutePainter({required this.color});

  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    canvas.save();
    canvas.scale(size.width / 24.0, size.height / 24.0);
    // Center the asymmetric arrow/circle bounds (x: 1.75..21.56) in the 24x24 box.
    canvas.translate(0.35, 0.0);

    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.5
      ..strokeCap = StrokeCap.square
      ..strokeJoin = StrokeJoin.miter
      ..strokeMiterLimit = 3.5
      ..isAntiAlias = true;

    canvas.drawCircle(const Offset(4.5, 12.0), 2.0, paint);

    final path = Path()
      // Main stem and upper branch
      ..moveTo(6.5, 12.0)
      ..lineTo(10.0, 12.0)
      ..cubicTo(12.5, 12.0, 13.5, 6.5, 16.0, 6.5)
      ..lineTo(20.5, 6.5)
      // Lower branch
      ..moveTo(10.0, 12.0)
      ..cubicTo(12.5, 12.0, 13.5, 17.5, 16.0, 17.5)
      ..lineTo(20.5, 17.5)
      // Upper arrowhead
      ..moveTo(18.0, 4.0)
      ..lineTo(20.5, 6.5)
      ..lineTo(18.0, 9.0)
      // Lower arrowhead
      ..moveTo(18.0, 15.0)
      ..lineTo(20.5, 17.5)
      ..lineTo(18.0, 20.0);

    canvas.drawPath(path, paint);
    canvas.restore();
  }

  @override
  bool shouldRepaint(covariant _AutoRoutePainter oldDelegate) {
    return oldDelegate.color != color;
  }
}

/// Animated radar scanning vector icon matching the radar sweep SVG.
class ScanningRadarIcon extends StatefulWidget {
  const ScanningRadarIcon({
    super.key,
    required this.size,
    required this.color,
    this.animate = true,
  });

  final double size;
  final Color color;
  final bool animate;

  @override
  State<ScanningRadarIcon> createState() => _ScanningRadarIconState();
}

class _ScanningRadarIconState extends State<ScanningRadarIcon>
    with SingleTickerProviderStateMixin {
  late final AnimationController _controller = AnimationController(
    vsync: this,
    duration: const Duration(seconds: 2),
  );

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _syncAnimation();
  }

  @override
  void didUpdateWidget(ScanningRadarIcon oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.animate != widget.animate) {
      _syncAnimation();
    }
  }

  void _syncAnimation() {
    final bool still = MediaQuery.disableAnimationsOf(context);
    if (widget.animate && !still) {
      if (!_controller.isAnimating) {
        _controller.repeat();
      }
    } else {
      if (_controller.isAnimating) {
        _controller.stop();
      }
      _controller.value = 0.35;
    }
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return RepaintBoundary(
      child: SizedBox(
        width: widget.size,
        height: widget.size,
        child: CustomPaint(
          painter: _ScanningRadarPainter(
            animation: _controller,
            color: widget.color,
          ),
        ),
      ),
    );
  }
}

class _BlipSpec {
  const _BlipSpec({
    required this.offset,
    required this.appearStart,
    required this.appearEnd,
    required this.fadeStart,
    required this.fadeEnd,
  });

  final Offset offset;
  final double appearStart;
  final double appearEnd;
  final double fadeStart;
  final double fadeEnd;

  double scaleAt(double t) {
    if (t < appearStart || t >= fadeEnd) return 0.0;
    if (t < appearEnd) {
      return ((t - appearStart) / (appearEnd - appearStart)).clamp(0.0, 1.0);
    }
    if (t < fadeStart) return 1.0;
    return (1.0 - (t - fadeStart) / (fadeEnd - fadeStart)).clamp(0.0, 1.0);
  }
}

class _ScanningRadarPainter extends CustomPainter {
  _ScanningRadarPainter({required this.animation, required this.color})
    : super(repaint: animation);

  final Animation<double> animation;
  final Color color;

  static const Offset _center = Offset(256.0, 256.0);
  static const List<double> _ringRadii = [22.0, 62.5, 106.0, 154.0, 204.0];
  static const double _sweepStartAngle = math.pi;
  // Leading edge from (0,0) to (79.44, -234.751) -> atan2 + 2*pi = 5.038 rad.
  static const double _sweepAngle = 1.897;
  static const double _sweepRadius = 248.0;

  static const List<_BlipSpec> _blips = [
    _BlipSpec(
      offset: Offset(-145.0, 49.5),
      appearStart: 0.6333,
      appearEnd: 0.7000,
      fadeStart: 0.9167,
      fadeEnd: 0.9833,
    ),
    _BlipSpec(
      offset: Offset(126.0, 89.5),
      appearStart: 0.2500,
      appearEnd: 0.3333,
      fadeStart: 0.5833,
      fadeEnd: 0.6667,
    ),
    _BlipSpec(
      offset: Offset(138.5, -152.5),
      appearStart: 0.0000,
      appearEnd: 0.0833,
      fadeStart: 0.4167,
      fadeEnd: 0.5000,
    ),
  ];

  @override
  void paint(Canvas canvas, Size size) {
    if (size.width <= 0 || size.height <= 0) return;

    final double scale = size.width / 512.0;
    canvas.save();
    canvas.scale(scale, size.height / 512.0);

    // Keep concentric rings and crosshairs crisp at small nav icon sizes.
    final double gridStroke = math.max(3.0, 0.65 / scale);
    final gridPaint = Paint()
      ..color = color.withValues(alpha: 0.5)
      ..style = PaintingStyle.stroke
      ..strokeWidth = gridStroke
      ..isAntiAlias = true;

    for (final r in _ringRadii) {
      canvas.drawCircle(_center, r, gridPaint);
    }
    canvas.drawLine(
      Offset(_center.dx - 204.0, _center.dy),
      Offset(_center.dx + 204.0, _center.dy),
      gridPaint,
    );
    canvas.drawLine(
      Offset(_center.dx, _center.dy - 204.0),
      Offset(_center.dx, _center.dy + 204.0),
      gridPaint,
    );

    final double t = animation.value;

    // Rotating radar sweep sector + leading arm.
    canvas.save();
    canvas.translate(_center.dx, _center.dy);
    canvas.rotate(t * 2.0 * math.pi);

    final sweepRect = Rect.fromCircle(center: Offset.zero, radius: _sweepRadius);
    final sweepPath = Path()
      ..moveTo(0.0, 0.0)
      ..arcTo(sweepRect, _sweepStartAngle, _sweepAngle, false)
      ..close();

    final sweepPaint = Paint()
      ..shader = ui.Gradient.sweep(
        Offset.zero,
        [
          color.withValues(alpha: 0.0),
          color.withValues(alpha: 0.25),
          color.withValues(alpha: 0.85),
        ],
        const [0.0, 0.45, 1.0],
        TileMode.clamp,
        _sweepStartAngle,
        _sweepStartAngle + _sweepAngle,
      )
      ..style = PaintingStyle.fill
      ..isAntiAlias = true;
    canvas.drawPath(sweepPath, sweepPaint);

    // Leading radar beam.
    final beamEnd = Offset(
      _sweepRadius * math.cos(_sweepStartAngle + _sweepAngle),
      _sweepRadius * math.sin(_sweepStartAngle + _sweepAngle),
    );
    final beamPaint = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = math.max(5.0, 1.0 / scale)
      ..strokeCap = StrokeCap.round
      ..isAntiAlias = true;
    canvas.drawLine(Offset.zero, beamEnd, beamPaint);
    canvas.restore();

    // Pulsing target blips.
    final blipPaint = Paint()
      ..color = color
      ..style = PaintingStyle.fill
      ..isAntiAlias = true;
    final double blipRadius = math.max(13.0, 1.15 / scale);
    for (final blip in _blips) {
      final s = blip.scaleAt(t);
      if (s <= 0.0) continue;
      canvas.drawCircle(_center + blip.offset, blipRadius * s, blipPaint);
    }

    canvas.restore();
  }

  @override
  bool shouldRepaint(covariant _ScanningRadarPainter oldDelegate) {
    return oldDelegate.color != color || oldDelegate.animation != animation;
  }
}
