// Main-screen screenshots with real fonts, for review (not goldens: text rendering differs per
// platform). Runs only when asked:
//   NOMI_SHOT_FONTS=<dir with NotoSansSC-Regular.otf, NotoSansSC-Bold.otf, RobotoMono.ttf> \
//   NOMI_SHOTS=<out dir> flutter test test/screenshots_test.dart --update-goldens
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:nomi_mobile/core/client.dart';

import 'fake_server.dart';
import 'ui_harness.dart';

final _fonts = Platform.environment['NOMI_SHOT_FONTS'] ?? '';
final _out = Platform.environment['NOMI_SHOTS'] ?? '';
final _skip = _fonts.isEmpty || _out.isEmpty;
const _shot = Key('shot');

Future<void> _load(String family, List<String> files) async {
  final l = FontLoader(family);
  for (final f in files) {
    l.addFont(Future.value(ByteData.sublistView(File(f).readAsBytesSync())));
  }
  await l.load();
}

/// Decode the placeholder art for real (the fake clock never finishes image decoding), then
/// write the PNG.
Future<void> _snap(WidgetTester t, String name, [String prefix = 'v3']) async {
  await t.runAsync(() async {
    for (final e in find.byType(Image).evaluate()) {
      await precacheImage((e.widget as Image).image, e);
    }
  });
  await t.pump(const Duration(milliseconds: 60));
  await expectLater(find.byKey(_shot), matchesGoldenFile('${Uri.directory(_out)}$prefix-$name.png'));
}

Future<void> _tap(WidgetTester t, String key, [int frames = 12]) async {
  await t.tap(find.byKey(Key(key)));
  await settle(t, frames);
}

void _dark(WidgetTester t) {
  t.platformDispatcher.platformBrightnessTestValue = Brightness.dark;
  addTearDown(t.platformDispatcher.clearPlatformBrightnessTestValue);
}

/// A session with the kind of content real ones have: prose, a list, a code fence, tool lines.
FakeServer _richComputer({bool approvals = true, bool streaming = false}) {
  final srv = fakeComputer();
  final events = [
    if (streaming)
      for (var i = 0; i < 6; i++) ...[
        {'id': 'f$i', 'role': 'user', 'text': '先看看第 ${i + 1} 个模块的日志'},
        {'id': 'g$i', 'role': 'assistant', 'text': '第 ${i + 1} 个模块没有异常，请求耗时都在 200ms 以内。'},
      ],
    {'id': 'm1', 'role': 'user', 'text': '登录接口偶尔超时，帮我查一下原因'},
    {'id': 'm2', 'role': 'tool', 'text': 'Grep  "timeout" server/auth'},
    {'id': 'm3', 'role': 'tool', 'text': 'Read  server/auth/pool.go\npackage auth\n\nvar Max = 4'},
    {
      'id': 'm4',
      'role': 'assistant',
      'text': '找到了。连接池上限是 **4**，高峰期请求会排队，超过 `3s` 就超时了。\n\n建议：\n- 把上限改成 16\n- 获取连接失败时重试一次\n\n```go\npool := NewPool(Options{Max: 16, Retry: 1})\n```',
    },
    {'id': 'm5', 'role': 'user', 'text': '可以，改吧，顺便跑一下测试'},
    if (streaming) {'id': 'm6', 'role': 'tool', 'text': 'Edit  server/auth/pool.go'},
    if (streaming) {'id': 'm7', 'role': 'assistant', 'text': '已经改好了，正在跑 `go test ./server/auth/...`', 'partial': true},
  ];
  final aps = approvals
      ? [
          {
            'id': 'ap1',
            'kind': 'tool',
            'toolName': 'Bash',
            'summary': 'go test ./server/auth/... -run TestPool -count=1',
          },
          {'id': 'ap2', 'kind': 'tool', 'toolName': 'Edit', 'summary': 'server/auth/pool.go'},
        ]
      : <Map<String, Object?>>[];
  srv.handlers['sessions.history'] = (p) => {
    'session': {'id': p['sessionId'], 'title': '修复登录超时', 'status': streaming ? 'running' : 'waitingApproval'},
    'events': events,
    'approvals': aps,
    'watermark': 9,
  };
  srv.handlers['sessions.subscribe'] = (p) => {
    'session': {'id': p['sessionId'], 'title': '修复登录超时', 'status': streaming ? 'running' : 'waitingApproval'},
    'approvals': aps,
    'watermark': 9,
  };
  return srv;
}

