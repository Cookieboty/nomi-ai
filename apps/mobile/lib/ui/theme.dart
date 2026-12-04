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

/// 4/8 grid with fine 2/6/10/14 steps matching desktop spacing tokens.
abstract final class Space {
  static const double x0_5 = 2;
  static const double x1 = 4;
  static const double x1_5 = 6;
  static const double x2 = 8;
  static const double x2_5 = 10;
  static const double x3 = 12;
  static const double x3_5 = 14;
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

/// Motion tokens from the v2 artboard (`--ease-spring` / `--ease-fluid` / `--ease-press`
/// and the 110 / 180 / 300 / 520 ms steps). Colours stay on the desktop light / dark
/// palette; these curves only move things. Respect [MediaQuery.disableAnimationsOf].
abstract final class Motion {
  static const press = Duration(milliseconds: 110);
  static const fast = Duration(milliseconds: 180);
  static const normal = Duration(milliseconds: 300);
  static const slow = Duration(milliseconds: 520);
  /// CSS `cubic-bezier(0.22, 1.15, 0.36, 1)`.
  static const spring = Cubic(0.22, 1.15, 0.36, 1);
  /// CSS `cubic-bezier(0.32, 0.72, 0, 1)`.
  static const fluid = Cubic(0.32, 0.72, 0, 1);
  /// CSS `cubic-bezier(0.2, 0, 0, 1)`.
  static const pressCurve = Cubic(0.2, 0, 0, 1);
  /// Backward-compatible alias used by existing pages; same as [fluid].
  static const curve = fluid;
  static const pressScale = 0.965;

  static Duration of(BuildContext context, Duration d) =>
      MediaQuery.disableAnimationsOf(context) ? Duration.zero : d;
}

abstract final class IconSizes {
  static const double xs = 14;
  static const double sm = 16;
  static const double md = 18;
  static const double lg = 20;
  static const double xl = 24;
}

abstract final class Sizes {
  static const double avatar = 40;
  static const double rowMin = 72;
  static const double groupedRow = 48;
  static const double button = 48;
  static const double buttonSm = 38;
  static const double composerAction = 36;
  static const double hairline = 0.5;
}

/// Colour palette: the desktop's light / dark themes (near-white or neutral dark grey, black /
/// white text, one sunset-orange accent). Green / red are semantic only (online dot,
/// destructive rows, error notice), never decoration.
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
    required this.cardBorder,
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

  final Color bgTop; // page wash, top (flat: same as bg)
  final Color bgBottom; // page wash, bottom (flat: same as bg)
  final Color glow; // light bands over the page (transparent: the desktop has no app glow)
  final Color bg; // page colour (--cd-color-bg)
  final Color surface; // cards, sheets, composer
  final Color surfaceMuted; // chips, icon tiles, pressed rows
  final Color surfaceSunken; // code blocks, tool output, metric tiles
  final Color bubble; // the user message bubble
  final Color text;
  final Color textSecondary;
  final Color textTertiary;
  final Color separator;
  final Color border;
  final Color cardBorder; // subtle hairline facet border for cards and pills
  final Color accent; // sunset accent: emphasis, selection, primary buttons
  final Color accentEnd; // second stop of the accent fill (same as accent: flat like the desktop)
  final Color onAccent;
  final Color accentSoft; // tinted backgrounds (icon tiles, approval)
  final Color accentText; // accent text and links (--cd-color-accent-strong)
  final Color brand; // primary pill buttons, selected tab (desktop primary = accent)
  final Color onBrand; // text on [brand]
  final Color success;
  final Color warning;
  final Color danger;
  final Color dangerSoft;
  final Color shadow; // neutral card shadow (desktop shadow-md, large layer)
  final Color skeleton;

  /// Top-to-bottom page wash.
  LinearGradient get page =>
      LinearGradient(begin: Alignment.topCenter, end: Alignment.bottomCenter, colors: [bgTop, bgBottom]);

  /// The accent fill for primary pills (flat; kept as a gradient so callers stay unchanged).
  LinearGradient get accentGradient =>
      LinearGradient(begin: Alignment.centerLeft, end: Alignment.centerRight, colors: [accent, accentEnd]);

  /// Subtle near-surface shadow for list cards, chips and segmented controls.
  List<BoxShadow> get subtleShadow => [
    BoxShadow(
      color: shadow.withValues(alpha: shadow.a * 0.45),
      blurRadius: 8,
      offset: const Offset(0, 2),
    ),
  ];

  /// Neutral card shadow after the desktop's shadow-md (a tight layer plus a wide soft one),
  /// reserved for floating sheets, approval cards, and the composer pill.
  List<BoxShadow> get cardShadow => [
    BoxShadow(
      color: shadow.withValues(alpha: shadow.a * 0.55),
      blurRadius: 6,
      offset: const Offset(0, 2),
    ),
    BoxShadow(color: shadow, blurRadius: 24, spreadRadius: -6, offset: const Offset(0, 10)),
  ];

