import 'package:flutter/foundation.dart';
import 'package:material_ui/material_ui.dart';

// Design tokens (docs/design/mobile-control-plane.md「视觉规范」). Pages read colours from
// [NomiColors] (a ThemeExtension, tuned per brightness), text from [NomiType], and sizes from
// [Space] / [Radii] / [Motion] / [IconSizes]. No page hard-codes a colour or a magic number.

/// 4/8 grid.
abstract final class Space {
  static const double x1 = 4;
  static const double x2 = 8;
  static const double x3 = 12;
  static const double x4 = 16;
  static const double x5 = 20;
  static const double x6 = 24;
  static const double x8 = 32;
  static const double x10 = 40;
  static const double x12 = 48;
  static const double x16 = 64;

  /// Horizontal page inset.
  static const double page = x4;
}

abstract final class Radii {
  static const double xs = 6;
  static const double sm = 10;
  static const double md = 14;
  static const double lg = 20;
  static const double xl = 26;
  static const double pill = 999;
}

abstract final class Motion {
  static const fast = Duration(milliseconds: 120);
  static const normal = Duration(milliseconds: 200);
  static const slow = Duration(milliseconds: 320);
  static const curve = Curves.easeOutCubic;
}

abstract final class IconSizes {
  static const double sm = 16;
  static const double md = 20;
  static const double lg = 24;
}

abstract final class Sizes {
  static const double avatar = 44;
  static const double rowMin = 72;
  static const double groupedRow = 50;
  static const double button = 50;
  static const double buttonSm = 40;
  static const double composerAction = 36;
  static const double hairline = 0.5;
}

/// Colour palette. One accent (iris); success/warning/danger are semantic only (status dot,
/// destructive rows, error banner), never decoration.
@immutable
class NomiColors extends ThemeExtension<NomiColors> {
  const NomiColors({
    required this.bg,
    required this.bgGrouped,
    required this.surface,
    required this.surfaceMuted,
    required this.surfaceSunken,
    required this.text,
    required this.textSecondary,
    required this.textTertiary,
    required this.separator,
    required this.border,
    required this.accent,
    required this.onAccent,
    required this.accentSoft,
    required this.accentText,
    required this.success,
    required this.warning,
    required this.danger,
    required this.dangerSoft,
    required this.shadow,
    required this.skeleton,
  });

  final Color bg; // plain screens
  final Color bgGrouped; // grouped lists (settings)
  final Color surface; // cards, grouped rows, sheets
  final Color surfaceMuted; // user bubble, composer, chips
  final Color surfaceSunken; // code blocks, tool output
  final Color text;
  final Color textSecondary;
  final Color textTertiary;
  final Color separator;
  final Color border;
  final Color accent;
  final Color onAccent;
  final Color accentSoft;
  final Color accentText;
  final Color success;
  final Color warning;
  final Color danger;
  final Color dangerSoft;
  final Color shadow;
  final Color skeleton;

  static const light = NomiColors(
    bg: Color(0xFFFFFFFF),
    bgGrouped: Color(0xFFF2F2F7),
    surface: Color(0xFFFFFFFF),
    surfaceMuted: Color(0xFFF3F3F6),
    surfaceSunken: Color(0xFFF6F6F8),
    text: Color(0xFF111114),
    textSecondary: Color(0xFF6B6B76),
    textTertiary: Color(0xFFA2A2AC),
    separator: Color(0xFFE6E6EB),
    border: Color(0xFFDCDCE3),
    accent: Color(0xFF5B5BD6),
    onAccent: Color(0xFFFFFFFF),
    accentSoft: Color(0xFFEEEEFC),
    accentText: Color(0xFF4A4AC4),
    success: Color(0xFF2FA66A),
    warning: Color(0xFFD9822B),
    danger: Color(0xFFD93F3F),
    dangerSoft: Color(0xFFFDEEEE),
    shadow: Color(0x1A16162B),
    skeleton: Color(0xFFEDEDF1),
  );

  static const dark = NomiColors(
    bg: Color(0xFF0C0C0E),
    bgGrouped: Color(0xFF0C0C0E),
    surface: Color(0xFF1A1A1E),
    surfaceMuted: Color(0xFF202025),
    surfaceSunken: Color(0xFF16161A),
    text: Color(0xFFF2F2F5),
    textSecondary: Color(0xFFA3A3AE),
    textTertiary: Color(0xFF6E6E7A),
    separator: Color(0xFF26262C),
    border: Color(0xFF33333B),
    accent: Color(0xFF7B7BEA),
    onAccent: Color(0xFFFFFFFF),
    accentSoft: Color(0xFF24243F),
    accentText: Color(0xFF9D9DF5),
    success: Color(0xFF3DBE7E),
    warning: Color(0xFFE8A04E),
    danger: Color(0xFFF06464),
    dangerSoft: Color(0xFF2E1A1C),
    shadow: Color(0x66000000),
    skeleton: Color(0xFF1F1F24),
  );

