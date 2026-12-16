import 'dart:math' as math;
import 'dart:ui' as ui;

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';

import '../theme/app_theme.dart';

/// What the window's status light shows.
enum LightStatus { off, finding, on, blocked }

/// Glass is translucent only where the platform can afford it and the user
/// has not asked for more contrast. Everywhere else it is a solid surface.
bool glassIsSolid(BuildContext context) {
  return defaultTargetPlatform == TargetPlatform.android ||
      MediaQuery.highContrastOf(context);
}

/// Secondary text on glass. The usual secondary grey drops below 4.5:1 once
/// the status light tints the glass, so glass gets a lighter one.
Color glassSecondaryInk(BuildContext context) {
  return Theme.of(context).brightness == Brightness.dark
      ? const Color(0xFFD2D6DF)
      : const Color(0xFF3F4756);
}

class _GlassLook {
  const _GlassLook({
    required this.tintTop,
    required this.tintBottom,
    required this.edge,
    required this.rimBright,
    required this.rimSoft,
    required this.fill,
    required this.fillEdge,
    required this.lensTop,
    required this.lensBottom,
    required this.shadow,
  });

  final Color tintTop;
  final Color tintBottom;
  final Color edge;
  final Color rimBright;
  final Color rimSoft;
  final Color fill;
  final Color fillEdge;
  final Color lensTop;
  final Color lensBottom;
  final Color shadow;

  static const dark = _GlassLook(
    tintTop: Color(0x1CFFFFFF), // 11%
    tintBottom: Color(0x0DFFFFFF), // 5%
    edge: Color(0x1AFFFFFF),
    rimBright: Color(0x8CFFFFFF),
    rimSoft: Color(0x38FFFFFF),
    fill: Color(0x12FFFFFF), // 7%
    fillEdge: Color(0x0FFFFFFF),
    lensTop: Color(0x33FFFFFF),
    lensBottom: Color(0x17FFFFFF),
    shadow: Color(0x61000000), // 38%
  );

  static const light = _GlassLook(
    tintTop: Color(0x9EFFFFFF),
    tintBottom: Color(0x73FFFFFF),
    edge: Color(0x14000000),
    rimBright: Color(0xF2FFFFFF),
    rimSoft: Color(0x80FFFFFF),
    fill: Color(0x0A000000),
    fillEdge: Color(0x0F000000),
    lensTop: Color(0xF2FFFFFF),
    lensBottom: Color(0xC7FFFFFF),
    shadow: Color(0x24000000),
  );

  static _GlassLook of(BuildContext context) =>
      Theme.of(context).brightness == Brightness.dark ? dark : light;
}

/// Saturation boost applied to what the glass sees, so colors behind it
/// stay alive instead of washing out to grey when blurred.
const List<double> _saturate170 = <double>[
  1.5512, -0.5006, -0.0505, 0, 0, //
  -0.1488, 1.1994, -0.0505, 0, 0, //
  -0.1488, -0.5006, 1.6495, 0, 0, //
  0, 0, 0, 1, 0, //
];

final ui.ImageFilter _glassFilter = ui.ImageFilter.compose(
  outer: const ColorFilter.matrix(_saturate170),
  inner: ui.ImageFilter.blur(
    sigmaX: 24,
    sigmaY: 24,
    tileMode: TileMode.clamp,
  ),
);

/// A floating control surface: the tab bar, the control dock, route tiles.
///
/// Content such as list rows stays solid; only things that float over it are
/// glass. Controls inside glass use [GlassFill], never another [Glass].
class Glass extends StatelessWidget {
  const Glass({
    super.key,
    required this.child,
    this.radius = 24,
    this.padding = EdgeInsets.zero,
    this.shadow = true,
  });

  final Widget child;
  final double radius;
  final EdgeInsetsGeometry padding;
  final bool shadow;

