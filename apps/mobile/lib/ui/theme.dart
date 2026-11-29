import 'package:flutter/foundation.dart';
import 'package:material_ui/material_ui.dart';

// Design tokens (docs/design/mobile-control-plane.md「视觉规范」). Pages read colours from
// [NomiColors] (a ThemeExtension, tuned per brightness), text from [NomiType], and sizes from
// [Space] / [Radii] / [Motion] / [IconSizes]. No page hard-codes a colour or a magic number.

/// Fixed brand colours (docs/BRAND.md §5); the logo's own colours never follow the theme.
abstract final class BrandColors {
  /// Cream tile behind the Nomi mark (app-icon plate, Nomi agent tile).
  static const cream = Color(0xFFFCEFE1);
}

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

/// Colour palette: warm cream-peach paper, deep-brown ink, one vivid orange accent. Green /
/// red are semantic only (online dot, destructive rows, error notice), never decoration.
@immutable
class NomiColors extends ThemeExtension<NomiColors> {
  const NomiColors({
    required this.bgTop,
    required this.bgBottom,
    required this.glow,
    required this.bg,
    required this.surface,
    required this.surfaceMuted,
    required this.surfaceSunken,
    required this.bubble,
    required this.text,
    required this.textSecondary,
    required this.textTertiary,
    required this.separator,
    required this.border,
    required this.accent,
    required this.accentEnd,
    required this.onAccent,
    required this.accentSoft,
    required this.accentText,
    required this.brand,
    required this.onBrand,
    required this.success,
    required this.warning,
    required this.danger,
    required this.dangerSoft,
    required this.shadow,
    required this.skeleton,
  });

  final Color bgTop; // page gradient, top
  final Color bgBottom; // page gradient, bottom
  final Color glow; // soft light bands over the gradient
  final Color bg; // solid page colour (gradient average)
  final Color surface; // cards, sheets, composer
  final Color surfaceMuted; // chips, icon tiles, pressed rows
  final Color surfaceSunken; // code blocks, tool output, metric tiles
  final Color bubble; // the user message bubble
  final Color text;
  final Color textSecondary;
  final Color textTertiary;
  final Color separator;
  final Color border;
  final Color accent; // vivid orange: emphasis, selection, gradient primary
  final Color accentEnd; // second stop of the orange gradient
  final Color onAccent;
  final Color accentSoft; // tinted backgrounds (icon tiles, approval)
  final Color accentText; // orange text on light surfaces
  final Color brand; // deep brown pill buttons, selected tab
  final Color onBrand; // text on [brand]
  final Color success;
  final Color warning;
  final Color danger;
  final Color dangerSoft;
  final Color shadow; // warm soft card shadow
  final Color skeleton;

  /// Top-to-bottom page wash.
  LinearGradient get page =>
      LinearGradient(begin: Alignment.topCenter, end: Alignment.bottomCenter, colors: [bgTop, bgBottom]);

  /// The orange primary-button gradient.
  LinearGradient get accentGradient =>
      LinearGradient(begin: Alignment.centerLeft, end: Alignment.centerRight, colors: [accent, accentEnd]);

  /// Soft warm shadow for cards: wide blur, no hard edge.
  List<BoxShadow> get cardShadow => [
    BoxShadow(color: shadow, blurRadius: 24, spreadRadius: -7, offset: const Offset(0, 8)),
  ];

  static const light = NomiColors(
    bgTop: Color(0xFFFDEADB),
    bgBottom: Color(0xFFFDF4EC),
    glow: Color(0x8CFFFFFF),
    bg: Color(0xFFFDF0E6),
    surface: Color(0xFFFFFFFF),
    surfaceMuted: Color(0xFFFBEEE4),
    surfaceSunken: Color(0xFFFBF3ED),
    bubble: Color(0xFFFFE4D0),
    text: Color(0xFF2B1D18),
    textSecondary: Color(0xFF8A766C),
    textTertiary: Color(0xFFB9A79D),
    separator: Color(0xFFF3E7DE),
    border: Color(0xFFEDDCCF),
    accent: Color(0xFFF47B2A),
    accentEnd: Color(0xFFFFA24D),
    onAccent: Color(0xFFFFFFFF),
    accentSoft: Color(0xFFFFEADB),
    accentText: Color(0xFFDB6418),
    brand: Color(0xFF4A2A20),
    onBrand: Color(0xFFFFFFFF),
    success: Color(0xFF2EAA5C),
    warning: Color(0xFFE39A2E),
    danger: Color(0xFFE0483E),
    dangerSoft: Color(0xFFFDE9E5),
    shadow: Color(0x1FB0643A),
    skeleton: Color(0xFFF6E6DA),
  );

