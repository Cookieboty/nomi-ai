import 'dart:async';
import 'dart:io' show Platform;

import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:markdown/markdown.dart' as md;
import 'package:material_ui/material_ui.dart';
import 'package:url_launcher/url_launcher.dart';

import 'icons.dart';
import 'md/highlight.dart';
import 'md/math.dart';
import 'md/policy.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';

// Session Markdown, aligned with the desktop Agents conversation (packages/ai-chat
// Conversation/Markdown.tsx): GFM tables / task lists / strikethrough / literal links, GFM alerts,
// lightweight math rendering, headings one level down, no raw HTML (only bare <br>), allowlists,
// diff line highlighting, collapsible long code with word-wrap & inline copy feedback, and
// chunked streaming cache.

/// Opens an allowed link outside the app. Tests replace it.
Future<void> Function(Uri uri) openExternalLink = (uri) async {
  await launchUrl(uri, mode: LaunchMode.externalApplication);
};

void _open(String href) {
  final uri = Uri.tryParse(href);
  if (uri != null) unawaited(openExternalLink(uri));
}

// ---- parsing ----

/// Drops raw HTML blocks entirely (desktop skipHtml).
class _SkipHtmlBlock extends md.BlockSyntax {
  const _SkipHtmlBlock();
  static const _inner = md.HtmlBlockSyntax();
  @override
  RegExp get pattern => _inner.pattern;
  @override
  bool canEndBlock(md.BlockParser parser) => _inner.canEndBlock(parser);
  @override
  bool canParse(md.BlockParser parser) => _inner.canParse(parser);
  @override
  md.Node? parse(md.BlockParser parser) {
    _inner.parse(parser);
    return null;
  }
}

final _bareBr = RegExp(r'^<br\s*/?>$', caseSensitive: false);

/// Inline HTML is dropped, except an attribute-less <br>, <br/> or <br /> (desktop remarkSafeBreaks).
class _InlineHtmlDrop extends md.InlineSyntax {
  _InlineHtmlDrop() : super(md.InlineHtmlSyntax().pattern.pattern, startCharacter: 0x3C);
  @override
  bool onMatch(md.InlineParser parser, Match match) {
    if (_bareBr.hasMatch(match[0]!)) parser.addNode(md.Element.empty('br'));
    return true;
  }
}

final _cjkSuffix = RegExp(r'[。，、；：！？）】》」』]+$');

/// GFM trailing-punctuation rules plus the desktop's CJK suffix trim.
String trimAutolink(String s) {
  var out = s;
  while (true) {
    final before = out;
    out = out.replaceFirst(_cjkSuffix, '');
    out = out.replaceFirst(RegExp(r'''[?!.,:*_~'"]+$'''), '');
    if (out.endsWith(')') && ')'.allMatches(out).length > '('.allMatches(out).length) {
      out = out.substring(0, out.length - 1);
    }
    if (out == before) return out;
  }
}

/// Literal http(s):// and www. autolinks only (bare e-mails stay text, like the desktop).
class _LiteralLinkSyntax extends md.InlineSyntax {
  _LiteralLinkSyntax() : super(r'(?:https?://|www\.)[^\s<>]+', caseSensitive: false);
  @override
  bool tryMatch(md.InlineParser parser, [int? startMatchPos]) {
    final at = startMatchPos ?? parser.pos;
    if (at > 0 && RegExp(r'[A-Za-z0-9]').hasMatch(parser.source[at - 1])) return false;
    return super.tryMatch(parser, startMatchPos);
  }

  @override
  bool onMatch(md.InlineParser parser, Match match) {
    final raw = trimAutolink(match[0]!);
    if (raw.length < 5 || (raw.toLowerCase().startsWith('www.') && !raw.substring(4).contains('.'))) {
      parser.addNode(md.Text(match[0]!));
      return true;
    }
    final href = raw.toLowerCase().startsWith('www.') ? 'http://$raw' : raw;
    parser.addNode(md.Element('a', [md.Text(raw)])..attributes['href'] = href);
    parser.consume(raw.length);
    return false;
  }
}

List<md.Node> parseMarkdown(String text) => md.Document(
  encodeHtml: false,
  withDefaultBlockSyntaxes: false,
  extensionSet: md.ExtensionSet.none,
  blockSyntaxes: const [
    md.EmptyBlockSyntax(),
    _SkipHtmlBlock(),
    md.SetextHeaderSyntax(),
    md.HeaderSyntax(),
    md.FencedCodeBlockSyntax(),
    MathBlockSyntax(),
    md.TableSyntax(),
    md.CodeBlockSyntax(),
    md.BlockquoteSyntax(),
    md.HorizontalRuleSyntax(),
    md.UnorderedListWithCheckboxSyntax(),
    md.OrderedListWithCheckboxSyntax(),
    md.LinkReferenceDefinitionSyntax(),
    md.ParagraphSyntax(),
  ],
  inlineSyntaxes: [_InlineHtmlDrop(), md.StrikethroughSyntax(), _LiteralLinkSyntax(), InlineMathSyntax()],
).parse(stripReportTags(text));

// Settled chunks are parsed once (LRU by characters, like the desktop's chunk cache).
final _parsed = <String, List<md.Node>>{};
var _parsedChars = 0;

