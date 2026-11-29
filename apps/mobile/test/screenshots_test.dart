// Main-screen screenshots with real fonts, for review (not goldens: text rendering differs per
// platform). Runs only when asked:
//   NOMI_SHOT_FONTS=<dir with NotoSansSC-Regular.otf/-Bold.otf> NOMI_SHOTS=<out dir> \
//     flutter test test/screenshots_test.dart --update-goldens
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'ui_harness.dart';

final _fonts = Platform.environment['NOMI_SHOT_FONTS'] ?? '';
final _out = Platform.environment['NOMI_SHOTS'] ?? '';
final _skip = _fonts.isEmpty || _out.isEmpty ? 'set NOMI_SHOT_FONTS and NOMI_SHOTS to render screenshots' : null;
const _shot = Key('shot');

Future<void> _load(String family, List<String> files) async {
  final l = FontLoader(family);
  for (final f in files) {
    l.addFont(Future.value(ByteData.sublistView(File(f).readAsBytesSync())));
  }
  await l.load();
}

Future<void> _snap(WidgetTester t, String name) async {
  await expectLater(find.byKey(_shot), matchesGoldenFile('${Uri.directory(_out)}$name.png'));
}

void main() {
  setUpAll(() async {
    if (_skip != null) return;
    final flutterRoot = Platform.environment['FLUTTER_ROOT'] ?? '/workspace/toolchains/flutter';
    final material = '$flutterRoot/bin/cache/artifacts/material_fonts';
    await _load('Roboto', ['Roboto-Regular.ttf', 'Roboto-Medium.ttf', 'Roboto-Bold.ttf'].map((f) => '$material/$f').toList());
    await _load('Noto Sans CJK SC', ['$_fonts/NotoSansSC-Regular.otf', '$_fonts/NotoSansSC-Bold.otf']);
    await _load('MaterialIcons', ['$material/MaterialIcons-Regular.otf']);
    autoUpdateGoldenFiles = true;
  });

  testWidgets('01 pairing', (t) async {
    final h = await boot(t, paired: false, boundary: _shot);
    await t.tap(find.byKey(const Key('pair-paste')));
    await settle(t);
    await t.enterText(find.byKey(const Key('pair-field')), 'https://example.com/#pair=abc');
    await t.tap(find.byKey(const Key('pair-submit')));
    await settle(t);
    FocusManager.instance.primaryFocus?.unfocus();
    await settle(t);
    await _snap(t, '01-pairing-zh');
    await h.close(t);
  }, skip: _skip != null);

  testWidgets('02 session list', (t) async {
    final h = await boot(t, boundary: _shot);
    await _snap(t, '02-sessions-zh');
    await h.close(t);
  }, skip: _skip != null);

  testWidgets('03 session with approval card', (t) async {
    final h = await boot(t, boundary: _shot);
    await t.tap(find.byKey(const Key('session-c:b')));
    await settle(t, 12);
    await _snap(t, '03-session-approval-zh');
    await h.close(t);
  }, skip: _skip != null);

  testWidgets('04 streaming with stop and back-to-latest', (t) async {
    final srv = fakeComputer();
    srv.handlers['sessions.history'] = (p) => {
          'session': {'id': p['sessionId'], 'title': '跑一遍端到端测试', 'status': 'running'},
          'events': [
            for (var i = 0; i < 14; i++)
              i.isEven
                  ? {'id': 'u$i', 'role': 'user', 'text': '第 ${i ~/ 2 + 1} 轮：继续跑下一组用例'}
                  : {'id': 'a$i', 'role': 'assistant', 'text': '第 ${i ~/ 2 + 1} 组用例通过，用时 ${3 + i} 秒。'},
            {'id': 'tool', 'role': 'tool', 'text': 'Bash  pnpm test --filter e2e'},
            {'id': 'live', 'role': 'assistant', 'text': '正在跑登录和支付两组用例，目前 18/24 通过', 'partial': true},
          ],
          'approvals': [],
          'watermark': 20,
        };
    srv.handlers['sessions.subscribe'] = (p) => {'session': {'id': p['sessionId'], 'title': '跑一遍端到端测试', 'status': 'running'}, 'watermark': 20};
    final h = await boot(t, server: srv, boundary: _shot);
    await t.tap(find.byKey(const Key('session-t:c')));
    await settle(t, 12);
    await _snap(t, '04-session-streaming-zh');
    await t.drag(find.byKey(const Key('transcript')), const Offset(0, 500));
    await settle(t);
    await _snap(t, '05-session-back-to-latest-zh');
    await h.close(t);
  }, skip: _skip != null);

  testWidgets('06 settings', (t) async {
    final h = await boot(t, boundary: _shot);
    await t.tap(find.byKey(const Key('open-settings')));
    await settle(t, 12);
    await _snap(t, '06-settings-zh');
    await h.close(t);
  }, skip: _skip != null);

  testWidgets('07 english, dark, offline', (t) async {
    t.platformDispatcher.platformBrightnessTestValue = Brightness.dark;
    addTearDown(t.platformDispatcher.clearPlatformBrightnessTestValue);
    final h = await boot(t, language: 'en', boundary: _shot);
    await _snap(t, '07-sessions-en-dark');
    await t.tap(find.byKey(const Key('session-c:b')));
    await settle(t, 12);
    h.dialer.directResults.clear();
    h.server.current!.drop();
    await settle(t);
    await _snap(t, '09-session-offline-en-dark');
    await t.pageBack();
    await settle(t, 12);
    await _snap(t, '08-sessions-offline-en-dark');
    await h.close(t);
  }, skip: _skip != null);
}
