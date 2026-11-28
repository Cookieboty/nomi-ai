// Storage seams. Credentials (the one ConnInfo blob) go to a SecretStore that the app backs with the
// OS keychain (flutter_secure_storage); the UI cache (session list, transcripts) is plain app data —
// the computer is the source of truth and the cache is only "what it looked like last time".

import 'dart:convert';

import 'models.dart';

const storageKey = 'nomi.mobilecp.v1';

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
