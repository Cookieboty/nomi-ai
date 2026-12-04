import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:nomi_mobile/core/client.dart';
import 'package:nomi_mobile/core/errors.dart';
import 'package:nomi_mobile/core/files.dart';
import 'package:nomi_mobile/core/models.dart';
import 'package:nomi_mobile/core/store.dart';
import 'package:nomi_mobile/platform/file_cache.dart';

import 'fake_files.dart';
import 'fake_server.dart';

Future<(NomiClient, FakeServer)> onlineClient({Map<String, List<int>>? toPhone}) async {
  final server = FakeServer();
  server.handlers['hello'] = (_) => {'protocol': 1, 'reachability': 'lan', 'tls': {'spkiSha256': 'ab' * 32}};
  server.handlers['sessions.list'] = (_) => {'sessions': []};
  server.handlers['devices.list'] = (_) => {'devices': []};
  installFakeFiles(server, toPhone: toPhone);
  final dialer = FakeDialer(server);
  dialer.directResults['10.0.0.2:47800'] = 'ok';
  final secrets = MemorySecretStore();
  secrets.values[storageKey] = jsonEncode({
    'v': 1,
    'conn': {
      'host': '10.0.0.2',
      'port': 47800,
      'token': 'tok',
      'tlsPin': 'ab' * 32,
      'deviceId': 'dev1',
      'deviceName': 'Pixel 9',
      'hostname': 'studio-mac',
    },
  });
  final client = NomiClient(secrets: secrets, cache: MemoryCache(), dialer: dialer, discover: () async => []);
  await client.start();
  expect(client.phase, Phase.online);
  return (client, server);
}

void main() {
  group('cleanFileName / fileMaxBytes (shared with Go)', () {
    test('accepts ordinary and CJK names, caps length, rejects traversal', () {
      expect(cleanFileName('notes.txt'), 'notes.txt');
      expect(cleanFileName('  照片.PNG  '), '照片.PNG');
      expect(cleanFileName('a'), 'a');
      expect(cleanFileName('${'n' * 200}.txt'), '${'n' * 176}.txt');
      for (final bad in ['', '.', '..', '...', '/', 'a/b', r'a\b', '../etc/passwd', 'foo\x00.jpg']) {
        expect(cleanFileName(bad), isNull, reason: bad);
      }
    });

    test('single-file cap is 25 MiB = 26214400', () {
      expect(fileMaxBytes, 26214400);
    });
  });

  group('FileTransferClient', () {
    test('put reports progress and lands in the inbox', () async {
      final (client, server) = await onlineClient();
      final ticks = <int>[];
      final body = Uint8List.fromList(utf8.encode('hello from the phone'));
      final done = await client.files.put(
        name: 'hello.txt',
        bytes: body,
        onProgress: (got, total) => ticks.add(got),
      );
      expect(done.name, 'hello.txt');
      expect(done.size, body.length);
      expect(ticks, isNotEmpty);
      expect(ticks.last, body.length);
      expect(utf8.decode(server.inbox['hello.txt']!), 'hello from the phone');
      expect(server.calls, containsAll(['files.put.start', 'files.put.chunk', 'files.put.finish']));
      await client.dispose();
    });

    test('oversize is a hard error and does not start a transfer', () async {
      final calls = <String>[];
      expect(
        () => FileTransferClient((m, [p]) async {
          calls.add(m);
          throw StateError('must not call $m');
        }, maxBytes: 16).put(
          name: 'big.bin',
          bytes: Uint8List(17),
        ),
        throwsA(isA<RpcError>().having((e) => e.message, 'message', contains('25 MiB'))),
      );
      expect(calls, isEmpty);
    });

    test('bad name is rejected before RPC', () async {
      final calls = <String>[];
      expect(
        () => FileTransferClient((m, [p]) async {
          calls.add(m);
          throw StateError('must not call $m');
        }).put(name: '../etc/passwd', bytes: Uint8List.fromList([1])),
        throwsA(isA<RpcError>()),
      );
      expect(calls, isEmpty);
    });

    test('get pulls To Phone bytes with progress', () async {
      final body = utf8.encode('for the phone');
      final (client, _) = await onlineClient(toPhone: {'notes.txt': body});
      final ticks = <int>[];
      final list = await client.files.list();
      expect(list.single.name, 'notes.txt');
      final got = await client.files.get(id: 'notes.txt', size: body.length, onProgress: (a, b) => ticks.add(a));
      expect(got, body);
      expect(ticks, isNotEmpty);
      expect(ticks.last, body.length);
      await client.dispose();
    });

    test('cleanFileName preserves complete CJK rune on exact byte boundary and caps oversized ext', () {
      // 58 * 3 = 174 bytes + '.txt' (4 bytes) = 178 <= 180; 60 * 3 + 4 = 184 -> keeps 58 CJK runes without dropping the 58th.
      final exact = cleanFileName('${'汉' * 60}.txt');
      expect(exact, '${'汉' * 58}.txt');
      expect(utf8.encode(exact!).length, lessThanOrEqualTo(fileMaxName));

      final hugeExt = cleanFileName('a.${'测' * 70}');
      expect(hugeExt, isNotNull);
      expect(utf8.encode(hugeExt!).length, lessThanOrEqualTo(fileMaxName));
    });

    test('FileCache serializes concurrent writes without temp file collisions', () async {
      final dir = await Directory.systemTemp.createTemp('nomi_cache_race_');
      addTearDown(() async {
        if (await dir.exists()) await dir.delete(recursive: true);
      });
      final cache = FileCache(dir);
      await Future.wait([
        for (var i = 0; i < 12; i++)
          cache.saveSessions([
            SessionSummary(id: 'c:$i', title: 'S$i', status: SessionStatus.idle, updatedAt: i),
          ]),
      ]);
      final loaded = await cache.loadSessions();
      expect(loaded, hasLength(1));
    });
  });
}
