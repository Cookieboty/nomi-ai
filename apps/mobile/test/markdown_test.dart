import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:nomi_mobile/ui/markdown.dart';
import 'package:nomi_mobile/ui/md/highlight.dart';
import 'package:nomi_mobile/ui/md/policy.dart';
import 'package:nomi_mobile/ui/strings.dart';
import 'package:nomi_mobile/ui/theme.dart';

Widget wrap(Widget child, {Brightness b = Brightness.light, String lang = 'zh'}) => MaterialApp(
  theme: buildTheme(b),
  locale: Locale(lang),
  supportedLocales: S.supported,
  localizationsDelegates: GlobalMaterialLocalizations.delegates,
  home: Scaffold(body: SingleChildScrollView(child: child)),
);

Future<void> show(WidgetTester t, String text, {bool streaming = false}) async {
  await t.pumpWidget(wrap(MarkdownView(text: text, streaming: streaming)));
  await t.pump();
}

/// Every TextSpan on screen, flattened.
List<TextSpan> spans(WidgetTester t) {
  final out = <TextSpan>[];
  for (final r in t.widgetList<RichText>(find.byType(RichText))) {
    r.text.visitChildren((s) {
      if (s is TextSpan && s.text != null) out.add(s);
      return true;
    });
  }
  return out;
}

String plain(WidgetTester t) =>
    t.widgetList<RichText>(find.byType(RichText)).map((r) => r.text.toPlainText()).join('\n');

TextSpan spanOf(WidgetTester t, String text) => spans(t).firstWhere((s) => s.text == text);