List<md.Node> _parseCached(String text, bool settled) {
  if (!settled) return parseMarkdown(text);
  final hit = _parsed.remove(text);
  if (hit != null) return _parsed[text] = hit;
  final nodes = parseMarkdown(text);
  _parsed[text] = nodes;
  _parsedChars += text.length;
  while (_parsedChars > 300000 || _parsed.length > 400) {
    final k = _parsed.keys.first;
    _parsed.remove(k);
    _parsedChars -= k.length;
  }
  return nodes;
}

@visibleForTesting
int get markdownAstCacheSize => _parsed.length;

@visibleForTesting
void clearMarkdownAstCache() {
  _parsed.clear();
  _parsedChars = 0;
}

// ---- view ----

/// Assistant / plan Markdown. While [streaming], renders are throttled like the desktop
/// (leading + trailing, 66–320 ms by length and cores) and only the last chunk is rebuilt.
class MarkdownView extends StatefulWidget {
  const MarkdownView({super.key, required this.text, this.streaming = false, this.style});
  final String text;
  final bool streaming;

  /// Body text style (defaults to the type scale's body).
  final TextStyle? style;

  @override
  State<MarkdownView> createState() => _MarkdownViewState();
}

class _MarkdownViewState extends State<MarkdownView> {
  late String _shown = widget.text;
  Timer? _timer;
  final _clock = Stopwatch()..start();
  int _lastEmit = -1 << 30;
  List<_Chunk> _chunks = const [];
  String? _chunksFor;
  bool _chunksStreaming = false;
  TextStyle? _chunksStyle;

  static final int _cores = _safeCores();
  static int _safeCores() {
    try {
      return Platform.numberOfProcessors;
    } on Object {
      return 0;
    }
  }

  @override
  void didUpdateWidget(MarkdownView old) {
    super.didUpdateWidget(old);
    if (!widget.streaming) {
      _timer?.cancel();
      _timer = null;
      _shown = widget.text;
      return;
    }
    if (widget.text == _shown) return;
    final gap = streamRenderIntervalMs(widget.text.length, _cores);
    final since = _clock.elapsedMilliseconds - _lastEmit;
    if (since >= gap && _timer == null) {
      _shown = widget.text;
      _lastEmit = _clock.elapsedMilliseconds;
    } else {
      _timer ??= Timer(Duration(milliseconds: (gap - since).clamp(16, gap)), () {
        _timer = null;
        if (!mounted) return;
        setState(() {
          _shown = widget.text;
          _lastEmit = _clock.elapsedMilliseconds;
        });
      });
    }
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  List<_Chunk> _build(TextStyle style) {
    final streaming = widget.streaming;
    if (_chunksFor == _shown && _chunksStreaming == streaming && _chunksStyle == style) return _chunks;
    final texts = hasLinkDefinition(_shown) ? [_shown] : splitMarkdownChunks(_shown);
    final next = <_Chunk>[];
    for (var i = 0; i < texts.length; i++) {
      final last = i == texts.length - 1;
      final open = streaming && last && hasOpenFence(texts[i]);
      final cursor = streaming && last;
      final settled = !streaming || !last;
      final prev = i < _chunks.length ? _chunks[i] : null;
      // Same text and flags: reuse the very same widget so Flutter skips rebuilding it.
      if (prev != null &&
          prev.text == texts[i] &&
          prev.open == open &&
          prev.cursor == cursor &&
          prev.style == style &&
          prev.settled == settled) {
        next.add(prev);
      } else {
        next.add(_Chunk(key: ValueKey(i), text: texts[i], open: open, cursor: cursor, settled: settled, style: style));
      }
    }
    _chunks = next;
    _chunksFor = _shown;
    _chunksStreaming = streaming;
    _chunksStyle = style;
    return next;
  }

  @override
  Widget build(BuildContext context) {
    final style = widget.style ?? context.type.body;
    final chunks = _build(style);
    return Column(
      key: const ValueKey('md-view'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      spacing: Space.x3,
      children: chunks,
    );
  }
}

class _Chunk extends StatefulWidget {
  const _Chunk({
    super.key,
    required this.text,
    required this.open,
    required this.cursor,
    required this.settled,
    required this.style,
  });
  final String text;

  /// Ends inside an unclosed fence while streaming: no highlighting, no diagram.
  final bool open;
  final bool cursor;
  final bool settled;
  final TextStyle style;

  @override
  State<_Chunk> createState() => _ChunkState();
}

class _ChunkState extends State<_Chunk> {
  final _recognizers = <GestureRecognizer>[];

  void _dropRecognizers() {
    for (final r in _recognizers) {
      r.dispose();
    }
    _recognizers.clear();
  }

  @override
  void dispose() {
    _dropRecognizers();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    _dropRecognizers();
    final nodes = _parseCached(widget.text, widget.settled);
    final b = _Builder(context, widget.style, _recognizers, open: widget.open);
    if (widget.cursor) b.cursorAt = _cursorTarget(nodes);
    final out = b.blocks(nodes, parent: null);
    if (widget.cursor && !b.cursorPlaced) out.add(Text.rich(b.cursorSpan()));
    if (out.isEmpty) return const SizedBox.shrink();
    if (out.length == 1) return out.single;
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, spacing: Space.x3, children: out);
  }
}

const _blockTags = {
  'p', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'pre', 'math-block', 'blockquote', 'ul', 'ol', 'li', 'hr', 'table', //
};

bool _isBlock(md.Node n) => n is md.Element && _blockTags.contains(n.tag);

/// The element whose last inline run should carry the streaming cursor, or null when the
/// chunk ends in a code block / table / rule (the cursor then gets its own line).
md.Element? _cursorTarget(List<md.Node> nodes) {
  if (nodes.isEmpty) return null;
  final last = nodes.last;
  if (last is! md.Element) return null;
  switch (last.tag) {
    case 'p' || 'h1' || 'h2' || 'h3' || 'h4' || 'h5' || 'h6':
      return last;
    case 'blockquote':
      return _cursorTarget(last.children ?? const []);
    case 'ul' || 'ol':
      final items = last.children ?? const [];
      if (items.isEmpty || items.last is! md.Element) return null;
      final li = items.last as md.Element;
      final kids = li.children ?? const [];
      if (kids.isNotEmpty && _isBlock(kids.last)) return _cursorTarget(kids);
      return li;
  }
  return null;
}

final _alertPattern = RegExp(r'^\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*(?:\n|$)', caseSensitive: false);

class _Builder {
  _Builder(BuildContext context, this.base, this.recognizers, {required this.open})
    : c = context.colors,
      t = context.type,
      s = S.of(context);
  final NomiColors c;
  final NomiType t;
  final S s;
  final TextStyle base;
  final List<GestureRecognizer> recognizers;
  final bool open;
  md.Element? cursorAt;
  bool cursorPlaced = false;

