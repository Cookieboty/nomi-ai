import 'package:material_ui/material_ui.dart';

/// Monochrome plus one accent (principle 3). The accent marks only what needs the user: the
/// needs-you dot, the primary button and send.
const accent = Color(0xFF3B5BDB);

ThemeData buildTheme(Brightness b) {
  final dark = b == Brightness.dark;
  final fg = dark ? const Color(0xFFEDEDED) : const Color(0xFF111111);
  final bg = dark ? const Color(0xFF0E0E0E) : Colors.white;
  final muted = dark ? const Color(0xFF9A9A9A) : const Color(0xFF6B6B6B);
  final line = dark ? const Color(0xFF2A2A2A) : const Color(0xFFE6E6E6);
  final bubble = dark ? const Color(0xFF1E1E1E) : const Color(0xFFF2F2F2);
  final scheme = ColorScheme(
    brightness: b,
    primary: accent,
    onPrimary: Colors.white,
    secondary: fg,
    onSecondary: bg,
    error: dark ? const Color(0xFFFF6B6B) : const Color(0xFFC92A2A),
    onError: Colors.white,
    surface: bg,
    onSurface: fg,
    onSurfaceVariant: muted,
    outline: line,
    outlineVariant: line,
    surfaceContainerHighest: bubble,
  );
  return ThemeData(
    useMaterial3: true,
    colorScheme: scheme,
    scaffoldBackgroundColor: bg,
    fontFamily: 'Roboto',
    fontFamilyFallback: const ['Noto Sans CJK SC', 'PingFang SC', 'sans-serif'],
    dividerTheme: DividerThemeData(color: line, space: 1, thickness: 1),
    appBarTheme: AppBarTheme(
      backgroundColor: bg,
      foregroundColor: fg,
      elevation: 0,
      scrolledUnderElevation: 0,
      surfaceTintColor: Colors.transparent,
    ),
    textTheme: TextTheme(
      titleMedium: TextStyle(fontSize: 17, fontWeight: FontWeight.w600, color: fg),
      bodyLarge: TextStyle(fontSize: 16, height: 1.45, color: fg),
      bodyMedium: TextStyle(fontSize: 15, height: 1.4, color: fg),
      bodySmall: TextStyle(fontSize: 13, height: 1.3, color: muted),
      labelLarge: const TextStyle(fontSize: 15, fontWeight: FontWeight.w600),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(minimumSize: const Size(64, 48), shape: const StadiumBorder()),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: OutlinedButton.styleFrom(
          minimumSize: const Size(64, 48), foregroundColor: fg, side: BorderSide(color: muted), shape: const StadiumBorder()),
    ),
    textButtonTheme: TextButtonThemeData(style: TextButton.styleFrom(foregroundColor: fg, minimumSize: const Size(48, 44))),
  );
}
