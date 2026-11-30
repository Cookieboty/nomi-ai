// Storage seams. Credentials (one ConnInfo per paired computer) go to a SecretStore that the app
// backs with the OS keychain (flutter_secure_storage). v1 was a single `conn`; v2 is `hosts` plus
// `current`. The UI cache (session list, transcripts) is plain app data — the computer is the
// source of truth and the cache is only "what it looked like last time".

import 'dart:convert';

import 'models.dart';

const storageKey = 'nomi.mobilecp.v1';

/// Stable id for a paired computer: the TLS pin, or host:port if the pin is missing.
String hostId(ConnInfo c) => c.tlsPin.isNotEmpty ? c.tlsPin : '${c.host}:${c.port}';

/// The phone's book of paired computers (keychain JSON).
class HostBook {
  HostBook({List<ConnInfo>? hosts, String? currentId})
      : hosts = List<ConnInfo>.from(hosts ?? const []),
        currentId = currentId ?? '';

  final List<ConnInfo> hosts;
  String currentId;

  ConnInfo? get current {
    if (hosts.isEmpty) return null;
    final i = hosts.indexWhere((h) => hostId(h) == currentId);
    return i >= 0 ? hosts[i] : hosts.first;
  }

  static HostBook decode(String? raw) {
    if (raw == null || raw.isEmpty) return HostBook();
    Object? j;
    try {
      j = jsonDecode(raw);
    } on FormatException {
      return HostBook();
    }
    if (j is! Map) return HostBook();
    final v = j['v'];
    if (v is int && v >= 2) {
      final list = <ConnInfo>[];
      for (final item in (j['hosts'] as List? ?? const [])) {
        final c = ConnInfo.fromJson(item);
        if (c != null) list.add(c);
      }
      var id = '${j['current'] ?? ''}';
      if (id.isEmpty && list.isNotEmpty) id = hostId(list.first);
      return HostBook(hosts: list, currentId: id);
    }
    final c = ConnInfo.fromJson(j['conn']);
    if (c == null) return HostBook();
    return HostBook(hosts: [c], currentId: hostId(c));
  }

  String encode() => jsonEncode({
        'v': 2,
        'current': currentId,
        'hosts': hosts.map((h) => h.toJson()).toList(),
      });

  void put(ConnInfo c, {bool select = false}) {
    final id = hostId(c);
    final i = hosts.indexWhere((h) => hostId(h) == id);
    if (i >= 0) {
      hosts[i] = c;
    } else {
      hosts.add(c);
    }
    if (select) currentId = id;
  }

  void upsert(ConnInfo c) => put(c, select: true);

  /// Returns the next current computer after removal, or null if the book is empty.
  ConnInfo? remove(String id) {
    hosts.removeWhere((h) => hostId(h) == id);
    if (hosts.isEmpty) {
      currentId = '';
      return null;
    }
    if (currentId == id || hosts.every((h) => hostId(h) != currentId)) {
      currentId = hostId(hosts.last);
    }
    return current;
  }

  bool select(String id) {
    if (hosts.every((h) => hostId(h) != id)) return false;
    currentId = id;
    return true;
  }
}


abstract class SecretStore {
  Future<String?> read(String key);
  Future<void> write(String key, String value);
  Future<void> delete(String key);
}

class MemorySecretStore implements SecretStore {
  final Map<String, String> values = {};
  @override
  Future<String?> read(String key) async => values[key];
  @override
  Future<void> write(String key, String value) async => values[key] = value;
  @override
  Future<void> delete(String key) async => values.remove(key);
}

abstract class Cache {
  Future<List<SessionSummary>> loadSessions();
  Future<void> saveSessions(List<SessionSummary> list);
  Future<List<HistoryMessage>> loadTranscript(String sessionId);
  Future<void> saveTranscript(String sessionId, List<HistoryMessage> messages);
  Future<void> clear();
}

class MemoryCache implements Cache {
  final Map<String, String> data = {};
  @override
  Future<List<SessionSummary>> loadSessions() async => _list(data['sessions'], SessionSummary.fromJson);
  @override
  Future<void> saveSessions(List<SessionSummary> list) async =>
      data['sessions'] = jsonEncode(list.map((s) => s.toJson()).toList());
  @override
  Future<List<HistoryMessage>> loadTranscript(String id) async => _list(data['t:$id'], HistoryMessage.fromJson);
  @override
  Future<void> saveTranscript(String id, List<HistoryMessage> m) async =>
      data['t:$id'] = jsonEncode(m.map((e) => e.toJson()).toList());
  @override
  Future<void> clear() async => data.clear();
}

List<T> decodeList<T>(String? raw, T? Function(Object?) f) => _list(raw, f);

List<T> _list<T>(String? raw, T? Function(Object?) f) {
  if (raw == null) return [];
  try {
    final j = jsonDecode(raw);
    if (j is! List) return [];
    return j.map(f).whereType<T>().toList();
  } on FormatException {
    return [];
  }
}
