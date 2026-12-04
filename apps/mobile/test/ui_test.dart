import 'package:flutter_svg/flutter_svg.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:nomi_mobile/core/client.dart';
import 'package:nomi_mobile/core/errors.dart';
import 'package:nomi_mobile/core/models.dart';
import 'package:nomi_mobile/core/store.dart';
import 'package:nomi_mobile/ui/markdown.dart';
import 'package:nomi_mobile/ui/session_screen.dart';
import 'package:nomi_mobile/ui/features_screen.dart';
import 'package:nomi_mobile/ui/icons.dart';
import 'package:nomi_mobile/ui/prefs.dart';
import 'package:nomi_mobile/ui/theme.dart';
import 'package:nomi_mobile/ui/widgets.dart';

import 'package:nomi_mobile/core/files.dart';

import 'fake_files.dart';
import 'ui_harness.dart';

void main() {
  group('pairing', () {
    testWidgets('paste: a foreign link is refused, a real one pairs and lands on the list', (t) async {
      final h = await boot(t, paired: false);
      expect(find.text('让每一种 AI 能力，\n都为你所用。'), findsOneWidget);
      await startPairing(t);
      expect(find.text('连接你的电脑'), findsOneWidget);
      await t.tap(find.byKey(const Key('pair-paste')));
      await settle(t);
      await t.enterText(find.byKey(const Key('pair-field')), 'https://example.com/#pair=abc');
      await t.tap(find.byKey(const Key('pair-submit')));
      await settle(t);
      expect(find.text('这不是配对链接'), findsOneWidget);
      expect(h.dialer.dials, isEmpty);

      await t.enterText(find.byKey(const Key('pair-field')), pairLink());
      await t.tap(find.byKey(const Key('pair-submit')));
      await settle(t, 12);
      expect(h.dialer.dials.first, 'direct 192.168.1.20:47800 pair');
      expect(h.client.phase, Phase.online);
      expect(find.byKey(const Key('home')), findsOneWidget);
      expect(find.text('studio-mac'), findsOneWidget);
      expect(h.secrets.values[storageKey], contains('"token":"tok"'));
      await h.close(t);
    });

    testWidgets('scan: the scanner result pairs', (t) async {
      final h = await boot(t, paired: false);
      h.scanResult = pairLink();
      await startPairing(t);
      await t.tap(find.byKey(const Key('pair-scan')));
      await settle(t);
      await t.tap(find.byKey(const Key('fake-scan')));
      await settle(t, 12);
      expect(h.client.phase, Phase.online);
      expect(find.byKey(const Key('home')), findsOneWidget);
      await h.close(t);
    });

    testWidgets('deep link: nomi-phone://pair pairs when unpaired', (t) async {
      final h = await boot(t, paired: false);
      h.links.add(Uri.parse(pairLink()));
      await settle(t, 12);
      expect(h.client.phase, Phase.online);
      expect(find.byKey(const Key('home')), findsOneWidget);
      await h.close(t);
    });

    testWidgets('deep link while paired asks before replacing the computer', (t) async {
      final h = await boot(t);
      h.links.add(Uri.parse(pairLink(host: '192.168.1.20', hostname: 'other-pc')));
      await settle(t);
      expect(find.text('添加这台电脑？'), findsOneWidget);
      await t.tap(find.byKey(const Key('confirm-replace')));
      await settle(t, 16);
      expect(h.dialer.dials, contains('direct 192.168.1.20:47800 pair'));
      expect(h.client.conn?.hostname, 'other-pc');
      await h.close(t);
    });

    testWidgets('short code: invalid input and a quiet LAN show plain reasons', (t) async {
      final h = await boot(t, paired: false);
      await startPairing(t);
      await t.tap(find.byKey(const Key('pair-code')));
      await settle(t);
      expect(find.byKey(const Key('pair-code-field')), findsOneWidget);
      await t.enterText(find.byKey(const Key('pair-code-field')), 'abc');
      await t.tap(find.byKey(const Key('pair-code-submit')));
      await settle(t);
      expect(find.text('请输入电脑上显示的 8 位短码'), findsOneWidget);
      await t.enterText(find.byKey(const Key('pair-code-field')), '7K3M-9Q2P');
      await t.tap(find.byKey(const Key('pair-code-submit')));
      await settle(t);
      expect(find.textContaining('没有找到电脑'), findsOneWidget);
      expect(h.client.phase, Phase.unpaired);
      await h.close(t);
    });

    testWidgets('an unreachable computer shows a plain reason, not a code', (t) async {
      final h = await boot(t, paired: false, reachable: false);
      await startPairing(t);
      await t.tap(find.byKey(const Key('pair-paste')));
      await settle(t);
      await t.enterText(find.byKey(const Key('pair-field')), pairLink());
      await t.tap(find.byKey(const Key('pair-submit')));
      await settle(t);
      expect(find.textContaining('连不上电脑'), findsOneWidget);
      await h.close(t);
    });
  });

  group('session list', () {
    testWidgets('status line and needs-you sessions first', (t) async {
      final h = await boot(t);
      await openTasks(t);
      expect(find.byKey(const Key('status-line')), findsOneWidget);
      expect(find.text('直连 · 局域网'), findsOneWidget);
      final waiting = t.getTopLeft(find.text('修复登录超时')).dy;
      final running = t.getTopLeft(find.text('跑一遍端到端测试')).dy;
      final idle = t.getTopLeft(find.text('整理发布说明')).dy;
      expect(waiting < running && running < idle, isTrue);
      expect(find.byKey(const Key('needs-you-c:b')), findsOneWidget);
      expect(find.byKey(const Key('needs-you-c:a')), findsNothing);
      expect(find.textContaining('等你批准'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('offline shows the reason and a retry countdown', (t) async {
      final h = await boot(t, reachable: false);
      expect(h.client.phase, Phase.offline);
      expect(find.textContaining('离线 · 电脑要开着'), findsOneWidget);
      expect(find.textContaining('秒后重试'), findsOneWidget);
      expect(find.textContaining('秒后重试'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('a session.update event re-sorts the list', (t) async {
      final h = await boot(t);
      await openTasks(t);
      h.server.push('session.update', {
        'sessionId': 'c:a',
        'id': 'c:a',
        'title': '整理发布说明',
        'status': 'waitingApproval',
        'updatedAt': 9,
      });
      await settle(t);
      expect(find.byKey(const Key('needs-you-c:a')), findsOneWidget);
      await h.close(t);
    });
  });

  group('session', () {
    Future<Harness> openWaiting(WidgetTester t) async {
      final h = await boot(t);
      await openTasks(t);
      await t.tap(find.byKey(const Key('session-c:b')));
      await settle(t, 12);
      return h;
    }

    testWidgets('renders roles and pins the approval card above the composer', (t) async {
      final h = await openWaiting(t);
      expect(find.text('登录接口偶尔超时，帮我查一下原因'), findsOneWidget);
      expect(find.text('Read  server/auth/pool.go'), findsOneWidget);
      final card = find.byKey(const Key('approval-card'));
      expect(card, findsOneWidget);
      expect(find.text('要运行 Bash'), findsOneWidget);
      expect(find.text('还有 1 张'), findsOneWidget);
      expect(t.getBottomLeft(card).dy <= t.getTopLeft(find.byKey(const Key('composer'))).dy, isTrue);
      // user right, assistant left
      final user = t.getTopRight(find.text('登录接口偶尔超时，帮我查一下原因')).dx;
      final asst = t.getTopLeft(find.text('先看一下最近的超时日志和连接池配置。')).dx;
      expect(user > 300 && asst < 40, isTrue);

      await t.tap(find.byKey(const Key('approval-approve')));
      await settle(t);
      expect(h.server.calls, contains('sessions.approve'));
      expect(find.text('要运行 Edit'), findsOneWidget);
      expect(find.text('还有 1 张'), findsNothing);
      await t.tap(find.byKey(const Key('approval-reject')));
      await settle(t);
      expect(h.server.calls, contains('sessions.reject'));
      expect(find.byKey(const Key('approval-card')), findsNothing);
      await h.close(t);
    });

    testWidgets('a plan card can only be rejected', (t) async {
      final srv = fakeComputer();
      srv.handlers['sessions.history'] = (p) => {
        'session': {'id': p['sessionId'], 'status': 'waitingApproval'},
        'events': [],
        'approvals': [
          {'id': 'p1', 'kind': 'plan', 'summary': '1. 改连接池 2. 加重试'},
        ],
        'watermark': 1,
      };
      srv.handlers['sessions.subscribe'] = (p) => {
        'session': {'id': p['sessionId'], 'status': 'waitingApproval'},
        'watermark': 1,
        'approvals': [
          {'id': 'p1', 'kind': 'plan', 'summary': '1. 改连接池 2. 加重试'},
        ],
      };
      final h = await boot(t, server: srv);
      await openTasks(t);
      await t.tap(find.byKey(const Key('session-c:b')));
      await settle(t, 12);
      expect(find.byKey(const Key('approval-reject')), findsOneWidget);
      expect(find.byKey(const Key('approval-approve')), findsNothing);
      expect(find.textContaining('计划请在电脑上批准'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('streaming text repaints only its own row; stop and send', (t) async {
      final h = await boot(t);
      await openTasks(t);
      await t.tap(find.byKey(const Key('session-t:c')));
      await settle(t, 12);
      h.server.push('session.message', {
        'sessionId': 't:c',
        'seq': 5,
        'message': {'id': 'm5', 'role': 'assistant', 'text': '正在', 'partial': true},
      });
      await settle(t);
      expect(find.text('正在 ●'), findsOneWidget);
      final before = t.state<State>(find.byKey(const ValueKey('m:m1')));
      h.server.push('session.message', {
        'sessionId': 't:c',
        'seq': 6,
        'message': {'id': 'm5', 'role': 'assistant', 'text': '正在跑测试', 'partial': true},
      });
      await settle(t);
      expect(find.text('正在跑测试 ●'), findsOneWidget);
      expect(identical(before, t.state<State>(find.byKey(const ValueKey('m:m1')))), isTrue);
      expect(find.byType(MessageTile), findsWidgets);

      await t.tap(find.byKey(const Key('composer-stop')));
      await settle(t);
      expect(h.server.calls, contains('sessions.cancel'));

      await t.enterText(find.byKey(const Key('composer')), '顺便看下覆盖率');
      await settle(t);
      await t.tap(find.byKey(const Key('composer-send')));
      await settle(t);
      expect(h.server.calls, contains('sessions.send'));
      expect(find.text('顺便看下覆盖率'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('scrolling up shows 回到最新, tapping it returns to the bottom', (t) async {
      final srv = fakeComputer();
      srv.handlers['sessions.subscribe'] = (p) => {
        'session': {'id': p['sessionId'], 'status': 'idle'},
        'watermark': 60,
      };
      srv.handlers['sessions.history'] = (p) => {
        'session': {'id': p['sessionId'], 'status': 'idle'},
        'events': [
          for (var i = 0; i < 60; i++) {'id': 'x$i', 'role': i.isEven ? 'user' : 'assistant', 'text': '第 $i 条消息'},
        ],
        'approvals': [],
        'watermark': 60,
      };
      final h = await boot(t, server: srv);
      await openTasks(t);
      await t.tap(find.byKey(const Key('session-c:a')));
      await settle(t, 12);
      expect(find.text('第 59 条消息'), findsOneWidget);
      expect(find.byKey(const Key('back-to-latest')), findsNothing);
      await t.drag(find.byKey(const Key('transcript')), const Offset(0, 900));
      await settle(t);
      expect(find.byKey(const Key('back-to-latest')), findsOneWidget);
      await t.tap(find.byKey(const Key('back-to-latest')));
      await settle(t, 12);
      expect(find.text('第 59 条消息'), findsOneWidget);
      expect(find.byKey(const Key('back-to-latest')), findsNothing);
      await h.close(t);
    });

    testWidgets('scrolled up: a growing reply and a new message do not move what you are reading', (t) async {
      final srv = fakeComputer();
      srv.handlers['sessions.history'] = (p) => {
        'session': {'id': p['sessionId'], 'status': 'running'},
        'events': [
          for (var i = 0; i < 40; i++)
            {'id': 'x$i', 'role': i.isEven ? 'user' : 'assistant', 'text': '第 $i 条消息', 'partial': i == 39},
        ],
        'approvals': [],
        'watermark': 40,
      };
      srv.handlers['sessions.subscribe'] = (p) => {
        'session': {'id': p['sessionId'], 'status': 'running'},
        'watermark': 40,
      };
      final h = await boot(t, server: srv);
      await openTasks(t);
      await t.tap(find.byKey(const Key('session-t:c')));
      await settle(t, 12);
      await t.drag(find.byKey(const Key('transcript')), const Offset(0, 260));
      await settle(t);
      final probe = find.text('第 30 条消息');
      expect(probe, findsOneWidget);
      final y0 = t.getTopLeft(probe).dy;

      h.server.push('session.message', {
        'sessionId': 't:c',
        'seq': 41,
        'message': {
          'id': 'x39',
          'role': 'assistant',
          'text': '第 39 条消息\n\n多了一段\n\n又多了一段，而且这一段比较长，会在手机屏幕上折成两行甚至三行来显示。',
          'partial': true,
        },
      });
      await settle(t);
      expect(t.getTopLeft(probe).dy, moreOrLessEquals(y0, epsilon: 0.5));

      h.server.push('session.message', {
        'sessionId': 't:c',
        'seq': 42,
        'message': {'id': 'x40', 'role': 'user', 'text': '新的一条'},
      });
      await settle(t);
      expect(t.getTopLeft(probe).dy, moreOrLessEquals(y0, epsilon: 0.5));

      await t.tap(find.byKey(const Key('back-to-latest')));
      await settle(t, 12);
      expect(find.text('新的一条'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('at the bottom, new output is followed', (t) async {
      final h = await boot(t);
      await openTasks(t);
      await t.tap(find.byKey(const Key('session-c:b')));
      await settle(t, 12);
      h.server.push('session.message', {
        'sessionId': 'c:b',
        'seq': 5,
        'message': {'id': 'm5', 'role': 'assistant', 'text': '好的，改完了。'},
      });
      await settle(t);
      expect(find.text('好的，改完了。'), findsOneWidget);
      expect(find.byKey(const Key('back-to-latest')), findsNothing);
      await h.close(t);
    });

    testWidgets('code fences render as a code block; tool rows expand', (t) async {
      final srv = fakeComputer();
      srv.handlers['sessions.history'] = (p) => {
        'session': {'id': p['sessionId'], 'status': 'idle'},
        'events': [
          {'id': 'a', 'role': 'assistant', 'text': '改成这样：\n\n```go\npool.Max = 16\n```'},
          {'id': 'b', 'role': 'tool', 'text': 'Bash  go test ./...\nok  server/auth 0.41s'},
        ],
        'approvals': [],
        'watermark': 2,
      };
      srv.handlers['sessions.subscribe'] = (p) => {
        'session': {'id': p['sessionId'], 'status': 'idle'},
        'watermark': 2,
      };
      final h = await boot(t, server: srv);
      await openTasks(t);
      await t.tap(find.byKey(const Key('session-c:a')));
      await settle(t, 12);
      expect(find.byType(CodeBlock), findsOneWidget);
      expect(find.text('pool.Max = 16'), findsOneWidget);
      expect(find.text('ok  server/auth 0.41s', findRichText: true), findsNothing);
      await t.tap(find.text('Bash  go test ./...'));
      await settle(t);
      expect(find.textContaining('ok  server/auth 0.41s'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('offline: composer is read-only and says why', (t) async {
      final h = await boot(t);
      await openTasks(t);
      await t.tap(find.byKey(const Key('session-c:a')));
      await settle(t, 12);
      h.dialer.directResults.clear();
      h.server.current!.drop();
      await settle(t);
      expect(find.text('离线时只能看缓存'), findsOneWidget);
      final send = t.widget<IconButton>(find.byKey(const Key('composer-send')));
      expect(send.onPressed, isNull);
      expect(find.byKey(const Key('composer-stop')), findsNothing);
      await h.close(t);
    });

    testWidgets('offline: a cached approval card stays visible but cannot be answered', (t) async {
      final h = await boot(t);
      await openTasks(t);
      await t.tap(find.byKey(const Key('session-c:b')));
      await settle(t, 12);
      h.dialer.directResults.clear();
      h.server.current!.drop();
      await settle(t);
      expect(find.byKey(const Key('approval-card')), findsOneWidget);
      expect(find.byKey(const Key('approval-offline')), findsOneWidget);
      expect(t.widget<FilledButton>(find.byKey(const Key('approval-approve'))).onPressed, isNull);
      expect(t.widget<OutlinedButton>(find.byKey(const Key('approval-reject'))).onPressed, isNull);
      await h.close(t);
    });
  });

  group('settings', () {
    testWidgets('device detail lists phones and the fingerprint; revoke on Settings asks, calls devices.revoke', (t) async {
      final h = await boot(t);
      await openSettings(t);
      await t.tap(find.byKey(const Key('open-devices')));
      await settle(t);
      await t.tap(find.byKey(const Key('computer-card')));
      await settle(t);
      await scrollTo(t, find.byKey(const Key('device-dev2')), find.byKey(const Key('device-detail')));
      expect(find.byKey(const Key('device-dev1')), findsOneWidget);
      expect(
        find.descendant(of: find.byKey(const Key('device-dev1')), matching: find.byKey(const Key('this-phone'))),
        findsOneWidget,
      );
      expect(find.text('abab abab abab abab\nabab abab abab abab'), findsOneWidget);
      await t.tap(find.byKey(const Key('page-back')));
      await settle(t, 16);
      await t.tap(find.byKey(const Key('page-back')));
      await settle(t, 16);
      await openSettings(t);
      expect(find.text('studio-mac'), findsWidgets);
      await scrollTo(t, find.byKey(const Key('revoke')), find.byKey(const Key('settings')));
      await t.tap(find.byKey(const Key('revoke')));
      await settle(t);
      expect(find.text('撤销这台手机'), findsWidgets);
      await t.tap(find.byKey(const Key('confirm-action')));
      await settle(t, 12);
      expect(h.server.calls, contains('devices.revoke'));
      expect(h.client.phase, Phase.unpaired);
      expect(h.secrets.values[storageKey], isNot(contains('tok')));
      expect(find.text('这台手机已被撤销，需要重新配对'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('language switch changes every screen to English', (t) async {
      final h = await boot(t);
      await openSettings(t);
      await scrollTo(t, find.byKey(const Key('open-general')), find.byKey(const Key('settings')));
      await t.tap(find.byKey(const Key('open-general')));
      await settle(t);
      await t.tap(find.text('English'));
      await settle(t);
      expect(h.prefs.language, 'en');
      expect(find.text('General'), findsOneWidget);
      expect(find.text('Language'), findsOneWidget);
      await t.tap(find.byKey(const Key('page-back')));
      await settle(t, 12);
      expect(find.byType(GeneralScreen), findsNothing);
      await scrollTo(t, find.byKey(const Key('revoke')), find.byKey(const Key('settings')));
      expect(find.text('Revoke this phone'), findsOneWidget);
      await openSessions(t);
      expect(find.text('Direct · local network'), findsOneWidget);
      expect(find.text('Needs you'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('forget clears only this phone (no devices.revoke)', (t) async {
      final h = await boot(t);
      await openSettings(t);
      await t.tap(find.byKey(const Key('open-devices')));
      await settle(t);
      await t.tap(find.byKey(const Key('computer-card')));
      await settle(t);
      await scrollTo(t, find.byKey(const Key('forget')), find.byKey(const Key('device-detail')));
      await t.tap(find.byKey(const Key('forget')));
      await settle(t);
      await t.tap(find.byKey(const Key('confirm-action')));
      await settle(t, 12);
      expect(h.server.calls, isNot(contains('devices.revoke')));
      expect(h.client.phase, Phase.unpaired);
      expect(find.text('连接你的电脑'), findsOneWidget);
      await h.close(t);
    });
  });

  group('home and new pages', () {
    testWidgets('the Nomi character is off by default and the Settings switch brings it back', (t) async {
      bool artShown(String asset) =>
          find.byWidgetPredicate((w) => w is ArtImage && w.asset == asset).evaluate().isNotEmpty;
      final h = await boot(t);
      expect(h.prefs.showMascot, isFalse);
      expect(artShown(Art.homeMascot), isFalse);
      await openWorkbench(t);
      expect(artShown(Art.homeMascot), isFalse);
      await openSettings(t);
      expect(find.text('显示诺米形象'), findsOneWidget);
      expect(t.widget<Switch>(find.byKey(const Key('mascot-switch'))).value, isFalse);
      await t.tap(find.byKey(const Key('mascot-switch')));
      await settle(t);
      expect(h.prefs.showMascot, isTrue);
      expect((h.prefs.store as MemoryPrefsStore).value, contains('"mascot":true'));
      expect(artShown(Art.homeMascot), isTrue);
      await openWorkbench(t);
      expect(artShown(Art.homeMascot), isTrue);
      await h.close(t);
    });

    testWidgets('agent tiles use the desktop icon set, never letter tiles', (t) async {
      const cases = {
        'claude': 'agent-brand-claudecode',
        'codex': 'agent-brand-codex-color',
        'gemini': 'agent-brand-gemini',
        'grok': 'agent-brand-grok',
        'nomi': 'agent-brand-nomi',
        '': 'agent-brand-nomi',
        'someday-agent': 'agent-brand-generic',
      };
      for (final dark in [false, true]) {
        await t.pumpWidget(
          MaterialApp(
            theme: buildTheme(dark ? Brightness.dark : Brightness.light),
            home: Scaffold(
              body: Column(
                children: [
                  for (final b in cases.keys)
                    AgentIcon(key: Key('tile-$b'), backend: b, fallback: NomiIconData.messageCircle),
                ],
              ),
            ),
          ),
        );
        await t.pump(const Duration(seconds: 1)); // let the theme cross-fade finish
        for (final MapEntry(key: b, value: k) in cases.entries) {
          final tile = find.byKey(Key('tile-$b'));
          expect(
            find.descendant(of: tile, matching: find.byKey(Key(k))),
            findsOneWidget,
            reason: b,
          );
          expect(
            find.descendant(of: tile, matching: find.byType(Text)),
            findsNothing,
            reason: b,
          );
        }
        for (final b in ['claude', 'codex', 'gemini', 'grok']) {
          final svg = find.descendant(of: find.byKey(Key('tile-$b')), matching: find.byType(SvgPicture));
          expect(svg, findsOneWidget, reason: b);
        }
      }
      // grok is a monochrome mark: it takes the theme's text colour so it reads on dark tiles too.
      final grok = t.widget<SvgPicture>(
        find.descendant(of: find.byKey(const Key('tile-grok')), matching: find.byType(SvgPicture)),
      );
      expect(
        grok.colorFilter,
        ColorFilter.mode(buildTheme(Brightness.dark).extension<NomiColors>()!.text, BlendMode.srcIn),
      );
    });

    test('the character preference persists and defaults to off', () async {
      final store = MemoryPrefsStore();
      final fresh = Prefs(store);
      await fresh.load();
      expect(fresh.showMascot, isFalse);
      await fresh.setShowMascot(true);
      final again = Prefs(store);
      await again.load();
      expect(again.showMascot, isTrue);
      store.value = '{"language":"en"}';
      final old = Prefs(store);
      await old.load();
      expect(old.showMascot, isFalse);
      expect(old.language, 'en');
      expect(old.themeMode, '');
      expect(old.taskReminders, isFalse);
    });

    testWidgets('workbench counts agents and filters sessions tab', (t) async {
      final h = await boot(t);
      await openWorkbench(t);
      expect(find.byKey(const Key('wb-running-count')), findsOneWidget);
      expect(find.descendant(of: find.byKey(const Key('wb-running-count')), matching: find.text('1')), findsOneWidget);
      expect(find.descendant(of: find.byKey(const Key('wb-confirm-count')), matching: find.text('1')), findsOneWidget);
      expect(find.byKey(const Key('wb-pending-banner')), findsOneWidget);
      await t.tap(find.byKey(const Key('wb-running-count')));
      await settle(t);
      expect(find.byKey(const Key('session-list')), findsOneWidget);
      expect(find.byKey(const Key('session-c:a')), findsNothing);
      expect(find.byKey(const Key('session-c:b')), findsNothing);
      expect(find.byKey(const Key('session-t:c')), findsOneWidget);
      await t.tap(find.byKey(const Key('filter-confirm')));
      await settle(t);
      expect(find.byKey(const Key('session-c:b')), findsOneWidget);
      expect(find.byKey(const Key('session-t:c')), findsNothing);
      await t.tap(find.byKey(const Key('filter-done')));
      await settle(t);
      expect(find.byKey(const Key('session-c:a')), findsOneWidget);
      expect(find.byKey(const Key('session-c:b')), findsNothing);
      await h.close(t);
    });

    testWidgets('workbench exposes real tools and device detail stays honest', (t) async {
      final h = await boot(t);
      await openWorkbench(t);
      expect(find.byKey(const Key('quick-assist')), findsNothing);
      await t.tap(find.byKey(const Key('quick-transfer')));
      await settle(t);
      expect(find.textContaining('文件传输即将支持'), findsNothing);
      expect(find.text('设计稿.zip'), findsNothing);
      expect(find.text('还没有传输记录'), findsOneWidget);
      await t.tap(find.byKey(const Key('page-back')));
      await settle(t, 16);
      await openSettings(t);
      await t.tap(find.byKey(const Key('open-devices')));
      await settle(t);
      await t.tap(find.byKey(const Key('computer-card')));
      await settle(t);
      expect(find.byKey(const Key('action-send-file')), findsOneWidget);
      expect(find.byKey(const Key('action-sync')), findsOneWidget);
      expect(find.byKey(const Key('metrics')), findsNothing);
      await h.close(t);
    });

    testWidgets('file transfer send shows real progress then delivered', (t) async {
      final h = await boot(t);
      installFakeFiles(h.server);
      h.picker.next.add(memoryFile('notes.txt', 'hello from the phone'.codeUnits));
      await openWorkbench(t);
      await t.tap(find.byKey(const Key('quick-transfer')));
      await settle(t);
      await t.tap(find.byKey(const Key('transfer-drop')));
      await settle(t, 30);
      expect(find.byKey(const Key('transfer-progress')), findsWidgets);
      expect(find.textContaining('已送达'), findsWidgets);
      expect(find.text('notes.txt'), findsWidgets);
      expect(h.server.calls, contains('files.put.finish'));
      expect(find.text('设计稿.zip'), findsNothing);
      await h.close(t);
    });

    testWidgets('file transfer oversize is a clear error and does not call put', (t) async {
      final h = await boot(t);
      installFakeFiles(h.server);
      h.picker.next.add(memoryFile('huge.bin', const [1, 2, 3], size: fileMaxBytes + 1));
      await openWorkbench(t);
      await t.tap(find.byKey(const Key('quick-transfer')));
      await settle(t);
      await t.tap(find.byKey(const Key('transfer-drop')));
      await settle(t, 16);
      expect(find.textContaining('超过 25 MB'), findsWidgets);
      expect(h.server.calls.where((c) => c.startsWith('files.put')), isEmpty);
      await h.close(t);
    });

    testWidgets('file transfer receive lists computer files and saves them', (t) async {
      final h = await boot(t);
      installFakeFiles(h.server, toPhone: {'brief.pdf': 'from the computer'.codeUnits});
      await openWorkbench(t);
      await t.tap(find.byKey(const Key('quick-transfer')));
      await settle(t);
      await t.tap(find.text('从电脑接收'));
      await settle(t, 20);
      expect(find.text('brief.pdf'), findsOneWidget);
      await t.tap(find.byKey(const Key('transfer-remote-brief.pdf')));
      await settle(t, 30);
      expect(find.textContaining('已保存到本机'), findsWidgets);
      expect(h.received['brief.pdf'], 'from the computer'.codeUnits);
      await h.close(t);
    });

    testWidgets('task sync pulls list and history over the live link and records last sync', (t) async {
      final h = await boot(t);
      await openWorkbench(t);
      await t.tap(find.byKey(const Key('quick-sync')));
      await settle(t);
      expect(find.text('尚未同步'), findsOneWidget);
      expect(find.textContaining('任务同步即将支持'), findsNothing);
      expect(find.descendant(of: find.byKey(const Key('sync-files')), matching: find.text('即将支持')), findsNothing);
      await t.tap(find.byKey(const Key('start-sync')));
      await settle(t, 40);
      expect(h.server.calls, contains('sessions.list'));
      expect(h.server.calls.where((c) => c == 'sessions.history').length, greaterThanOrEqualTo(3));
      expect(find.textContaining('上次同步于刚刚'), findsOneWidget);
      expect(find.textContaining('已同步'), findsWidgets);
      expect(find.textContaining('3 个任务'), findsWidgets);
      final cached = await h.client.cache.loadTranscript('c:a');
      expect(cached, isNotEmpty);
      await h.close(t);
    });

    testWidgets('task sync requires a scope and stays honest when offline', (t) async {
      final h = await boot(t, reachable: false);
      await openWorkbench(t);
      await t.tap(find.byKey(const Key('quick-sync')));
      await settle(t);
      await t.tap(find.byKey(const Key('sync-tasks')));
      await t.tap(find.byKey(const Key('sync-history')));
      await t.tap(find.byKey(const Key('sync-files')));
      await settle(t);
      await t.tap(find.byKey(const Key('start-sync')));
      await settle(t, 12);
      expect(find.text('请至少选择 1 项'), findsOneWidget);
      expect(h.server.calls, isNot(contains('sessions.history')));
      await t.tap(find.byKey(const Key('sync-tasks')));
      await settle(t);
      await t.tap(find.byKey(const Key('start-sync')));
      await settle(t, 16);
      expect(find.text('连上电脑后才能同步'), findsOneWidget);
      expect(find.text('尚未同步'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('task sync downloads only files the user checked via files.*', (t) async {
      final h = await boot(t);
      installFakeFiles(h.server, toPhone: {
        'brief.pdf': 'from the computer'.codeUnits,
        'skip.txt': 'leave me'.codeUnits,
      });
      await openWorkbench(t);
      await t.tap(find.byKey(const Key('quick-sync')));
      await settle(t, 20);
      expect(find.text('brief.pdf'), findsOneWidget);
      await t.tap(find.byKey(const Key('sync-file-brief.pdf')));
      await settle(t);
      await t.tap(find.byKey(const Key('start-sync')));
      await settle(t, 40);
      expect(h.received['brief.pdf'], 'from the computer'.codeUnits);
      expect(h.received.containsKey('skip.txt'), isFalse);
      expect(h.server.calls, contains('files.get.chunk'));
      expect(find.textContaining('1 个文件'), findsWidgets);
      await h.close(t);
    });

    testWidgets('add device opens pairing without forgetting the current computer', (t) async {
      final h = await boot(t);
      await openSettings(t);
      await t.tap(find.byKey(const Key('open-devices')));
      await settle(t);
      expect(find.text('上次活跃：刚刚'), findsOneWidget);
      await t.tap(find.byKey(const Key('add-device')));
      await settle(t);
      expect(find.text('添加另一台电脑？'), findsOneWidget);
      await t.tap(find.byKey(const Key('confirm-action')));
      await settle(t, 12);
      expect(h.client.phase, Phase.online);
      expect(h.client.pairedHosts, hasLength(1));
      expect(find.text('添加电脑'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('scan from the device sheet goes through the replace prompt', (t) async {
      final h = await boot(t);
      h.scanResult = pairLink(hostname: 'other-pc');
      await t.tap(find.byKey(const Key('device-capsule')));
      await settle(t);
      await t.tap(find.byKey(const Key('scan-button')));
      await settle(t);
      await t.tap(find.byKey(const Key('fake-scan')));
      await settle(t);
      expect(find.text('添加这台电脑？'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('three-tab bar, device sheet, new-session entry and theme tiles', (t) async {
      final h = await boot(t);
      expect(find.byKey(const Key('tab-sessions')), findsOneWidget);
      expect(find.byKey(const Key('tab-workbench')), findsOneWidget);
      expect(find.byKey(const Key('tab-settings')), findsOneWidget);
      expect(find.byKey(const Key('tab-agents')), findsNothing);
      expect(find.byKey(const Key('tab-home')), findsNothing);
      expect(find.byKey(const Key('tab-tasks')), findsNothing);
      expect(find.byKey(const Key('tab-me')), findsNothing);
      expect(find.text('当前设备的对话记录'), findsOneWidget);
      expect(find.text('置顶重点'), findsOneWidget);
      expect(find.text('最近时间流'), findsOneWidget);
      await t.tap(find.byKey(const Key('new-session')));
      await settle(t, 16);
      expect(find.byKey(const Key('coming-soon')), findsOneWidget);
      await t.tap(find.text('知道了'));
      await settle(t, 16);
      await t.tap(find.byKey(const Key('device-capsule')));
      await settle(t);
      expect(find.byKey(const Key('device-sheet')), findsOneWidget);
      expect(find.text('切换当前工作空间关联的主机'), findsOneWidget);
      expect(find.text('studio-mac'), findsWidgets);
      await t.tap(find.byKey(const Key('device-sheet-close')));
      await settle(t, 16);
      await t.tap(find.byKey(const Key('session-c:b')));
      await settle(t, 12);
      expect(find.text('继续这段会话···'), findsOneWidget);
      await t.tap(find.byKey(const Key('page-back')));
      await settle(t, 16);
      await openSettings(t);
      expect(find.text('此手机的连接与偏好'), findsOneWidget);
      await t.tap(find.byKey(const Key('theme-dark')));
      await settle(t);
      expect(h.prefs.themeMode, 'dark');
      await t.tap(find.byKey(const Key('theme-light')));
      await settle(t);
      expect(h.prefs.themeMode, 'light');
      await t.tap(find.byKey(const Key('theme-system')));
      await settle(t);
      expect(h.prefs.themeMode, '');
      expect(t.widget<Switch>(find.byKey(const Key('reminders-switch'))).value, isFalse);
      expect(find.byKey(const Key('device-capsule-route')), findsOneWidget);
      expect(find.text('局域网'), findsWidgets);
      await h.close(t);
    });

    testWidgets('capsule and settings show tunnel or relay, not a hardcoded LAN label', (t) async {
      final srv = fakeComputer();
      srv.handlers['hello'] = (_) => {
            'protocol': 1,
            'reachability': 'tunnel',
            'tls': {'spkiSha256': pin},
          };
      final h = await boot(t, server: srv);
      expect(find.text('自建通道'), findsWidgets);
      expect(h.client.reachability, 'tunnel');
      await openSettings(t);
      expect(find.textContaining('自建通道'), findsWidgets);
      await h.close(t);
    });

    testWidgets('device sheet lists every real pairing and can switch; sample names stay out', (t) async {
      final pinB = 'cd' * 32;
      final h = await boot(t);
      final serverB = fakeComputer();
      serverB.handlers['hello'] = (_) => {
            'protocol': 1,
            'reachability': 'lan',
            'tls': {'spkiSha256': pinB},
          };
      h.dialer.directResults['10.0.0.8:47800'] = 'ok';
      h.dialer.servers['10.0.0.8:47800'] = serverB;
      await h.client.pair(PairLink(host: '10.0.0.8', port: 47800, secret: 's', hostname: 'office-pc', tlsPin: pinB));
      await settle(t);
      expect(h.client.pairedHosts, hasLength(2));
      expect(find.text('office-pc'), findsWidgets);
      await t.tap(find.byKey(const Key('device-capsule')));
      await settle(t);
      expect(find.text('studio-mac'), findsWidgets);
      expect(find.text('office-pc'), findsWidgets);
      expect(find.text('MacBook Pro'), findsNothing);
      expect(find.text('Windows PC'), findsNothing);
      expect(find.text('Mac mini'), findsNothing);
      expect(find.textContaining('示例设备'), findsNothing);
      await t.tap(find.byKey(Key('device-option-$pin')));
      await settle(t, 16);
      expect(h.client.conn?.hostname, 'studio-mac');
      await h.close(t);
    });

    testWidgets('needs-you link opens the approval session only when reminders are on', (t) async {
      final h = await boot(t);
      h.links.add(Uri.parse('nomi-phone://needs-you'));
      await settle(t, 16);
      expect(find.text('继续这段会话···'), findsNothing);
      h.prefs.setTaskReminders(true);
      h.links.add(Uri.parse('nomi-phone://needs-you'));
      await settle(t, 20);
      expect(find.text('继续这段会话···'), findsOneWidget);
      expect(find.text('需要你批准'), findsWidgets);
      await h.close(t);
    });

    testWidgets('live session.reminder shows in-app alert only when reminders are on and opens session', (t) async {
      final h = await boot(t);
      h.server.push('session.reminder', {'sessionId': 'c:b', 'kind': 'approval'});
      await settle(t);
      expect(find.byKey(const Key('live-reminder-bar')), findsNothing);

      h.prefs.setTaskReminders(true);
      h.server.push('session.reminder', {'sessionId': 'c:b', 'kind': 'approval'});
      await settle(t);
      expect(find.byKey(const Key('live-reminder-bar')), findsOneWidget);
      expect(find.text('有操作正在等你批准'), findsOneWidget);

      await t.tap(find.byKey(const Key('live-reminder-view')));
      await settle(t, 16);
      expect(find.text('继续这段会话···'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('background push settings can be configured and tested from the phone', (t) async {
      final srv = fakeComputer();
      Map<String, Object?>? saved;
      var tested = false;
      srv.handlers['push.set'] = (p) {
        saved = Map<String, Object?>.from(p);
        return {
          'enabled': p['enabled'] == true,
          'url': '${p['url'] ?? ''}',
          'hasToken': (p['token'] is String && (p['token'] as String).isNotEmpty),
          'lastSentAt': 0,
          'lastError': '',
        };
      };
      srv.handlers['push.test'] = (_) {
        tested = true;
        return {
          'enabled': true,
          'url': 'https://ntfy.example.com/nomi-test',
          'hasToken': true,
          'lastSentAt': 100,
          'lastError': '',
        };
      };
      final h = await boot(t, server: srv);
      await openSettings(t);
      await scrollTo(t, find.byKey(const Key('open-push-settings')), find.byKey(const Key('settings')));
      await t.tap(find.byKey(const Key('open-push-settings')));
      await settle(t);

      await t.tap(find.byKey(const Key('push-enable-switch')));
      await settle(t);

      // 非法地址在本地拦截
      await t.enterText(find.byKey(const Key('push-url-field')), 'http://ntfy.example.com/bad');
      await t.tap(find.byKey(const Key('push-save')));
      await settle(t);
      expect(saved, isNull);
      expect(find.textContaining('https://'), findsWidgets);

      await t.enterText(find.byKey(const Key('push-url-field')), 'https://ntfy.example.com/nomi-test');
      await t.enterText(find.byKey(const Key('push-token-field')), 'tk_phone');
      await t.tap(find.byKey(const Key('push-save')));
      await settle(t);
      expect(saved?['enabled'], isTrue);
      expect(saved?['url'], 'https://ntfy.example.com/nomi-test');
      expect(saved?['token'], 'tk_phone');
      expect(find.text('后台推送配置已保存'), findsOneWidget);

      await t.tap(find.byKey(const Key('push-test')));
      await settle(t);
      expect(tested, isTrue);
      expect(find.text('测试推送已发送'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('stops auto reconnect after 3 retries and shows offline chip', (t) async {
      final h = await boot(t, reachable: false);
      expect(h.client.phase, Phase.offline);
      expect(h.client.nextRetry, isNotNull);

      // 推进第 1、2、3 次自动重连耗尽
      await t.pump(const Duration(seconds: 2));
      await t.pump();
      await t.pump(const Duration(seconds: 3));
      await t.pump();
      await t.pump(const Duration(seconds: 6));
      await t.pump();

      expect(h.client.phase, Phase.offline);
      expect(h.client.nextRetry, isNull);
      expect(find.byKey(const Key('device-capsule-offline')), findsOneWidget);
      expect(find.textContaining('秒后重试'), findsNothing);

      // 点击「重试」应重置计数并恢复在线
      h.dialer.directResults['10.0.0.2:47800'] = 'ok';
      await t.tap(find.text('重试').first);
      await settle(t, 12);
      expect(h.client.phase, Phase.online);
      await h.close(t);
    });

    testWidgets('can create session and switch runtime, and shows specific send error', (t) async {
      final srv = fakeComputer();
      var currentBackend = 'api';
      srv.handlers['sessions.runtimes'] = (p) => {
            'sessionId': p['sessionId'] ?? '',
            'current': currentBackend,
            'projectId': (p['sessionId'] ?? '') == 'c:new' ? 'p1' : '',
            'canSwitch': true,
            'runtimes': [
              {'id': 'api', 'available': true, 'status': 'ready'},
              {'id': 'claude', 'available': true, 'requiresProject': true, 'status': 'ready'},
              {'id': 'codex', 'available': true, 'requiresProject': true, 'status': 'ready'},
            ],
            'projects': [
              {'id': 'p1', 'name': 'Demo Repo', 'folder': 'demo-repo'},
            ],
          };
      srv.handlers['sessions.modelCatalog'] = (p) {
        final b = '${p['backend'] ?? currentBackend}';
        return {
          'state': {
            'sessionId': p['sessionId'] ?? '',
            'backend': b,
            'source': 'local',
            'availableSources': ['local'],
            'model': '',
            'supportedEfforts': ['low', 'medium', 'high'],
            'canSwitchModel': true,
          },
          'models': const [],
        };
      };
      srv.handlers['sessions.create'] = (p) {
        currentBackend = '${p['backend']}';
        return {
          'session': {
            'id': 'c:new',
            'kind': 'conversation',
            'title': '${p['title'] ?? '新对话'}',
            'status': 'idle',
            'backend': currentBackend,
            'projectId': '${p['projectId'] ?? ''}',
            'projectName': '${p['projectId'] ?? ''}' == 'p1' ? 'Demo Repo' : '',
            'updatedAt': DateTime.now().millisecondsSinceEpoch,
          }
        };
      };
      srv.handlers['sessions.switchRuntime'] = (p) {
        currentBackend = '${p['backend']}';
        return {
          'session': {
            'id': p['sessionId'],
            'kind': 'conversation',
            'title': 'Mobile Created',
            'status': 'idle',
            'backend': currentBackend,
            'projectId': '${p['projectId'] ?? 'p1'}',
            'projectName': 'Demo Repo',
            'updatedAt': DateTime.now().millisecondsSinceEpoch,
          }
        };
      };
      srv.handlers['sessions.history'] = (p) => {
            'session': {
              'id': p['sessionId'],
              'title': 'Mobile Created',
              'status': 'idle',
              'backend': currentBackend,
            },
            'events': [],
            'approvals': [],
            'watermark': 1,
          };
      srv.handlers['sessions.subscribe'] = (p) => {
            'session': {
              'id': p['sessionId'],
              'title': 'Mobile Created',
              'status': 'idle',
              'backend': currentBackend,
            },
            'approvals': [],
            'watermark': 1,
            'replay': [],
          };
      srv.handlers['sessions.send'] = (_) => throw RpcError('UNAVAILABLE', '请先配置模型');

      final h = await boot(t, server: srv);
      await openTasks(t);

      // 1) 新建会话：选择 Claude + 项目
      await t.tap(find.byKey(const Key('new-session')));
      await settle(t, 12);
      expect(find.byKey(const Key('new-session-sheet')), findsOneWidget);
      await t.enterText(find.byKey(const Key('new-session-title')), 'Mobile Created');
      await t.tap(find.byKey(const Key('runtime-option-claude')));
      await settle(t);
      await t.tap(find.byKey(const Key('project-option-p1')));
      await settle(t);
      await t.tap(find.byKey(const Key('runtime-confirm')));
      await settle(t, 16);

      expect(find.text('Mobile Created'), findsWidgets);
      expect(find.byKey(const Key('model-selector-pill')), findsOneWidget);

      // 2) 在一体化的底座与模型抽屉内切换底座到 Codex
      await t.tap(find.byKey(const Key('model-selector-pill')));
      await settle(t, 12);
      expect(find.byKey(const Key('model-selector-sheet')), findsOneWidget);
      await t.tap(find.byKey(const Key('model-runtime-chip-codex')));
      await settle(t, 8);
      await t.tap(find.byKey(const Key('model-switch-runtime-only')));
      await settle(t, 12);
      await t.tap(find.byKey(const Key('model-sheet-close')));
      await settle(t, 10);
      expect(find.descendant(of: find.byKey(const Key('model-selector-pill')), matching: find.text('Codex')), findsOneWidget);

      // 3) 发送失败时显示服务端具体原因而非笼统文案
      await t.enterText(find.byKey(const Key('composer')), 'hello');
      await settle(t);
      await t.tap(find.byKey(const Key('composer-send')));
      await settle(t, 12);
      expect(find.textContaining('请先配置模型'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('assistant trailing thinking and tool trace collapse cleanly', (t) async {
      final srv = fakeComputer();
      srv.handlers['sessions.history'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'idle'},
            'events': [
              {
                'id': 'm1',
                'role': 'assistant',
                'text': '已经排查完成。\n\n💭 先检查连接池上限与超时配置\n🔧 Read server/auth/pool.go ✓\nvar Max = 16',
              },
            ],
            'approvals': [],
            'watermark': 1,
          };
      srv.handlers['sessions.subscribe'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'idle'},
            'watermark': 1,
          };
      final h = await boot(t, server: srv);
      await openTasks(t);
      await t.tap(find.byKey(const Key('session-c:a')));
      await settle(t, 12);
      expect(find.text('已经排查完成。'), findsOneWidget);
      // 移动端默认极简模式：过程步骤默认收起为单行折叠条，点击后再展开完整思考与工具轨迹
      expect(find.byKey(const Key('minimal-steps-toggle')), findsOneWidget);
      expect(find.byKey(const Key('thinking-tile')), findsNothing);
      await t.tap(find.byKey(const Key('minimal-steps-toggle')));
      await settle(t);
      expect(find.byKey(const Key('thinking-tile')), findsOneWidget);
      expect(find.text('Read server/auth/pool.go'), findsOneWidget);
      expect(find.text('var Max = 16'), findsNothing);
      await t.tap(find.text('Read server/auth/pool.go'));
      await settle(t);
      expect(find.text('var Max = 16'), findsOneWidget);
      await h.close(t);
    });
  });
}