FakeServer _englishComputer() {
  final srv = fakeComputer();
  int ago(int m) => DateTime.now().subtract(Duration(minutes: m)).millisecondsSinceEpoch;
  srv.handlers['sessions.list'] = (_) => {
    'sessions': [
      {
        'id': 'c:b',
        'title': 'Fix login timeouts',
        'status': 'waitingApproval',
        'backend': 'codex',
        'updatedAt': ago(4),
      },
      {'id': 't:c', 'title': 'Run the e2e suite', 'status': 'running', 'backend': 'claude', 'updatedAt': ago(1)},
      {'id': 'c:a', 'title': 'Draft release notes', 'status': 'idle', 'backend': 'claude', 'updatedAt': ago(60 * 26)},
      {
        'id': 'c:d',
        'title': 'Upgrade the build toolchain',
        'status': 'error',
        'backend': 'codex',
        'updatedAt': ago(60 * 24 * 3),
      },
      {
        'id': 'c:e',
        'title': 'Triage flaky tests',
        'status': 'idle',
        'backend': 'claude',
        'updatedAt': ago(60 * 24 * 12),
      },
    ],
  };
  srv.handlers['sessions.history'] = (p) => {
    'session': {'id': p['sessionId'], 'title': 'Fix login timeouts', 'status': 'waitingApproval'},
    'events': [
      {'id': 'm1', 'role': 'user', 'text': 'Login sometimes times out. Can you find out why?'},
      {'id': 'm2', 'role': 'tool', 'text': 'Read  server/auth/pool.go'},
      {
        'id': 'm3',
        'role': 'assistant',
        'text': 'Found it: the pool is capped at **4** connections, so requests queue at peak and hit the `3s` timeout.\n\n```go\npool := NewPool(Options{Max: 16, Retry: 1})\n```',
      },
    ],
    'approvals': [
      {'id': 'ap1', 'kind': 'tool', 'toolName': 'Bash', 'summary': 'go test ./server/auth/... -count=1'},
    ],
    'watermark': 3,
  };
  srv.handlers['sessions.subscribe'] = (p) => {
    'session': {'id': p['sessionId'], 'title': 'Fix login timeouts', 'status': 'waitingApproval'},
    'approvals': [
      {'id': 'ap1', 'kind': 'tool', 'toolName': 'Bash', 'summary': 'go test ./server/auth/... -count=1'},
    ],
    'watermark': 3,
  };
  return srv;
}

FakeServer _moreSessions() {
  final srv = fakeComputer();
  int ago(int m) => DateTime.now().subtract(Duration(minutes: m)).millisecondsSinceEpoch;
  srv.handlers['sessions.list'] = (_) => {
    'sessions': [
      {'id': 'c:b', 'title': '修复登录超时', 'status': 'waitingApproval', 'backend': 'codex', 'updatedAt': ago(4)},
      {'id': 't:c', 'title': '跑一遍端到端测试', 'status': 'running', 'backend': 'claude', 'updatedAt': ago(1)},
      {'id': 'c:a', 'title': '整理 2.6 发布说明', 'status': 'idle', 'backend': 'claude', 'updatedAt': ago(60 * 26)},
      {'id': 'c:d', 'title': '升级构建工具链', 'status': 'error', 'backend': 'codex', 'updatedAt': ago(60 * 24 * 3)},
      {'id': 'c:e', 'title': '排查不稳定的测试', 'status': 'idle', 'backend': 'claude', 'updatedAt': ago(60 * 24 * 12)},
      {'id': 't:f', 'title': '给设置页补无障碍标签', 'status': 'idle', 'backend': 'claude', 'updatedAt': ago(60 * 24 * 40)},
    ],
  };
  return srv;
}

/// One session per agent the desktop knows, plus Nomi itself and an unknown backend.
FakeServer _everyAgent() {
  final srv = fakeComputer();
  int ago(int m) => DateTime.now().subtract(Duration(minutes: m)).millisecondsSinceEpoch;
  srv.handlers['sessions.list'] = (_) => {
    'sessions': [
      {'id': 'c:b', 'title': '修复登录超时', 'status': 'waitingApproval', 'backend': 'codex', 'updatedAt': ago(4)},
      {'id': 't:c', 'title': '跑一遍端到端测试', 'status': 'running', 'backend': 'claude', 'updatedAt': ago(1)},
      {'id': 'c:g', 'title': '翻译帮助文档', 'status': 'running', 'backend': 'gemini', 'updatedAt': ago(9)},
      {'id': 'c:k', 'title': '整理竞品资料', 'status': 'idle', 'backend': 'grok', 'updatedAt': ago(60 * 5)},
      {'id': 'c:n', 'title': '今天的待办', 'status': 'idle', 'backend': 'nomi', 'updatedAt': ago(60 * 26)},
      {'id': 'c:x', 'title': '自定义脚本代理', 'status': 'idle', 'backend': 'my-agent', 'updatedAt': ago(60 * 24 * 3)},
    ],
  };
  return srv;
}