  @override
  Widget build(BuildContext context) {
    final look = _GlassLook.of(context);
    final borderRadius = BorderRadius.circular(radius);
    final content = Padding(padding: padding, child: child);

    if (glassIsSolid(context)) {
      final p = ChoriTheme.paletteOf(context);
      return DecoratedBox(
        decoration: BoxDecoration(
          color: p.recessed,
          borderRadius: borderRadius,
          border: Border.all(color: p.border),
        ),
        child: content,
      );
    }

    return CustomPaint(
      painter: shadow ? _OuterShadowPainter(radius, look.shadow) : null,
      child: ClipRRect(
        borderRadius: borderRadius,
        child: BackdropFilter(
          filter: _glassFilter,
          child: CustomPaint(
            foregroundPainter: _RimPainter(
              radius: radius,
              bright: look.rimBright,
              soft: look.rimSoft,
            ),
            child: DecoratedBox(
              decoration: BoxDecoration(
                borderRadius: borderRadius,
                gradient: LinearGradient(
                  begin: Alignment.topCenter,
                  end: Alignment.bottomCenter,
                  colors: [look.tintTop, look.tintBottom],
                ),
                border: Border.all(color: look.edge),
              ),
              child: content,
            ),
          ),
        ),
      ),
    );
  }
}

/// Flat translucent fill for controls that sit inside [Glass].
BoxDecoration glassFillDecoration(BuildContext context, {double radius = 16}) {
  if (glassIsSolid(context)) {
    final p = ChoriTheme.paletteOf(context);
    return BoxDecoration(
      color: p.surface,
      borderRadius: BorderRadius.circular(radius),
      border: Border.all(color: p.border),
    );
  }
  final look = _GlassLook.of(context);
  return BoxDecoration(
    color: look.fill,
    borderRadius: BorderRadius.circular(radius),
    border: Border.all(color: look.fillEdge),
  );
}

Color glassFillColor(BuildContext context) => glassIsSolid(context)
    ? ChoriTheme.paletteOf(context).surface
    : _GlassLook.of(context).fill;

Color glassFillEdge(BuildContext context) => glassIsSolid(context)
    ? ChoriTheme.paletteOf(context).border
    : _GlassLook.of(context).fillEdge;

/// Background of the selected segment in a control that sits inside glass,
/// such as the Routes filter.
Color glassSelectedColor(BuildContext context) {
  if (glassIsSolid(context)) {
    final p = ChoriTheme.paletteOf(context);
    return Color.alphaBlend(p.ink.withValues(alpha: 0.08), p.recessed);
  }
  return Theme.of(context).brightness == Brightness.dark
      ? const Color(0x24FFFFFF)
      : const Color(0xE6FFFFFF);
}

/// Overlay for hovered and pressed controls that sit on glass. A soft
/// version of the lens, so hover reads as the same material as selection.
WidgetStateProperty<Color?> glassOverlay(
  BuildContext context, {
  bool selected = false,
}) {
  final p = ChoriTheme.paletteOf(context);
  final bool dark = Theme.of(context).brightness == Brightness.dark;
  final bool solid = glassIsSolid(context);
  final Color hover = solid
      ? p.ink.withValues(alpha: 0.06)
      : (dark ? const Color(0x14FFFFFF) : const Color(0x66FFFFFF));
  final Color press = solid
      ? p.ink.withValues(alpha: 0.10)
      : (dark ? const Color(0x1FFFFFFF) : const Color(0x99FFFFFF));
  return WidgetStateProperty.resolveWith((states) {
    if (states.contains(WidgetState.pressed)) return press;
    // The selected item already shows the lens; hover adds nothing on top.
    if (selected) return Colors.transparent;
    if (states.contains(WidgetState.hovered) ||
        states.contains(WidgetState.focused)) {
      return hover;
    }
    return Colors.transparent;
  });
}

/// Text fields inside a glass card use the flat glass fill instead of the
/// app's solid field color.
class GlassInputTheme extends StatelessWidget {
  const GlassInputTheme({super.key, required this.child});

  final Widget child;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final d = theme.inputDecorationTheme;
    final edge = glassFillEdge(context);
    InputBorder? recolor(InputBorder? b) => b is OutlineInputBorder
        ? b.copyWith(borderSide: b.borderSide.copyWith(color: edge))
        : b;
    return Theme(
      data: theme.copyWith(
        inputDecorationTheme: d.copyWith(
          fillColor: glassFillColor(context),
          border: recolor(d.border),
          enabledBorder: recolor(d.enabledBorder),
        ),
      ),
      child: child,
    );
  }
}

/// Shape for a [PopupMenuButton] whose menu is a [GlassMenu]. The button's
/// own panel is made invisible so the glass is the only surface.
const ShapeBorder kGlassMenuShape = RoundedRectangleBorder(
  borderRadius: BorderRadius.all(Radius.circular(20)),
);

