import 'dart:async';
import 'dart:convert';
import 'dart:math';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:nomi_mobile/core/client.dart';
import 'package:nomi_mobile/core/discovery.dart';
import 'package:nomi_mobile/core/store.dart';
import 'package:nomi_mobile/core/sync_store.dart';
import 'package:nomi_mobile/core/transfer_log.dart';
import 'package:nomi_mobile/ui/app.dart';
import 'package:nomi_mobile/ui/prefs.dart';
import 'package:nomi_mobile/ui/transfer_scope.dart';

import 'fake_files.dart';
import 'fake_server.dart';

final pin = 'ab' * 32;
const relayKey = 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA';
const mailbox = 'BBBBBBBBBBBBBBBBBBBBBB';

/// A nomi-phone://pair link exactly as the desktop builds it.
String pairLink({
  String host = '192.168.1.20',
  int port = 47800,
  String secret = 'sec',
  String hostname = 'studio-mac',
  String? tlsPin,
}) {
  final payload = jsonEncode({
    'v': 1,
    'host': host,
    'port': port,
    'secret': secret,
    'hostname': hostname,
    'tls': {'spkiSha256': tlsPin ?? pin},
  });
  return 'nomi-phone://pair#${base64Url.encode(utf8.encode(payload)).replaceAll('=', '')}';
}

FakeServer fakeComputer() {
  final s = FakeServer();
  s.handlers['hello'] = (_) => {
    'protocol': 1,
    'reachability': 'lan',
    'tls': {'spkiSha256': pin},
  };
  s.handlers['sessions.list'] = (_) => {
    'sessions': [
      {'id': 'c:a', 'title': '整理发布说明', 'status': 'idle', 'backend': 'claude', 'updatedAt': _ago(90)},
      {'id': 'c:b', 'title': '修复登录超时', 'status': 'waitingApproval', 'backend': 'codex', 'updatedAt': _ago(5)},
      {'id': 't:c', 'title': '跑一遍端到端测试', 'status': 'running', 'backend': 'claude', 'updatedAt': _ago(1)},
    ],
  };
  s.handlers['devices.list'] = (_) => {
    'devices': [
      {'id': 'dev1', 'name': 'Pixel 9', 'createdAt': _ago(60 * 24 * 3), 'lastSeenAt': _ago(0)},
      {'id': 'dev2', 'name': 'iPhone', 'createdAt': _ago(60 * 24 * 9), 'lastSeenAt': _ago(60 * 26)},
    ],
  };
  s.handlers['relay.info'] = (_) => {'enabled': false};
  s.handlers['push.get'] = (_) => {
    'enabled': false,
    'url': '',
    'hasToken': false,
    'lastSentAt': 0,
    'lastError': '',
  };
  s.handlers['push.set'] = (p) => {
    'enabled': p['enabled'] == true,
    'url': '${p['url'] ?? ''}',
    'hasToken': (p['token'] is String && (p['token'] as String).isNotEmpty),
    'lastSentAt': 0,
    'lastError': '',
  };
  s.handlers['push.test'] = (_) => {
    'enabled': true,
    'url': 'https://ntfy.example.com/topic',
    'hasToken': false,
    'lastSentAt': _ago(0),
    'lastError': '',
  };
  s.handlers['pair.complete'] = (p) => {
    'token': 'tok',
    'device': {'id': 'dev1', 'name': 'Pixel 9'},
    'relay': {'key': relayKey, 'mailbox': mailbox},
  };
  s.handlers['sessions.history'] = (p) => {
    'session': _session(p['sessionId']),
    'events': [
      {'id': 'm1', 'role': 'user', 'text': '登录接口偶尔超时，帮我查一下原因'},
      {'id': 'm2', 'role': 'assistant', 'text': '先看一下最近的超时日志和连接池配置。'},
      {'id': 'm3', 'role': 'tool', 'text': 'Read  server/auth/pool.go'},
      {'id': 'm4', 'role': 'assistant', 'text': '连接池上限是 4，高峰期会排队。我准备把上限改成 16 并加上超时重试。'},
    ],
    'approvals': _approvals(p['sessionId']),
    'watermark': 4,
  };
  // Like the desktop, subscribe returns the summary and the approvals still pending.
  s.handlers['sessions.subscribe'] = (p) => {
    'session': _session(p['sessionId']),
    'approvals': _approvals(p['sessionId']),
    'watermark': 4,
    'replay': [],
  };
  for (final m in ['sessions.send', 'sessions.cancel', 'sessions.approve', 'sessions.reject', 'devices.revoke']) {
    s.handlers[m] = (_) => {'ok': true};
  }
  return s;
}

const _titles = {'c:a': '整理发布说明', 'c:b': '修复登录超时', 't:c': '跑一遍端到端测试'};
const _status = {'c:a': 'idle', 'c:b': 'waitingApproval', 't:c': 'running'};

Map<String, Object?> _session(Object? id) => {'id': id, 'title': _titles[id] ?? '', 'status': _status[id] ?? 'idle'};

List<Map<String, Object?>> _approvals(Object? id) => id != 'c:b'
    ? []
    : [
        {'id': 'ap1', 'kind': 'tool', 'toolName': 'Bash', 'summary': 'go test ./server/auth/...'},
        {'id': 'ap2', 'kind': 'tool', 'toolName': 'Edit', 'summary': 'server/auth/pool.go'},
      ];

