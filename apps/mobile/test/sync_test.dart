import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:nomi_mobile/core/client.dart';
import 'package:nomi_mobile/core/errors.dart';
import 'package:nomi_mobile/core/files.dart';
import 'package:nomi_mobile/core/models.dart';
import 'package:nomi_mobile/core/store.dart';
import 'package:nomi_mobile/core/sync.dart';
import 'package:nomi_mobile/ui/format.dart';
import 'package:nomi_mobile/ui/strings.dart';

import 'fake_files.dart';
import 'fake_server.dart';

Future<(NomiClient, FakeServer)> onlineClient({Map<String, List<int>>? toPhone}) async {
  final server = FakeServer();
  server.handlers['hello'] = (_) => {'protocol': 1, 'reachability': 'lan', 'tls': {'spkiSha256': 'ab' * 32}};
  server.handlers['sessions.list'] = (_) => {
        'sessions': [
          {'id': 'c:a', 'title': '整理发布说明', 'status': 'idle', 'backend': 'claude', 'updatedAt': 1},
          {'id': 'c:b', 'title': '修复登录超时', 'status': 'waitingApproval', 'backend': 'codex', 'updatedAt': 2},
        ],
      };
  server.handlers['sessions.history'] = (p) => {
        'session': {'id': p['sessionId'], 'title': 't', 'status': 'idle'},
        'events': [
          {'id': 'm1', 'role': 'user', 'text': '请改连接池'},
          {'id': 'm2', 'role': 'assistant', 'text': '已经把上限改成 16。'},
        ],
        'approvals': [],
        'watermark': 2,
        'more': p['sessionId'] == 'c:b',
      };
  server.handlers['devices.list'] = (_) => {'devices': []};
  if (toPhone != null) installFakeFiles(server, toPhone: toPhone);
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
  test('resultPreview prefers the last finished assistant line', () {
    expect(
      resultPreview([
        const HistoryMessage(role: 'user', text: 'hello'),
        const HistoryMessage(role: 'assistant', text: 'working', partial: true),
        const HistoryMessage(role: 'assistant', text: 'done, 16 connections'),
      ]),
      'done, 16 connections',
    );
  });

  test('lastSyncStamp uses just now / today / older dates', () {
    final s = S.forLocale(const Locale('zh'));
    final now = DateTime(2026, 11, 30, 22, 18);
    expect(lastSyncStamp(s, 0, now: now), '尚未同步');
    expect(lastSyncStamp(s, now.millisecondsSinceEpoch - 10 * 1000, now: now), '上次同步于刚刚');
    expect(lastSyncStamp(s, DateTime(2026, 11, 30, 9, 18).millisecondsSinceEpoch, now: now), '上次同步于今天 09:18');
  });

  test('WorkspaceSync snapshots tasks and stores recent histories', () async {
    final (client, server) = await onlineClient();
    final report = await WorkspaceSync(client, now: () => DateTime.fromMillisecondsSinceEpoch(1000)).run(
      tasks: true,
      history: true,
    );
    expect(report.ok, isTrue);
    expect(report.tasks, 2);
    expect(report.histories, 2);
    expect(report.files, 0);
    expect(report.historyMore, isTrue);
    expect(report.snapshots.first.result, contains('上限改成 16'));
    expect(await client.cache.loadTranscript('c:a'), isNotEmpty);
    expect(server.calls, containsAll(['sessions.list', 'sessions.history']));
    await client.dispose();
  });

  test('WorkspaceSync pulls only checked files over files.* and respects the 25 MiB cap', () async {
    final pulled = <String>[];
    final (client, server) = await onlineClient(toPhone: {
      'ok.txt': utf8.encode('hello'),
    });
    final before = List<String>.of(server.calls);
    final report = await WorkspaceSync(
      client,
      now: () => DateTime.fromMillisecondsSinceEpoch(1000),
      pullFile: (f, _) async {
        pulled.add(f.id);
      },
    ).run(
      tasks: false,
      history: false,
      files: [
        const SyncFilePick(id: 'ok.txt', name: 'ok.txt', size: 5),
        SyncFilePick(id: 'huge.bin', name: 'huge.bin', size: fileMaxBytes + 1),
      ],
    );
    expect(pulled, ['ok.txt']);
    expect(report.files, 1);
    expect(report.failed, 1);
    expect(server.calls.sublist(before.length).where((c) => c.startsWith('sessions.')), isEmpty);
    await client.dispose();
  });

  test('WorkspaceSync refuses to run offline', () async {
    final client = NomiClient(secrets: MemorySecretStore(), cache: MemoryCache(), discover: () async => []);
    expect(
      () => WorkspaceSync(client).run(tasks: true, history: false),
      throwsA(isA<RpcError>()),
    );
  });
}
