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

/// Chat-list style: time today, "Yesterday", weekday within a week, then a short date.
String listTime(S s, int ms, {DateTime? now}) {
  if (ms <= 0) return '';
  final n = now ?? DateTime.now();
  final d = DateTime.fromMillisecondsSinceEpoch(ms);
  final today = DateTime(n.year, n.month, n.day);
  final day = DateTime(d.year, d.month, d.day);
  final days = today.difference(day).inDays;
  String two(int v) => v.toString().padLeft(2, '0');
  if (days <= 0) return '${two(d.hour)}:${two(d.minute)}';
  if (days == 1) return s.yesterday;
  if (days < 7) return s.weekdays[d.weekday - 1];
  if (d.year == n.year) return s.zh ? '${d.month}月${d.day}日' : '${d.month}/${d.day}';
  return s.zh ? '${d.year}/${d.month}/${d.day}' : '${d.month}/${d.day}/${d.year % 100}';
}

String statusLabel(S s, SessionSummary x) {
  if (x.needsYou) return s.needsYou;
  return switch (x.status) {
    SessionStatus.running => s.running,
    SessionStatus.error => s.failed,
    _ => s.idle,
  };
}

/// "abcd ef01 …" groups of four, first 16 bytes, two rows of four groups, for reading aloud
/// against the computer.
String shortPin(String pin) {
  final p = pin.length > 32 ? pin.substring(0, 32) : pin;
  final out = StringBuffer();
  for (var i = 0; i < p.length; i += 4) {
    if (i > 0) out.write(i == 16 ? '\n' : ' ');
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


/// Design-copy last-sync line: "刚刚" / "今天 09:18" / an older list date.
String lastSyncStamp(S s, int ms, {DateTime? now}) {
  if (ms <= 0) return s.lastSyncNever;
  final n = now ?? DateTime.now();
  final d = DateTime.fromMillisecondsSinceEpoch(ms);
  if (n.difference(d).inMinutes < 1) return s.lastSyncJustNow;
  final today = DateTime(n.year, n.month, n.day);
  final day = DateTime(d.year, d.month, d.day);
  if (today == day) {
    String two(int v) => v.toString().padLeft(2, '0');
    return s.lastSyncToday('${two(d.hour)}:${two(d.minute)}');
  }
  final when = listTime(s, ms, now: now);
  return when.isEmpty ? s.lastSyncNever : s.lastSyncAt(when);
}
