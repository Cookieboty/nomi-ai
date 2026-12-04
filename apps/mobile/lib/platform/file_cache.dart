// Cache on disk: "what the computer looked like last time", so the list and a transcript show
// instantly on launch while the link comes up. Not a source of truth and not secret (no tokens,
// keys or pins — those live in KeychainSecretStore only).
//
// It lives in the OS cache directory (iOS Library/Caches, Android cacheDir): excluded from
// backups on both platforms, and the OS may purge it — that only costs a slower first paint.
// Writes go to a unique temp file and are renamed into place sequentially so concurrent saves
// never collide on the same temp file or leave half a file.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:path_provider/path_provider.dart';

import '../core/b64.dart';
import '../core/models.dart';
import '../core/store.dart';

class FileCache implements Cache {
  FileCache(this.dir, {this.maxTranscripts = 30});

  /// The app's cache directory (getApplicationCacheDirectory) plus a folder of our own.
  static Future<FileCache> open() async {
    final base = await getApplicationCacheDirectory();
    return FileCache(Directory('${base.path}${Platform.pathSeparator}mobilecp'));
  }

  final Directory dir;
  final int maxTranscripts;
  int _tmpSeq = 0;
  Future<void> _writeChain = Future<void>.value();

  File _f(String name) => File('${dir.path}${Platform.pathSeparator}$name');

  // session ids are like "c:chat1" / "t:tab1": encode so any id is a safe file name
  File _transcript(String id) => _f('t_${b64urlEncode(utf8.encode(id))}.json');

  Future<T> _serialized<T>(Future<T> Function() op) {
    final next = _writeChain.then((_) => op());
    _writeChain = next.then((_) {}, onError: (Object _) {});
    return next;
  }

  Future<String?> _read(File f) async {
    try {
      return await f.readAsString();
    } on FileSystemException {
      return null;
    }
  }

  Future<void> _write(File f, String body) async {
    await dir.create(recursive: true);
    final tmp = File('${f.path}.tmp.${_tmpSeq++}');
    try {
      await tmp.writeAsString(body, flush: true);
      await tmp.rename(f.path);
    } on Object {
      try {
        if (await tmp.exists()) await tmp.delete();
      } on Object {
        // ignore cleanup error
      }
      rethrow;
    }
  }

  @override
  Future<List<SessionSummary>> loadSessions() async =>
      decodeList(await _read(_f('sessions.json')), SessionSummary.fromJson);

  @override
  Future<void> saveSessions(List<SessionSummary> list) => _serialized(
        () => _write(_f('sessions.json'), jsonEncode(list.map((s) => s.toJson()).toList())),
      );

  @override
  Future<List<HistoryMessage>> loadTranscript(String id) async =>
      decodeList(await _read(_transcript(id)), HistoryMessage.fromJson);

  @override
  Future<void> saveTranscript(String id, List<HistoryMessage> messages) => _serialized(() async {
        // pending local echoes are not facts from the computer: never persist them
        final keep = messages.where((m) => !m.pending).map((m) => m.toJson()).toList();
        await _write(_transcript(id), jsonEncode(keep));
        await _prune();
      });

  Future<void> _prune() async {
    if (!await dir.exists()) return;
    final files = <File>[];
    await for (final e in dir.list()) {
      if (e is File && e.path.endsWith('.json') && e.uri.pathSegments.last.startsWith('t_')) files.add(e);
    }
    if (files.length <= maxTranscripts) return;
    final stamped = <(File, DateTime)>[];
    for (final f in files) {
      try {
        final st = await f.stat();
        if (st.type != FileSystemEntityType.notFound) stamped.add((f, st.modified));
      } on FileSystemException {
        // already gone
      }
    }
    if (stamped.length <= maxTranscripts) return;
    stamped.sort((a, b) => b.$2.compareTo(a.$2));
    for (final (f, _) in stamped.skip(maxTranscripts)) {
      try {
        await f.delete();
      } on FileSystemException {
        // already gone
      }
    }
  }

  @override
  Future<void> clear() => _serialized(() async {
        if (await dir.exists()) await dir.delete(recursive: true);
      });
}
