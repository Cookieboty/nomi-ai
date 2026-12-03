import 'dart:async';
import 'dart:io' show Platform;

import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:markdown/markdown.dart' as md;
import 'package:material_ui/material_ui.dart';
import 'package:url_launcher/url_launcher.dart';

import 'md/highlight.dart';
import 'md/policy.dart';
import 'strings.dart';
import 'theme.dart';

// Session Markdown, aligned with the desktop Agents conversation (packages/ai-chat
// Conversation/Markdown.tsx): GFM tables / task lists / strikethrough / literal links, headings
// one level down, no raw HTML (only a bare <br> becomes a line break), link and image protocol
// allowlists, highlighted fenced code with a copy button, and streaming split into chunks so
// finished chunks are not parsed or laid out again per token.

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
    md.TableSyntax(),
    md.CodeBlockSyntax(),
    md.BlockquoteSyntax(),
    md.HorizontalRuleSyntax(),
    md.UnorderedListWithCheckboxSyntax(),
    md.OrderedListWithCheckboxSyntax(),
    md.LinkReferenceDefinitionSyntax(),
    md.ParagraphSyntax(),
  ],
  inlineSyntaxes: [_InlineHtmlDrop(), md.StrikethroughSyntax(), _LiteralLinkSyntax()],
).parse(text);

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
      final prev = i < _chunks.length ? _chunks[i] : null;
      // Same text and flags: reuse the very same widget so Flutter skips rebuilding it.
      if (prev != null &&
          prev.text == texts[i] &&
          prev.open == open &&
          prev.cursor == cursor &&
          prev.style == style &&
          prev.settled == !last) {
        next.add(prev);
      } else {
        next.add(_Chunk(key: ValueKey(i), text: texts[i], open: open, cursor: cursor, settled: !last, style: style));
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
  'p', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'pre', 'blockquote', 'ul', 'ol', 'li', 'hr', 'table', //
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

  double get _size => base.fontSize ?? 16;

  TextSpan cursorSpan() => TextSpan(
    text: ' ●',
    style: TextStyle(color: c.textTertiary, fontSize: 11),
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
      case 'blockquote':
        final qs = st.copyWith(color: c.textSecondary);
        return Container(
          padding: const EdgeInsets.only(left: Space.x3),
          decoration: BoxDecoration(
            border: Border(left: BorderSide(color: c.border, width: 3)),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            spacing: Space.x2,
            children: blocks(kids, parent: el, style: qs, depth: depth),
          ),
        );
      case 'hr':
        return Divider(height: Space.x4, thickness: 1, color: c.separator);
      case 'ul' || 'ol':
        return _list(el, st, depth);
      case 'table':
        return _table(el, st);
    }
    return null;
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
          padding: EdgeInsets.only(top: (_size * 1.55 - 18) / 2),
          child: Icon(
            checked ? Icons.check_box_rounded : Icons.check_box_outline_blank_rounded,
            key: ValueKey(checked ? 'md-task-done' : 'md-task-todo'),
            size: 18,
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
            SizedBox(width: ordered ? Space.x6 + 4 : Space.x5 + 2, child: marker),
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
      spacing: Space.x1 + 2,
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
    final cs = st.copyWith(fontSize: _size * 0.94, height: 1.45);
    TableRow row((bool, List<md.Element>) r) {
      final (head, cells) = r;
      return TableRow(
        decoration: head ? BoxDecoration(color: c.surfaceMuted) : null,
        children: [
          for (var i = 0; i < cols; i++)
            Container(
              constraints: const BoxConstraints(maxWidth: 260),
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
              child: i < cells.length
                  ? Text.rich(
                      TextSpan(children: inline(cells[i].children ?? const [], cs)),
                      style: head ? cs.copyWith(fontWeight: FontWeight.w600) : cs,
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

    return SingleChildScrollView(
      key: const ValueKey('md-table'),
      scrollDirection: Axis.horizontal,
      child: Table(
        defaultColumnWidth: const IntrinsicColumnWidth(),
        border: TableBorder.all(color: c.separator, width: 1, borderRadius: BorderRadius.circular(Radii.xs)),
        children: [for (final r in rows) row(r)],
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
                fontSize: (st.fontSize ?? _size) * 0.875,
                backgroundColor: c.text.withValues(alpha: 0.075),
                color: rec == null ? c.text : st.color,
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

// ---- images ----

/// Markdown image with the desktop's allowlist and placeholders. Tap to view larger.
class MarkdownImage extends StatelessWidget {
  const MarkdownImage({super.key, required this.src, this.alt = ''});
  final String src;
  final String alt;

  Widget _note(BuildContext context, String key, IconData icon, String text) {
    final c = context.colors;
    return Container(
      key: ValueKey(key),
      padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: 2),
      decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.xs)),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(icon, size: 14, color: c.textTertiary),
          const SizedBox(width: Space.x1),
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
          ? _note(context, 'md-img-local', Icons.image_not_supported_outlined, s.mdImageLocal(src.trim()))
          : _note(context, 'md-img-unsupported', Icons.link_off_rounded, s.mdImageUnsupported);
    }
    Widget failed(BuildContext context, Object _, StackTrace? _) =>
        _note(context, 'md-img-failed', Icons.broken_image_outlined, s.mdImageFailed);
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
    } else {
      // blob: / chat-asset:// point at the desktop's own resources; the phone cannot load them.
      return _note(context, 'md-img-remote', Icons.computer_rounded, s.mdImageOnComputer);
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

// ---- code ----

class CodeBlock extends StatelessWidget {
  const CodeBlock({super.key, required this.code, this.language = '', this.highlight = true});
  final String code;
  final String language;

  /// False for the still-open last fence while streaming (desktop: no highlight until closed).
  final bool highlight;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final s = S.of(context);
    final lang = language.trim();
    final tokens = highlight ? highlightTokens(lang, code) : null;
    final mono = t.mono.copyWith(fontSize: 13.5, height: 1.55);
    final body = tokens == null
        ? Text(code, key: const ValueKey('md-code-plain'), style: mono)
        : Text.rich(
            TextSpan(
              children: [for (final tk in tokens) TextSpan(text: tk.text, style: hlStyle(c, tk.scope))],
            ),
            key: const ValueKey('md-code-hl'),
            style: mono,
          );
    return Container(
      width: double.infinity,
      decoration: BoxDecoration(
        color: c.surfaceSunken,
        borderRadius: BorderRadius.circular(Radii.md),
        border: Border.all(color: c.separator, width: Sizes.hairline * 2),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(Space.x3, Space.x1, Space.x1, 0),
            child: Row(
              children: [
                Expanded(child: Text(lang.isEmpty ? s.code : lang, style: t.caption)),
                IconButton(
                  key: const ValueKey('md-copy'),
                  tooltip: s.copy,
                  visualDensity: VisualDensity.compact,
                  iconSize: IconSizes.sm,
                  onPressed: () async {
                    await Clipboard.setData(ClipboardData(text: code));
                    if (context.mounted) {
                      ScaffoldMessenger.of(context)
                          .showSnackBar(SnackBar(content: Text(s.copied), duration: const Duration(seconds: 1)));
                    }
                  },
                  icon: Icon(Icons.content_copy_rounded, color: c.textTertiary),
                ),
              ],
            ),
          ),
          SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            padding: const EdgeInsets.fromLTRB(Space.x3, 0, Space.x3, Space.x3),
            child: body,
          ),
        ],
      ),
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