void main() {
  setUpAll(() async {
    if (_skip) return;
    final flutterRoot = Platform.environment['FLUTTER_ROOT'] ?? '/workspace/toolchains/flutter';
    final material = '$flutterRoot/bin/cache/artifacts/material_fonts';
    await _load(
      'Roboto',
      ['Roboto-Regular.ttf', 'Roboto-Medium.ttf', 'Roboto-Bold.ttf'].map((f) => '$material/$f').toList(),
    );
    await _load('Noto Sans SC', ['$_fonts/NotoSansSC-Regular.otf', '$_fonts/NotoSansSC-Bold.otf']);
    // Stand-in for Android's system monospace family.
    await _load('monospace', ['$_fonts/RobotoMono.ttf']);
    await _load('MaterialIcons', ['$material/MaterialIcons-Regular.otf']);
    autoUpdateGoldenFiles = true;
  });

  testWidgets('welcome', (t) async {
    final h = await boot(t, paired: false, boundary: _shot, mascot: true);
    await _snap(t, '01-welcome-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, paired: false, language: 'en', boundary: _shot, mascot: true);
    await _snap(t, '02-welcome-en-dark');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('pairing', (t) async {
    final h = await boot(t, paired: false, boundary: _shot, mascot: true);
    await _tap(t, 'welcome-start');
    await _snap(t, '03-pairing-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, paired: false, language: 'en', reachable: false, boundary: _shot, mascot: true);
    await _tap(t, 'welcome-start');
    await _tap(t, 'pair-paste');
    await t.enterText(find.byKey(const Key('pair-field')), pairLink());
    await t.tap(find.byKey(const Key('pair-submit')));
    await settle(t);
    FocusManager.instance.primaryFocus?.unfocus();
    await settle(t);
    await _snap(t, '04-pairing-error-en-dark');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('home', (t) async {
    final h = await boot(t, server: _moreSessions(), boundary: _shot, mascot: true);
    await _snap(t, '05-home-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, server: _englishComputer(), language: 'en', boundary: _shot, mascot: true);
    await _snap(t, '06-home-en-dark');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('agents', (t) async {
    final h = await boot(t, server: _moreSessions(), boundary: _shot, mascot: true);
    await _tap(t, 'tab-tasks');
    await _snap(t, '07-agents-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, server: _englishComputer(), language: 'en', boundary: _shot, mascot: true);
    await _tap(t, 'tab-tasks');
    await _snap(t, '08-agents-en-dark');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('file transfer, devices, sync, coming soon', (t) async {
    final h = await boot(t, server: _moreSessions(), boundary: _shot, mascot: true);
    await _tap(t, 'quick-transfer');
    await _snap(t, '09-transfer-zh-light');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'quick-sync');
    await _tap(t, 'start-sync');
    await _snap(t, '11-sync-zh-light');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'quick-assist');
    await _snap(t, '20-coming-soon-zh-light');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'tab-me');
    await _tap(t, 'open-devices');
    await _snap(t, '10-devices-zh-light');
    await h.close(t);
  }, skip: _skip);

  testWidgets('me', (t) async {
    final h = await boot(t, boundary: _shot, mascot: true);
    await _tap(t, 'tab-me');
    await _snap(t, '12-me-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, language: 'en', boundary: _shot, mascot: true);
    await _tap(t, 'tab-me');
    await _snap(t, '13-me-en-dark');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('device detail', (t) async {
    final h = await boot(t, server: _moreSessions(), boundary: _shot, mascot: true);
    await _tap(t, 'computer-card');
    await _snap(t, '14-device-detail-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, server: _englishComputer(), language: 'en', boundary: _shot, mascot: true);
    await _tap(t, 'computer-card');
    await _snap(t, '21-device-detail-en-dark');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('session + approval', (t) async {
    final h = await boot(t, server: _richComputer(), boundary: _shot, mascot: true);
    await _tap(t, 'tab-tasks');
    await _tap(t, 'session-c:b');
    await _snap(t, '15-session-approval-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, server: _richComputer(), boundary: _shot, mascot: true);
    await _tap(t, 'tab-tasks');
    await _tap(t, 'session-c:b');
    await _snap(t, '16-session-approval-zh-dark');
    await h2.close(t);
    t.platformDispatcher.clearPlatformBrightnessTestValue();
    final h3 = await boot(t, server: _englishComputer(), language: 'en', boundary: _shot, mascot: true);
    await _tap(t, 'tab-tasks');
    await _tap(t, 'session-c:b');
    await _snap(t, '17-session-approval-en-light');
    await h3.close(t);
  }, skip: _skip);

  testWidgets('session streaming with stop, tool expanded', (t) async {
    final h = await boot(t, server: _richComputer(approvals: false, streaming: true), boundary: _shot, mascot: true);
    await _tap(t, 'tab-tasks');
    await _tap(t, 'session-c:b');
    await t.tap(find.text('Read  server/auth/pool.go'));
    await settle(t);
    await _snap(t, '18-session-streaming-zh-light');
    await t.drag(find.byKey(const Key('transcript')), const Offset(0, 300));
    await settle(t);
    await _snap(t, '19-session-back-to-latest-zh-light');
    await h.close(t);
  }, skip: _skip);

  testWidgets('offline session and list', (t) async {
    final h = await boot(t, server: _richComputer(), boundary: _shot, mascot: true);
    await _tap(t, 'tab-tasks');
    await _tap(t, 'session-c:b');
    h.dialer.directResults.clear();
    h.server.current!.drop();
    await settle(t);
    await _snap(t, '22-session-offline-zh-light');
    t.state<NavigatorState>(find.byType(Navigator)).pop();
    await settle(t, 16);
    await _tap(t, 'tab-home');
    await _snap(t, '23-home-offline-zh-light');
    await h.close(t);
  }, skip: _skip);

  testWidgets('empty, unreachable and loading', (t) async {
    final srv = fakeComputer();
    srv.handlers['sessions.list'] = (_) => {'sessions': []};
    final h = await boot(t, server: srv, boundary: _shot, mascot: true);
    await _tap(t, 'tab-tasks');
    await _snap(t, '24-agents-empty-zh-light');
    await h.close(t);

    final h2 = await boot(t, reachable: false, boundary: _shot, mascot: true);
    expect(h2.client.phase, Phase.offline);
    await _tap(t, 'tab-tasks');
    await _snap(t, '25-agents-unreachable-zh-light');
    await h2.close(t);

    final h3 = await boot(t, boundary: _shot, reachable: false, mascot: true);
    await _tap(t, 'tab-tasks');
    // Hold the client in "connecting" to show the skeleton.
    h3.client.phase = Phase.connecting;
    h3.client.changed.notify();
    await t.pump(const Duration(milliseconds: 550));
    await _snap(t, '26-agents-loading-zh-light');
    await h3.close(t);
  }, skip: _skip);

  // v3b (user, 11/29): the Nomi character is off by default outside the welcome page.
  testWidgets('v3b: character off by default, then on', (t) async {
    final h = await boot(t, server: _moreSessions(), boundary: _shot);
    await _snap(t, '01-home-mascot-off-zh-light', 'v3b');
    await _tap(t, 'tab-tasks');
    await _snap(t, '02-agents-mascot-off-zh-light', 'v3b');
    await _tap(t, 'tab-me');
    await _snap(t, '03-me-mascot-off-zh-light', 'v3b');
    await _tap(t, 'open-general');
    await _snap(t, '04-general-mascot-off-zh-light', 'v3b');
    await _tap(t, 'mascot-switch');
    await _snap(t, '05-general-mascot-on-zh-light', 'v3b');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'tab-home');
    await _snap(t, '06-home-mascot-on-zh-light', 'v3b');
    await h.close(t);
    final h2 = await boot(t, server: _moreSessions(), boundary: _shot);
    await _tap(t, 'tab-me');
    await _tap(t, 'open-devices');
    await _snap(t, '07-devices-mascot-off-zh-light', 'v3b');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'tab-home');
    await _tap(t, 'quick-assist');
    await _snap(t, '08-coming-soon-mascot-off-zh-light', 'v3b');
    await h2.close(t);
    _dark(t);
    final h3 = await boot(t, server: _englishComputer(), language: 'en', boundary: _shot);
    await _snap(t, '09-home-mascot-off-en-dark', 'v3b');
    await h3.close(t);
  }, skip: _skip);

  // v3c (user, 11/29): official brand mark and the desktop's agent icon set.
  testWidgets('v3c: brand logo and agent icons', (t) async {
    final h = await boot(t, paired: false, boundary: _shot);
    await _snap(t, '01-welcome-logo-zh-light', 'v3c');
    await h.close(t);
    final h2 = await boot(t, server: _everyAgent(), boundary: _shot);
    await _snap(t, '03-home-mascot-off-zh-light', 'v3c');
    await _tap(t, 'tab-tasks');
    await _snap(t, '04-agents-icons-zh-light', 'v3c');
    await h2.close(t);
    _dark(t);
    final h3 = await boot(t, paired: false, language: 'en', boundary: _shot);
    await _snap(t, '02-welcome-logo-en-dark', 'v3c');
    await h3.close(t);
    final h4 = await boot(t, server: _everyAgent(), language: 'en', boundary: _shot);
    await _snap(t, '06-home-mascot-off-en-dark', 'v3c');
    await _tap(t, 'tab-tasks');
    await _snap(t, '05-agents-icons-en-dark', 'v3c');
    await h4.close(t);
  }, skip: _skip);
}