  double get _size => base.fontSize ?? 15;

  TextSpan cursorSpan() => TextSpan(
    text: ' ●',
    style: TextStyle(color: c.accent, fontSize: 10),
  );

  Widget _rich(List<InlineSpan> spans, TextStyle style, {bool cursor = false}) {
    if (cursor) {
      spans.add(cursorSpan());
      cursorPlaced = true;
    }
    return Text.rich(TextSpan(children: spans), style: style);
  }

  List<Widget> blocks(List<md.Node> nodes, {required md.Element? parent, TextStyle? style, int depth = 0}) {
    final st = style ?? base;
    final out = <Widget>[];
    final run = <md.Node>[];
    void flush({bool end = false}) {
      if (run.isEmpty) return;
      final spans = inline(run, st);
      run.clear();
      if (spans.isEmpty) return;
      out.add(_rich(spans, st, cursor: end && parent != null && identical(parent, cursorAt)));
    }

    for (final n in nodes) {
      if (!_isBlock(n)) {
        if (n is md.Element && n.tag == 'input') continue;
        run.add(n);
        continue;
      }
      flush();
      final w = block(n as md.Element, st, depth);
      if (w != null) out.add(w);
    }
    flush(end: true);
    return out;
  }

  Widget? block(md.Element el, TextStyle st, int depth) {
    final kids = el.children ?? const <md.Node>[];
    switch (el.tag) {
      case 'p':
        final spans = inline(kids, st);
        if (spans.isEmpty) return null;
        return _rich(spans, st, cursor: identical(el, cursorAt));
      case 'h1' || 'h2' || 'h3' || 'h4' || 'h5' || 'h6':
        // One level down, like the desktop (h1 → h2 size): 1.25em / 1.12em / 1em, bold.
        final level = int.parse(el.tag.substring(1));
        final size = level == 1
            ? _size * 1.25
            : level == 2
            ? _size * 1.12
            : _size;
        final hs = st.copyWith(fontSize: size, fontWeight: FontWeight.w700, height: 1.35, color: c.text);
        final spans = inline(kids, hs);
        if (spans.isEmpty) return null;
        return Padding(
          padding: const EdgeInsets.only(top: Space.x1),
          child: Semantics(header: true, child: _rich(spans, hs, cursor: identical(el, cursorAt))),
        );
      case 'pre':
        final code = kids.isNotEmpty && kids.first is md.Element ? kids.first as md.Element : el;
        final cls = code.attributes['class'] ?? '';
        final lang = cls.startsWith('language-') ? cls.substring(9) : '';
        var text = code.textContent;
        if (text.endsWith('\n')) text = text.substring(0, text.length - 1);
        return CodeBlock(code: text, language: lang, highlight: !open);
      case 'math-block':
        return _MathBlock(tex: el.textContent);
      case 'blockquote':
        return _blockquote(el, st, depth);
      case 'hr':
        return Divider(height: Space.x4, thickness: 1, color: c.separator);
      case 'ul' || 'ol':
        return _list(el, st, depth);
      case 'table':
        return _table(el, st);
    }
    return null;
  }

