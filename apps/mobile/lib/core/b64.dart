import 'dart:convert';
import 'dart:typed_data';

/// base64url without padding (the form the desktop and relay use).
String b64urlEncode(List<int> bytes) => base64Url.encode(bytes).replaceAll('=', '');

/// Returns null when [s] is not valid base64url.
Uint8List? b64urlDecode(String s) {
  if (!RegExp(r'^[A-Za-z0-9_-]*$').hasMatch(s)) return null;
  final pad = (4 - s.length % 4) % 4;
  if (pad == 3) return null;
  try {
    return base64Url.decode(s + '=' * pad);
  } on FormatException {
    return null;
  }
}

String hexOf(List<int> bytes) =>
    bytes.map((b) => b.toRadixString(16).padLeft(2, '0')).join();

Uint8List hexDecode(String hex) {
  final out = Uint8List(hex.length ~/ 2);
  for (var i = 0; i < out.length; i++) {
    out[i] = int.parse(hex.substring(i * 2, i * 2 + 2), radix: 16);
  }
  return out;
}

Object? jsonDecodeUtf8(List<int> bytes) => jsonDecode(utf8.decode(bytes));
