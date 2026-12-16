import 'package:flutter/material.dart';

/// Vector icon matching Iconify `fluent:filmstrip-split-24-regular`.
class FragmentSplitIcon extends StatelessWidget {
  const FragmentSplitIcon({super.key, required this.size, required this.color});

  final double size;
  final Color color;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: size,
      height: size,
      child: CustomPaint(painter: _FragmentSplitPainter(color: color)),
    );
  }
}

class _FragmentSplitPainter extends CustomPainter {
  const _FragmentSplitPainter({required this.color});

  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    canvas.save();
    canvas.scale(size.width / 24.0, size.height / 24.0);

    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.fill
      ..isAntiAlias = true;

    final path = Path()
      // Center vertical split divider (x=11.25..12.75, y=2..22)
      ..addRRect(
        RRect.fromLTRBR(11.25, 2.0, 12.75, 22.0, const Radius.circular(0.75)),
      )
      // Left filmstrip frame
      ..moveTo(2, 7.25)
      ..arcToPoint(
        const Offset(5.25, 4),
        radius: const Radius.circular(3.25),
        clockwise: true,
      )
      ..lineTo(10.25, 4)
      ..lineTo(10.25, 5.5)
      ..lineTo(5.25, 5.5)
      ..arcToPoint(
        const Offset(3.5, 7.25),
        radius: const Radius.circular(1.75),
        clockwise: false,
      )
      ..lineTo(3.5, 16.75)
      ..arcToPoint(
        const Offset(5.25, 18.5),
        radius: const Radius.circular(1.75),
        clockwise: false,
      )
      ..lineTo(10.25, 18.5)
      ..lineTo(10.25, 20)
      ..lineTo(5.25, 20)
      ..arcToPoint(
        const Offset(2, 16.75),
        radius: const Radius.circular(3.25),
        clockwise: true,
      )
      ..close()
      // Right filmstrip frame
      ..moveTo(13.75, 5.5)
      ..lineTo(13.75, 4)
      ..lineTo(18.75, 4)
      ..arcToPoint(
        const Offset(22, 7.25),
        radius: const Radius.circular(3.25),
        clockwise: true,
      )
      ..lineTo(22, 16.75)
      ..arcToPoint(
        const Offset(18.75, 20),
        radius: const Radius.circular(3.25),
        clockwise: true,
      )
      ..lineTo(13.75, 20)
      ..lineTo(13.75, 18.5)
      ..lineTo(18.75, 18.5)
      ..arcToPoint(
        const Offset(20.5, 16.75),
        radius: const Radius.circular(1.75),
        clockwise: false,
      )
      ..lineTo(20.5, 7.25)
      ..arcToPoint(
        const Offset(18.75, 5.5),
        radius: const Radius.circular(1.75),
        clockwise: false,
      )
      ..close();

    // Left & right filmstrip sprocket pills
    for (final y in const [7.0, 11.0, 15.0]) {
      path.addRRect(
        RRect.fromLTRBR(5.0, y, 6.5, y + 2.0, const Radius.circular(0.75)),
      );
      path.addRRect(
        RRect.fromLTRBR(17.5, y, 19.0, y + 2.0, const Radius.circular(0.75)),
      );
    }

    canvas.drawPath(path, paint);
    canvas.restore();
  }

  @override
  bool shouldRepaint(covariant _FragmentSplitPainter oldDelegate) {
    return oldDelegate.color != color;
  }
}