  Widget _blockquote(md.Element el, TextStyle st, int depth) {
    final kids = el.children ?? const <md.Node>[];
    final parsed = _extractAlert(kids);
    if (parsed != null) {
      final (kind, bodyNodes) = parsed;
      final (color, bg, icon, label) = switch (kind) {
        'TIP' => (c.success, c.success.withValues(alpha: 0.08), NomiIconData.bulb, s.alertTip),
        'IMPORTANT' => (c.accentText, c.accentSoft, NomiIconData.sparkles, s.alertImportant),
        'WARNING' => (c.warning, c.warning.withValues(alpha: 0.1), NomiIconData.alertTriangle, s.alertWarning),
        'CAUTION' => (c.danger, c.dangerSoft, NomiIconData.alertCircle, s.alertCaution),
        _ => (c.accentText, c.accentSoft, NomiIconData.infoCircle, s.alertNote),
      };
      return Container(
        key: ValueKey('md-alert-${kind.toLowerCase()}'),
        padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2_5),
        decoration: BoxDecoration(
          color: bg,
          borderRadius: BorderRadius.circular(Radii.sm),
          border: Border(left: BorderSide(color: color, width: 3)),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          spacing: Space.x1_5,
          children: [
            Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                NomiIcon(icon, size: IconSizes.sm, color: color),
                const SizedBox(width: Space.x1_5),
                Text(label, style: st.copyWith(fontSize: _size * 0.92, fontWeight: FontWeight.w600, color: color)),
              ],
            ),
            ...blocks(bodyNodes, parent: el, style: st.copyWith(color: c.text), depth: depth),
          ],
        ),
      );
    }

    final qs = st.copyWith(color: c.textSecondary);
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2),
      decoration: BoxDecoration(
        color: c.surfaceMuted.withValues(alpha: 0.55),
        borderRadius: const BorderRadius.only(
          topRight: Radius.circular(Radii.xs),
          bottomRight: Radius.circular(Radii.xs),
        ),
        border: Border(left: BorderSide(color: c.textTertiary.withValues(alpha: 0.45), width: 3)),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        spacing: Space.x2,
        children: blocks(kids, parent: el, style: qs, depth: depth),
      ),
    );
  }

  (String, List<md.Node>)? _extractAlert(List<md.Node> kids) {
    if (kids.isEmpty) return null;
    final first = kids.first;
    if (first is! md.Element || first.tag != 'p') return null;
    final pKids = first.children;
    if (pKids == null || pKids.isEmpty || pKids.first is! md.Text) return null;
    final txt = (pKids.first as md.Text).text;
    final m = _alertPattern.firstMatch(txt);
    if (m == null) return null;
    final kind = m[1]!.toUpperCase();
    final remainder = txt.substring(m.end);
    final newPKids = <md.Node>[if (remainder.isNotEmpty) md.Text(remainder), ...pKids.skip(1)];
    final newKids = <md.Node>[if (newPKids.isNotEmpty) md.Element('p', newPKids), ...kids.skip(1)];
    return (kind, newKids);
  }

  Widget _list(md.Element el, TextStyle st, int depth) {
    final ordered = el.tag == 'ol';
    var n = int.tryParse(el.attributes['start'] ?? '') ?? 1;
    final bullets = ['•', '◦', '▪'];
    final items = <Widget>[];
    for (final li in el.children ?? const <md.Node>[]) {
      if (li is! md.Element) continue;
      final kids = li.children ?? const <md.Node>[];
      final box = kids.isNotEmpty && kids.first is md.Element && (kids.first as md.Element).tag == 'input'
          ? kids.first as md.Element
          : null;
      final Widget marker;
      if (box != null) {
        final checked = box.attributes['checked'] == 'true';
        marker = Padding(
          padding: EdgeInsets.only(top: ((_size * (st.height ?? 1.55)) - IconSizes.md) / 2),
          child: NomiIcon(
            checked ? NomiIconData.squareCheck : NomiIconData.square,
            key: ValueKey(checked ? 'md-task-done' : 'md-task-todo'),
            size: IconSizes.md,
            color: checked ? c.accent : c.textTertiary,
          ),
        );
      } else {
        marker = Text(
          ordered ? '${n++}.' : bullets[depth % bullets.length],
          style: st.copyWith(color: c.textSecondary),
        );
      }
      final body = blocks(kids, parent: li, style: st, depth: depth + 1);
      items.add(
        Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            SizedBox(width: ordered ? Space.x6 + 2 : Space.x5 + 2, child: marker),
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, spacing: Space.x1, children: body),
            ),
          ],
        ),
      );
    }
    return Column(
      key: ValueKey(box(el) ? 'md-task-list' : (ordered ? 'md-ol' : 'md-ul')),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      spacing: Space.x1_5,
      children: items,
    );
  }

  static bool box(md.Element list) => (list.attributes['class'] ?? '').contains('contains-task-list');

  Widget _table(md.Element el, TextStyle st) {
    final rows = <(bool, List<md.Element>)>[];
    void collect(md.Element e, bool head) {
      for (final ch in e.children ?? const <md.Node>[]) {
        if (ch is! md.Element) continue;
        if (ch.tag == 'thead') collect(ch, true);
        if (ch.tag == 'tbody') collect(ch, false);
        if (ch.tag == 'tr') {
          rows.add((
            head,
            [
              for (final cell in ch.children ?? const <md.Node>[])
                if (cell is md.Element) cell,
            ],
          ));
        }
      }
    }

    collect(el, false);
    if (rows.isEmpty) return const SizedBox.shrink();
    final cols = rows.map((r) => r.$2.length).reduce((a, b) => a > b ? a : b);
    final cs = st.copyWith(fontSize: _size * 0.92, height: 1.45);
    final headStyle = cs.copyWith(fontSize: _size * 0.85, fontWeight: FontWeight.w600, color: c.textSecondary);
    TableRow row((bool, List<md.Element>) r) {
      final (head, cells) = r;
      return TableRow(
        decoration: head ? BoxDecoration(color: c.surfaceMuted) : null,
        children: [
          for (var i = 0; i < cols; i++)
            Container(
              constraints: const BoxConstraints(maxWidth: 260),
              padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2),
              child: i < cells.length
                  ? Text.rich(
                      TextSpan(children: inline(cells[i].children ?? const [], head ? headStyle : cs)),
                      style: head ? headStyle : cs,
                      textAlign: switch (cells[i].attributes['align'] ?? cells[i].attributes['style']) {
                        'center' || 'text-align: center' => TextAlign.center,
                        'right' || 'text-align: right' => TextAlign.right,
                        _ => TextAlign.left,
                      },
                    )
                  : const SizedBox.shrink(),
            ),
        ],
      );
    }

    return Container(
      decoration: BoxDecoration(
        color: c.surface,
        borderRadius: BorderRadius.circular(Radii.sm),
        border: Border.all(color: c.cardBorder, width: 0.8),
      ),
      clipBehavior: Clip.antiAlias,
      child: SingleChildScrollView(
        key: const ValueKey('md-table'),
        scrollDirection: Axis.horizontal,
        child: Table(
          defaultColumnWidth: const IntrinsicColumnWidth(),
          border: TableBorder(horizontalInside: BorderSide(color: c.separator, width: 0.6)),
          children: [for (final r in rows) row(r)],
        ),
      ),
    );
  }

  List<InlineSpan> inline(List<md.Node> nodes, TextStyle st, {GestureRecognizer? rec}) {
    final out = <InlineSpan>[];
    for (final n in nodes) {
      if (n is md.Text) {
        if (n.text.isNotEmpty) out.add(TextSpan(text: n.text, style: st, recognizer: rec));
        continue;
      }
      if (n is! md.Element) continue;
      final kids = n.children ?? const <md.Node>[];
      switch (n.tag) {
        case 'strong':
          out.addAll(inline(kids, st.copyWith(fontWeight: FontWeight.w700), rec: rec));
        case 'em':
          out.addAll(inline(kids, st.copyWith(fontStyle: FontStyle.italic), rec: rec));
        case 'del':
          out.addAll(
            inline(
              kids,
              st.copyWith(
                decoration: TextDecoration.combine([
                  if (st.decoration != null) st.decoration!,
                  TextDecoration.lineThrough,
                ]),
                decorationColor: st.color,
              ),
              rec: rec,
            ),
          );
        case 'code':
          out.add(
            TextSpan(
              text: n.textContent,
              recognizer: rec,
              style: st.copyWith(
                fontFamily: t.mono.fontFamily,
                fontFamilyFallback: t.mono.fontFamilyFallback,
                fontSize: (st.fontSize ?? _size) * 0.88,
                backgroundColor: c.surfaceMuted,
                color: rec == null ? c.accentText : st.color,
              ),
            ),
          );
        case 'math-inline':
          out.add(
            TextSpan(
              text: formatLatex(n.textContent),
              recognizer: rec,
              style: st.copyWith(
                fontStyle: FontStyle.italic,
                color: rec == null ? c.text : st.color,
                letterSpacing: 0.2,
              ),
            ),
          );
        case 'a':
          final href = sanitizeHref(n.attributes['href']);
          if (href.isEmpty) {
            out.addAll(inline(kids, st, rec: rec)); // unsafe link: its text only
            break;
          }
          final r = TapGestureRecognizer()..onTap = () => _open(href);
          recognizers.add(r);
          out.addAll(
            inline(
              kids,
              st.copyWith(
                color: c.accentText,
                decoration: TextDecoration.underline,
                decorationColor: c.accentText.withValues(alpha: 0.5),
              ),
              rec: r,
            ),
          );
        case 'br':
          out.add(TextSpan(text: '\n', style: st));
        case 'img':
          out.add(
            WidgetSpan(
              alignment: PlaceholderAlignment.middle,
              child: MarkdownImage(src: n.attributes['src'] ?? '', alt: n.attributes['alt'] ?? ''),
            ),
          );
        case 'input':
          break;
        default:
          out.addAll(inline(kids, st, rec: rec));
      }
    }
    return out;
  }
}

