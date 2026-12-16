import 'package:flutter/material.dart';

class ChoriPalette {
  const ChoriPalette({
    required this.canvas,
    required this.surface,
    required this.recessed,
    required this.border,
    required this.ink,
    required this.mutedInk,
    required this.subtleInk,
    required this.accent,
    required this.onAccent,
    required this.success,
    required this.warning,
    required this.danger,
  });

  /// Page background.
  final Color canvas;

  /// Cards, tiles, list containers.
  final Color surface;

  /// Raised controls: inputs, selected rows, secondary buttons.
  final Color recessed;

  /// Hairlines.
  final Color border;

  /// Primary text.
  final Color ink;

  /// Secondary text.
  final Color mutedInk;

  /// Meta text and quiet icons.
  final Color subtleInk;

  /// Selection and the primary action (an off-white on dark).
  final Color accent;
  final Color onAccent;

  /// Means one thing only: traffic is going through.
  final Color success;
  final Color warning;
  final Color danger;

  static const light = ChoriPalette(
    canvas: Color(0xFFF5F7FA),
    surface: Color(0xFFFFFFFF),
    recessed: Color(0xFFECEFF4),
    border: Color(0xFFDFE3EA),
    ink: Color(0xFF111827),
    mutedInk: Color(0xFF4B5565),
    subtleInk: Color(0xFF5F687A),
    accent: Color(0xFF111827),
    onAccent: Color(0xFFFFFFFF),
    success: Color(0xFF0F7A52),
    warning: Color(0xFF8A5300),
    danger: Color(0xFFC81E1E),
  );

  static const dark = ChoriPalette(
    canvas: Color(0xFF0B0D14),
    surface: Color(0xFF11141C),
    recessed: Color(0xFF1A1E28),
    border: Color(0xFF1F232D),
    ink: Color(0xFFEEF0F5),
    mutedInk: Color(0xFFA3A9B8),
    subtleInk: Color(0xFF8A92A6),
    accent: Color(0xFFEEF0F5),
    onAccent: Color(0xFF0B0D14),
    success: Color(0xFF6BE3A4),
    warning: Color(0xFFF2B45A),
    danger: Color(0xFFFF7A7F),
  );
}

/// Monospace stack for figures (speeds, pings, ports, addresses).
const List<String> kChoriMonoFallback = [
  'Cascadia Mono',
  'Consolas',
  'Menlo',
  'monospace',
];

TextStyle choriMono(TextStyle? base) {
  return (base ?? const TextStyle()).copyWith(
    fontFamily: 'Cascadia Mono',
    fontFamilyFallback: kChoriMonoFallback,
    fontFeatures: const [FontFeature.tabularFigures()],
  );
}