int _ago(int minutes) => DateTime.now().subtract(Duration(minutes: minutes)).millisecondsSinceEpoch;

class Harness {
  Harness(this.server, this.dialer, this.client, this.prefs, this.secrets, this.picker, this.log, this.syncStore);
  final FakeServer server;
  final FakeDialer dialer;
  final NomiClient client;
  final Prefs prefs;
  final MemorySecretStore secrets;
  final ScriptedPicker picker;
  final TransferLog log;
  final SyncStore syncStore;
  final links = StreamController<Uri>.broadcast();
  final scanned = <String>[];
  String? scanResult;
  final received = <String, List<int>>{};

  Future<void> close(WidgetTester t) async {
    await t.pumpWidget(const SizedBox());
    await client.dispose();
    unawaited(links.close());
  }
}

/// Pumps a few frames; pumpAndSettle would spin on a focused field's blinking cursor.
Future<void> settle(WidgetTester t, [int frames = 8]) async {
  for (var i = 0; i < frames; i++) {
    await t.pump(const Duration(milliseconds: 60));
  }
}

Future<Harness> boot(
  WidgetTester t, {
  bool paired = true,
  String language = 'zh',
  bool reachable = true,
  FakeServer? server,
  Key? boundary,
  bool mascot = false,
  DiscoverFn? discover,
  bool splash = false,
  Uri? initialLink,
  bool reduceMotion = false,
}) async {
  // A phone-sized surface (390×844 pt at 3×) instead of the 800×600 default.
  t.view.physicalSize = const Size(1170, 2532);
  t.view.devicePixelRatio = 3;
  addTearDown(t.view.reset);
  if (reduceMotion) {
    t.platformDispatcher.accessibilityFeaturesTestValue = FakeAccessibilityFeatures(disableAnimations: true);
    addTearDown(t.platformDispatcher.clearAccessibilityFeaturesTestValue);
  }
  final srv = server ?? fakeComputer();
  final dialer = FakeDialer(srv);
  if (reachable) {
    dialer.directResults['10.0.0.2:47800'] = 'ok';
    dialer.directResults['192.168.1.20:47800'] = 'ok';
  }
  dialer.relayResult = 'UNREACHABLE';
  final secrets = MemorySecretStore();
  if (paired) {
    secrets.values[storageKey] = jsonEncode({
      'v': 1,
      'conn': {
        'host': '10.0.0.2',
        'port': 47800,
        'token': 'tok',
        'tlsPin': pin,
        'deviceId': 'dev1',
        'deviceName': 'Pixel 9',
        'hostname': 'studio-mac',
        'relay': {'key': relayKey, 'mailbox': mailbox},
      },
    });
  }
  final client = NomiClient(
    secrets: secrets,
    cache: MemoryCache(),
    dialer: dialer,
    discover: discover ?? () async => [],
    random: Random(1),
    deviceName: 'Pixel 9',
  );
  final prefs = Prefs(MemoryPrefsStore())
    ..language = language
    ..showMascot = mascot;
  final picker = ScriptedPicker();
  final log = TransferLog();
  final syncStore = SyncStore();
  final h = Harness(srv, dialer, client, prefs, secrets, picker, log, syncStore);
  await t.pumpWidget(
    RepaintBoundary(
      key: boundary,
      child: TransferScope(
        picker: picker,
        log: log,
        syncStore: syncStore,
        receiveWriter: (name, bytes) async {
          h.received[name] = bytes;
          return name;
        },
        child: NomiApp(
          client: client,
          prefs: prefs,
          links: h.links.stream,
          splash: splash,
          initialLink: initialLink,
          scanner: (context) => Scaffold(
            body: Center(
              child: TextButton(
                key: const Key('fake-scan'),
                onPressed: () => Navigator.of(context).pop(h.scanResult),
                child: const Text('scan'),
              ),
            ),
          ),
        ),
      ),
    ),
  );
  unawaited(client.start());
  if (splash) {
    // Let the first frame and client.start land, but do not run out the splash.
    for (var i = 0; i < 8; i++) {
      await t.pump(const Duration(milliseconds: 16));
    }
  } else {
    await settle(t);
  }
  return h;
}

/// Welcome → pairing step.
Future<void> startPairing(WidgetTester t) async {
  await t.tap(find.byKey(const Key('welcome-start')));
  await settle(t);
}

/// Switch to the Chats tab (default after boot).
Future<void> openSessions(WidgetTester t) async {
  await t.tap(find.byKey(const Key('tab-sessions')));
  await settle(t);
}

/// Switch to the Agents tab.
Future<void> openAgents(WidgetTester t) async {
  await t.tap(find.byKey(const Key('tab-agents')));
  await settle(t);
}

/// Backward-compatible alias: session-list tests now live on the Chats tab.
Future<void> openTasks(WidgetTester t) => openSessions(t);

Future<void> openWorkbench(WidgetTester t) async {
  await t.tap(find.byKey(const Key('tab-workbench')));
  await settle(t);
}

Future<void> openSettings(WidgetTester t) async {
  await t.tap(find.byKey(const Key('tab-settings')));
  await settle(t);
}

/// Scroll a lazily built list until [target] is built and visible.
Future<void> scrollTo(WidgetTester t, Finder target, Finder list) async {
  await t.scrollUntilVisible(
    target,
    200,
    scrollable: find.descendant(of: list, matching: find.byType(Scrollable)).first,
  );
  await settle(t, 4);
}
