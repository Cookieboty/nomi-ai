// Main-screen screenshots with real fonts, for review (not goldens: text rendering differs per
// platform). Runs only when asked:
//   NOMI_SHOT_FONTS=<dir with NotoSansSC-Regular.otf, NotoSansSC-Bold.otf, RobotoMono.ttf> \
//   NOMI_SHOTS=<out dir> flutter test test/screenshots_test.dart --update-goldens
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:nomi_mobile/core/client.dart';
import 'package:nomi_mobile/ui/splash.dart';
import 'package:nomi_mobile/ui/theme.dart';

import 'fake_files.dart';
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

const _mdZh =
    '## 登录超时排查小结\n\n'
    '连接池上限是 **4**，高峰期请求会*排队*，超过 `3s` 就超时。~~加大超时~~ 治标不治本，'
    '参考 [database/sql 文档](https://pkg.go.dev/database/sql)。\n\n'
    '### 改动清单\n\n'
    '1. 把上限改成 16\n   - 读取 `NOMI_POOL_MAX` 环境变量\n   - 默认值保持兼容\n2. 获取失败时重试一次\n\n'
    '- [x] 复现超时\n- [x] 定位到连接池\n- [ ] 压测验证\n\n'
    '| 指标 | 改前 | 改后 |\n|:--|--:|--:|\n| P99 延迟 | 3.2s | 180ms |\n| 超时率 | 4.1% | 0% |\n\n'
    '> 注意：重试只做一次，避免雪崩。\n\n'
    '```go\n// NewPool 创建连接池\nfunc NewPool(o Options) *Pool {\n    if o.Max <= 0 {\n        o.Max = 16\n    }\n'
    '    return &Pool{max: o.Max, retry: o.Retry}\n}\n```\n\n'
    '---\n\n有问题随时告诉我。';

const _mdEn =
    '## Login timeout: summary\n\n'
    'The pool is capped at **4**, so requests *queue* at peak and hit the `3s` timeout. '
    '~~Raising the timeout~~ only hides it; see the [database/sql docs](https://pkg.go.dev/database/sql).\n\n'
    '### Changes\n\n'
    '1. Raise the cap to 16\n   - read `NOMI_POOL_MAX`\n   - keep the old default working\n2. Retry once on failure\n\n'
    '- [x] Reproduce\n- [x] Find the pool\n- [ ] Load test\n\n'
    '| Metric | Before | After |\n|:--|--:|--:|\n| P99 latency | 3.2s | 180ms |\n| Timeouts | 4.1% | 0% |\n\n'
    '> Retry only once to avoid a stampede.\n\n'
    '```go\n// NewPool builds the pool\nfunc NewPool(o Options) *Pool {\n    if o.Max <= 0 {\n        o.Max = 16\n    }\n'
    '    return &Pool{max: o.Max, retry: o.Retry}\n}\n```\n\n'
    '---\n\nTell me if anything else breaks.';