class _MathBlock extends StatefulWidget {
  const _MathBlock({required this.tex});
  final String tex;

  @override
  State<_MathBlock> createState() => _MathBlockState();
}

class _MathBlockState extends State<_MathBlock> {
  bool _copied = false;
  Timer? _timer;

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  Future<void> _copy() async {
    await Clipboard.setData(ClipboardData(text: widget.tex));
    if (!mounted) return;
    _timer?.cancel();
    setState(() => _copied = true);
    _timer = Timer(const Duration(milliseconds: 1500), () {
      if (mounted) setState(() => _copied = false);
    });
  }

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final s = S.of(context);
    final formatted = formatLatex(widget.tex);
    return Container(
      key: const ValueKey('md-math-block'),
      width: double.infinity,
      decoration: BoxDecoration(
        color: c.surfaceSunken,
        borderRadius: BorderRadius.circular(Radii.md),
        border: Border.all(color: c.cardBorder, width: 0.8),
      ),
      child: Stack(
        children: [
          Center(
            child: SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              padding: const EdgeInsets.fromLTRB(Space.x4, Space.x3_5, Space.x10, Space.x3_5),
              child: Text(
                formatted,
                style: t.body.copyWith(fontSize: 16, fontStyle: FontStyle.italic, letterSpacing: 0.3, color: c.text),
              ),
            ),
          ),
          Positioned(
            top: 4,
            right: 4,
            child: IconButton(
              key: const ValueKey('md-math-copy'),
              tooltip: _copied ? s.copied : s.copy,
              visualDensity: VisualDensity.compact,
              onPressed: _copy,
              icon: NomiIcon(
                _copied ? NomiIconData.check : NomiIconData.copy,
                size: IconSizes.xs,
                color: _copied ? c.success : c.textTertiary,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

// ---- images ----

/// Markdown image with the desktop's allowlist and placeholders. Tap to view larger.
class MarkdownImage extends StatelessWidget {
  const MarkdownImage({super.key, required this.src, this.alt = ''});
  final String src;
  final String alt;

  Widget _note(BuildContext context, String key, NomiIconData icon, String text) {
    final c = context.colors;
    return Container(
      key: ValueKey(key),
      padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: 3),
      decoration: BoxDecoration(
        color: c.surfaceMuted,
        borderRadius: BorderRadius.circular(Radii.xs),
        border: Border.all(color: c.cardBorder, width: 0.6),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          NomiIcon(icon, size: IconSizes.xs, color: c.textTertiary),
          const SizedBox(width: Space.x1_5),
          Flexible(
            child: Text(text, style: context.type.footnote, maxLines: 2, overflow: TextOverflow.ellipsis),
          ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final safe = sanitizeImgSrc(src);
    if (safe.isEmpty) {
      return isLocalImagePath(src)
          ? _note(context, 'md-img-local', NomiIconData.photoOff, s.mdImageLocal(src.trim()))
          : _note(context, 'md-img-unsupported', NomiIconData.linkOff, s.mdImageUnsupported);
    }
    Widget failed(BuildContext context, Object _, StackTrace? _) =>
        _note(context, 'md-img-failed', NomiIconData.photoOff, s.mdImageFailed);
    final lower = safe.toLowerCase();
    final ImageProvider provider;
    if (lower.startsWith('data:image/')) {
      Uint8List bytes;
      try {
        bytes = UriData.parse(safe).contentAsBytes();
      } on Object {
        return failed(context, 0, null);
      }
      provider = MemoryImage(bytes);
    } else if (lower.startsWith('https://')) {
      provider = NetworkImage(safe);
    } else if (lower.startsWith('chat-asset://')) {
      final scope = context.dependOnInheritedWidgetOfExactType<AppScope>();
      if (scope == null) {
        return _note(context, 'md-img-remote', NomiIconData.deviceLaptop, s.mdImageOnComputer);
      }
      return _ChatAssetMarkdownImage(assetUrl: safe, alt: alt);
    } else {
      return _note(context, 'md-img-remote', NomiIconData.deviceLaptop, s.mdImageOnComputer);
    }
    final image = Image(
      key: const ValueKey('md-img'),
      image: provider,
      semanticLabel: alt.isEmpty ? null : alt,
      fit: BoxFit.contain,
      errorBuilder: failed,
    );
    return GestureDetector(
      onTap: () => showDialog<void>(
        context: context,
        builder: (ctx) => GestureDetector(
          onTap: () => Navigator.of(ctx).pop(),
          child: InteractiveViewer(
            child: Center(
              child: Image(image: provider, errorBuilder: failed),
            ),
          ),
        ),
      ),
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxHeight: 320),
        child: ClipRRect(borderRadius: BorderRadius.circular(Radii.sm), child: image),
      ),
    );
  }
}

class _ChatAssetMarkdownImage extends StatefulWidget {
  const _ChatAssetMarkdownImage({required this.assetUrl, required this.alt});
  final String assetUrl;
  final String alt;

  @override
  State<_ChatAssetMarkdownImage> createState() => _ChatAssetMarkdownImageState();
}

class _ChatAssetMarkdownImageState extends State<_ChatAssetMarkdownImage> {
  Future<Uint8List?>? _future;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _future ??= AppScope.of(context).client.fetchChatImage(widget.assetUrl);
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    return FutureBuilder<Uint8List?>(
      future: _future,
      builder: (context, snap) {
        final bytes = snap.data;
        if (bytes != null && bytes.isNotEmpty) {
          final provider = MemoryImage(bytes);
          return GestureDetector(
            onTap: () => showDialog<void>(
              context: context,
              builder: (ctx) => GestureDetector(
                onTap: () => Navigator.of(ctx).pop(),
                child: InteractiveViewer(
                  child: Center(child: Image(image: provider)),
                ),
              ),
            ),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxHeight: 320),
              child: ClipRRect(
                borderRadius: BorderRadius.circular(Radii.sm),
                child: Image(
                  key: const ValueKey('md-img'),
                  image: provider,
                  semanticLabel: widget.alt.isEmpty ? null : widget.alt,
                  fit: BoxFit.contain,
                ),
              ),
            ),
          );
        }
        if (snap.connectionState == ConnectionState.waiting) {
          return Container(
            width: 140,
            height: 84,
            decoration: BoxDecoration(
              color: c.surfaceMuted,
              borderRadius: BorderRadius.circular(Radii.sm),
              border: Border.all(color: c.cardBorder, width: 0.6),
            ),
            alignment: Alignment.center,
            child: NomiIcon(NomiIconData.photo, size: IconSizes.lg, color: c.textTertiary),
          );
        }
        return Container(
          key: const ValueKey('md-img-remote'),
          padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: 3),
          decoration: BoxDecoration(
            color: c.surfaceMuted,
            borderRadius: BorderRadius.circular(Radii.xs),
            border: Border.all(color: c.cardBorder, width: 0.6),
          ),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              NomiIcon(NomiIconData.deviceLaptop, size: IconSizes.xs, color: c.textTertiary),
              const SizedBox(width: Space.x1_5),
              Flexible(
                child: Text(s.mdImageOnComputer, style: context.type.footnote, maxLines: 2, overflow: TextOverflow.ellipsis),
              ),
            ],
          ),
        );
      },
    );
  }
}

