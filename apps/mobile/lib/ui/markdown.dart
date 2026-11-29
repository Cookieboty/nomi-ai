import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'strings.dart';
import 'theme.dart';

/// A deliberately small Markdown subset for assistant text: fenced code blocks, headings,
/// bullet / numbered lists, `inline code` and **bold**. Anything else is plain text.
class MarkdownLite extends StatelessWidget {
  const MarkdownLite({super.key, required this.text, this.streaming = false});
  final String text;
  final bool streaming;

  @override
  Widget build(BuildContext context) {
    final blocks = _parseBlocks(text);
    final children = <Widget>[];
    for (var i = 0; i < blocks.length; i++) {
      final b = blocks[i];
      final last = i == blocks.length - 1;
      if (i > 0) {
        final list = (b.kind == _Kind.bullet || b.kind == _Kind.number) && blocks[i - 1].kind == b.kind;
        children.add(SizedBox(height: list ? Space.x1 + 2 : Space.x3));
      }
      children.add(switch (b.kind) {
        _Kind.code => CodeBlock(code: b.text, language: b.lang),
        _ => _TextBlock(block: b, cursor: streaming && last),
      });
    }
    if (streaming && (blocks.isEmpty || blocks.last.kind == _Kind.code)) {
      children.add(const _TextBlock(block: _Block(_Kind.para, ''), cursor: true));
    }
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: children);
  }
}

enum _Kind { para, heading, bullet, number, code }

class _Block {
  const _Block(this.kind, this.text, {this.lang = '', this.marker = ''});
  final _Kind kind;
  final String text;
  final String lang;
  final String marker;
}

final _numbered = RegExp(r'^(\d{1,3})[.)]\s+(.*)$');

List<_Block> _parseBlocks(String src) {
  final out = <_Block>[];
  final lines = src.split('\n');
  final para = <String>[];
  void flush() {
    if (para.isNotEmpty) {
      out.add(_Block(_Kind.para, para.join('\n')));
      para.clear();
    }
  }

  for (var i = 0; i < lines.length; i++) {
    final line = lines[i];
    final trimmed = line.trimLeft();
    if (trimmed.startsWith('```')) {
      flush();
      final lang = trimmed.substring(3).trim();
      final code = <String>[];
      i++;
      while (i < lines.length && !lines[i].trimLeft().startsWith('```')) {
        code.add(lines[i]);
        i++;
      }
      out.add(_Block(_Kind.code, code.join('\n'), lang: lang));
      continue;
    }
    if (trimmed.isEmpty) {
      flush();
      continue;
    }
    if (trimmed.startsWith('#')) {
      flush();
      out.add(_Block(_Kind.heading, trimmed.replaceFirst(RegExp(r'^#+\s*'), '')));
      continue;
    }
    if (trimmed.startsWith('- ') || trimmed.startsWith('* ')) {
      flush();
      out.add(_Block(_Kind.bullet, trimmed.substring(2)));
      continue;
    }
    final m = _numbered.firstMatch(trimmed);
    if (m != null) {
      flush();
      out.add(_Block(_Kind.number, m.group(2)!, marker: '${m.group(1)}.'));
      continue;
    }
    para.add(line);
  }
  flush();
  return out;
}

/// `code` and **bold** spans.
List<InlineSpan> inlineSpans(String text, TextStyle code) {
  final spans = <InlineSpan>[];
  final re = RegExp(r'`([^`]+)`|\*\*([^*]+)\*\*');
  var at = 0;
  for (final m in re.allMatches(text)) {
    if (m.start > at) spans.add(TextSpan(text: text.substring(at, m.start)));
    if (m.group(1) != null) {
      spans.add(TextSpan(text: m.group(1), style: code));
    } else {
      spans.add(
        TextSpan(
          text: m.group(2),
          style: const TextStyle(fontWeight: FontWeight.w600),
        ),
      );
    }
    at = m.end;
  }
  if (at < text.length) spans.add(TextSpan(text: text.substring(at)));
  return spans;
}

class _TextBlock extends StatelessWidget {
  const _TextBlock({required this.block, this.cursor = false});
  final _Block block;
  final bool cursor;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final code = t.mono.copyWith(fontSize: 14, backgroundColor: c.surfaceMuted, color: c.text);
    final style = block.kind == _Kind.heading ? t.headline : t.body;
    final spans = [
      ...inlineSpans(block.text, code),
      if (cursor)
        TextSpan(
          text: block.text.isEmpty ? '●' : ' ●',
          style: TextStyle(color: c.textTertiary, fontSize: 11),
        ),
    ];
    final body = Text.rich(TextSpan(children: spans), style: style);
    if (block.kind == _Kind.bullet || block.kind == _Kind.number) {
      return Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            width: Space.x6,
            child: Text(
              block.kind == _Kind.bullet ? '•' : block.marker,
              style: t.body.copyWith(color: c.textSecondary),
            ),
          ),
          Expanded(child: body),
        ],
      );
    }
    return body;
  }
}

class CodeBlock extends StatelessWidget {
  const CodeBlock({super.key, required this.code, this.language = ''});
  final String code;
  final String language;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final s = S.of(context);
    return Container(
      width: double.infinity,
      decoration: BoxDecoration(
        color: c.surface,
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
                Expanded(child: Text(language.isEmpty ? s.code : language, style: t.caption)),
                IconButton(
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
            child: Text(code, style: t.mono),
          ),
        ],
      ),
    );
  }
}