  @override
  NomiColors copyWith() => this;

  @override
  NomiColors lerp(NomiColors? other, double t) {
    if (other == null) return this;
    Color l(Color a, Color b) => Color.lerp(a, b, t)!;
    return NomiColors(
      bg: l(bg, other.bg),
      bgGrouped: l(bgGrouped, other.bgGrouped),
      surface: l(surface, other.surface),
      surfaceMuted: l(surfaceMuted, other.surfaceMuted),
      surfaceSunken: l(surfaceSunken, other.surfaceSunken),
      text: l(text, other.text),
      textSecondary: l(textSecondary, other.textSecondary),
      textTertiary: l(textTertiary, other.textTertiary),
      separator: l(separator, other.separator),
      border: l(border, other.border),
      accent: l(accent, other.accent),
      onAccent: l(onAccent, other.onAccent),
      accentSoft: l(accentSoft, other.accentSoft),
      accentText: l(accentText, other.accentText),
      success: l(success, other.success),
      warning: l(warning, other.warning),
      danger: l(danger, other.danger),
      dangerSoft: l(dangerSoft, other.dangerSoft),
      shadow: l(shadow, other.shadow),
      skeleton: l(skeleton, other.skeleton),
    );
  }
}

/// Type scale (logical px, line height as a ratio). CJK needs ~1.5 for body text.
@immutable
class NomiType extends ThemeExtension<NomiType> {
  const NomiType(this.c, {this.family, this.monoFamily = 'monospace', this.cjk = androidCjk});
  final NomiColors c;

  /// CJK fallbacks, the platform's own first (a missing family early in the list can shadow
  /// a later one).
  final List<String> cjk;
  static const appleCjk = ['PingFang SC', 'Hiragino Sans GB', 'Noto Sans SC'];
  static const androidCjk = ['Noto Sans SC', 'Noto Sans CJK SC', 'Source Han Sans SC'];

  /// The platform's UI family (Roboto on Android, the system font on iOS); CJK falls back to
  /// PingFang SC / Noto Sans SC.
  final String? family;
  final String monoFamily;


  TextStyle _s(double size, double height, FontWeight w, Color color, {double spacing = 0}) => TextStyle(
        fontFamily: family,
        fontSize: size,
        height: height,
        fontWeight: w,
        color: color,
        letterSpacing: spacing,
        fontFamilyFallback: cjk,
        leadingDistribution: TextLeadingDistribution.even,
      );

  TextStyle get display => _s(30, 1.2, FontWeight.w700, c.text, spacing: -0.4);
  TextStyle get title => _s(22, 1.27, FontWeight.w700, c.text, spacing: -0.2);
  TextStyle get headline => _s(17, 1.35, FontWeight.w600, c.text, spacing: -0.1);
  TextStyle get body => _s(16, 1.55, FontWeight.w400, c.text);
  TextStyle get bodyStrong => _s(16, 1.4, FontWeight.w600, c.text);
  TextStyle get rowTitle => _s(16, 1.35, FontWeight.w500, c.text);
  TextStyle get callout => _s(15, 1.45, FontWeight.w400, c.text);
  TextStyle get subhead => _s(14, 1.4, FontWeight.w400, c.textSecondary);
  TextStyle get footnote => _s(13, 1.35, FontWeight.w400, c.textSecondary);
  TextStyle get caption => _s(12, 1.3, FontWeight.w500, c.textTertiary, spacing: 0.1);
  TextStyle get label => _s(15, 1.2, FontWeight.w600, c.text);
  TextStyle get mono => TextStyle(
        fontFamily: monoFamily,
        fontFamilyFallback: cjk,
        fontSize: 13,
        height: 1.5,
        color: c.text,
      );

  @override
  NomiType copyWith() => this;
  @override
  NomiType lerp(NomiType? other, double t) =>
      other == null ? this : NomiType(c.lerp(other.c, t), family: family, monoFamily: monoFamily, cjk: cjk);
}

extension NomiTheme on BuildContext {
  NomiColors get colors => Theme.of(this).extension<NomiColors>()!;
  NomiType get type => Theme.of(this).extension<NomiType>()!;
}