// ---- code ----

class CodeBlock extends StatefulWidget {
  const CodeBlock({super.key, required this.code, this.language = '', this.highlight = true});
  final String code;
  final String language;

  /// False for the still-open last fence while streaming (desktop: no highlight until closed).
  final bool highlight;

  @override
  State<CodeBlock> createState() => _CodeBlockState();
}

class _CodeBlockState extends State<CodeBlock> {
  static const _collapseLineLimit = 18;
  bool _copied = false;
  bool _wrap = false;
  bool _expanded = false;
  Timer? _copyTimer;

  @override
  void dispose() {
    _copyTimer?.cancel();
    super.dispose();
  }

  Future<void> _copy() async {
    await Clipboard.setData(ClipboardData(text: widget.code));
    if (!mounted) return;
    _copyTimer?.cancel();
    setState(() => _copied = true);
    _copyTimer = Timer(const Duration(milliseconds: 1500), () {
      if (mounted) setState(() => _copied = false);
    });
  }

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final s = S.of(context);
    final lang = widget.language.trim();
    final lowerLang = lang.toLowerCase();
    final isDiff = widget.highlight && (lowerLang == 'diff' || lowerLang == 'patch');
    final isMermaid = lowerLang == 'mermaid';
    final lines = widget.code.isEmpty ? 0 : '\n'.allMatches(widget.code).length + 1;
    final collapsible = widget.highlight && lines > _collapseLineLimit;
    final mono = t.mono.copyWith(fontSize: 13, height: 1.55);

