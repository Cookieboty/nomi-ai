import 'dart:async';
import 'dart:convert';
import 'dart:math';

import 'package:nomi_mobile/core/client.dart';
import 'package:nomi_mobile/core/discovery.dart';
import 'package:nomi_mobile/core/errors.dart';
import 'package:nomi_mobile/core/models.dart';
import 'package:nomi_mobile/core/store.dart';
import 'package:test/test.dart';

import 'fake_server.dart';

final _pin = 'ab' * 32;
final _relayKey = 'A' * 43;
final _mailbox = 'B' * 22;

FakeServer _server() {
  final s = FakeServer();
  s.handlers['hello'] = (_) => {'protocol': 1, 'reachability': 'lan', 'tls': {'spkiSha256': _pin}};
  s.handlers['sessions.list'] = (_) => {
        'sessions': [
          {'id': 'c:a', 'title': 'Idle', 'status': 'idle', 'updatedAt': 3},
          {'id': 'c:b', 'title': 'Waiting', 'status': 'waitingApproval', 'updatedAt': 1},
          {'id': 't:c', 'title': 'Running', 'status': 'running', 'updatedAt': 2},
        ]
      };
  s.handlers['devices.list'] = (_) => {
        'devices': [
          {'id': 'dev1', 'name': 'Phone'}
        ]
      };
  s.handlers['relay.info'] = (_) => {'enabled': true, 'url': 'wss://relay.example', 'mailbox': _mailbox};
  s.handlers['pair.complete'] = (p) => {
        'token': 'tok',
        'device': {'id': 'dev1', 'name': 'Phone'},
        'relay': {'key': _relayKey, 'mailbox': _mailbox},
      };
  return s;
}

Future<void> _settle() => Future<void>.delayed(const Duration(milliseconds: 5));

Future<NomiClient> _paired(FakeServer server, FakeDialer dialer,
    {MemorySecretStore? secrets, DiscoverFn? discover, String relayUrl = ''}) async {
  final store = secrets ?? MemorySecretStore();
  store.values[storageKey] ??= jsonEncode({
    'v': 1,
    'conn': {
      'host': '10.0.0.2',
      'port': 47800,
      'token': 'tok',
      'tlsPin': _pin,
      'deviceId': 'dev1',
      'relay': {'key': _relayKey, 'mailbox': _mailbox, 'url': relayUrl},
    }
  });
  final c = NomiClient(
      secrets: store, cache: MemoryCache(), dialer: dialer, discover: discover ?? () async => [], random: Random(1));
  await c.start();
  await _settle();
  return c;
}

