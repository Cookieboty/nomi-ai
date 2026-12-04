// Ports of the desktop conversation Markdown policy (packages/ai-chat):
// utils/markdown.ts (streaming chunks), Conversation/Markdown.helpers.ts (URL allowlists) and
// utils/streamPolicy.ts (render throttling). Keep them behaving the same as the desktop.

final _listItem = RegExp(r'^\s*(?:[-*+]|\d+[.)])\s');
final _fenceOpen = RegExp(r'^ {0,3}(`{3,}|~{3,})');
final _quote = RegExp(r'^ {0,3}>\s?');
final _indented = RegExp(r'^\s{2,}\S');

RegExp _fenceClose(String open) => RegExp('^ {0,3}${RegExp.escape(open[0])}{${open.length},}\\s*\$');

/// Splits Markdown into chunks at safe boundaries so finished chunks need no re-parse while
/// streaming: only after a blank line outside fences, and never when the next line continues a
/// list, an indented block or a quote. Joining the chunks with '\n' gives back the input.
List<String> splitMarkdownChunks(String src) {
  final lines = src.replaceAll(RegExp(r'\r\n?'), '\n').split('\n');
  final chunks = <String>[];
  var start = 0;
  RegExp? fence;
  var prev = '';
  for (var i = 0; i < lines.length; i++) {
    final line = lines[i];
    if (fence != null) {
      if (fence.hasMatch(line)) fence = null;
      prev = line;
      continue;
    }
    final open = _fenceOpen.firstMatch(line);
    if (open != null) {
      fence = _fenceClose(open.group(1)!);
      prev = line;
      continue;
    }
    if (line.trim().isEmpty && prev.trim().isNotEmpty) {
      var j = i + 1;
      while (j < lines.length && lines[j].trim().isEmpty) {
        j++;
      }
      if (j < lines.length) {
        final next = lines[j];
        final sticky =
            _listItem.hasMatch(next) || _indented.hasMatch(next) || (_quote.hasMatch(next) && _quote.hasMatch(prev));
        if (!sticky) {
          chunks.add(lines.sublist(start, j).join('\n'));
          start = j;
          i = j - 1;
          prev = '';
          continue;
        }
      }
    }
    if (line.trim().isNotEmpty) prev = line;
  }
  chunks.add(lines.sublist(start).join('\n'));
  return chunks;
}

/// Whether the text ends inside a fenced code block that has not been closed yet.
bool hasOpenFence(String src) {
  RegExp? fence;
  for (final line in src.replaceAll(RegExp(r'\r\n?'), '\n').split('\n')) {
    if (fence != null) {
      if (fence.hasMatch(line)) fence = null;
      continue;
    }
    final open = _fenceOpen.firstMatch(line);
    if (open != null) fence = _fenceClose(open.group(1)!);
  }
  return fence != null;
}

/// Whether there is a fenced code block with a language tag (so the highlighter is needed).
bool hasLangFence(String src) => RegExp(r'^ {0,3}(?:`{3,}|~{3,})[ \t]*[\w+#.-]', multiLine: true).hasMatch(src);

/// Reference-style link definitions need the whole document, so such text is not chunked.
bool hasLinkDefinition(String src) => RegExp(r'^ {0,3}\[(?:\\.|[^\]\n])+\]:[ \t]*\S', multiLine: true).hasMatch(src);

/// Link allowlist: http / https / mailto only (rejects javascript:, data:, file: …).
String sanitizeHref(String? url) {
  final h = (url ?? '').trim();
  return RegExp(r'^(https?://|mailto:)', caseSensitive: false).hasMatch(h) ? h : '';
}

/// Image allowlist: https / data:image/ / blob: / chat-asset:// only (rejects http, file, …).
String sanitizeImgSrc(String? url) {
  final h = (url ?? '').trim();
  return RegExp(r'^(https://|data:image/|blob:|chat-asset://)', caseSensitive: false).hasMatch(h) ? h : '';
}

/// A path on the computer (absolute, ~/, file://, Windows drive).
bool isLocalImagePath(String? url) => RegExp(r'^(/|~/|file://|[A-Za-z]:[\\/])').hasMatch((url ?? '').trim());

/// Minimum gap between two Markdown renders while a reply streams, like the desktop's
/// streamRenderIntervalMs: longer text and fewer cores mean a larger gap (max 320 ms).
int streamRenderIntervalMs(int bodyLength, int cores) {
  final base = cores <= 0
      ? 110
      : cores <= 4
      ? 128
      : cores <= 8
      ? 110
      : cores <= 12
      ? 90
      : 66;
  final factor = bodyLength < 2000
      ? 1.0
      : bodyLength < 8000
      ? 1.5
      : bodyLength < 20000
      ? 2.0
      : 2.5;
  final ms = (base * factor).round();
  return ms > 320 ? 320 : ms;
}
