import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:nomi_mobile/core/client.dart';
import 'package:nomi_mobile/core/store.dart';
import 'package:nomi_mobile/ui/markdown.dart';
import 'package:nomi_mobile/ui/session_screen.dart';
import 'package:nomi_mobile/ui/settings_screen.dart';

import 'ui_harness.dart';

void main() {
  group('pairing', () {
    testWidgets('paste: a foreign link is refused, a real one pairs and lands on the list', (t) async {
      final h = await boot(t, paired: false);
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
      expect(find.byKey(const Key('session-list')), findsOneWidget);
      expect(find.text('studio-mac'), findsOneWidget);
      expect(h.secrets.values[storageKey], contains('"token":"tok"'));
      await h.close(t);
    });

    testWidgets('scan: the scanner result pairs', (t) async {
      final h = await boot(t, paired: false);
      h.scanResult = pairLink();
      await t.tap(find.byKey(const Key('pair-scan')));
      await settle(t);
      await t.tap(find.byKey(const Key('fake-scan')));
      await settle(t, 12);
      expect(h.client.phase, Phase.online);
      expect(find.byKey(const Key('session-list')), findsOneWidget);
      await h.close(t);
    });

    testWidgets('deep link: nomi-phone://pair pairs when unpaired', (t) async {
      final h = await boot(t, paired: false);
      h.links.add(Uri.parse(pairLink()));
      await settle(t, 12);
      expect(h.client.phase, Phase.online);
      expect(find.byKey(const Key('session-list')), findsOneWidget);
      await h.close(t);
    });

    testWidgets('deep link while paired asks before replacing the computer', (t) async {
      final h = await boot(t);
      h.links.add(Uri.parse(pairLink(host: '192.168.1.20', hostname: 'other-pc')));
      await settle(t);
      expect(find.text('换成另一台电脑？'), findsOneWidget);
      await t.tap(find.byKey(const Key('confirm-replace')));
      await settle(t, 16);
      expect(h.dialer.dials, contains('direct 192.168.1.20:47800 pair'));
      expect(h.client.conn?.hostname, 'other-pc');
      await h.close(t);
    });

    testWidgets('an unreachable computer shows a plain reason, not a code', (t) async {
      final h = await boot(t, paired: false, reachable: false);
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
      await h.close(t);
    });

    testWidgets('a session.update event re-sorts the list', (t) async {
      final h = await boot(t);
      h.server.push('session.update', {'sessionId': 'c:a', 'id': 'c:a', 'title': '整理发布说明', 'status': 'waitingApproval', 'updatedAt': 9});
      await settle(t);
      expect(find.byKey(const Key('needs-you-c:a')), findsOneWidget);
      await h.close(t);
    });
  });

  group('session', () {
    Future<Harness> openWaiting(WidgetTester t) async {
      final h = await boot(t);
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
              {'id': 'p1', 'kind': 'plan', 'summary': '1. 改连接池 2. 加重试'}
            ],
            'watermark': 1,
          };
      srv.handlers['sessions.subscribe'] = (p) => {'session': {'id': p['sessionId'], 'status': 'waitingApproval'}, 'watermark': 1, 'approvals': [
            {'id': 'p1', 'kind': 'plan', 'summary': '1. 改连接池 2. 加重试'}
          ]};
      final h = await boot(t, server: srv);
      await t.tap(find.byKey(const Key('session-c:b')));
      await settle(t, 12);
      expect(find.byKey(const Key('approval-reject')), findsOneWidget);
      expect(find.byKey(const Key('approval-approve')), findsNothing);
      expect(find.textContaining('计划请在电脑上批准'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('streaming text repaints only its own row; stop and send', (t) async {
      final h = await boot(t);
      await t.tap(find.byKey(const Key('session-t:c')));
      await settle(t, 12);
      h.server.push('session.message', {
        'sessionId': 't:c',
        'seq': 5,
        'message': {'id': 'm5', 'role': 'assistant', 'text': '正在', 'partial': true}
      });
      await settle(t);
      expect(find.text('正在 ●'), findsOneWidget);
      final before = t.state<State>(find.byKey(const ValueKey('m:m1')));
      h.server.push('session.message', {
        'sessionId': 't:c',
        'seq': 6,
        'message': {'id': 'm5', 'role': 'assistant', 'text': '正在跑测试', 'partial': true}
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
      srv.handlers['sessions.subscribe'] = (p) => {'session': {'id': p['sessionId'], 'status': 'idle'}, 'watermark': 60};
      srv.handlers['sessions.history'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'idle'},
            'events': [
              for (var i = 0; i < 60; i++) {'id': 'x$i', 'role': i.isEven ? 'user' : 'assistant', 'text': '第 $i 条消息'}
            ],
            'approvals': [],
            'watermark': 60,
          };
      final h = await boot(t, server: srv);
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
              for (var i = 0; i < 40; i++) {'id': 'x$i', 'role': i.isEven ? 'user' : 'assistant', 'text': '第 $i 条消息', 'partial': i == 39}
            ],
            'approvals': [],
            'watermark': 40,
          };
      srv.handlers['sessions.subscribe'] = (p) => {'session': {'id': p['sessionId'], 'status': 'running'}, 'watermark': 40};
      final h = await boot(t, server: srv);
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
        'message': {'id': 'x39', 'role': 'assistant', 'text': '第 39 条消息\n\n多了一段\n\n又多了一段，而且这一段比较长，会在手机屏幕上折成两行甚至三行来显示。', 'partial': true}
      });
      await settle(t);
      expect(t.getTopLeft(probe).dy, moreOrLessEquals(y0, epsilon: 0.5));

      h.server.push('session.message', {
        'sessionId': 't:c',
        'seq': 42,
        'message': {'id': 'x40', 'role': 'user', 'text': '新的一条'}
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
      await t.tap(find.byKey(const Key('session-c:b')));
      await settle(t, 12);
      h.server.push('session.message', {
        'sessionId': 'c:b',
        'seq': 5,
        'message': {'id': 'm5', 'role': 'assistant', 'text': '好的，改完了。'}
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
      srv.handlers['sessions.subscribe'] = (p) => {'session': {'id': p['sessionId'], 'status': 'idle'}, 'watermark': 2};
      final h = await boot(t, server: srv);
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
    testWidgets('device list marks this phone; revoke asks, calls devices.revoke and returns to pairing', (t) async {
      final h = await boot(t);
      await t.tap(find.byKey(const Key('open-settings')));
      await settle(t);
      expect(find.byKey(const Key('device-dev1')), findsOneWidget);
      expect(find.byKey(const Key('device-dev2')), findsOneWidget);
      expect(find.descendant(of: find.byKey(const Key('device-dev1')), matching: find.byKey(const Key('this-phone'))), findsOneWidget);
      expect(find.text('abab abab abab abab\nabab abab abab abab'), findsOneWidget);
      await t.ensureVisible(find.byKey(const Key('revoke')));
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
      await t.tap(find.byKey(const Key('open-settings')));
      await settle(t);
      await t.tap(find.text('English'));
      await settle(t);
      expect(h.prefs.language, 'en');
      expect(find.text('Settings'), findsOneWidget);
      expect(find.text('Paired devices'), findsOneWidget);
      await t.pageBack();
      await settle(t, 12);
      expect(find.byType(SettingsScreen), findsNothing);
      expect(find.text('Direct · local network'), findsOneWidget);
      expect(find.textContaining('Needs you'), findsOneWidget);
      await h.close(t);
    });

    testWidgets('forget clears only this phone (no devices.revoke)', (t) async {
      final h = await boot(t);
      await t.tap(find.byKey(const Key('open-settings')));
      await settle(t);
      await t.ensureVisible(find.byKey(const Key('forget')));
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
}
