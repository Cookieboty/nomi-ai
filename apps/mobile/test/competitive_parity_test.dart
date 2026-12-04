import 'dart:async';
import 'dart:convert';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:nomi_mobile/core/models.dart';
import 'package:nomi_mobile/platform/live_activity.dart';
import 'package:nomi_mobile/platform/speech.dart';

import 'fake_files.dart';
import 'ui_harness.dart';

/// 1x1 transparent PNG bytes for clean Image.memory decoding in widget tests.
final _png1x1 = base64Decode(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
);

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('Dynamic Island & Live Updates', () {
    testWidgets('LiveActivityController syncs priority, hides on same session, handles quick action', (t) async {
      final calls = <MethodCall>[];
      const ch = MethodChannel('test/live_activity');
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger.setMockMethodCallHandler(ch, (call) async {
        calls.add(call);
        return true;
      });
      addTearDown(() => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger.setMockMethodCallHandler(ch, null));

      final h = await boot(t);
      final quickActions = <(String, String)>[];
      final ctrl = LiveActivityController(
        client: h.client,
        prefs: h.prefs,
        channel: ch,
        onQuickAction: (action, sid) => quickActions.add((action, sid)),
      );
      await settle(t);

      // Default fixture has c:b (waitingApproval) prioritized over t:c (running).
      expect(ctrl.state.active, isTrue);
      expect(ctrl.state.status, 'waitingApproval');
      expect(ctrl.state.badgeText, isNotEmpty);
      expect(ctrl.state.sessionId, 'c:b');
      expect(ctrl.state.canQuickApprove, isTrue);
      expect(calls.where((c) => c.method == 'sync'), isNotEmpty);

      // Simulating viewing the same session sets activeSessionId async.
      ctrl.setActiveSession('c:b');
      await settle(t);
      expect(ctrl.activeSessionId, 'c:b');

      // Disabling liveIsland ends platform Live Activity cleanly.
      await h.prefs.setLiveIsland(false);
      await settle(t);
      expect(ctrl.state.active, isFalse);
      expect(calls.where((c) => c.method == 'end'), isNotEmpty);

      // Simulate Android notification quick approve callback.
      const codec = StandardMethodCodec();
      await TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger.handlePlatformMessage(
        ch.name,
        codec.encodeMethodCall(const MethodCall('onNotificationAction', {'action': 'approve', 'sessionId': 'c:b'})),
        (_) {},
      );
      expect(quickActions, [('approve', 'c:b')]);

      ctrl.dispose();
      await h.close(t);
    });

    testWidgets('LiveIslandBar shows top pill, supports quick-approve, and settings switch toggles it', (t) async {
      final approved = <Map<String, dynamic>>[];
      final srv = fakeComputer();
      srv.handlers['sessions.approve'] = (p) {
        approved.add(Map<String, dynamic>.from(p));
        return {'ok': true};
      };
      final h = await boot(t, server: srv);

      // Visible on session list because c:b needs approval.
      expect(find.byKey(const Key('live-island-bar')), findsOneWidget);
      expect(find.byKey(const Key('live-island-approve')), findsOneWidget);

      // Settings toggle hides and re-shows LiveIslandBar.
      await openSettings(t);
      await scrollTo(t, find.byKey(const Key('live-island-switch')), find.byKey(const Key('settings')));
      await t.tap(find.byKey(const Key('live-island-switch')));
      await settle(t);
      expect(h.prefs.liveIsland, isFalse);
      expect(find.byKey(const Key('live-island-bar')), findsNothing);

      await t.tap(find.byKey(const Key('live-island-switch')));
      await settle(t);
      expect(h.prefs.liveIsland, isTrue);
      expect(find.byKey(const Key('live-island-bar')), findsOneWidget);

      // Quick-approve directly from LiveIslandBar.
      await t.tap(find.byKey(const Key('live-island-approve')));
      await settle(t, 12);
      expect(approved, hasLength(1));
      expect(approved.first['sessionId'], 'c:b');
      expect(approved.first['approvalId'], 'ap1');

      // Deep link to open session hides LiveIslandBar for that active session.
      h.links.add(Uri.parse('nomi-phone://session?sessionId=t:c'));
      await settle(t, 14);
      expect(find.byKey(const Key('composer')), findsOneWidget);
      // t:c is currently prioritized in LiveIsland because ap1 resolved? No, c:b still has ap2 on server!
      // Verify opening c:b hides the island bar automatically.
      await t.tap(find.byKey(const Key('page-back')));
      await settle(t, 12);
      await t.tap(find.byKey(const Key('live-island-open')));
      await settle(t, 14);
      expect(find.byKey(const Key('approval-card')), findsOneWidget);
      expect(find.byKey(const Key('live-island-bar')), findsNothing);

      await h.close(t);
    });
  });

  group('Workspace Diff & Granular Approvals', () {
    testWidgets('SessionDiffSheet shows workspace changes and unified patch', (t) async {
      final srv = fakeComputer();
      srv.handlers['sessions.changes'] = (p) => {
            'available': true,
            'branch': 'feat/island',
            'project': 'nomi-ai',
            'additions': 12,
            'deletions': 3,
            'files': [
              {
                'path': 'apps/mobile/lib/ui/app.dart',
                'status': 'M',
                'additions': 12,
                'deletions': 3,
                'patch': '@@ -1,2 +1,3 @@\n-old\n+new line',
              },
            ],
          };
      final h = await boot(t, server: srv);
      await t.tap(find.byKey(const Key('session-c:a')));
      await settle(t, 14);

      expect(find.byKey(const Key('session-diff-chip')), findsOneWidget);
      await t.tap(find.byKey(const Key('session-diff-chip')));
      await settle(t, 12);

      expect(find.byKey(const Key('session-diff-sheet')), findsOneWidget);
      expect(find.text('feat/island'), findsOneWidget);
      expect(find.byKey(const Key('diff-file-apps/mobile/lib/ui/app.dart')), findsOneWidget);
      expect(find.textContaining('+new line'), findsOneWidget);

      await h.close(t);
    });

    testWidgets('Plan approval with acceptEdits, allow_session, and reject with feedback', (t) async {
      final approved = <Map<String, dynamic>>[];
      final rejected = <Map<String, dynamic>>[];
      final srv = fakeComputer();
      srv.handlers['sessions.history'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'waitingApproval', 'backend': 'claude'},
            'events': [],
            'approvals': [
              {
                'id': 'plan1',
                'kind': 'plan',
                'summary': '1. Update client\n2. Run tests',
                'canApprovePlan': true,
              },
              {
                'id': 'tool1',
                'kind': 'tool',
                'toolName': 'Bash',
                'summary': 'go test ./...',
                'canAllowSession': true,
                'options': [
                  {'id': 'allow_once', 'kind': 'allow_once', 'name': 'Allow once'},
                  {'id': 'allow_session', 'kind': 'allow_always', 'name': 'Allow session'},
                ],
              },
              {
                'id': 'tool2',
                'kind': 'tool',
                'toolName': 'Edit',
                'summary': 'file.dart',
              },
            ],
            'watermark': 1,
          };
      srv.handlers['sessions.subscribe'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'waitingApproval', 'backend': 'claude'},
            'approvals': [
              {
                'id': 'plan1',
                'kind': 'plan',
                'summary': '1. Update client\n2. Run tests',
                'canApprovePlan': true,
              },
              {
                'id': 'tool1',
                'kind': 'tool',
                'toolName': 'Bash',
                'summary': 'go test ./...',
                'canAllowSession': true,
                'options': [
                  {'id': 'allow_once', 'kind': 'allow_once', 'name': 'Allow once'},
                  {'id': 'allow_session', 'kind': 'allow_always', 'name': 'Allow session'},
                ],
              },
              {
                'id': 'tool2',
                'kind': 'tool',
                'toolName': 'Edit',
                'summary': 'file.dart',
              },
            ],
            'watermark': 1,
          };
      srv.handlers['sessions.approve'] = (p) {
        approved.add(Map<String, dynamic>.from(p));
        return {'ok': true};
      };
      srv.handlers['sessions.reject'] = (p) {
        rejected.add(Map<String, dynamic>.from(p));
        return {'ok': true};
      };

      final h = await boot(t, server: srv);
      await t.tap(find.byKey(const Key('session-c:b')));
      await settle(t, 14);

      // 1) Approve Plan with acceptEdits
      expect(find.byKey(const Key('plan-mode-auto')), findsOneWidget);
      await t.tap(find.byKey(const Key('plan-mode-auto')));
      await settle(t);
      await t.tap(find.byKey(const Key('approval-approve')));
      await settle(t, 10);
      expect(approved.last['approvalId'], 'plan1');
      expect(approved.last['choice'], 'acceptEdits');

      // 2) Allow for session
      expect(find.byKey(const Key('approval-allow-session')), findsOneWidget);
      await t.tap(find.byKey(const Key('approval-allow-session')));
      await settle(t, 10);
      expect(approved.last['approvalId'], 'tool1');
      expect(approved.last['optionId'], 'allow_session');

      // 3) Reject with feedback
      await t.tap(find.byKey(const Key('approval-feedback-toggle')));
      await settle(t);
      await t.enterText(find.byKey(const Key('approval-feedback-input')), 'Use safe helper instead');
      await t.tap(find.byKey(const Key('approval-reject-with-feedback')));
      await settle(t, 10);
      expect(rejected.last['approvalId'], 'tool2');
      expect(rejected.last['feedback'], 'Use safe helper instead');

      await h.close(t);
    });
  });

  group('Multimodal, Pagination, Structured Trace, Search & Input', () {
    testWidgets('picks and sends image attachment, uploads large image in chunks, renders chat-asset image', (t) async {
      final sends = <Map<String, dynamic>>[];
      final fetchedUrls = <String>[];
      final srv = fakeComputer();
      srv.handlers['sessions.history'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'idle'},
            'events': [
              {
                'id': 'm1',
                'role': 'assistant',
                'text': 'Look below:',
                'imageItems': [
                  {'url': 'chat-asset://images/demo.png', 'mime': 'image/png'},
                ],
              },
            ],
            'approvals': [],
            'watermark': 1,
          };
      srv.handlers['sessions.image.get'] = (p) {
        fetchedUrls.add('${p['url']}');
        return {'data': base64Encode(_png1x1), 'done': true};
      };
      srv.handlers['sessions.send'] = (p) {
        sends.add(Map<String, dynamic>.from(p));
        return {'ok': true};
      };
      final uploadedChunks = <int>[];
      srv.handlers['sessions.image.start'] = (_) => {'id': 'img1', 'maxChunk': 32768};
      srv.handlers['sessions.image.chunk'] = (p) {
        uploadedChunks.add((p['offset'] as num).toInt());
        return {'received': (p['offset'] as num).toInt()};
      };
      srv.handlers['sessions.image.finish'] = (_) => {'url': 'chat-asset://images/uploaded.png'};

      final h = await boot(t, server: srv);
      await t.tap(find.byKey(const Key('session-c:a')));
      await settle(t, 14);
      expect(fetchedUrls, contains('chat-asset://images/demo.png'));
      expect(find.byKey(const ValueKey('md-img')), findsOneWidget);

      // Pick image from Composer & send without requiring text
      h.picker.next.add(memoryFile('shot.png', _png1x1));
      await t.tap(find.byKey(const Key('composer-attach')));
      await settle(t, 10);
      expect(find.byKey(const Key('composer-remove-image-0')), findsOneWidget);

      await t.tap(find.byKey(const Key('composer-send')));
      await settle(t, 10);
      expect(sends, hasLength(1));
      expect((sends.first['images'] as List).length, 1);

      // Direct client chunk upload for image > 72 KiB
      final big = Uint8List.fromList(List<int>.filled(80 * 1024, 65));
      await h.client.send(
        h.client.open!,
        'big image',
        images: [PendingImageAttachment(name: 'big.png', mime: 'image/png', bytes: big)],
      );
      expect(uploadedChunks.length, greaterThanOrEqualTo(3));
      expect((sends.last['images'] as List).first['url'], 'chat-asset://images/uploaded.png');

      await h.close(t);
    });

    testWidgets('loadOlderHistory prepends earlier messages and structured trace renders cleanly', (t) async {
      final historyCalls = <Map<String, dynamic>>[];
      final srv = fakeComputer();
      srv.handlers['sessions.history'] = (p) {
        historyCalls.add(Map<String, dynamic>.from(p));
        if (p['beforeSeq'] == 10) {
          return {
            'session': {'id': p['sessionId'], 'status': 'idle'},
            'more': false,
            'events': [
              {'id': 'm0', 'seq': 5, 'role': 'user', 'text': 'Earliest question'},
            ],
            'approvals': [],
            'watermark': 12,
          };
        }
        return {
          'session': {'id': p['sessionId'], 'status': 'idle'},
          'more': true,
          'events': [
            {
              'id': 'm10',
              'seq': 10,
              'role': 'assistant',
              'text': 'Structured answer',
              'durationMs': 1400,
              'trace': [
                {'id': 't1', 'kind': 'thinking', 'detail': 'Checking logs'},
                {'id': 't2', 'kind': 'tool', 'name': 'Bash', 'title': 'Bash go test', 'status': 'done', 'durationMs': 600},
                {'id': 't3', 'kind': 'agent', 'name': 'Research', 'title': 'Research helper', 'status': 'done'},
              ],
            },
          ],
          'approvals': [],
          'watermark': 12,
        };
      };
      srv.handlers['sessions.subscribe'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'idle'},
            'watermark': 12,
          };

      final h = await boot(t, server: srv);
      await t.tap(find.byKey(const Key('session-c:a')));
      await settle(t, 14);

      expect(find.text('Structured answer'), findsOneWidget);
      // 默认极简模式：过程条先收起，不直接在正文下平铺 10 几行工具，也不显示残留 running 转圈
      expect(find.byKey(const Key('minimal-steps-toggle')), findsOneWidget);
      expect(find.byKey(const Key('thinking-tile')), findsNothing);
      expect(find.text('Bash go test'), findsNothing);
      await t.tap(find.byKey(const Key('minimal-steps-toggle')));
      await settle(t);
      expect(find.byKey(const Key('minimal-steps-body')), findsOneWidget);
      expect(find.byKey(const Key('thinking-tile')), findsOneWidget);
      expect(find.text('Bash go test'), findsOneWidget);
      expect(find.text('600ms'), findsOneWidget);
      expect(find.byKey(const Key('load-older-history')), findsOneWidget);

      await t.tap(find.byKey(const Key('load-older-history')));
      await settle(t, 12);
      expect(historyCalls.any((c) => c['beforeSeq'] == 10), isTrue);
      expect(find.text('Earliest question'), findsOneWidget);

      await h.close(t);
    });

    testWidgets('settled assistant message settles any leftover running tool status in minimal mode', (t) async {
      final srv = fakeComputer();
      srv.handlers['sessions.history'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'idle'},
            'events': [
              {
                'id': 'm_finished',
                'role': 'assistant',
                'text': '已结束轮次的结果',
                'partial': false,
                'durationMs': 12000,
                'trace': [
                  {'id': 't1', 'kind': 'tool', 'name': 'workspace_run', 'title': 'go test', 'status': 'running'},
                ],
              },
            ],
            'approvals': [],
            'watermark': 2,
          };
      srv.handlers['sessions.subscribe'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'idle'},
            'watermark': 2,
          };

      final h = await boot(t, server: srv);
      await t.tap(find.byKey(const Key('session-c:a')));
      await settle(t, 14);

      expect(find.byKey(const Key('minimal-steps-toggle')), findsOneWidget);
      await t.tap(find.byKey(const Key('minimal-steps-toggle')));
      await settle(t);
      // 已定稿消息里绝不能残留转圈加载器
      expect(
        find.descendant(of: find.byKey(const Key('minimal-steps-body')), matching: find.byType(CircularProgressIndicator)),
        findsNothing,
      );

      await h.close(t);
    });

    testWidgets('search sessions, project filter pills, and optional no-project create', (t) async {
      final created = <Map<String, dynamic>>[];
      final srv = fakeComputer();
      srv.handlers['sessions.list'] = (_) => {
            'sessions': [
              {
                'id': 'c:1',
                'title': 'Alpha Fix',
                'status': 'idle',
                'backend': 'claude',
                'projectId': 'p1',
                'projectName': 'Repo A',
                'updatedAt': 1000,
              },
              {
                'id': 'c:2',
                'title': 'Beta Docs',
                'status': 'idle',
                'backend': 'api',
                'projectId': 'p2',
                'projectName': 'Repo B',
                'updatedAt': 900,
              },
            ],
          };
      srv.handlers['sessions.runtimes'] = (p) => {
            'current': 'api',
            'canSwitch': true,
            'runtimes': [
              {'id': 'api', 'available': true, 'requiresProject': false},
              {'id': 'claude', 'available': true, 'requiresProject': true},
            ],
            'projects': [
              {'id': 'p1', 'name': 'Repo A', 'folder': 'repo-a'},
            ],
          };
      srv.handlers['sessions.create'] = (p) {
        created.add(Map<String, dynamic>.from(p));
        return {
          'session': {'id': 'c:new', 'title': 'General Chat', 'status': 'idle', 'backend': 'api', 'updatedAt': 2000},
        };
      };

      final h = await boot(t, server: srv);

      // Search box filters sessions live
      await t.enterText(find.byKey(const Key('session-search')), 'Beta');
      await settle(t);
      expect(find.text('Beta Docs'), findsOneWidget);
      expect(find.text('Alpha Fix'), findsNothing);
      await t.tap(find.byKey(const Key('session-search-clear')));
      await settle(t);
      expect(find.text('Alpha Fix'), findsOneWidget);

      // Project filter pill filters by projectId
      await t.tap(find.byKey(const Key('project-filter-p1')));
      await settle(t);
      expect(find.text('Alpha Fix'), findsOneWidget);
      expect(find.text('Beta Docs'), findsNothing);
      await t.tap(find.byKey(const Key('project-filter-all')));
      await settle(t);

      // Creating session with api allows explicit project-option-none
      await t.tap(find.byKey(const Key('new-session')));
      await settle(t, 12);
      expect(find.byKey(const Key('project-option-none')), findsOneWidget);
      await t.tap(find.byKey(const Key('project-option-none')));
      await settle(t);
      await t.tap(find.byKey(const Key('runtime-confirm')));
      await settle(t, 14);
      expect(created, hasLength(1));
      expect(created.first.containsKey('projectId'), isFalse);

      await h.close(t);
    });

    testWidgets('slash command chips and speech dictation fill composer text', (t) async {
      const speechCh = MethodChannel('nomi/speech');
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger.setMockMethodCallHandler(speechCh, (call) async {
        if (call.method == 'start') {
          const codec = StandardMethodCodec();
          scheduleMicrotask(() {
            unawaited(
              TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger.handlePlatformMessage(
                speechCh.name,
                codec.encodeMethodCall(const MethodCall('onSpeechResult', {'text': 'fix tests', 'isFinal': true})),
                (_) {},
              ),
            );
          });
          return true;
        }
        return true;
      });
      addTearDown(
        () => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger.setMockMethodCallHandler(speechCh, null),
      );

      final h = await boot(t);
      await t.tap(find.byKey(const Key('session-c:a')));
      await settle(t, 14);

      // Slash button opens command palette and inserts command
      await t.tap(find.byKey(const Key('composer-slash')));
      await settle(t);
      expect(find.byKey(const Key('composer-slash-panel')), findsOneWidget);
      await t.tap(find.byKey(const Key('slash-cmd-review')));
      await settle(t);
      final tf1 = t.widget<TextField>(find.byKey(const Key('composer')));
      expect(tf1.controller!.text, '/review ');

      // Clear and test voice dictation
      await t.enterText(find.byKey(const Key('composer')), '');
      await t.tap(find.byKey(const Key('composer-voice')));
      await settle(t, 8);
      final tf2 = t.widget<TextField>(find.byKey(const Key('composer')));
      expect(tf2.controller!.text, 'fix tests');

      await h.close(t);
    });

    testWidgets('model selector, thinking effort toggle, and Antigravity quota pools work end-to-end', (t) async {
      final setCalls = <Map<String, dynamic>>[];
      final refreshCalls = <Map<String, dynamic>>[];
      var currentModel = 'gemini-4-neon';
      var currentEffort = 'xhigh';
      var geminiUsed = 18.0;

      final srv = fakeComputer();
      srv.handlers['sessions.list'] = (_) => {
            'sessions': [
              {
                'id': 'c:agy',
                'kind': 'conversation',
                'title': 'Antigravity Chat',
                'status': 'idle',
                'backend': 'antigravity',
                'model': currentModel,
                'modelLabel': currentModel == 'gemini-4-neon' ? 'Gemini 4 Neon' : 'Claude Sonnet 4',
                'effort': currentEffort,
                'updatedAt': 2000,
              },
            ],
          };
      srv.handlers['sessions.modelCatalog'] = (_) => {
            'state': {
              'sessionId': 'c:agy',
              'backend': 'antigravity',
              'source': 'local',
              'availableSources': ['local'],
              'model': currentModel,
              'modelLabel': currentModel == 'gemini-4-neon' ? 'Gemini 4 Neon' : 'Claude Sonnet 4',
              'effort': currentEffort,
              'supportedEfforts': ['low', 'medium', 'high', 'xhigh'],
              'canSwitchModel': true,
            },
            'models': [
              {
                'id': 'gemini-4-neon',
                'label': 'Gemini 4 Neon',
                'reasoning': true,
                'efforts': ['low', 'medium', 'high', 'xhigh'],
                'defaultEffort': 'high',
                'vision': true,
              },
              {
                'id': 'claude-sonnet-4',
                'label': 'Claude Sonnet 4',
                'reasoning': true,
                'efforts': ['medium', 'high'],
                'defaultEffort': 'high',
                'vision': true,
              },
            ],
            'defaultModelId': 'gemini-4-neon',
            'localAuthLoggedIn': true,
          };
      srv.handlers['sessions.setModel'] = (p) {
        setCalls.add(Map<String, dynamic>.from(p));
        if (p['model'] is String && (p['model'] as String).isNotEmpty) {
          currentModel = p['model'] as String;
        }
        if (p['effort'] is String && (p['effort'] as String).isNotEmpty) {
          currentEffort = p['effort'] as String;
        }
        return {
          'state': {
            'sessionId': 'c:agy',
            'backend': 'antigravity',
            'source': 'local',
            'model': currentModel,
            'modelLabel': currentModel == 'gemini-4-neon' ? 'Gemini 4 Neon' : 'Claude Sonnet 4',
            'effort': currentEffort,
            'supportedEfforts': currentModel == 'gemini-4-neon' ? ['low', 'medium', 'high', 'xhigh'] : ['medium', 'high'],
            'canSwitchModel': true,
          },
        };
      };
      srv.handlers['quota.list'] = (_) => {
            'entries': [
              {
                'id': 'antigravity',
                'label': 'Antigravity CLI',
                'status': 'ok',
                'plan': 'Pro',
                'auth': 'subscription',
                'updatedAt': DateTime.now().millisecondsSinceEpoch.toDouble(),
                'windows': [
                  {
                    'id': 'gemini-5h',
                    'usedPercent': geminiUsed,
                    'windowMinutes': 300,
                    'resetAt': DateTime.now().add(const Duration(hours: 2)).millisecondsSinceEpoch.toDouble(),
                  },
                  {
                    'id': '3p-5h',
                    'usedPercent': 5.0,
                    'windowMinutes': 300,
                    'resetAt': DateTime.now().add(const Duration(hours: 4)).millisecondsSinceEpoch.toDouble(),
                  },
                ],
              },
            ],
          };
      srv.handlers['quota.refresh'] = (p) {
        refreshCalls.add(Map<String, dynamic>.from(p));
        geminiUsed = 25.0;
        return {
          'entries': [
            {
              'id': 'antigravity',
              'label': 'Antigravity CLI',
              'status': 'ok',
              'plan': 'Pro',
              'auth': 'subscription',
              'updatedAt': DateTime.now().millisecondsSinceEpoch.toDouble(),
              'windows': [
                {'id': 'gemini-5h', 'usedPercent': geminiUsed, 'windowMinutes': 300},
                {'id': '3p-5h', 'usedPercent': 5.0, 'windowMinutes': 300},
              ],
            },
          ],
          'tools': {
            'antigravity': {'state': 'ok'},
          },
        };
      };

      final h = await boot(t, server: srv);
      await t.tap(find.byKey(const Key('session-c:agy')));
      await settle(t, 14);

      // 会话控制条展示模型 + 思考深度，以及当前订阅底座剩余百分比
      expect(find.byKey(const Key('model-selector-pill')), findsOneWidget);
      expect(find.textContaining('Gemini 4 Neon · '), findsOneWidget);
      expect(find.byKey(const Key('session-quota-pill')), findsOneWidget);
      expect(find.textContaining('82%'), findsOneWidget);

      // 打开模型与思考深度抽屉：默认使用紧凑单行额度条留出大面积模型区，同时支持模型厂商快捷筛选与展开详情
      await t.tap(find.byKey(const Key('model-selector-pill')));
      await settle(t, 12);
      expect(find.byKey(const Key('model-selector-sheet')), findsOneWidget);
      expect(find.byKey(const Key('quota-card-antigravity')), findsOneWidget);
      expect(find.textContaining('Gemini · '), findsOneWidget);
      expect(find.textContaining('Claude / GPT · '), findsOneWidget);
      // 验证单底座多厂商模型快捷筛选（Google vs Anthropic）
      expect(find.byKey(const Key('model-vendor-google')), findsOneWidget);
      expect(find.byKey(const Key('model-vendor-anthropic')), findsOneWidget);
      await t.tap(find.byKey(const Key('model-vendor-anthropic')));
      await settle(t);
      expect(find.byKey(const Key('model-option-claude-sonnet-4')), findsOneWidget);
      expect(find.byKey(const Key('model-option-gemini-4-neon')), findsNothing);
      await t.tap(find.byKey(const Key('model-vendor-__all__')));
      await settle(t);
      // 展开折叠额度条核对详情，然后再收起
      await t.tap(find.byKey(const Key('quota-expand-antigravity')));
      await settle(t);
      expect(find.textContaining('82%'), findsWidgets);
      await t.tap(find.byKey(const Key('quota-expand-antigravity')));
      await settle(t);
      expect(find.byKey(const Key('thinking-depth-bar')), findsOneWidget);
      expect(find.byKey(const Key('effort-chip-high')), findsOneWidget);

      // 切换思考深度到 high
      await t.tap(find.byKey(const Key('effort-chip-high')));
      await settle(t, 10);
      expect(setCalls.any((c) => c['sessionId'] == 'c:agy' && c['effort'] == 'high'), isTrue);

      // 切换到 Claude Sonnet 4 模型
      await t.tap(find.byKey(const Key('model-option-claude-sonnet-4')));
      await settle(t, 10);
      expect(setCalls.any((c) => c['sessionId'] == 'c:agy' && c['model'] == 'claude-sonnet-4'), isTrue);

      // 点刷新 Antigravity 额度
      await t.tap(find.byKey(const Key('quota-refresh-antigravity')));
      await settle(t, 10);
      expect(refreshCalls.any((c) => c['tool'] == 'antigravity'), isTrue);
      expect(find.textContaining('75%'), findsWidgets);

      await h.close(t);
    });

    testWidgets('interactive QuestionCard renders choices and submits sessions.answerQuestion', (t) async {
      final answered = <Map<String, dynamic>>[];
      final srv = fakeComputer();
      srv.handlers['sessions.history'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'waitingApproval', 'backend': 'api'},
            'events': [
              {'id': 'u1', 'role': 'user', 'text': '最近天气怎么样'},
            ],
            'approvals': [],
            'questions': [
              {
                'id': 'q_city',
                'source': 'nomi',
                'expiresAt': DateTime.now().add(const Duration(minutes: 9)).millisecondsSinceEpoch,
                'questions': [
                  {
                    'id': 'city',
                    'header': '地点',
                    'prompt': '想查哪个城市的天气？',
                    'multi': false,
                    'options': [
                      {'id': 'bj', 'label': '北京'},
                      {'id': 'sh', 'label': '上海'},
                    ],
                  },
                ],
              },
            ],
            'watermark': 1,
          };
      srv.handlers['sessions.subscribe'] = (p) => {
            'session': {'id': p['sessionId'], 'status': 'waitingApproval', 'backend': 'api'},
            'watermark': 1,
            'replay': [],
          };
      srv.handlers['sessions.answerQuestion'] = (p) {
        answered.add(Map<String, dynamic>.from(p));
        return {'ok': true};
      };

      final h = await boot(t, server: srv);
      await t.tap(find.byKey(const Key('session-c:a')));
      await settle(t, 14);

      expect(find.byKey(const Key('user-question-card')), findsOneWidget);
      expect(find.text('地点'), findsOneWidget);
      expect(find.text('北京'), findsOneWidget);
      await t.tap(find.byKey(const Key('question-option-bj')));
      await settle(t);
      await t.enterText(find.byKey(const Key('question-details-field')), '含明天预报');
      await t.tap(find.byKey(const Key('question-submit')));
      await settle(t, 10);

      expect(answered, hasLength(1));
      expect(answered.first['questionId'], 'q_city');
      expect(answered.first['action'], 'answer');
      expect(answered.first['details'], '含明天预报');
      expect(((answered.first['answers'] as List).first as Map)['selected'], ['bj']);
      expect(find.byKey(const Key('user-question-card')), findsNothing);

      await h.close(t);
    });

    testWidgets('ModelSheet shows provider two-pane master-detail, live search, and FolderBrowserSheet binds workspace', (t) async {
      final pickCalls = <Map<String, dynamic>>[];
      final setProjCalls = <Map<String, dynamic>>[];
      var currentProjectId = '';
      var currentProjectName = '';

      final srv = fakeComputer();
      srv.handlers['sessions.list'] = (_) => {
            'sessions': [
              {
                'id': 'c:m',
                'kind': 'conversation',
                'title': 'API Multi Provider',
                'status': 'idle',
                'backend': 'api',
                'model': 'openai/gpt-5',
                'modelLabel': 'GPT-5',
                'projectId': currentProjectId,
                'projectName': currentProjectName,
                'updatedAt': 2000,
              },
            ],
          };
      srv.handlers['sessions.runtimes'] = (_) => {
            'sessionId': 'c:m',
            'current': 'api',
            'projectId': currentProjectId,
            'canSwitch': true,
            'runtimes': [
              {'id': 'api', 'available': true},
              {'id': 'claude', 'available': true, 'requiresProject': true},
            ],
            'projects': const [],
          };
      srv.handlers['sessions.modelCatalog'] = (_) => {
            'state': {
              'sessionId': 'c:m',
              'backend': 'api',
              'source': 'thirdParty',
              'availableSources': ['thirdParty'],
              'model': 'openai/gpt-5',
              'modelLabel': 'GPT-5',
              'canSwitchModel': true,
            },
            'models': [
              {'id': 'openai/gpt-5', 'label': 'GPT-5', 'providerId': 'openai', 'providerName': 'OpenAI'},
              {'id': 'deepseek/deepseek-chat', 'label': 'DeepSeek V3', 'providerId': 'deepseek', 'providerName': 'DeepSeek'},
            ],
          };
      srv.handlers['workspace.dirs'] = (p) {
        if (p['path'] == '/Users/alice/code/nomi-ai') {
          return {
            'currentPath': '/Users/alice/code/nomi-ai',
            'displayPath': '~/code/nomi-ai',
            'parentPath': '/Users/alice/code',
            'canSelect': true,
            'shortcuts': const [],
            'savedProjects': const [],
            'entries': const [],
          };
        }
        return {
          'currentPath': '/Users/alice/code',
          'displayPath': '~/code',
          'parentPath': '/Users/alice',
          'canSelect': false,
          'shortcuts': [
            {'name': 'code', 'path': '/Users/alice/code', 'kind': 'home'},
          ],
          'savedProjects': const [],
          'entries': [
            {'name': 'nomi-ai', 'path': '/Users/alice/code/nomi-ai', 'isGit': true},
          ],
        };
      };
      srv.handlers['workspace.pickDir'] = (p) {
        pickCalls.add(Map<String, dynamic>.from(p));
        return {
          'project': {'id': 'p_nomi', 'name': 'nomi-ai', 'folder': '/Users/alice/code/nomi-ai'},
        };
      };
      srv.handlers['sessions.setProject'] = (p) {
        setProjCalls.add(Map<String, dynamic>.from(p));
        currentProjectId = 'p_nomi';
        currentProjectName = 'nomi-ai';
        return {
          'session': {
            'id': 'c:m',
            'kind': 'conversation',
            'title': 'API Multi Provider',
            'status': 'idle',
            'backend': 'api',
            'projectId': currentProjectId,
            'projectName': currentProjectName,
          },
        };
      };

      final h = await boot(t, server: srv);
      await t.tap(find.byKey(const Key('session-c:m')));
      await settle(t, 14);

      // 1) 打开底座与模型工作台，验证顶部供应商快捷芯片切换与全局搜索
      await t.tap(find.byKey(const Key('model-selector-pill')));
      await settle(t, 12);
      expect(find.byKey(const Key('model-provider-__all__')), findsOneWidget);
      expect(find.byKey(const Key('model-provider-openai')), findsOneWidget);
      expect(find.byKey(const Key('model-provider-deepseek')), findsOneWidget);
      expect(find.byKey(const Key('model-option-openai/gpt-5')), findsOneWidget);

      // 切换供应商快捷芯片到 DeepSeek
      await t.tap(find.byKey(const Key('model-provider-deepseek')));
      await settle(t);
      expect(find.byKey(const Key('model-option-deepseek/deepseek-chat')), findsOneWidget);
      expect(find.byKey(const Key('model-option-openai/gpt-5')), findsNothing);

      // 切回全部供应商，确认厂商快捷筛选（OpenAI vs DeepSeek）同步可用
      await t.tap(find.byKey(const Key('model-provider-__all__')));
      await settle(t);
      expect(find.byKey(const Key('model-vendor-openai')), findsOneWidget);
      expect(find.byKey(const Key('model-vendor-deepseek')), findsOneWidget);

      // 搜索 GPT 命中 OpenAI 模型
      await t.enterText(find.byKey(const Key('model-search-field')), 'GPT');
      await settle(t);
      expect(find.byKey(const Key('model-option-openai/gpt-5')), findsOneWidget);
      await t.tap(find.byKey(const Key('model-sheet-close')));
      await settle(t, 10);

      // 2) 点击底部文件夹胶囊，浏览电脑目录进入 nomi-ai 并确认选择
      await t.tap(find.byKey(const Key('session-folder-pill')));
      await settle(t, 12);
      expect(find.byKey(const Key('folder-browser-sheet')), findsOneWidget);
      expect(find.text('nomi-ai'), findsWidgets);
      await t.tap(find.byKey(const Key('folder-entry-nomi-ai')));
      await settle(t, 12);
      await t.tap(find.byKey(const Key('folder-confirm-select')));
      await settle(t, 12);

      expect(pickCalls.single['path'], '/Users/alice/code/nomi-ai');
      expect(setProjCalls.single['projectId'], 'p_nomi');
      expect(find.descendant(of: find.byKey(const Key('session-folder-pill')), matching: find.text('nomi-ai')), findsOneWidget);

      await h.close(t);
    });
  });

  group('SpeechInputController unit checks', () {
    test('handles unavailable plugin gracefully', () async {
      final ctrl = SpeechInputController(channel: const MethodChannel('missing/speech'));
      expect(await ctrl.isAvailable(), isFalse);
      final ok = await ctrl.start(onResult: (_, _) {});
      expect(ok, isFalse);
      expect(ctrl.listening, isFalse);
      ctrl.dispose();
    });
  });
}