    Widget body;
    if (isDiff) {
      body = _DiffCodeBody(code: widget.code, style: mono, wrap: _wrap);
    } else {
      final tokens = widget.highlight ? highlightTokens(lang, widget.code) : null;
      body = tokens == null
          ? Text(
              widget.code,
              key: const ValueKey('md-code-plain'),
              style: mono,
              softWrap: _wrap,
            )
          : Text.rich(
              TextSpan(
                children: [for (final tk in tokens) TextSpan(text: tk.text, style: hlStyle(c, tk.scope))],
              ),
              key: const ValueKey('md-code-hl'),
              style: mono,
              softWrap: _wrap,
            );
    }

    Widget content = _wrap
        ? Padding(
            padding: const EdgeInsets.fromLTRB(Space.x3, Space.x2_5, Space.x3, Space.x3),
            child: SizedBox(width: double.infinity, child: body),
          )
        : SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            padding: const EdgeInsets.fromLTRB(Space.x3, Space.x2_5, Space.x3, Space.x3),
            child: body,
          );

    if (collapsible && !_expanded) {
      content = Stack(
        alignment: Alignment.bottomCenter,
        children: [
          ConstrainedBox(
            constraints: const BoxConstraints(maxHeight: 300),
            child: SingleChildScrollView(physics: const NeverScrollableScrollPhysics(), child: content),
          ),
          Positioned(
            left: 0,
            right: 0,
            bottom: 0,
            height: 48,
            child: IgnorePointer(
              child: DecoratedBox(
                decoration: BoxDecoration(
                  gradient: LinearGradient(
                    begin: Alignment.topCenter,
                    end: Alignment.bottomCenter,
                    colors: [c.surfaceSunken.withValues(alpha: 0), c.surfaceSunken],
                  ),
                ),
              ),
            ),
          ),
        ],
      );
    }

    return Container(
      width: double.infinity,
      decoration: BoxDecoration(
        color: c.surfaceSunken,
        borderRadius: BorderRadius.circular(Radii.md),
        border: Border.all(color: c.cardBorder, width: 0.8),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Container(
            padding: const EdgeInsets.fromLTRB(Space.x3, Space.x1, Space.x1_5, Space.x1),
            decoration: BoxDecoration(
              color: c.surfaceMuted.withValues(alpha: 0.5),
              border: Border(bottom: BorderSide(color: c.separator, width: 0.6)),
            ),
            child: Row(
              children: [
                if (isMermaid) ...[
                  NomiIcon(NomiIconData.gitBranch, size: IconSizes.xs, color: c.accentText),
                  const SizedBox(width: Space.x1_5),
                ],
                Expanded(
                  child: Row(
                    children: [
                      Flexible(
                        child: Text(
                          lang.isEmpty ? s.code : lang,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: t.caption.copyWith(color: c.textSecondary, fontWeight: FontWeight.w600),
                        ),
                      ),
                      if (lines >= 4) ...[
                        const SizedBox(width: Space.x1_5),
                        Text('· ${s.codeLines(lines)}', style: t.caption.copyWith(color: c.textTertiary)),
                      ],
                    ],
                  ),
                ),
                InkWell(
                  key: const Key('md-wrap'),
                  borderRadius: BorderRadius.circular(Radii.xs),
                  onTap: () => setState(() => _wrap = !_wrap),
                  child: Padding(
                    padding: const EdgeInsets.all(Space.x1_5),
                    child: NomiIcon(
                      NomiIconData.textWrap,
                      size: IconSizes.xs,
                      color: _wrap ? c.accentText : c.textTertiary,
                    ),
                  ),
                ),
                InkWell(
                  key: const ValueKey('md-copy'),
                  borderRadius: BorderRadius.circular(Radii.xs),
                  onTap: _copy,
                  child: Padding(
                    padding: const EdgeInsets.symmetric(horizontal: Space.x1_5, vertical: Space.x1),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        NomiIcon(
                          _copied ? NomiIconData.check : NomiIconData.copy,
                          size: IconSizes.xs,
                          color: _copied ? c.success : c.textTertiary,
                        ),
                        if (_copied) ...[
                          const SizedBox(width: Space.x1),
                          Text(s.copied, style: t.caption.copyWith(color: c.success, fontWeight: FontWeight.w600)),
                        ],
                      ],
                    ),
                  ),
                ),
              ],
            ),
          ),
          content,
          if (collapsible)
            InkWell(
              key: const Key('md-code-expand'),
              onTap: () => setState(() => _expanded = !_expanded),
              child: Container(
                padding: const EdgeInsets.symmetric(vertical: Space.x2),
                decoration: BoxDecoration(
                  border: Border(top: BorderSide(color: c.separator, width: 0.6)),
                ),
                child: Row(
                  mainAxisAlignment: MainAxisAlignment.center,
                  children: [
                    NomiIcon(
                      _expanded ? NomiIconData.chevronsUp : NomiIconData.chevronsDown,
                      size: IconSizes.xs,
                      color: c.accentText,
                    ),
                    const SizedBox(width: Space.x1),
                    Text(
                      _expanded ? s.codeCollapse : s.codeExpand(lines),
                      style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
                    ),
                  ],
                ),
              ),
            ),
        ],
      ),
    );
  }
}

