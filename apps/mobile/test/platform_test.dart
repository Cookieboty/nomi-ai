import 'dart:io';

import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nomi_mobile/core/models.dart';
import 'package:nomi_mobile/core/store.dart';
import 'package:nomi_mobile/platform/file_cache.dart';
import 'package:nomi_mobile/platform/secure_store.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('KeychainSecretStore', () {
    test('iOS: this device only, after first unlock, never synced', () {
      final m = iosSecretOptions.toMap();
      expect(m['accessibility'], 'first_unlock_this_device');
      expect(m['synchronizable'], 'false');
      expect(m['accountName'], 'agents.nomi.nomi_mobile');
    });

    test('Android: no migration through backups', () {
      final m = androidSecretOptions.toMap();
      expect(m['migrateWithBackup'], 'false');
      expect(m['resetOnError'], 'true');
      expect(m['storageNamespace'], 'agents.nomi.nomi_mobile');
    });

    test('round-trips the one credential blob', () async {
      FlutterSecureStorage.setMockInitialValues({});
      final s = KeychainSecretStore();
      expect(await s.read(storageKey), isNull);
      await s.write(storageKey, '{"conn":{}}');
      expect(await s.read(storageKey), '{"conn":{}}');
      await s.delete(storageKey);
      expect(await s.read(storageKey), isNull);
    });
  });

  test('a fresh install drops a credential left in the Keychain by a deleted app', () async {
    final tmp = Directory.systemTemp.createTempSync('nomi-install');
    addTearDown(() => tmp.deleteSync(recursive: true));
    final s = MemorySecretStore()..values[storageKey] = '{"conn":{}}';
    expect(await wipeIfFreshInstall(s, tmp), isTrue);
    expect(await s.read(storageKey), isNull);
    await s.write(storageKey, 'paired again');
    expect(await wipeIfFreshInstall(s, tmp), isFalse);
    expect(await s.read(storageKey), 'paired again');
  });

  group('FileCache', () {
    late Directory tmp;
    setUp(() => tmp = Directory.systemTemp.createTempSync('nomi-cache'));
    tearDown(() => tmp.existsSync() ? tmp.deleteSync(recursive: true) : null);

    test('empty and corrupt files read as nothing', () async {
      final c = FileCache(Directory('${tmp.path}/c'));
      expect(await c.loadSessions(), isEmpty);
      expect(await c.loadTranscript('c:x'), isEmpty);
      await Directory('${tmp.path}/c').create();
      await File('${tmp.path}/c/sessions.json').writeAsString('{not json');
      expect(await c.loadSessions(), isEmpty);
    });

    test('sessions and transcripts survive a new instance; echoes are not stored', () async {
      final dir = Directory('${tmp.path}/c');
      await FileCache(dir).saveSessions([
        const SessionSummary(id: 't:tab1', title: '重构', status: SessionStatus.waitingApproval, pendingApprovals: 1),
      ]);
      await FileCache(dir).saveTranscript('t:tab/1 ../x', const [
        HistoryMessage(id: 'a', role: 'assistant', text: '好'),
        HistoryMessage(id: 'local', role: 'user', text: '还没到电脑', pending: true),
      ]);
      final c = FileCache(dir);
      final s = await c.loadSessions();
      expect(s.single.id, 't:tab1');
      expect(s.single.needsYou, isTrue);
      final t = await c.loadTranscript('t:tab/1 ../x');
      expect(t.map((m) => m.text), ['好']);
      // the odd id stayed inside the cache folder
      expect(dir.listSync().every((e) => e.parent.path == dir.path), isTrue);
      expect(dir.listSync().any((e) => e.path.endsWith('.tmp')), isFalse);
    });

    test('keeps only the most recent transcripts; clear removes everything', () async {
      final c = FileCache(Directory('${tmp.path}/c'), maxTranscripts: 3);
      for (var i = 0; i < 6; i++) {
        await c.saveTranscript('c:$i', [HistoryMessage(id: '$i', text: '$i')]);
        await Future<void>.delayed(const Duration(milliseconds: 15));
      }
      expect(await c.loadTranscript('c:0'), isEmpty);
      expect((await c.loadTranscript('c:5')).single.text, '5');
      final kept = c.dir.listSync().where((e) => e.uri.pathSegments.last.startsWith('t_')).length;
      expect(kept, 3);
      await c.clear();
      expect(c.dir.existsSync(), isFalse);
      expect(await c.loadSessions(), isEmpty);
    });
  });
}
