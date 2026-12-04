// Certificate pinning: pin = lowercase hex SHA-256 of the leaf certificate's SubjectPublicKeyInfo DER,
// the same value as the desktop's TLSPin and the pairing link's tls.spkiSha256.

import 'dart:typed_data';

import 'package:cryptography/dart.dart';

import 'b64.dart';

/// Extracts the SubjectPublicKeyInfo element (tag + length + body) from an X.509 certificate DER.
/// Returns null for anything that does not parse.
Uint8List? spkiOf(Uint8List der) {
  try {
    final cert = _Der(der, 0);
    if (cert.tag != 0x30) return null;
    final tbs = _Der(der, cert.bodyStart);
    if (tbs.tag != 0x30) return null;
    var p = tbs.bodyStart;
    var el = _Der(der, p);
    if (el.tag == 0xa0) {
      // [0] EXPLICIT version
      p = el.end;
      el = _Der(der, p);
    }
    // serialNumber, signature, issuer, validity, subject, then subjectPublicKeyInfo
    for (var i = 0; i < 5; i++) {
      p = el.end;
      el = _Der(der, p);
    }
    if (el.tag != 0x30 || el.end > tbs.end) return null;
    return Uint8List.sublistView(der, el.start, el.end);
  } on RangeError {
    return null;
  } on FormatException {
    return null;
  }
}

/// SHA-256(SPKI) as lowercase hex, or '' when the certificate does not parse.
String spkiSha256Hex(Uint8List certDer) {
  final spki = spkiOf(certDer);
  if (spki == null) return '';
  return hexOf(const DartSha256().hashSync(spki).bytes);
}

/// Constant-time string comparison (pins are public, but there is no reason to leak timing).
bool pinEquals(String a, String b) {
  if (a.length != b.length) return false;
  var diff = 0;
  for (var i = 0; i < a.length; i++) {
    diff |= a.codeUnitAt(i) ^ b.codeUnitAt(i);
  }
  return diff == 0;
}

class _Der {
  _Der(Uint8List b, this.start) {
    tag = b[start];
    var i = start + 1;
    var len = b[i++];
    if (len & 0x80 != 0) {
      final n = len & 0x7f;
      if (n == 0 || n > 4) throw const FormatException('der length');
      len = 0;
      for (var k = 0; k < n; k++) {
        len = (len << 8) | b[i++];
      }
    }
    bodyStart = i;
    end = i + len;
    if (end > b.length) throw const FormatException('der overflow');
  }
  final int start;
  late final int tag;
  late final int bodyStart;
  late final int end;
}