ThemeData buildTheme(Brightness b) {
  final c = b == Brightness.dark ? NomiColors.dark : NomiColors.light;
  final platform = defaultTargetPlatform;
  final apple = platform == TargetPlatform.iOS || platform == TargetPlatform.macOS;
  final t = NomiType(
    c,
    family: Typography.material2021(platform: platform).black.bodyMedium?.fontFamily,
    monoFamily: apple ? 'Menlo' : 'monospace',
    cjk: apple ? NomiType.appleCjk : NomiType.androidCjk,
  );
  final scheme = ColorScheme(
    brightness: b,
    primary: c.accent,
    onPrimary: c.onAccent,
    primaryContainer: c.accentSoft,
    onPrimaryContainer: c.accentText,
    secondary: c.text,
    onSecondary: c.bg,
    error: c.danger,
    onError: c.onAccent,
    surface: c.bg,
    onSurface: c.text,
    onSurfaceVariant: c.textSecondary,
    outline: c.border,
    outlineVariant: c.separator,
    surfaceContainerLowest: c.bg,
    surfaceContainerLow: c.surface,
    surfaceContainer: c.surface,
    surfaceContainerHigh: c.surface,
    surfaceContainerHighest: c.surfaceMuted,
    shadow: c.shadow,
  );
  final pill = RoundedRectangleBorder(borderRadius: BorderRadius.circular(Radii.pill));
  return ThemeData(
    useMaterial3: true,
    brightness: b,
    colorScheme: scheme,
    extensions: [c, t],
    scaffoldBackgroundColor: c.bg,
    fontFamilyFallback: t.cjk,
    highlightColor: c.text.withValues(alpha: 0.04),
    splashColor: c.text.withValues(alpha: 0.06),
    dividerTheme: DividerThemeData(color: c.separator, space: Sizes.hairline, thickness: Sizes.hairline),
    iconTheme: IconThemeData(color: c.text, size: IconSizes.lg),
    appBarTheme: AppBarTheme(
      backgroundColor: c.bg,
      foregroundColor: c.text,
      elevation: 0,
      scrolledUnderElevation: 0,
      surfaceTintColor: Colors.transparent,
      centerTitle: false,
      titleSpacing: Space.page,
      titleTextStyle: t.headline,
      iconTheme: IconThemeData(color: c.text, size: IconSizes.lg),
    ),
    textTheme: TextTheme(
      displaySmall: t.display,
      headlineSmall: t.title,
      titleLarge: t.title,
      titleMedium: t.headline,
      titleSmall: t.label,
      bodyLarge: t.body,
      bodyMedium: t.callout,
      bodySmall: t.footnote,
      labelLarge: t.label,
      labelMedium: t.footnote,
      labelSmall: t.caption,
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(
        backgroundColor: c.accent,
        foregroundColor: c.onAccent,
        disabledBackgroundColor: c.surfaceMuted,
        disabledForegroundColor: c.textTertiary,
        minimumSize: const Size(64, Sizes.button),
        padding: const EdgeInsets.symmetric(horizontal: Space.x6),
        textStyle: t.label,
        shape: pill,
        elevation: 0,
      ),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: OutlinedButton.styleFrom(
        foregroundColor: c.text,
        disabledForegroundColor: c.textTertiary,
        minimumSize: const Size(64, Sizes.button),
        padding: const EdgeInsets.symmetric(horizontal: Space.x6),
        textStyle: t.label,
        side: BorderSide(color: c.border),
        shape: pill,
      ),
    ),
    textButtonTheme: TextButtonThemeData(
      style: TextButton.styleFrom(
        foregroundColor: c.accentText,
        minimumSize: const Size(48, Space.x10),
        textStyle: t.label,
        shape: pill,
      ),
    ),
    iconButtonTheme: IconButtonThemeData(style: IconButton.styleFrom(foregroundColor: c.text)),
    inputDecorationTheme: InputDecorationTheme(
      hintStyle: t.body.copyWith(color: c.textTertiary),
      border: InputBorder.none,
      isDense: true,
    ),
    textSelectionTheme: TextSelectionThemeData(
      cursorColor: c.accent,
      selectionColor: c.accent.withValues(alpha: 0.25),
      selectionHandleColor: c.accent,
    ),
    progressIndicatorTheme: ProgressIndicatorThemeData(color: c.accent, linearTrackColor: c.surfaceMuted),
    dialogTheme: DialogThemeData(
      backgroundColor: c.surface,
      surfaceTintColor: Colors.transparent,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(Radii.lg)),
      titleTextStyle: t.headline,
      contentTextStyle: t.callout.copyWith(color: c.textSecondary),
    ),
    bottomSheetTheme: BottomSheetThemeData(
      backgroundColor: c.surface,
      surfaceTintColor: Colors.transparent,
      showDragHandle: true,
      dragHandleColor: c.border,
      shape: const RoundedRectangleBorder(borderRadius: BorderRadius.vertical(top: Radius.circular(Radii.xl))),
    ),
    snackBarTheme: SnackBarThemeData(
      behavior: SnackBarBehavior.floating,
      backgroundColor: c.text,
      contentTextStyle: t.callout.copyWith(color: c.bg),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(Radii.md)),
      elevation: 0,
    ),
  );
}