void main() {
  test('pairing dials the link with its pin, stores credentials only in the secret store', () async {
    final server = _server();
    final dialer = FakeDialer(server)..directResults['192.168.1.20:47800'] = 'ok';
    final secrets = MemorySecretStore();
    final cache = MemoryCache();
    final c = NomiClient(secrets: secrets, cache: cache, dialer: dialer, discover: () async => []);
    await c.start();
    expect(c.phase, Phase.unpaired);
    await c.pair(const PairLink(host: '192.168.1.20', port: 47800, secret: 's', tlsPin: 'abababababababababababababababababababababababababababababababab'));
    await _settle();
    expect(dialer.dials.first, 'direct 192.168.1.20:47800 pair');
    expect(c.phase, Phase.online);
    expect(c.route, 'direct');
    final book = HostBook.decode(secrets.values[storageKey]!);
    expect(book.hosts, hasLength(1));
    final saved = book.current!.toJson();
    expect(saved['token'], 'tok');
    final relay = saved['relay'] as Map;
    expect(relay['key'], _relayKey);
    expect(relay['url'], 'wss://relay.example', reason: 'relay.info recorded the endpoint');
    expect(cache.data.values.join(), isNot(contains('tok')));
    expect(cache.data.values.join(), isNot(contains(_relayKey)));
    // list order: needs you → running → idle (newest first)
    expect(c.sessions.map((s) => s.id), ['c:b', 't:c', 'c:a']);
  });

  test('a link without a certificate pin is refused before dialing', () async {
    final dialer = FakeDialer(_server());
    final c = NomiClient(secrets: MemorySecretStore(), cache: MemoryCache(), dialer: dialer);
    await expectLater(c.pair(const PairLink(host: 'h', port: 1, secret: 's')), throwsA(anything));
    expect(dialer.dials, isEmpty);
  });

  test('fallback order: saved address → discovered address with the same pin → relay', () async {
    final server = _server();
    final dialer = FakeDialer(server)..directResults['10.0.0.9:47800'] = 'ok';
    final c = await _paired(server, dialer,
        discover: () async => [
              DiscoveryCandidate(host: '10.0.0.7', port: 47800, pin: 'cd' * 32), // another computer
              DiscoveryCandidate(host: '10.0.0.9', port: 47800, pin: _pin),
            ]);
    expect(dialer.dials, ['direct 10.0.0.2:47800', 'direct 10.0.0.9:47800']);
    expect(c.phase, Phase.online);
    expect(c.conn!.host, '10.0.0.9', reason: 'the new address is saved');

    final server2 = _server();
    final dialer2 = FakeDialer(server2);
    final c2 = await _paired(server2, dialer2, relayUrl: 'wss://relay.example');
    expect(dialer2.dials, ['direct 10.0.0.2:47800', 'relay']);
    expect(c2.route, 'relay');
    expect(server2.calls, isNot(contains('relay.info')), reason: 'relay.info only on direct links');
  });

  test('offline: retries with backoff; resume() retries right away', () async {
    final server = _server();
    final dialer = FakeDialer(server);
    final c = await _paired(server, dialer);
    expect(c.phase, Phase.offline);
    expect(c.nextRetry, isNotNull);
    expect(c.backoff(0).inMilliseconds, inInclusiveRange(1000, 1300));
    expect(c.backoff(10).inMilliseconds, inInclusiveRange(30000, 39000));
    dialer.directResults['10.0.0.2:47800'] = 'ok';
    c.resume();
    await _settle();
    expect(c.phase, Phase.online);
    // the link drops → offline again, and a retry is scheduled
    server.current!.drop();
    await _settle();
    expect(c.phase, Phase.offline);
    expect(c.lastError, 'DISCONNECTED');
    await c.dispose();
  });

  test('UNAUTHORIZED on connect = revoked on the computer: credentials are wiped', () async {
    final server = _server();
    final dialer = FakeDialer(server)..directResults['10.0.0.2:47800'] = 'UNAUTHORIZED';
    final secrets = MemorySecretStore();
    final c = await _paired(server, dialer, secrets: secrets, relayUrl: 'wss://relay.example');
    expect(c.phase, Phase.unpaired);
    expect(c.unpairedReason, 'revoked');
    expect(secrets.values, isEmpty);
    expect(dialer.dials, ['direct 10.0.0.2:47800'], reason: 'no fallback after an auth failure');
  });

  test('session: history then subscribe(after=watermark); buffered live events, seq dedupe, streaming in place', () async {
    final server = _server();
    final dialer = FakeDialer(server)..directResults['10.0.0.2:47800'] = 'ok';
    server.handlers['sessions.history'] = (p) => {
          'session': {'id': p['sessionId'], 'title': 'T', 'status': 'running'},
          'events': [
            {'id': 'm1', 'role': 'user', 'text': 'hi'},
            {'id': 'm2', 'role': 'assistant', 'text': 'Hel', 'partial': true},
          ],
          'approvals': [],
          'watermark': 10,
        };
    Map<String, dynamic>? subParams;
    server.handlers['sessions.subscribe'] = (p) {
      subParams = p;
      // a live event arrives before the subscribe response (it must not be lost or reordered)
      server.push('session.message', {
        'sessionId': 'c:a',
        'seq': 12,
        'message': {'id': 'm2', 'role': 'assistant', 'text': 'Hello world'}
      });
      return {
        'session': {'id': 'c:a', 'status': 'running'},
        'watermark': 12,
        'approvals': [],
        'replay': [
          {'type': 'session.message', 'sessionId': 'c:a', 'seq': 11, 'message': {'id': 'm2', 'role': 'assistant', 'text': 'Hello'}},
          {'type': 'session.message', 'sessionId': 'c:a', 'seq': 9, 'message': {'id': 'old', 'role': 'assistant', 'text': 'dup'}},
        ],
      };
    };
    final c = await _paired(server, dialer);
    final s = await c.openSession('c:a');
    await _settle();
    expect(subParams!['after'], 10);
    expect(s.messages.map((m) => m.text), ['hi', 'Hello world']);
    expect(s.messageRevision['m2'], greaterThanOrEqualTo(2), reason: 'm2 was updated in place');
    expect(s.live, isTrue);
    // duplicate seq is ignored; an approval arrives and resolves
    server.push('session.message', {'sessionId': 'c:a', 'seq': 12, 'message': {'id': 'x', 'text': 'dup'}});
    server.push('session.approval', {'sessionId': 'c:a', 'seq': 13, 'approval': {'id': 'ap1', 'kind': 'tool', 'toolName': 'Bash'}});
    await _settle();
    expect(s.messages.length, 2);
    expect(s.approvals.single.toolName, 'Bash');
    server.push('session.approvalResolved', {'sessionId': 'c:a', 'seq': 14, 'approvalId': 'ap1', 'decision': 'allow'});
    // events for other sessions don't touch this one
    server.push('session.message', {'sessionId': 'c:b', 'seq': 15, 'message': {'id': 'z', 'text': 'other'}});
    await _settle();
    expect(s.approvals, isEmpty);
    expect(s.messages.length, 2);
    // final assistant message with a different ID replaces temporary partial-* bubble in place
    server.push('session.message', {
      'sessionId': 'c:a',
      'seq': 16,
      'message': {'id': 'partial-c:a', 'role': 'assistant', 'text': '半截内容', 'partial': true}
    });
    await _settle();
    expect(s.messages.length, 3);
    expect(s.messages.last.partial, isTrue);
    server.push('session.message', {
      'sessionId': 'c:a',
      'seq': 17,
      'message': {'id': 'm_final_1', 'role': 'assistant', 'text': '完整内容', 'partial': false}
    });
    await _settle();
    expect(s.messages.length, 3);
    expect(s.messages.last.id, 'm_final_1');
    expect(s.messages.last.text, '完整内容');
    expect(s.messages.last.partial, isFalse);
    expect(s.messages.any((m) => m.partial), isFalse);
    await c.dispose();
  });

  test('send echoes locally until the computer\'s copy arrives; approve / reject call the right method', () async {
    final server = _server();
    final dialer = FakeDialer(server)..directResults['10.0.0.2:47800'] = 'ok';
    server.handlers['sessions.history'] = (p) => {'session': {'id': 'c:a'}, 'events': [], 'approvals': [
          {'id': 'ap1', 'kind': 'tool'},
          {'id': 'ap2', 'kind': 'plan'},
        ], 'watermark': 1};
    server.handlers['sessions.subscribe'] = (p) => {'session': {'id': 'c:a'}, 'watermark': 1, 'approvals': [
          {'id': 'ap1', 'kind': 'tool'},
          {'id': 'ap2', 'kind': 'plan'},
        ], 'replay': []};
    final sent = <Map<String, dynamic>>[];
    server.handlers['sessions.send'] = (p) {
      sent.add(p);
      return {'accepted': true};
    };
    final answers = <String>[];
    server.handlers['sessions.approve'] = (p) {
      answers.add('approve ${p['approvalId']}');
      return {};
    };
    server.handlers['sessions.reject'] = (p) {
      answers.add('reject ${p['approvalId']}');
      return {};
    };
    final c = await _paired(server, dialer);
    final s = await c.openSession('c:a');
    await c.send(s, '  run the tests  ');
    expect(sent.single['text'], 'run the tests');
    expect(s.messages.single.pending, isTrue);
    server.push('session.message', {'sessionId': 'c:a', 'seq': 2, 'message': {'id': 'u1', 'role': 'user', 'text': 'run the tests'}});
    await _settle();
    expect(s.messages.single.pending, isFalse);
    expect(s.messages.single.id, 'u1');
    expect(s.approvals.last.isPlan, isTrue);
    await c.answer(s, s.approvals.first, approve: true);
    await c.answer(s, s.approvals.first, approve: false);
    expect(answers, ['approve ap1', 'reject ap2']);
    expect(s.approvals, isEmpty);
    await c.dispose();
  });

  test('revokeSelf revokes this device on the computer, then forgets', () async {
    final server = _server();
    final dialer = FakeDialer(server)..directResults['10.0.0.2:47800'] = 'ok';
    String? revoked;
    server.handlers['devices.revoke'] = (p) {
      revoked = p['id'] as String;
      return {'revoked': true};
    };
    final secrets = MemorySecretStore();
    final c = await _paired(server, dialer, secrets: secrets);
    await c.revokeSelf();
    expect(revoked, 'dev1');
    expect(c.phase, Phase.unpaired);
    expect(secrets.values, isEmpty);
  });

  test('v1 secret blob is read and rewritten as a v2 host book', () async {
    final server = _server();
    final dialer = FakeDialer(server)..directResults['10.0.0.2:47800'] = 'ok';
    final c = await _paired(server, dialer);
    final raw = await c.secrets.read(storageKey);
    final book = HostBook.decode(raw);
    expect(book.hosts, hasLength(1));
    expect(book.currentId, _pin);
    expect(jsonDecode(raw!)['v'], 2);
    await c.dispose();
  });

  test('pause drops the link without scheduling a retry; resume prefers direct', () async {
    final server = _server();
    final dialer = FakeDialer(server)..directResults['10.0.0.2:47800'] = 'ok';
    final c = await _paired(server, dialer);
    expect(c.phase, Phase.online);
    await c.pause();
    expect(c.phase, Phase.offline);
    expect(c.nextRetry, isNull);
    expect(server.current, isNull);
    await _settle();
    expect(c.phase, Phase.offline, reason: 'no background retry while paused');
    c.resume();
    await _settle();
    expect(c.phase, Phase.online);
    expect(c.route, 'direct');
    await c.dispose();
  });

  test('a second computer can be paired and switched; revoke only forgets the current one', () async {
    final pinB = 'cd' * 32;
    final serverA = _server();
    final serverB = FakeServer();
    serverB.handlers['hello'] = (_) => {'protocol': 1, 'reachability': 'tunnel', 'tls': {'spkiSha256': pinB}};
    serverB.handlers['sessions.list'] = (_) => {
          'sessions': [
            {'id': 'b:1', 'title': 'On B', 'status': 'waitingApproval', 'updatedAt': 1},
          ]
        };
    serverB.handlers['devices.list'] = (_) => {'devices': []};
    serverB.handlers['relay.info'] = (_) => {'enabled': false};
    serverB.handlers['pair.complete'] = (p) => {
          'token': 'tok-b',
          'device': {'id': 'devB', 'name': 'Phone'},
        };
    serverB.handlers['devices.revoke'] = (p) => {'revoked': true};
    final dialer = FakeDialer(serverA)
      ..directResults['10.0.0.2:47800'] = 'ok'
      ..directResults['10.0.0.8:47800'] = 'ok';
    dialer.servers['10.0.0.8:47800'] = serverB;
    final secrets = MemorySecretStore();
    final c = await _paired(serverA, dialer, secrets: secrets);
    expect(c.phase, Phase.online);
    await c.pair(PairLink(host: '10.0.0.8', port: 47800, secret: 's', hostname: 'office-pc', tlsPin: pinB));
    await _settle();
    expect(c.phase, Phase.online);
    expect(c.conn!.hostname, 'office-pc');
    expect(c.reachability, 'tunnel');
    expect(c.pairedHosts, hasLength(2));
    expect(c.sessions.single.id, 'b:1');
    final book = HostBook.decode(secrets.values[storageKey]!);
    expect(book.hosts, hasLength(2));

    await c.switchTo(_pin);
    await _settle();
    expect(c.conn!.host, '10.0.0.2');
    expect(c.sessions.map((s) => s.id), ['c:b', 't:c', 'c:a']);

    await c.switchTo(pinB);
    await _settle();
    await c.revokeSelf();
    expect(c.phase, Phase.online, reason: 'the first computer is still paired');
    expect(c.pairedHosts, hasLength(1));
    expect(hostId(c.conn!), _pin);
    expect(secrets.values[storageKey], isNot(contains('tok-b')));
    expect(secrets.values[storageKey], contains('tok'));
    await c.dispose();
  });

  test('short-code pairing waits for the computer to confirm before storing a token', () async {
    final server = _server();
    final pending = Completer<Map<String, dynamic>>();
    var issued = false;
    server.handlers['pair.offer'] = (p) {
      expect(p['code'], '7K3M9Q2P');
      expect(p['name'], 'Pixel 9');
      return pending.future;
    };
    final dialer = FakeDialer(server)..directResults['10.0.0.9:47800'] = 'ok';
    final secrets = MemorySecretStore();
    final c = NomiClient(
        secrets: secrets,
        cache: MemoryCache(),
        dialer: dialer,
        deviceName: 'Pixel 9',
        discover: () async => [DiscoveryCandidate(host: '10.0.0.9', port: 47800, pin: _pin, hostname: 'studio-mac')]);
    await c.start();
    final done = c.pairWithShortCode('7k3m-9q2p');
    await Future<void>.delayed(const Duration(milliseconds: 30));
    expect(issued, isFalse);
    expect(secrets.values[storageKey], isNull);
    expect(c.phase, Phase.unpaired);
    issued = true;
    pending.complete({
      'token': 'tok-short',
      'device': {'id': 'dev1', 'name': 'Pixel 9'},
      'relay': {'key': _relayKey, 'mailbox': _mailbox},
    });
    await done;
    await _settle();
    expect(c.phase, Phase.online);
    expect(c.conn!.host, '10.0.0.9');
    expect(c.conn!.hostname, 'studio-mac');
    expect(secrets.values[storageKey], contains('tok-short'));
    await c.dispose();
  });

  test('a short-code typo does not store a credential', () async {
    final server = _server();
    server.handlers['pair.offer'] = (_) => throw RpcError('UNAUTHORIZED', 'pairing code is expired or invalid');
    final dialer = FakeDialer(server)..directResults['10.0.0.9:47800'] = 'ok';
    final c = NomiClient(
        secrets: MemorySecretStore(),
        cache: MemoryCache(),
        dialer: dialer,
        discover: () async => [DiscoveryCandidate(host: '10.0.0.9', port: 47800, pin: _pin)]);
    await c.start();
    await expectLater(c.pairWithShortCode('2222-2222'), throwsA(isA<RpcError>().having((e) => e.code, 'code', 'UNAUTHORIZED')));
    expect(c.phase, Phase.unpaired);
    await c.dispose();
  });

  test('session.update inserts unknown sessions and session.reminder emits live notices', () async {
    final server = _server();
    final dialer = FakeDialer(server)..directResults['10.0.0.2:47800'] = 'ok';
    final c = await _paired(server, dialer);
    final got = <ReminderNotice>[];
    final sub = c.reminders.stream.listen(got.add);

    server.push('session.update', {
      'sessionId': 'c:new',
      'title': '新推送会话',
      'status': 'waitingApproval',
      'updatedAt': 99,
    });
    server.push('session.reminder', {'sessionId': 'c:new', 'kind': 'approval'});
    await _settle();

    expect(c.sessions.first.id, 'c:new');
    expect(got.length, 1);
    expect(got.single.sessionId, 'c:new');
    expect(got.single.kind, 'approval');

    await sub.cancel();
    await c.dispose();
  });

  test('push.get / push.set / push.test configure computer background push', () async {
    final server = _server();
    var enabled = false;
    var url = '';
    var hasToken = false;
    server.handlers['push.get'] = (_) => {
          'enabled': enabled,
          'url': url,
          'hasToken': hasToken,
          'lastSentAt': 0,
          'lastError': '',
        };
    server.handlers['push.set'] = (p) {
      enabled = p['enabled'] == true;
      url = '${p['url'] ?? ''}';
      if (p['token'] is String) hasToken = (p['token'] as String).isNotEmpty;
      return {'enabled': enabled, 'url': url, 'hasToken': hasToken, 'lastSentAt': 0, 'lastError': ''};
    };
    server.handlers['push.test'] = (_) => {
          'enabled': enabled,
          'url': url,
          'hasToken': hasToken,
          'lastSentAt': 123456,
          'lastError': '',
        };
    final dialer = FakeDialer(server)..directResults['10.0.0.2:47800'] = 'ok';
    final c = await _paired(server, dialer);

    final initial = await c.getPushConfig();
    expect(initial.enabled, isFalse);

    final updated = await c.setPushConfig(enabled: true, url: 'https://ntfy.example.com/nomi', token: 'sec');
    expect(updated.enabled, isTrue);
    expect(updated.url, 'https://ntfy.example.com/nomi');
    expect(updated.hasToken, isTrue);

    final tested = await c.testPush();
    expect(tested.lastSentAt, 123456);
    await c.dispose();
  });

  test('stops auto-retrying after 3 retries and reconnects on resume', () async {
    final server = _server();
    final dialer = FakeDialer(server);
    final c = await _paired(server, dialer);
    expect(c.phase, Phase.offline);
    expect(c.nextRetry, isNotNull);

    // 等待第 1、2、3 次自动重连耗尽（1s + 2s + 4s + 抖动 <= 10s）
    final deadline = DateTime.now().add(const Duration(seconds: 12));
    while (c.nextRetry != null && DateTime.now().isBefore(deadline)) {
      await Future<void>.delayed(const Duration(milliseconds: 100));
    }
    await _settle();

    expect(c.phase, Phase.offline);
    expect(c.nextRetry, isNull, reason: 'must stop auto-retrying after 3 retries');
    expect(dialer.dials.length, 4, reason: '1 initial start + 3 auto retries');

    // 再等一段时间不会再自动拨号
    await Future<void>.delayed(const Duration(milliseconds: 400));
    expect(dialer.dials.length, 4);

    // 手动/前台 resume() 重置计数并立即连上
    dialer.directResults['10.0.0.2:47800'] = 'ok';
    c.resume();
    await _settle();
    expect(c.phase, Phase.online);
    await c.dispose();
  });

  test('getSessionRuntimes, switchRuntime, and createSession update local state', () async {
    final server = _server();
    final dialer = FakeDialer(server)..directResults['10.0.0.2:47800'] = 'ok';
    server.handlers['sessions.runtimes'] = (p) => {
          'sessionId': p['sessionId'] ?? '',
          'current': 'api',
          'canSwitch': true,
          'runtimes': [
            {'id': 'api', 'available': true, 'status': 'ready'},
            {'id': 'claude', 'available': true, 'requiresProject': true, 'status': 'ready'},
          ],
          'projects': [
            {'id': 'p1', 'name': 'Repo', 'folder': 'repo'},
          ],
        };
    server.handlers['sessions.switchRuntime'] = (p) => {
          'session': {
            'id': p['sessionId'],
            'kind': 'conversation',
            'title': 'Idle',
            'status': 'idle',
            'backend': p['backend'],
            'updatedAt': 999,
          }
        };
    server.handlers['sessions.create'] = (p) => {
          'session': {
            'id': 'c:created',
            'kind': 'conversation',
            'title': p['title'] ?? 'Untitled',
            'status': 'idle',
            'backend': p['backend'],
            'updatedAt': 1000,
          }
        };
    final c = await _paired(server, dialer);

    final info = await c.getSessionRuntimes('c:a');
    expect(info.current, 'api');
    expect(info.runtimes.map((r) => r.id), ['api', 'claude']);
    expect(info.projects.single.id, 'p1');

    final switched = await c.switchRuntime('c:a', backend: 'claude', projectId: 'p1');
    expect(switched.backend, 'claude');
    expect(c.sessions.firstWhere((s) => s.id == 'c:a').backend, 'claude');

    final created = await c.createSession(backend: 'claude', projectId: 'p1', title: 'New Chat');
    expect(created.id, 'c:created');
    expect(c.sessions.any((s) => s.id == 'c:created' && s.backend == 'claude'), isTrue);
    await c.dispose();
  });
}