void main() {
  group('chunks (desktop utils/markdown.ts)', () {
    const doc = '# 标题\n\n第一段\n\n- a\n- b\n\n- c\n\n```ts\nconst a = 1\n\nconst b = 2\n```\n\n> q1\n\n> q2\n\n结尾';

    test('splits only at safe boundaries and joins back', () {
      final chunks = splitMarkdownChunks(doc);
      expect(chunks.join('\n'), doc);
      expect(chunks.any((c) => c.contains('```ts') && !c.contains('const b = 2\n```')), isFalse);
      expect(chunks.where((c) => c.contains('- a')).single, contains('- c'));
      expect(chunks.where((c) => c.contains('> q1')).single, contains('> q2'));
    });

    // Same document and sampling as the desktop's tests/markdown.test.ts.
    const desk =
        '## 小结\n\n段落 **一**，含 `code`。\n\n- 条目一\n- 条目二\n\n```ts\nconst x = 1;\n\nconsole.log(x);\n```\n\n'
        '1. 第一\n\n2. 第二\n\n> 引用一\n\n> 引用二\n\n尾段';

    test('desktop doc: safe boundaries, join reproduces the input', () {
      final chunks = splitMarkdownChunks(desk);
      expect(chunks.length, greaterThan(3));
      expect(chunks.any((c) => c.contains('const x = 1;\n\nconsole.log(x);')), isTrue);
      expect(chunks.any((c) => c.contains('1. 第一') && c.contains('2. 第二')), isTrue);
      expect(chunks.join('\n'), desk);
    });

    test('is prefix-stable while streaming', () {
      final full = splitMarkdownChunks(desk);
      for (var n = 40; n < desk.length; n += 17) {
        final part = splitMarkdownChunks(desk.substring(0, n));
        for (var i = 0; i < part.length - 1; i++) {
          expect(part[i], full[i], reason: 'prefix $n chunk $i');
        }
      }
    });

    test('an unclosed fence is its own open last chunk', () {
      final chunks = splitMarkdownChunks('前文\n\n```bash\nnpm i\n\nnpm test');
      expect(chunks, hasLength(2));
      expect(hasOpenFence(chunks.last), isTrue);
      expect(hasOpenFence('```bash\nnpm i\n```'), isFalse);
      expect(hasLangFence('```bash\nx\n```'), isTrue);
      expect(hasLangFence('```\nx\n```'), isFalse);
    });

    test('CRLF is normalised', () => expect(splitMarkdownChunks('a\r\n\r\nb'), ['a\n', 'b']));

    test('link allowlists match the desktop', () {
      expect(sanitizeHref('https://a.com'), 'https://a.com');
      expect(sanitizeHref('mailto:a@b.com'), 'mailto:a@b.com');
      expect(sanitizeHref('javascript:alert(1)'), '');
      expect(sanitizeHref('JaVaScRiPt:alert(1)'), '');
      expect(sanitizeHref('data:text/html,x'), '');
      expect(sanitizeHref('file:///etc/passwd'), '');
      expect(sanitizeImgSrc('https://a.com/x.png'), isNotEmpty);
      expect(sanitizeImgSrc('data:image/png;base64,AA=='), isNotEmpty);
      expect(sanitizeImgSrc('blob:x'), isNotEmpty);
      expect(sanitizeImgSrc('chat-asset://x'), isNotEmpty);
      expect(sanitizeImgSrc('http://a.com/x.png'), '');
      expect(sanitizeImgSrc('data:text/html,x'), '');
      expect(sanitizeImgSrc('javascript:alert(1)'), '');
    });

    test('stream throttle follows the desktop policy', () {
      expect(streamRenderIntervalMs(100, 8), 110);
      expect(streamRenderIntervalMs(100, 4), 128);
      expect(streamRenderIntervalMs(100, 16), 66);
      expect(streamRenderIntervalMs(5000, 8), 165);
      expect(streamRenderIntervalMs(50000, 4), 320);
    });

    test('highlighting: only known language tags', () {
      expect(highlightTokens('ts', 'const a = 1'), isNotNull);
      expect(highlightTokens('', 'const a = 1'), isNull);
      expect(highlightTokens('no-highlight', 'const a = 1'), isNull);
      expect(highlightTokens('nohighlight', 'const a = 1'), isNull);
      expect(highlightTokens('klingon', 'const a = 1'), isNull);
      expect(highlightTokens('mermaid', 'graph TD; A-->B'), isNull);
    });
  });

  group('render', () {
    testWidgets('GFM table', (t) async {
      await show(t, '| 名称 | 数量 |\n|:--|--:|\n| 苹果 | 3 |\n| 梨 | 12 |');
      expect(find.byKey(const ValueKey('md-table')), findsOneWidget);
      expect(find.byType(Table), findsOneWidget);
      expect(find.text('苹果'), findsOneWidget);
      expect(find.text('12'), findsOneWidget);
      expect(t.widget<Text>(find.text('12')).textAlign, TextAlign.right);
      expect(t.takeException(), isNull);
    });

    testWidgets('task list', (t) async {
      await show(t, '- [x] 写测试\n- [ ] 发版');
      expect(find.byKey(const ValueKey('md-task-list')), findsOneWidget);
      expect(find.byKey(const ValueKey('md-task-done')), findsOneWidget);
      expect(find.byKey(const ValueKey('md-task-todo')), findsOneWidget);
      expect(plain(t), isNot(contains('[x]')));
      expect(plain(t), isNot(contains('•')));
    });

    testWidgets('strikethrough, emphasis, inline code, nested lists, quote, rule', (t) async {
      await show(t, '~~旧~~ **粗** *斜* `code`\n\n1. 一\n   - 嵌套\n2. 二\n\n> 引用\n\n---\n\n后');
      expect(spanOf(t, '旧').style!.decoration!.contains(TextDecoration.lineThrough), isTrue);
      expect(spanOf(t, '粗').style!.fontWeight, FontWeight.w700);
      expect(spanOf(t, '斜').style!.fontStyle, FontStyle.italic);
      expect(spanOf(t, 'code').style!.backgroundColor, isNotNull);
      expect(find.text('1.'), findsOneWidget);
      expect(find.text('2.'), findsOneWidget);
      expect(find.text('◦'), findsOneWidget);
      expect(find.byType(Divider), findsOneWidget);
    });

    testWidgets('headings are demoted one level', (t) async {
      await show(t, '# 一\n\n## 二\n\n### 三\n\n#### 四\n\n正文');
      final body = spanOf(t, '正文').style!.fontSize!;
      expect(spanOf(t, '一').style!.fontSize, closeTo(body * 1.25, 0.01));
      expect(spanOf(t, '二').style!.fontSize, closeTo(body * 1.12, 0.01));
      expect(spanOf(t, '三').style!.fontSize, body);
      expect(spanOf(t, '四').style!.fontSize, body);
      expect(spanOf(t, '一').style!.fontWeight, FontWeight.w700);
    });

    testWidgets('raw HTML is not rendered (desktop resource regression)', (t) async {
      await show(
        t,
        'safe<br onclick="alert(1)">text <script>alert(1)</script> [bad](javascript:alert%281%29)\n\n'
        '<iframe src="https://example.com"></iframe>\n\n`<br>` and &lt;br&gt; and a<br>b',
      );
      final text = plain(t);
      expect(text, contains('safetext'));
      expect(text, isNot(contains('<script')));
      expect(text, isNot(contains('onclick')));
      expect(text, isNot(contains('iframe')));
      expect(text, contains('bad'));
      expect(spanOf(t, '<br>').style!.backgroundColor, isNotNull); // inline code keeps the text
      expect(text, contains('and <br> and a\nb')); // entity stays text; a bare <br> is a line break
      expect(spans(t).where((s) => s.recognizer != null), isEmpty);
    });

    testWidgets('javascript: links are plain text; https links open', (t) async {
      final opened = <Uri>[];
      final keep = openExternalLink;
      openExternalLink = (u) async => opened.add(u);
      addTearDown(() => openExternalLink = keep);
      await show(t, '[坏](javascript:alert(1)) [好](https://nomi.dev/a) 见 https://nomi.dev/b。 a@b.com');
      expect(spanOf(t, '坏').recognizer, isNull);
      final good = spanOf(t, '好');
      (good.recognizer! as TapGestureRecognizer).onTap!();
      final lit = spanOf(t, 'https://nomi.dev/b');
      (lit.recognizer! as TapGestureRecognizer).onTap!();
      expect(opened, [Uri.parse('https://nomi.dev/a'), Uri.parse('https://nomi.dev/b')]);
      expect(spans(t).where((s) => s.text!.contains('a@b.com') && s.recognizer != null), isEmpty);
    });

    testWidgets('images: http and unknown schemes refused, local paths and failures have placeholders', (t) async {
      const png =
          'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
      await show(
        t,
        '![a](http://x.com/a.png) ![b](javascript:x) ![c](/Users/me/c.png) ![d]($png) ![e](chat-asset://e)',
      );
      expect(find.byKey(const ValueKey('md-img-unsupported')), findsNWidgets(2));
      expect(find.byKey(const ValueKey('md-img-local')), findsOneWidget);
      expect(find.byKey(const ValueKey('md-img')), findsOneWidget);
      expect(find.byKey(const ValueKey('md-img-remote')), findsOneWidget);
      await show(t, '![bad](data:image/png;base64,bm90IGFuIGltYWdl)');
      await t.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 100)));
      await t.pump();
      expect(find.byKey(const ValueKey('md-img-failed')), findsOneWidget);
    });

    testWidgets('code: highlighted with a language tag, plain otherwise; copy works', (t) async {
      String? copied;
      t.binding.defaultBinaryMessenger.setMockMethodCallHandler(SystemChannels.platform, (call) async {
        if (call.method == 'Clipboard.setData') copied = (call.arguments as Map)['text'] as String;
        return null;
      });
      await show(
        t,
        '```ts\nconst a = 1 // x\n```\n\n```\nplain\n```\n\n```no-highlight\nconst b\n```\n\n```klingon\nq\n```',
      );
      expect(find.byKey(const ValueKey('md-code-hl')), findsOneWidget);
      expect(find.byKey(const ValueKey('md-code-plain')), findsNWidgets(3));
      expect(find.text('ts'), findsOneWidget);
      expect(find.text('代码'), findsOneWidget);
      await t.tap(find.byKey(const ValueKey('md-copy')).first);
      await t.pump();
      expect(copied, 'const a = 1 // x');
      expect(find.text('已复制'), findsOneWidget);
    });

    testWidgets('streaming: open last fence stays plain, earlier chunks highlighted, end applies at once', (t) async {
      const head = '```go\nx := 1\n```\n\n文字\n\n';
      await show(t, '$head```bash\nnpm i', streaming: true);
      expect(find.byKey(const ValueKey('md-code-hl')), findsOneWidget);
      expect(find.byKey(const ValueKey('md-code-plain')), findsOneWidget);
      expect(plain(t), contains('●'));
      await t.pumpWidget(wrap(const MarkdownView(text: '$head```bash\nnpm i\n```', streaming: false)));
      expect(find.byKey(const ValueKey('md-code-hl')), findsNWidgets(2));
      expect(plain(t), isNot(contains('●')));
    });

    testWidgets('streaming: settled chunks are reused and renders are throttled', (t) async {
      const first = '第一段已经结束。\n\n';
      await show(t, '$first第二', streaming: true);
      Widget chunk0() =>
          t.widget(find.descendant(of: find.byKey(const ValueKey('md-view')), matching: find.byKey(const ValueKey(0))));
      final before = chunk0();
      for (final s in ['段', '在', '流']) {
        await t.pumpWidget(wrap(MarkdownView(text: '$first第二$s', streaming: true)));
      }
      expect(plain(t), isNot(contains('第二流'))); // throttled: trailing update not shown yet
      await t.pump(const Duration(milliseconds: 400));
      expect(plain(t), contains('第二流'));
      expect(identical(chunk0(), before), isTrue);
    });

    testWidgets('dark theme and English render without errors', (t) async {
      await t.pumpWidget(
        wrap(
          const MarkdownView(text: '# Title\n\n```py\nprint(1)\n```\n\n![x](http://a/x.png)'),
          b: Brightness.dark,
          lang: 'en',
        ),
      );
      await t.pump();
      expect(find.text('Unsupported image link'), findsOneWidget);
      expect(find.byKey(const ValueKey('md-code-hl')), findsOneWidget);
      expect(t.takeException(), isNull);
    });

    testWidgets('user text: only links are tappable, the rest stays as typed', (t) async {
      await t.pumpWidget(
        wrap(const LinkifiedText('看 [文档](https://a.com) 和 `https://b.com` **不加粗** https://c.com/x。 [x](javascript:y)')),
      );
      expect(spanOf(t, '文档').recognizer, isNotNull);
      expect(spanOf(t, 'https://c.com/x').recognizer, isNotNull);
      final text = plain(t);
      expect(text, contains('`https://b.com` **不加粗** '));
      expect(text, contains('。 [x](javascript:y)'));
      expect(spans(t).where((s) => s.recognizer != null), hasLength(2));
    });

    testWidgets('single-chunk settled messages populate AST cache', (t) async {
      clearMarkdownAstCache();
      await show(t, '这是一段单独的完整回复。', streaming: false);
      expect(markdownAstCacheSize, 1);
    });

    testWidgets('long code block collapses and expands, wrap toggle works', (t) async {
      final longCode = List.generate(24, (i) => 'final line$i = $i;').join('\n');
      await show(t, '```dart\n$longCode\n```');
      expect(find.byKey(const Key('md-code-expand')), findsOneWidget);
      expect(find.textContaining('展开全部'), findsOneWidget);
      await t.tap(find.byKey(const Key('md-code-expand')));
      await t.pump();
      expect(find.text('收起代码'), findsOneWidget);
      await t.tap(find.byKey(const Key('md-wrap')));
      await t.pump();
      expect(t.takeException(), isNull);
    });

    testWidgets('diff fences render highlighted add/delete rows', (t) async {
      await show(t, '```diff\n@@ -1,2 +1,2 @@\n-oldLine()\n+newLine()\n```');
      expect(find.byKey(const ValueKey('md-diff-add')), findsOneWidget);
      expect(find.byKey(const ValueKey('md-diff-del')), findsOneWidget);
    });

    testWidgets('GFM alerts render styled callouts', (t) async {
      await show(t, '> [!NOTE]\n> 注意检查证书指纹\n\n> [!WARNING]\n> 操作不可逆');
      expect(find.byKey(const ValueKey('md-alert-note')), findsOneWidget);
      expect(find.byKey(const ValueKey('md-alert-warning')), findsOneWidget);
      expect(find.text('提示'), findsOneWidget);
      expect(find.text('注意'), findsOneWidget);
    });

    testWidgets('math expressions render cleanly without false-positive currency', (t) async {
      await show(t, r'价格从 $100 到 $200 不等。公式 $E = mc^2$ 与：' '\n\n' r'$$\sum_{i=1}^{n} \alpha_i \le \infty$$');
      expect(find.byKey(const ValueKey('md-math-block')), findsOneWidget);
      final text = plain(t);
      expect(text, contains(r'$100'));
      expect(text, contains(r'$200'));
      expect(text, contains('E = mc²'));
      expect(text, contains('∑'));
      expect(text, contains('α'));
      expect(text, contains('∞'));
    });
  });
}