  static const dark = NomiColors(
    bgTop: Color(0xFF2A1C16),
    bgBottom: Color(0xFF16100D),
    glow: Color(0x0DFFFFFF),
    bg: Color(0xFF1D1511),
    surface: Color(0xFF2A201B),
    surfaceMuted: Color(0xFF342822),
    surfaceSunken: Color(0xFF221A16),
    bubble: Color(0xFF4A2F22),
    text: Color(0xFFF7EDE6),
    textSecondary: Color(0xFFBDA89B),
    textTertiary: Color(0xFF86736A),
    separator: Color(0xFF3A2D26),
    border: Color(0xFF4A3A31),
    accent: Color(0xFFF68A45),
    accentEnd: Color(0xFFFFAA62),
    onAccent: Color(0xFFFFFFFF),
    accentSoft: Color(0xFF46291A),
    accentText: Color(0xFFFFA468),
    brand: Color(0xFFF3E2D5),
    onBrand: Color(0xFF3A2219),
    success: Color(0xFF3DC173),
    warning: Color(0xFFF0B04E),
    danger: Color(0xFFF06A5E),
    dangerSoft: Color(0xFF3E221D),
    shadow: Color(0x66000000),
    skeleton: Color(0xFF342822),
  );

  @override
  NomiColors copyWith() => this;

  @override
  NomiColors lerp(NomiColors? other, double t) {
    if (other == null) return this;
    Color l(Color a, Color b) => Color.lerp(a, b, t)!;
    return NomiColors(
      bgTop: l(bgTop, other.bgTop),
      bgBottom: l(bgBottom, other.bgBottom),
      glow: l(glow, other.glow),
      bg: l(bg, other.bg),
      surface: l(surface, other.surface),
      surfaceMuted: l(surfaceMuted, other.surfaceMuted),
      surfaceSunken: l(surfaceSunken, other.surfaceSunken),
      bubble: l(bubble, other.bubble),
      text: l(text, other.text),
      textSecondary: l(textSecondary, other.textSecondary),
      textTertiary: l(textTertiary, other.textTertiary),
      separator: l(separator, other.separator),
      border: l(border, other.border),
      accent: l(accent, other.accent),
      accentEnd: l(accentEnd, other.accentEnd),
      onAccent: l(onAccent, other.onAccent),
      accentSoft: l(accentSoft, other.accentSoft),
      accentText: l(accentText, other.accentText),
      brand: l(brand, other.brand),
      onBrand: l(onBrand, other.onBrand),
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
  TextStyle get mono =>
      TextStyle(fontFamily: monoFamily, fontFamilyFallback: cjk, fontSize: 13, height: 1.5, color: c.text);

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
    onSecondary: c.surface,
    error: c.danger,
    onError: c.onAccent,
    surface: c.surface,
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
    canvasColor: c.bg,
    fontFamilyFallback: t.cjk,
    highlightColor: c.text.withValues(alpha: 0.04),
    splashColor: c.text.withValues(alpha: 0.06),
    dividerTheme: DividerThemeData(color: c.separator, space: Sizes.hairline, thickness: Sizes.hairline),
    iconTheme: IconThemeData(color: c.text, size: IconSizes.lg),
    appBarTheme: AppBarTheme(
      backgroundColor: Colors.transparent,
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
        backgroundColor: c.brand,
        foregroundColor: c.onBrand,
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
        backgroundColor: c.surface,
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
      backgroundColor: c.brand,
      contentTextStyle: t.callout.copyWith(color: c.onBrand),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(Radii.md)),
      elevation: 0,
    ),
  );
}