/// One row in a [GlassMenu], or a quiet gap between groups.
sealed class GlassMenuItem<T> {
  const GlassMenuItem();
}

class GlassMenuOption<T> extends GlassMenuItem<T> {
  const GlassMenuOption({
    required this.value,
    required this.label,
    this.subtitle,
    this.hint,
    this.selected = false,
    this.enabled = true,
    this.trailing,
    this.mono = false,
    this.icon,
  });

  final T value;
  final String label;
  final String? subtitle;

  /// Short note after the label, such as "Recommended".
  final String? hint;
  final bool selected;
  final bool enabled;
  final Widget? trailing;

  /// Use the figures font for the label (route names with speeds).
  final bool mono;

  /// Leading icon, drawn in the row's text color.
  final IconData? icon;
}

class GlassMenuGap<T> extends GlassMenuItem<T> {
  const GlassMenuGap();
}

/// A whole popup menu drawn as one glass panel.
///
/// Give it as the only entry of a [PopupMenuButton] that uses
/// `color: Colors.transparent`, `elevation: 0`, `menuPadding: EdgeInsets.zero`
/// and [kGlassMenuShape].
class GlassMenu<T> extends PopupMenuEntry<T> {
  const GlassMenu({super.key, required this.items});

  final List<GlassMenuItem<T>> items;

  static const double _rowHeight = 44;
  static const double _twoLineHeight = 52;
  static const double _gapHeight = 9;

  @override
  double get height => items.fold<double>(
    12,
    (h, item) => switch (item) {
      GlassMenuOption<T>(:final subtitle) =>
        h + (subtitle == null ? _rowHeight : _twoLineHeight),
      GlassMenuGap<T>() => h + _gapHeight,
    },
  );

  /// Height of a menu with [rows] one-line options and no gaps.
  static double heightFor(int rows) => 12 + rows * _rowHeight;

  // The menu marks its own selected row. Claiming a value here would make
  // PopupMenuButton paint a square highlight behind the whole glass panel.
  @override
  bool represents(T? value) => false;

  @override
  State<GlassMenu<T>> createState() => _GlassMenuState<T>();
}

class _GlassMenuState<T> extends State<GlassMenu<T>> {
  @override
  Widget build(BuildContext context) {
    final edge = glassFillEdge(context);
    return Glass(
      radius: 20,
      padding: const EdgeInsets.all(6),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          for (final item in widget.items)
            switch (item) {
              GlassMenuOption<T>() => _GlassMenuRow<T>(option: item),
              GlassMenuGap<T>() => Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: 4,
                ),
                child: Divider(height: 1, thickness: 1, color: edge),
              ),
            },
        ],
      ),
    );
  }
}

class _GlassMenuRow<T> extends StatelessWidget {
  const _GlassMenuRow({required this.option});

  final GlassMenuOption<T> option;

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    final textTheme = Theme.of(context).textTheme;
    final ink2 = glassSecondaryInk(context);
    final bool enabled = option.enabled;
    final Color labelColor = enabled ? p.ink : p.ink.withValues(alpha: 0.38);
    final base = textTheme.bodyMedium?.copyWith(
      color: labelColor,
      fontWeight: option.selected ? FontWeight.w600 : FontWeight.w400,
    );