class _DiffCodeBody extends StatelessWidget {
  const _DiffCodeBody({required this.code, required this.style, required this.wrap});
  final String code;
  final TextStyle style;
  final bool wrap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final lines = code.split('\n');
    return Column(
      key: const ValueKey('md-code-hl'),
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        for (final line in lines) _diffLine(c, line),
      ],
    );
  }

  Widget _diffLine(NomiColors c, String line) {
    final isAdd = line.startsWith('+') && !line.startsWith('+++');
    final isDel = line.startsWith('-') && !line.startsWith('---');
    final isHunk = line.startsWith('@@');
    final isMeta = line.startsWith('+++') || line.startsWith('---') || line.startsWith('diff ');
    final Color? bg = isAdd
        ? c.success.withValues(alpha: 0.13)
        : isDel
        ? c.danger.withValues(alpha: 0.13)
        : isHunk
        ? c.accentSoft
        : null;
    final Color fg = isAdd
        ? c.success
        : isDel
        ? c.danger
        : isHunk
        ? c.accentText
        : isMeta
        ? c.textSecondary
        : c.text;
    return Container(
      key: isAdd ? const ValueKey('md-diff-add') : (isDel ? const ValueKey('md-diff-del') : null),
      width: wrap ? double.infinity : null,
      padding: const EdgeInsets.symmetric(horizontal: Space.x1, vertical: 1),
      decoration: bg == null ? null : BoxDecoration(color: bg, borderRadius: BorderRadius.circular(3)),
      child: Text(line, softWrap: wrap, style: style.copyWith(color: fg)),
    );
  }
}

// ---- user text ----

final _userLink = RegExp(
  r'(```[\s\S]*?(?:```|$)|`[^`\n]+`)' // code: left alone
  r'|\[([^\]\n]+)\]\(\s*<?([^\s)>]+)>?(?:\s+"[^"]*")?\s*\)' // [label](url)
  r'|<((?:https?://|mailto:)[^\s>]+)>' // <url>
  r'|((?:https?://|www\.)[^\s<>]+)' // literal link
  r'|([A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,})', // literal e-mail
  caseSensitive: false,
);

/// The desktop's UserMessageLinks: user text stays as typed, only links become tappable
/// (inline, `<autolink>` and literal links / e-mails; http, https, mailto; CJK suffix trimmed).
class LinkifiedText extends StatefulWidget {
  const LinkifiedText(this.text, {super.key, this.style});
  final String text;
  final TextStyle? style;

  @override
  State<LinkifiedText> createState() => _LinkifiedTextState();
}

class _LinkifiedTextState extends State<LinkifiedText> {
  final _recognizers = <GestureRecognizer>[];

  void _drop() {
    for (final r in _recognizers) {
      r.dispose();
    }
    _recognizers.clear();
  }

  @override
  void dispose() {
    _drop();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    _drop();
    final c = context.colors;
    final link = TextStyle(
      color: c.accentText,
      decoration: TextDecoration.underline,
      decorationColor: c.accentText.withValues(alpha: 0.5),
    );
    final text = widget.text;
    final spans = <InlineSpan>[];
    var at = 0;
    void add(int start, int end, String label, String href) {
      final safe = sanitizeHref(href);
      if (safe.isEmpty) return;
      if (start > at) spans.add(TextSpan(text: text.substring(at, start)));
      final r = TapGestureRecognizer()..onTap = () => _open(safe);
      _recognizers.add(r);
      spans.add(TextSpan(text: label, style: link, recognizer: r));
      at = end;
    }

    for (final m in _userLink.allMatches(text)) {
      if (m.start < at || m.group(1) != null) continue;
      if (m.group(2) != null) {
        add(m.start, m.end, m.group(2)!, m.group(3)!);
      } else if (m.group(4) != null) {
        add(m.start, m.end, m.group(4)!, m.group(4)!);
      } else if (m.group(5) != null) {
        if (m.start > 0 && RegExp(r'[A-Za-z0-9]').hasMatch(text[m.start - 1])) continue;
        final raw = trimAutolink(m.group(5)!);
        add(m.start, m.start + raw.length, raw, raw.toLowerCase().startsWith('www.') ? 'http://$raw' : raw);
      } else if (m.group(6) != null) {
        add(m.start, m.end, m.group(6)!, 'mailto:${m.group(6)}');
      }
    }
    if (at < text.length) spans.add(TextSpan(text: text.substring(at)));
    return Text.rich(TextSpan(children: spans), style: widget.style);
  }
}
