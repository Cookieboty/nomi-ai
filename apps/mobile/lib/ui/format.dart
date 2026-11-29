import '../core/models.dart';
import 'strings.dart';

String ago(S s, int ms, {DateTime? now}) {
  if (ms <= 0) return '';
  final d = (now ?? DateTime.now()).difference(DateTime.fromMillisecondsSinceEpoch(ms));
  if (d.inMinutes < 1) return s.justNow;
  if (d.inHours < 1) return s.minutesAgo(d.inMinutes);
  if (d.inDays < 1) return s.hoursAgo(d.inHours);
  return s.daysAgo(d.inDays);
}

String statusLabel(S s, SessionSummary x) {
  if (x.needsYou) return s.needsYou;
  return switch (x.status) {
    SessionStatus.running => s.running,
    SessionStatus.error => s.failed,
    _ => s.idle,
  };
}

/// "abcd ef01 …" groups of four, first 16 bytes, for reading aloud against the computer.
String shortPin(String pin) {
  final p = pin.length > 32 ? pin.substring(0, 32) : pin;
  final out = StringBuffer();
  for (var i = 0; i < p.length; i += 4) {
    if (i > 0) out.write(' ');
    out.write(p.substring(i, i + 4 > p.length ? p.length : i + 4));
  }
  return out.toString();
}

/// PairLink.parse returns null for foreign links and throws for broken nomi-phone ones; the UI
/// treats both as "not a pairing link".
PairLink? tryPairLink(String raw) {
  try {
    return PairLink.parse(raw.trim());
  } on FormatException {
    return null;
  }
}