  // Desktop default optical themes (packages/ui/src/tokens.css): `alabaster` (light) and
  // `obsidian` (dark). Field ← token: bg ← bg, surface ← surface, surfaceMuted ← bg-subtle,
  // surfaceSunken ← surface-sunken, bubble ← user-msg, text / textSecondary / textTertiary ←
  // text / text-muted / text-subtle, separator ← border-subtle, border ← border, accent ← accent,
  // brand ← brand, onAccent / onBrand ← text-on-accent, accentSoft ← accent-soft,
  // accentText ← accent-strong, skeleton ← active.
  static const light = NomiColors(
    bgTop: Color(0xFFF5F4EF),
    bgBottom: Color(0xFFF5F4EF),
    glow: Color(0x00FFFFFF),
    bg: Color(0xFFF5F4EF),
    surface: Color(0xFFFAF9F5),
    surfaceMuted: Color(0xFFEEECE4),
    surfaceSunken: Color(0xFFF0EEE6),
    bubble: Color(0xFFEFEDE5),
    text: Color(0xFF262420),
    textSecondary: Color(0xFF5E5950),
    textTertiary: Color(0xFF7A7368),
    separator: Color(0xFFECE8DF),
    border: Color(0xFFE3DFD5),
    cardBorder: Color(0xFFE6E2D8),
    accent: Color(0xFFA84A2D),
    accentEnd: Color(0xFFA84A2D),
    onAccent: Color(0xFFFFFFFF),
    accentSoft: Color(0x1AA84A2D),
    accentText: Color(0xFF8F3F27),
    brand: Color(0xFFC45C3C),
    onBrand: Color(0xFFFFFFFF),
    success: Color(0xFF21734B),
    warning: Color(0xFF8F5A17),
    danger: Color(0xFFB8382F),
    dangerSoft: Color(0xFFFDEBE8),
    shadow: Color(0x14000000),
    skeleton: Color(0xFFE3DACB),
  );

  static const dark = NomiColors(
    bgTop: Color(0xFF09090B),
    bgBottom: Color(0xFF09090B),
    glow: Color(0x00FFFFFF),
    bg: Color(0xFF09090B),
    surface: Color(0xFF111114),
    surfaceMuted: Color(0xFF18181C),
    surfaceSunken: Color(0xFF0C0C0F),
    bubble: Color(0xFF1C1C21),
    text: Color(0xFFE6E6EB),
    textSecondary: Color(0xFFA8A8B3),
    textTertiary: Color(0xFF8E8E9A),
    separator: Color(0xFF19191F),
    border: Color(0xFF222228),
    cardBorder: Color(0xFF1F1F27),
    accent: Color(0xFF68A2FF),
    accentEnd: Color(0xFF68A2FF),
    onAccent: Color(0xFF091326),
    accentSoft: Color(0x2468A2FF),
    accentText: Color(0xFF8BB8FF),
    brand: Color(0xFF68A2FF),
    onBrand: Color(0xFF091326),
    success: Color(0xFF6CC59A),
    warning: Color(0xFFE5B567),
    danger: Color(0xFFF29A8E),
    dangerSoft: Color(0x24F29A8E),
    shadow: Color(0x6B000000),
    skeleton: Color(0xFF242833),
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
      cardBorder: l(cardBorder, other.cardBorder),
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

/// Type scale (logical px, line height as a ratio). Restrained weights (400/500/600)
/// aligned with the desktop optical typography.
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

  TextStyle get display => _s(26, 1.24, FontWeight.w600, c.text, spacing: -0.4);
  TextStyle get title => _s(20, 1.28, FontWeight.w600, c.text, spacing: -0.25);
  TextStyle get headline => _s(16, 1.35, FontWeight.w600, c.text, spacing: -0.15);
  TextStyle get body => _s(15, 1.60, FontWeight.w400, c.text);
  TextStyle get bodyStrong => _s(15, 1.45, FontWeight.w600, c.text);
  TextStyle get rowTitle => _s(15, 1.36, FontWeight.w500, c.text);
  TextStyle get callout => _s(14, 1.48, FontWeight.w400, c.text);
  TextStyle get subhead => _s(13.5, 1.42, FontWeight.w400, c.textSecondary);
  TextStyle get footnote => _s(12.5, 1.38, FontWeight.w400, c.textSecondary);
  TextStyle get caption => _s(11.5, 1.32, FontWeight.w500, c.textTertiary, spacing: 0.1);
  TextStyle get label => _s(14, 1.25, FontWeight.w600, c.text);
  TextStyle get mono =>
      TextStyle(fontFamily: monoFamily, fontFamilyFallback: cjk, fontSize: 13, height: 1.55, color: c.text);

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
      backgroundColor: c.text,
      contentTextStyle: t.callout.copyWith(color: c.bg),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(Radii.md)),
      elevation: 0,
    ),
  );
}