/// v3d: one session showing the Markdown the desktop renders (headings, lists, task list, table,
/// quote, code, link, strikethrough, rule); optionally a reply still streaming an open fence,
/// or a plan waiting for approval.
FakeServer _mdComputer({bool en = false, bool streaming = false, bool plan = false}) {
  final srv = fakeComputer();
  final events = [
    {
      'id': 'm1',
      'role': 'user',
      'text': en
          ? 'Why does login time out? Notes: https://nomi.dev/issue/42'
          : '登录为什么会超时？记录见 https://nomi.dev/issue/42。',
    },
    {'id': 'm2', 'role': 'tool', 'text': 'Read  server/auth/pool.go'},
    {'id': 'm3', 'role': 'assistant', 'text': en ? _mdEn : _mdZh},
    if (streaming) ...[
      {'id': 'm4', 'role': 'user', 'text': en ? 'Give me a script to run the tests locally' : '再给我一个本地跑测试的脚本'},
      {
        'id': 'm5',
        'role': 'assistant',
        'partial': true,
        'text':
            '${en ? 'Install, then test:' : '先装依赖，再跑测试：'}\n\n```ts\nexport const retries = 1\n```\n\n'
            '```bash\nset -euo pipefail\nnpm ci\nnpm test -- --run # ${en ? 'once' : '只跑一次'}',
      },
    ],
  ];
  final aps = plan
      ? [
          {
            'id': 'ap1',
            'kind': 'plan',
            'summary': '1. 修改 `server/auth/pool.go`，上限 **4 → 16**\n2. 获取失败时重试一次\n3. 运行 `go test ./server/auth/...`\n\n> 不改动数据库结构',
          },
        ]
      : <Map<String, Object?>>[];
  final status = streaming ? 'running' : (plan ? 'waitingApproval' : 'idle');
  final title = en ? 'Fix login timeouts' : '修复登录超时';
  srv.handlers['sessions.history'] = (p) => {
    'session': {'id': p['sessionId'], 'title': title, 'status': status},
    'events': events,
    'approvals': aps,
    'watermark': 9,
  };
  srv.handlers['sessions.subscribe'] = (p) => {
    'session': {'id': p['sessionId'], 'title': title, 'status': status},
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

  testWidgets('short-code pairing', (t) async {
    final h = await boot(t, paired: false, boundary: _shot, mascot: true);
    await _tap(t, 'welcome-start');
    await _tap(t, 'pair-code');
    await settle(t);
    await t.enterText(find.byKey(const Key('pair-code-field')), '7K3M-9Q2P');
    FocusManager.instance.primaryFocus?.unfocus();
    await settle(t);
    await _snap(t, 'pairing-code-zh-light', 'v2s3');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, paired: false, language: 'en', boundary: _shot, mascot: true);
    await _tap(t, 'welcome-start');
    await _tap(t, 'pair-code');
    await settle(t);
    await t.enterText(find.byKey(const Key('pair-code-field')), '7K3M-9Q2P');
    FocusManager.instance.primaryFocus?.unfocus();
    await settle(t);
    await _snap(t, 'pairing-code-en-dark', 'v2s3');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('file transfer v2s4', (t) async {
    final light = fakeComputer();
    installFakeFiles(light, toPhone: {'brief.pdf': List<int>.filled(2400, 1)});
    final h = await boot(t, server: light, boundary: _shot, mascot: false);
    h.picker.next.add(memoryFile('notes.txt', 'hello from the phone'.codeUnits));
    await _tap(t, 'tab-workbench');
    await _tap(t, 'quick-transfer');
    await _snap(t, 'send-zh-light', 'v2s4');
    await t.tap(find.byKey(const Key('transfer-drop')));
    await settle(t, 30);
    await _snap(t, 'delivered-zh-light', 'v2s4');
    await t.tap(find.text('从电脑接收'));
    await settle(t, 20);
    await _snap(t, 'receive-zh-light', 'v2s4');
    await h.close(t);

    _dark(t);
    final dark = fakeComputer();
    installFakeFiles(dark, toPhone: {'brief.pdf': List<int>.filled(2400, 1)});
    final h2 = await boot(t, server: dark, language: 'en', boundary: _shot, mascot: false);
    await _tap(t, 'tab-workbench');
    await _tap(t, 'quick-transfer');
    await _snap(t, 'send-en-dark', 'v2s4');
    await t.tap(find.text('Receive'));
    await settle(t, 20);
    await _snap(t, 'receive-en-dark', 'v2s4');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('task sync v2s5', (t) async {
    final light = fakeComputer();
    installFakeFiles(light, toPhone: {'brief.pdf': List<int>.filled(2400, 1)});
    final h = await boot(t, server: light, boundary: _shot, mascot: false);
    await _tap(t, 'tab-workbench');
    await _tap(t, 'quick-sync');
    await settle(t, 20);
    await _snap(t, 'scope-zh-light', 'v2s5');
    await t.tap(find.byKey(const Key('sync-file-brief.pdf')));
    await settle(t);
    await t.tap(find.byKey(const Key('start-sync')));
    await settle(t, 20);
    await _snap(t, 'done-zh-light', 'v2s5');
    await h.close(t);

    _dark(t);
    final dark = fakeComputer();
    installFakeFiles(dark, toPhone: {'brief.pdf': List<int>.filled(2400, 1)});
    final h2 = await boot(t, server: dark, language: 'en', boundary: _shot, mascot: false);
    await _tap(t, 'tab-workbench');
    await _tap(t, 'quick-sync');
    await settle(t, 20);
    await _snap(t, 'scope-en-dark', 'v2s5');
    await t.tap(find.byKey(const Key('start-sync')));
    await settle(t, 20);
    await _snap(t, 'done-en-dark', 'v2s5');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('home', (t) async {
    final h = await boot(t, server: _moreSessions(), boundary: _shot, mascot: true);
    await _tap(t, 'tab-workbench');
    await _snap(t, '05-home-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, server: _englishComputer(), language: 'en', boundary: _shot, mascot: true);
    await _tap(t, 'tab-workbench');
    await _snap(t, '06-home-en-dark');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('agents', (t) async {
    final h = await boot(t, server: _moreSessions(), boundary: _shot, mascot: true);
    await _tap(t, 'tab-sessions');
    await _snap(t, '07-agents-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, server: _englishComputer(), language: 'en', boundary: _shot, mascot: true);
    await _tap(t, 'tab-sessions');
    await _snap(t, '08-agents-en-dark');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('file transfer, devices, sync, coming soon', (t) async {
    final h = await boot(t, server: _moreSessions(), boundary: _shot, mascot: true);
    await _tap(t, 'tab-workbench');
    await _tap(t, 'quick-transfer');
    await _snap(t, '09-transfer-zh-light');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'quick-sync');
    await _tap(t, 'start-sync');
    await _snap(t, '11-sync-zh-light');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'device-capsule');
    await _snap(t, '20-coming-soon-zh-light');
    await _tap(t, 'device-sheet-close');
    await _tap(t, 'tab-settings');
    await _tap(t, 'open-devices');
    await _snap(t, '10-devices-zh-light');
    await h.close(t);
  }, skip: _skip);

  testWidgets('me', (t) async {
    final h = await boot(t, boundary: _shot, mascot: true);
    await _tap(t, 'tab-settings');
    await _snap(t, '12-me-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, language: 'en', boundary: _shot, mascot: true);
    await _tap(t, 'tab-settings');
    await _snap(t, '13-me-en-dark');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('device detail', (t) async {
    final h = await boot(t, server: _moreSessions(), boundary: _shot, mascot: true);
    await _tap(t, 'tab-settings');
    await _tap(t, 'open-devices');
    await _tap(t, 'computer-card');
    await _snap(t, '14-device-detail-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, server: _englishComputer(), language: 'en', boundary: _shot, mascot: true);
    await _tap(t, 'tab-settings');
    await _tap(t, 'open-devices');
    await _tap(t, 'computer-card');
    await _snap(t, '21-device-detail-en-dark');
    await h2.close(t);
  }, skip: _skip);

  testWidgets('session + approval', (t) async {
    final h = await boot(t, server: _richComputer(), boundary: _shot, mascot: true);
    await _tap(t, 'tab-sessions');
    await _tap(t, 'session-c:b');
    await _snap(t, '15-session-approval-zh-light');
    await h.close(t);
    _dark(t);
    final h2 = await boot(t, server: _richComputer(), boundary: _shot, mascot: true);
    await _tap(t, 'tab-sessions');
    await _tap(t, 'session-c:b');
    await _snap(t, '16-session-approval-zh-dark');
    await h2.close(t);
    t.platformDispatcher.clearPlatformBrightnessTestValue();
    final h3 = await boot(t, server: _englishComputer(), language: 'en', boundary: _shot, mascot: true);
    await _tap(t, 'tab-sessions');
    await _tap(t, 'session-c:b');
    await _snap(t, '17-session-approval-en-light');
    await h3.close(t);
  }, skip: _skip);

  testWidgets('session streaming with stop, tool expanded', (t) async {
    final h = await boot(t, server: _richComputer(approvals: false, streaming: true), boundary: _shot, mascot: true);
    await _tap(t, 'tab-sessions');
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
    await _tap(t, 'tab-sessions');
    await _tap(t, 'session-c:b');
    h.dialer.directResults.clear();
    h.server.current!.drop();
    await settle(t);
    await _snap(t, '22-session-offline-zh-light');
    t.state<NavigatorState>(find.byType(Navigator)).pop();
    await settle(t, 16);
    await _tap(t, 'tab-workbench');
    await _snap(t, '23-home-offline-zh-light');
    await h.close(t);
  }, skip: _skip);

  testWidgets('empty, unreachable and loading', (t) async {
    final srv = fakeComputer();
    srv.handlers['sessions.list'] = (_) => {'sessions': []};
    final h = await boot(t, server: srv, boundary: _shot, mascot: true);
    await _tap(t, 'tab-sessions');
    await _snap(t, '24-agents-empty-zh-light');
    await h.close(t);

    final h2 = await boot(t, reachable: false, boundary: _shot, mascot: true);
    expect(h2.client.phase, Phase.offline);
    await _tap(t, 'tab-sessions');
    await _snap(t, '25-agents-unreachable-zh-light');
    await h2.close(t);

    final h3 = await boot(t, boundary: _shot, reachable: false, mascot: true);
    await _tap(t, 'tab-sessions');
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
    await _tap(t, 'tab-workbench');
    await _snap(t, '01-home-mascot-off-zh-light', 'v3b');
    await _tap(t, 'tab-sessions');
    await _snap(t, '02-agents-mascot-off-zh-light', 'v3b');
    await _tap(t, 'tab-settings');
    await _snap(t, '03-me-mascot-off-zh-light', 'v3b');
    await _tap(t, 'open-general');
    await _snap(t, '04-general-mascot-off-zh-light', 'v3b');
    await _tap(t, 'mascot-switch');
    await _snap(t, '05-general-mascot-on-zh-light', 'v3b');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'tab-workbench');
    await _snap(t, '06-home-mascot-on-zh-light', 'v3b');
    await h.close(t);
    final h2 = await boot(t, server: _moreSessions(), boundary: _shot);
    await _tap(t, 'tab-settings');
    await _tap(t, 'open-devices');
    await _snap(t, '07-devices-mascot-off-zh-light', 'v3b');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'tab-workbench');
    await _tap(t, 'device-capsule');
    await _snap(t, '08-coming-soon-mascot-off-zh-light', 'v3b');
    await h2.close(t);
    _dark(t);
    final h3 = await boot(t, server: _englishComputer(), language: 'en', boundary: _shot);
    await _tap(t, 'tab-workbench');
    await _snap(t, '09-home-mascot-off-en-dark', 'v3b');
    await h3.close(t);
  }, skip: _skip);

  // v3c (user, 11/29): official brand mark and the desktop's agent icon set.
  testWidgets('v3c: brand logo and agent icons', (t) async {
    final h = await boot(t, paired: false, boundary: _shot);
    await _snap(t, '01-welcome-logo-zh-light', 'v3c');
    await h.close(t);
    final h2 = await boot(t, server: _everyAgent(), boundary: _shot);
    await _tap(t, 'tab-workbench');
    await _snap(t, '03-home-mascot-off-zh-light', 'v3c');
    await _tap(t, 'tab-sessions');
    await _snap(t, '04-agents-icons-zh-light', 'v3c');
    await h2.close(t);
    _dark(t);
    final h3 = await boot(t, paired: false, language: 'en', boundary: _shot);
    await _snap(t, '02-welcome-logo-en-dark', 'v3c');
    await h3.close(t);
    final h4 = await boot(t, server: _everyAgent(), language: 'en', boundary: _shot);
    await _tap(t, 'tab-workbench');
    await _snap(t, '06-home-mascot-off-en-dark', 'v3c');
    await _tap(t, 'tab-sessions');
    await _snap(t, '05-agents-icons-en-dark', 'v3c');
    await h4.close(t);
  }, skip: _skip);
  // v3d (user, 11/29): session Markdown aligned with the desktop Agents conversation.
  testWidgets('v3d: session markdown', (t) async {
    Future<void> open() async {
      await _tap(t, 'tab-sessions');
      await _tap(t, 'session-c:b');
    }

    Future<void> up(double dy) async {
      await t.drag(find.byKey(const Key('transcript')), Offset(0, dy));
      await settle(t);
    }

    final h = await boot(t, server: _mdComputer(), boundary: _shot);
    await open();
    await _snap(t, '01-md-sample-bottom-zh-light', 'v3d');
    await up(560);
    await _snap(t, '02-md-sample-top-zh-light', 'v3d');
    await h.close(t);

    final h2 = await boot(t, server: _mdComputer(streaming: true), boundary: _shot);
    await open();
    await _snap(t, '03-md-streaming-open-fence-zh-light', 'v3d');
    await h2.close(t);

    final h3 = await boot(t, server: _mdComputer(plan: true), boundary: _shot);
    await open();
    await _snap(t, '04-md-plan-approval-zh-light', 'v3d');
    await h3.close(t);

    _dark(t);
    final h5 = await boot(t, server: _mdComputer(), boundary: _shot);
    await open();
    await _snap(t, '05-md-sample-bottom-zh-dark', 'v3d');
    await up(560);
    await _snap(t, '06-md-sample-top-zh-dark', 'v3d');
    await h5.close(t);
  }, skip: _skip);

  testWidgets('v3d: session markdown (English)', (t) async {
    Future<void> open() async {
      await _tap(t, 'tab-sessions');
      await _tap(t, 'session-c:b');
    }

    Future<void> up(double dy) async {
      await t.drag(find.byKey(const Key('transcript')), Offset(0, dy));
      await settle(t);
    }

    final h4 = await boot(t, server: _mdComputer(en: true), language: 'en', boundary: _shot);
    await open();
    await _snap(t, '07-md-sample-bottom-en-light', 'v3d');
    await up(560);
    await _snap(t, '08-md-sample-top-en-light', 'v3d');
    await h4.close(t);

    _dark(t);
    final h6 = await boot(t, server: _mdComputer(en: true, streaming: true), language: 'en', boundary: _shot);
    await open();
    await _snap(t, '09-md-streaming-open-fence-en-dark', 'v3d');
    await h6.close(t);
  }, skip: _skip);
  // v3e (user, 11/29): the desktop's light / dark themes instead of the warm draft.
  Future<void> v3eSet(WidgetTester t, String theme) async {
    Future<void> open() async {
      await _tap(t, 'tab-sessions');
      await _tap(t, 'session-c:b');
    }

    final h = await boot(t, paired: false, boundary: _shot);
    await _snap(t, '01-welcome-zh-$theme', 'v3e');
    await h.close(t);

    final h2 = await boot(t, server: _moreSessions(), boundary: _shot);
    await _tap(t, 'tab-workbench');
    await _snap(t, '02-home-zh-$theme', 'v3e');
    await _tap(t, 'tab-sessions');
    await _snap(t, '03-agents-zh-$theme', 'v3e');
    await _tap(t, 'tab-settings');
    await _snap(t, '04-me-zh-$theme', 'v3e');
    await _tap(t, 'open-general');
    await _snap(t, '05-settings-general-zh-$theme', 'v3e');
    await h2.close(t);

    final h3 = await boot(t, server: _mdComputer(), boundary: _shot);
    await open();
    await _snap(t, '06-session-md-bottom-zh-$theme', 'v3e');
    await t.drag(find.byKey(const Key('transcript')), const Offset(0, 560));
    await settle(t);
    await _snap(t, '07-session-md-top-zh-$theme', 'v3e');
    await h3.close(t);

    final h4 = await boot(t, server: _mdComputer(streaming: true), boundary: _shot);
    await open();
    await _snap(t, '08-session-streaming-zh-$theme', 'v3e');
    await h4.close(t);

    final h5 = await boot(t, server: _mdComputer(plan: true), boundary: _shot);
    await open();
    await _snap(t, '09-plan-approval-zh-$theme', 'v3e');
    await h5.close(t);
  }

  testWidgets('v3e: desktop light theme (zh)', (t) async {
    await v3eSet(t, 'light');
  }, skip: _skip);

  testWidgets('v3e: desktop dark theme (zh)', (t) async {
    _dark(t);
    await v3eSet(t, 'dark');
  }, skip: _skip);

  testWidgets('v3e: desktop light theme (en)', (t) async {
    final srv = _mdComputer(en: true);
    srv.handlers['sessions.list'] = _englishComputer().handlers['sessions.list']!;
    final h = await boot(t, server: srv, language: 'en', boundary: _shot);
    await _tap(t, 'tab-workbench');
    await _snap(t, '10-home-en-light', 'v3e');
    await _tap(t, 'tab-sessions');
    await _tap(t, 'session-c:b');
    await _snap(t, '11-session-md-en-light', 'v3e');
    await h.close(t);
  }, skip: _skip);


  Future<void> v2s1Set(WidgetTester t, String theme, {String language = 'zh'}) async {
    final h = await boot(t, server: _moreSessions(), language: language, boundary: _shot);
    await _snap(t, '01-sessions-$language-$theme', 'v2s1');
    await _tap(t, 'device-capsule');
    await _snap(t, '02-device-sheet-$language-$theme', 'v2s1');
    await _tap(t, 'device-sheet-close');
    await _tap(t, 'session-c:b');
    await _snap(t, '03-session-$language-$theme', 'v2s1');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'tab-workbench');
    await _snap(t, '04-workbench-$language-$theme', 'v2s1');
    await _tap(t, 'tab-sessions');
    await _snap(t, '05-agents-$language-$theme', 'v2s1');
    await _tap(t, 'tab-workbench');
    await _tap(t, 'quick-transfer');
    await _snap(t, '06-file-transfer-$language-$theme', 'v2s1');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'quick-sync');
    await _snap(t, '07-task-sync-$language-$theme', 'v2s1');
    await _tap(t, 'page-back', 16);
    await _tap(t, 'tab-settings');
    await _snap(t, '08-settings-$language-$theme', 'v2s1');
    await h.close(t);
  }

  testWidgets('v2s1: eight screens light (zh)', (t) async {
    await v2s1Set(t, 'light');
  }, skip: _skip);

  testWidgets('v2s1: eight screens dark (zh)', (t) async {
    _dark(t);
    await v2s1Set(t, 'dark');
  }, skip: _skip);

  Future<void> v2s2Set(WidgetTester t, String theme, {String language = 'zh'}) async {
    final h = await boot(t, server: _moreSessions(), language: language, boundary: _shot);
    await _snap(t, '01-sessions-route-$language-$theme', 'v2s2');
    await _tap(t, 'device-capsule');
    await _snap(t, '02-device-sheet-$language-$theme', 'v2s2');
    await _tap(t, 'device-sheet-close');
    await _tap(t, 'tab-settings');
    await _snap(t, '03-settings-route-$language-$theme', 'v2s2');
    await h.close(t);
  }

  testWidgets('v2s2: route visibility light (zh)', (t) async {
    await v2s2Set(t, 'light');
  }, skip: _skip);

  testWidgets('v2s2: route visibility dark (zh)', (t) async {
    _dark(t);
    await v2s2Set(t, 'dark');
  }, skip: _skip);


  testWidgets('launch splash frames', (t) async {
    t.view.physicalSize = const Size(1170, 2532);
    t.view.devicePixelRatio = 3;
    t.view.padding = const FakeViewPadding(top: 141, bottom: 102);
    addTearDown(t.view.reset);

    Future<void> frame(String name, {required double reveal, bool dark = false}) async {
      final brightness = dark ? Brightness.dark : Brightness.light;
      t.platformDispatcher.platformBrightnessTestValue = brightness;
      addTearDown(t.platformDispatcher.clearPlatformBrightnessTestValue);
      await t.pumpWidget(const SizedBox());
      await t.pumpWidget(
        RepaintBoundary(
          key: _shot,
          child: MaterialApp(
            debugShowCheckedModeBanner: false,
            theme: buildTheme(brightness),
            home: LaunchSplashView(reveal: reveal, brightness: brightness),
          ),
        ),
      );
      await _snap(t, name, 'splash');
    }

    await frame('mid-zh-light', reveal: 0.28);
    await frame('settled-zh-light', reveal: 1);
    await frame('static-zh-light', reveal: 1);
    await frame('mark-zh-light', reveal: 0);
    await frame('mid-zh-dark', reveal: 0.28, dark: true);
    await frame('settled-zh-dark', reveal: 1, dark: true);
    await frame('static-zh-dark', reveal: 1, dark: true);
    await frame('mark-zh-dark', reveal: 0, dark: true);
  }, skip: _skip);

  testWidgets('launch splash skip button', (t) async {
    t.view.physicalSize = const Size(1170, 2532);
    t.view.devicePixelRatio = 3;
    t.view.padding = const FakeViewPadding(top: 141, bottom: 102);
    addTearDown(t.view.reset);

    Future<void> frame(String name, {required String label, bool dark = false}) async {
      final brightness = dark ? Brightness.dark : Brightness.light;
      t.platformDispatcher.platformBrightnessTestValue = brightness;
      addTearDown(t.platformDispatcher.clearPlatformBrightnessTestValue);
      await t.pumpWidget(const SizedBox());
      await t.pumpWidget(
        RepaintBoundary(
          key: _shot,
          child: MaterialApp(
            debugShowCheckedModeBanner: false,
            theme: buildTheme(brightness),
            home: LaunchSplashView(
              reveal: 1,
              brightness: brightness,
              onSkip: () {},
              skipLabel: label,
            ),
          ),
        ),
      );
      await _snap(t, name, 'splash-skip');
    }

    await frame('zh-light', label: '跳过');
    await frame('zh-dark', label: '跳过', dark: true);
    await frame('en-light', label: 'Skip');
    await frame('en-dark', label: 'Skip', dark: true);
  }, skip: _skip);

}