class ChoriTheme {
  static ThemeData build(Brightness brightness) {
    final p = brightness == Brightness.dark
        ? ChoriPalette.dark
        : ChoriPalette.light;
    final scheme = ColorScheme(
      brightness: brightness,
      primary: p.accent,
      onPrimary: p.onAccent,
      secondary: p.ink,
      onSecondary: p.surface,
      error: p.danger,
      onError: p.canvas,
      surface: p.surface,
      onSurface: p.ink,
      surfaceContainerHighest: p.recessed,
      outline: p.border,
    );

    final base = ThemeData(
      useMaterial3: true,
      brightness: brightness,
      colorScheme: scheme,
    );
    final text = base.textTheme.apply(bodyColor: p.ink, displayColor: p.ink);

    return base.copyWith(
      scaffoldBackgroundColor: p.canvas,
      dividerColor: p.border,
      textTheme: text,
      splashFactory: InkSparkle.splashFactory,
      cardTheme: CardThemeData(
        color: p.surface,
        elevation: 0,
        margin: EdgeInsets.zero,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(14),
          side: BorderSide(color: p.border),
        ),
      ),
      popupMenuTheme: PopupMenuThemeData(
        color: p.surface,
        elevation: 8,
        shadowColor: Colors.black54,
        mouseCursor: WidgetStateMouseCursor.clickable,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
          side: BorderSide(color: p.border),
        ),
        textStyle: text.bodyMedium?.copyWith(color: p.ink),
      ),
      tooltipTheme: TooltipThemeData(
        decoration: BoxDecoration(
          color: p.recessed,
          borderRadius: BorderRadius.circular(8),
          border: Border.all(color: p.border),
        ),
        textStyle: text.bodySmall?.copyWith(color: p.ink),
      ),
      snackBarTheme: SnackBarThemeData(
        backgroundColor: p.recessed,
        contentTextStyle: text.bodyMedium?.copyWith(color: p.ink),
        behavior: SnackBarBehavior.floating,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
          side: BorderSide(color: p.border),
        ),
      ),
      switchTheme: SwitchThemeData(
        mouseCursor: WidgetStateMouseCursor.clickable,
        thumbColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.selected) ? p.onAccent : p.mutedInk,
        ),
        trackColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.selected) ? p.accent : p.recessed,
        ),
        trackOutlineColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.selected) ? p.accent : p.border,
        ),
      ),
      checkboxTheme: const CheckboxThemeData(
        mouseCursor: WidgetStateMouseCursor.clickable,
      ),
      listTileTheme: const ListTileThemeData(
        mouseCursor: WidgetStateMouseCursor.clickable,
      ),
      progressIndicatorTheme: ProgressIndicatorThemeData(
        color: p.ink,
        linearTrackColor: p.recessed,
      ),
      inputDecorationTheme: InputDecorationTheme(
        filled: true,
        fillColor: p.recessed,
        isDense: true,
        contentPadding: const EdgeInsets.symmetric(
          horizontal: 12,
          vertical: 12,
        ),
        hintStyle: text.bodyMedium?.copyWith(color: p.subtleInk),
        border: OutlineInputBorder(
          borderRadius: BorderRadius.circular(8),
          borderSide: BorderSide(color: p.border),
        ),
        enabledBorder: OutlineInputBorder(
          borderRadius: BorderRadius.circular(8),
          borderSide: BorderSide(color: p.border),
        ),
        focusedBorder: OutlineInputBorder(
          borderRadius: BorderRadius.circular(8),
          borderSide: BorderSide(color: p.ink, width: 1.5),
        ),
      ),
      elevatedButtonTheme: ElevatedButtonThemeData(
        style: ElevatedButton.styleFrom(
          minimumSize: const Size(44, 44),
          elevation: 0,
          backgroundColor: p.accent,
          foregroundColor: p.onAccent,
          enabledMouseCursor: SystemMouseCursors.click,
          disabledMouseCursor: SystemMouseCursors.basic,
          textStyle: text.titleSmall?.copyWith(fontWeight: FontWeight.w600),
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(10),
          ),
        ),
      ),
      outlinedButtonTheme: OutlinedButtonThemeData(
        style: OutlinedButton.styleFrom(
          minimumSize: const Size(44, 44),
          backgroundColor: p.recessed,
          side: BorderSide(color: p.border),
          foregroundColor: p.ink,
          enabledMouseCursor: SystemMouseCursors.click,
          disabledMouseCursor: SystemMouseCursors.basic,
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(10),
          ),
        ),
      ),
      textButtonTheme: TextButtonThemeData(
        style: TextButton.styleFrom(
          minimumSize: const Size(44, 44),
          foregroundColor: p.ink,
          enabledMouseCursor: SystemMouseCursors.click,
          disabledMouseCursor: SystemMouseCursors.basic,
        ),
      ),
      iconButtonTheme: IconButtonThemeData(
        style: IconButton.styleFrom(
          enabledMouseCursor: SystemMouseCursors.click,
          disabledMouseCursor: SystemMouseCursors.basic,
        ),
      ),
      segmentedButtonTheme: SegmentedButtonThemeData(
        style: SegmentedButton.styleFrom(
          enabledMouseCursor: SystemMouseCursors.click,
          disabledMouseCursor: SystemMouseCursors.basic,
        ),
      ),
    );
  }

  static ChoriPalette paletteOf(BuildContext context) {
    return Theme.of(context).brightness == Brightness.dark
        ? ChoriPalette.dark
        : ChoriPalette.light;
  }
}
