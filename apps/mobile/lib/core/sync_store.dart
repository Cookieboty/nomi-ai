import 'dart:convert';
import 'dart:io';

import 'sync.dart';

/// Last sync report per paired computer. [path] null = memory only (tests).
class SyncStore {
  SyncStore({this.path, Map<String, SyncReport>? seed}) : _byHost = Map.of(seed ?? const {});

  final String? path;
  final Map<String, SyncReport> _byHost;

  SyncReport? of(String hostId) => _byHost[hostId];

  Future<void> load() async {
    final p = path;
    if (p == null) return;
    try {
      final raw = jsonDecode(await File(p).readAsString());
      if (raw is! Map) return;
      _byHost
        ..clear()
        ..addEntries([
          for (final e in raw.entries)
            if (SyncReport.fromJson(e.value) case final r?) MapEntry('${e.key}', r),
        ]);
    } on Object {
      // keep what we have
    }
  }

  Future<void> save(String hostId, SyncReport report) async {
    _byHost[hostId] = report;
    final p = path;
    if (p == null) return;
    final f = File(p);
    await f.parent.create(recursive: true);
    final tmp = File('$p.tmp');
    await tmp.writeAsString(jsonEncode(_byHost.map((k, v) => MapEntry(k, v.toJson()))), flush: true);
    await tmp.rename(p);
  }
}
