/// Short-code pairing (supplement to nomi-phone://pair#). The code itself is not
/// authorization: the computer must confirm this phone before a token is issued.
const shortCodeAlphabet = '23456789ABCDEFGHJKLMNPQRSTUVWXYZ';
const shortCodeLen = 8;

/// Strips separators, uppercases, and accepts only the short-code alphabet.
String? normalizeShortCode(String raw) {
  final b = StringBuffer();
  for (final unit in raw.trim().toUpperCase().codeUnits) {
    final ch = String.fromCharCode(unit);
    if (ch == ' ' || ch == '-' || ch == '_') continue;
    if (!shortCodeAlphabet.contains(ch)) return null;
    b.write(ch);
  }
  if (b.length != shortCodeLen) return null;
  return b.toString();
}

/// Displays a canonical 8-character code as XXXX-XXXX.
String formatShortCode(String code) =>
    code.length == shortCodeLen ? '${code.substring(0, 4)}-${code.substring(4)}' : code;