    return Semantics(
      button: true,
      selected: option.selected,
      enabled: enabled,
      child: Material(
        type: MaterialType.transparency,
        child: InkWell(
          borderRadius: BorderRadius.circular(14),
          mouseCursor: enabled
              ? SystemMouseCursors.click
              : SystemMouseCursors.basic,
          overlayColor: glassOverlay(context),
          onTap: enabled
              ? () => Navigator.of(context).pop<T>(option.value)
              : null,
          child: Ink(
            height: option.subtitle == null
                ? GlassMenu._rowHeight
                : GlassMenu._twoLineHeight,
            decoration: option.selected
                ? BoxDecoration(
                    color: glassSelectedColor(context),
                    borderRadius: BorderRadius.circular(14),
                  )
                : null,
            padding: const EdgeInsets.symmetric(horizontal: 12),
            child: Row(
              children: [
                if (option.icon case final IconData icon) ...[
                  Icon(
                    icon,
                    size: 18,
                    color: !enabled
                        ? labelColor
                        : (option.selected ? p.ink : ink2),
                  ),
                  const SizedBox(width: 12),
                ],
                Expanded(
                  child: Column(
                    mainAxisAlignment: MainAxisAlignment.center,
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        option.label,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: option.mono ? choriMono(base) : base,
                      ),
                      if (option.subtitle case final String sub)
                        Text(
                          sub,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: textTheme.bodySmall?.copyWith(color: ink2),
                        ),
                    ],
                  ),
                ),
                if (option.hint case final String hint) ...[
                  const SizedBox(width: 12),
                  Text(hint, style: textTheme.bodySmall?.copyWith(color: ink2)),
                ],
                if (option.trailing case final Widget t) ...[
                  const SizedBox(width: 8),
                  t,
                ],
                if (option.selected) ...[
                  const SizedBox(width: 8),
                  Icon(Icons.check_rounded, size: 18, color: p.ink),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// The brighter pill that marks the selected tab inside a glass bar.
class GlassLens extends StatelessWidget {
  const GlassLens({super.key, this.radius = 24});

  final double radius;

  @override
  Widget build(BuildContext context) {
    final borderRadius = BorderRadius.circular(radius);
    if (glassIsSolid(context)) {
      final p = ChoriTheme.paletteOf(context);
      return DecoratedBox(
        decoration: BoxDecoration(
          color: Color.alphaBlend(p.ink.withValues(alpha: 0.08), p.recessed),
          borderRadius: borderRadius,
        ),
      );
    }
    final look = _GlassLook.of(context);
    return CustomPaint(
      foregroundPainter: _RimPainter(
        radius: radius,
        bright: look.rimBright.withValues(alpha: look.rimBright.a * 0.7),
        soft: look.rimSoft.withValues(alpha: look.rimSoft.a * 0.5),
      ),
      child: DecoratedBox(
        decoration: BoxDecoration(
          borderRadius: borderRadius,
          gradient: LinearGradient(
            begin: Alignment.topCenter,
            end: Alignment.bottomCenter,
            colors: [look.lensTop, look.lensBottom],
          ),
        ),
      ),
    );
  }
}

/// The 1px light caught by the glass edge: bright at the top left, a softer
/// echo at the bottom right, nothing along the sides.
class _RimPainter extends CustomPainter {
  const _RimPainter({
    required this.radius,
    required this.bright,
    required this.soft,
  });

  final double radius;
  final Color bright;
  final Color soft;

  @override
  void paint(Canvas canvas, Size size) {
    final rect = (Offset.zero & size).deflate(0.5);
    final rrect = RRect.fromRectAndRadius(rect, Radius.circular(radius - 0.5));
    final paint = Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1
      ..shader = LinearGradient(
        begin: Alignment.topLeft,
        end: Alignment.bottomRight,
        colors: [
          bright,
          bright.withValues(alpha: 0),
          soft.withValues(alpha: 0),
          soft,
        ],
        stops: const [0, 0.32, 0.68, 1],
      ).createShader(rect);
    canvas.drawRRect(rrect, paint);
  }

  @override
  bool shouldRepaint(_RimPainter old) =>
      old.radius != radius || old.bright != bright || old.soft != soft;
}

/// A soft shadow drawn only outside the shape. A plain BoxShadow would also
/// darken the area under the glass, which the blur then picks up.
class _OuterShadowPainter extends CustomPainter {
  const _OuterShadowPainter(this.radius, this.color);

  final double radius;
  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    final rrect = RRect.fromRectAndRadius(
      Offset.zero & size,
      Radius.circular(radius),
    );
    final outside = Path.combine(
      PathOperation.difference,
      Path()..addRect((Offset.zero & size).inflate(64)),
      Path()..addRRect(rrect),
    );
    canvas.save();
    canvas.clipPath(outside);
    canvas.drawRRect(
      rrect.shift(const Offset(0, 12)),
      Paint()
        ..color = color
        ..maskFilter = const MaskFilter.blur(BlurStyle.normal, 16),
    );
    canvas.restore();
  }

  @override
  bool shouldRepaint(_OuterShadowPainter old) =>
      old.radius != radius || old.color != color;
}

/// The colored light that rises behind the glass and says, at a glance,
/// whether traffic is flowing.
///
/// It only changes when the status changes. Between changes it is a still
/// image, so the glass above it never has to re-blur.
class StatusLight extends StatefulWidget {
  const StatusLight({super.key, required this.status});

  final LightStatus status;

  @override
  State<StatusLight> createState() => _StatusLightState();
}

class _LightLook {
  const _LightLook(this.color, this.horizon);

  /// Strongest color, reached at the bottom edge.
  final Color color;

  /// Where the light starts, as a fraction of the height from the top.
  final double horizon;

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is _LightLook && other.color == color && other.horizon == horizon;

  @override
  int get hashCode => Object.hash(color, horizon);
}

_LightLook _lookFor(LightStatus status, Brightness brightness) {
  final bool dark = brightness == Brightness.dark;
  switch (status) {
    case LightStatus.on:
      return _LightLook(
        dark ? const Color(0xFF1A4D3F) : const Color(0xFFC9EBDA),
        0.28,
      );
    case LightStatus.finding:
      return _LightLook(
        dark ? const Color(0xFF4D3816) : const Color(0xFFF2DFBC),
        0.36,
      );
    case LightStatus.blocked:
      return _LightLook(
        dark ? const Color(0xFF4D1F24) : const Color(0xFFF2CFD2),
        0.30,
      );
    case LightStatus.off:
      return _LightLook(
        dark ? const Color(0xFF262D40) : const Color(0xFFDDE2EC),
        0.46,
      );
  }
}

class _StatusLightState extends State<StatusLight>
    with SingleTickerProviderStateMixin {
  // Long enough to read as light changing, short enough not to lag the
  // status title, which changes at once.
  static const Duration _duration = Duration(milliseconds: 1600);

  late final AnimationController _controller = AnimationController(
    vsync: this,
    duration: _duration,
    value: 1,
  );

  _LightLook? _from;
  _LightLook? _to;
  Brightness? _brightness;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    final brightness = Theme.of(context).brightness;
    if (brightness != _brightness) {
      _brightness = brightness;
      final look = _lookFor(widget.status, brightness);
      _from = look;
      _to = look;
      _controller.value = 1;
    }
  }

  @override
  void didUpdateWidget(StatusLight oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.status == widget.status) return;
    final next = _lookFor(widget.status, _brightness ?? Brightness.dark);
    // Start from wherever the light is right now, so a quick second change
    // bends the animation instead of snapping back.
    _from = _currentLook();
    _to = next;
    if (MediaQuery.disableAnimationsOf(context)) {
      _controller.value = 1;
    } else {
      _controller.forward(from: 0);
    }
  }

  _LightLook _currentLook() {
    final t = Curves.easeInOutCubic.transform(_controller.value);
    return _LightLook(
      _oklabLerp(_from!.color, _to!.color, t),
      ui.lerpDouble(_from!.horizon, _to!.horizon, t)!,
    );
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final p = ChoriTheme.paletteOf(context);
    return RepaintBoundary(
      child: ClipRect(
        clipBehavior: Clip.hardEdge,
        child: CustomPaint(
          size: Size.infinite,
          painter: _StatusLightPainter(
            animation: _controller,
            base: p.canvas,
            from: _from!,
            to: _to!,
          ),
        ),
      ),
    );
  }
}

class _StatusLightPainter extends CustomPainter {
  _StatusLightPainter({
    required this.animation,
    required this.base,
    required this.from,
    required this.to,
  }) : super(repaint: animation);

  final Animation<double> animation;
  final Color base;
  final _LightLook from;
  final _LightLook to;

  // Enough stops that the eased curve reads as one smooth ramp. The engine
  // dithers gradients itself, so no grain is needed on top.
  static const int _stops = 24;

  @override
  void paint(Canvas canvas, Size size) {
    if (size.isEmpty) return;

    final double raw = animation.value;
    final double t = Curves.easeInOutCubic.transform(raw);

    // The light dips while it changes color, then blooms into the new one,
    // so the two colors never sit on screen as a muddy mix.
    final bool changingColor = from.color != to.color;
    final double bloom = changingColor ? 1 - 0.42 * math.sin(math.pi * raw) : 1;

    final Color color = Color.lerp(
      base,
      _oklabLerp(from.color, to.color, t),
      bloom,
    )!;
    final double horizon = ui.lerpDouble(from.horizon, to.horizon, t)!
        .clamp(0.0, 1.0);

    // Overdraw by 1px inside the hard-clipped RepaintBoundary with AA off so
    // fractional DPI/window dimensions never expose a 1px seam along the edges.
    final overdraw = Rect.fromLTRB(-1, -1, size.width + 1, size.height + 1);
    if (horizon >= 1.0) {
      canvas.drawRect(
        overdraw,
        Paint()
          ..isAntiAlias = false
          ..color = base,
      );
      return;
    }

    final full = Offset.zero & size;
    final colors = <Color>[];
    final stops = <double>[];
    if (horizon > 0) {
      colors.add(base);
      stops.add(0.0);
    }
    for (int i = 0; i <= _stops; i++) {
      final double s = i / _stops;
      // Smoothstep: no visible start line, no flat band at the bottom.
      final double k = math.pow(s * s * (3 - 2 * s), 1.15).toDouble();
      colors.add(Color.lerp(base, color, k)!);
      stops.add(horizon + (1.0 - horizon) * s);
    }
    canvas.drawRect(
      overdraw,
      Paint()
        ..isAntiAlias = false
        ..shader = LinearGradient(
          begin: Alignment.topCenter,
          end: Alignment.bottomCenter,
          colors: colors,
          stops: stops,
          tileMode: TileMode.clamp,
        ).createShader(full),
    );
  }

  @override
  bool shouldRepaint(_StatusLightPainter old) =>
      old.base != base || old.from != from || old.to != to;
}

/// Mixes two colors in OKLab, which keeps the in-between hues clean
/// (mint to amber passes through a clear olive, not grey mud).
Color _oklabLerp(Color a, Color b, double t) {
  if (t <= 0) return a;
  if (t >= 1) return b;
  final la = _toOklab(a);
  final lb = _toOklab(b);
  return _fromOklab(
    la[0] + (lb[0] - la[0]) * t,
    la[1] + (lb[1] - la[1]) * t,
    la[2] + (lb[2] - la[2]) * t,
    a.a + (b.a - a.a) * t,
  );
}

double _toLinear(double c) =>
    c <= 0.04045 ? c / 12.92 : math.pow((c + 0.055) / 1.055, 2.4).toDouble();

double _toSrgb(double c) {
  final v = c <= 0.0031308
      ? 12.92 * c
      : 1.055 * math.pow(c, 1 / 2.4).toDouble() - 0.055;
  return v.clamp(0.0, 1.0);
}

double _cbrt(double x) =>
    x < 0 ? -math.pow(-x, 1 / 3).toDouble() : math.pow(x, 1 / 3).toDouble();

List<double> _toOklab(Color c) {
  final r = _toLinear(c.r), g = _toLinear(c.g), b = _toLinear(c.b);
  final l = _cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
  final m = _cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
  final s = _cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  return [
    0.2104542553 * l + 0.7936177850 * m - 0.0040720468 * s,
    1.9779984951 * l - 2.4285922050 * m + 0.4505937099 * s,
    0.0259040371 * l + 0.7827717662 * m - 0.8086757660 * s,
  ];
}

Color _fromOklab(double lightness, double a, double b, double alpha) {
  final l = math.pow(lightness + 0.3963377774 * a + 0.2158037573 * b, 3);
  final m = math.pow(lightness - 0.1055613458 * a - 0.0638541728 * b, 3);
  final s = math.pow(lightness - 0.0894841775 * a - 1.2914855480 * b, 3);
  final r = 4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s;
  final g = -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s;
  final bl = -0.0041960863 * l - 0.7034186147 * m + 1.7076147010 * s;
  return Color.from(
    alpha: alpha,
    red: _toSrgb(r),
    green: _toSrgb(g),
    blue: _toSrgb(bl),
  );
}

/// Reports its child's laid-out size so scrolling content can clear a floating
/// glass header regardless of text scaling or header wrapping.
class MeasureSize extends SingleChildRenderObjectWidget {
  const MeasureSize({super.key, required this.onChange, required super.child});

  final ValueChanged<Size> onChange;

  @override
  RenderObject createRenderObject(BuildContext context) =>
      _RenderMeasureSize(onChange);

  @override
  void updateRenderObject(
    BuildContext context,
    _RenderMeasureSize renderObject,
  ) {
    renderObject.onChange = onChange;
  }
}

class _RenderMeasureSize extends RenderProxyBox {
  _RenderMeasureSize(this.onChange);

  ValueChanged<Size> onChange;
  Size? _reported;

  @override
  void performLayout() {
    super.performLayout();
    final measured = size;
    if (measured == _reported) return;
    _reported = measured;
    WidgetsBinding.instance.addPostFrameCallback((_) => onChange(measured));
  }
}
