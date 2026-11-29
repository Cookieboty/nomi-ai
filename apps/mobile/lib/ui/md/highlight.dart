// Code block syntax highlighting, the phone's counterpart of the desktop's markdownHighlight.ts:
// one shared highlighter, created on first use, with the same language set as the desktop
// (lowlight `common`, 37 grammars). Only fences with a language tag are highlighted; unknown
// languages, no tag and no-highlight stay plain. No language guessing.
import 'package:material_ui/material_ui.dart';
import 'package:re_highlight/re_highlight.dart';

import 'package:re_highlight/languages/arduino.dart';
import 'package:re_highlight/languages/bash.dart';
import 'package:re_highlight/languages/c.dart';
import 'package:re_highlight/languages/cpp.dart';
import 'package:re_highlight/languages/csharp.dart';
import 'package:re_highlight/languages/css.dart';
import 'package:re_highlight/languages/diff.dart';
import 'package:re_highlight/languages/go.dart';
import 'package:re_highlight/languages/graphql.dart';
import 'package:re_highlight/languages/ini.dart';
import 'package:re_highlight/languages/java.dart';
import 'package:re_highlight/languages/javascript.dart';
import 'package:re_highlight/languages/json.dart';
import 'package:re_highlight/languages/kotlin.dart';
import 'package:re_highlight/languages/less.dart';
import 'package:re_highlight/languages/lua.dart';
import 'package:re_highlight/languages/makefile.dart';
import 'package:re_highlight/languages/markdown.dart';
import 'package:re_highlight/languages/objectivec.dart';
import 'package:re_highlight/languages/perl.dart';
import 'package:re_highlight/languages/php.dart';
import 'package:re_highlight/languages/php-template.dart';
import 'package:re_highlight/languages/plaintext.dart';
import 'package:re_highlight/languages/python.dart';
import 'package:re_highlight/languages/python-repl.dart';
import 'package:re_highlight/languages/r.dart';
import 'package:re_highlight/languages/ruby.dart';
import 'package:re_highlight/languages/rust.dart';
import 'package:re_highlight/languages/scss.dart';
import 'package:re_highlight/languages/shell.dart';
import 'package:re_highlight/languages/sql.dart';
import 'package:re_highlight/languages/swift.dart';
import 'package:re_highlight/languages/typescript.dart';
import 'package:re_highlight/languages/vbnet.dart';
import 'package:re_highlight/languages/wasm.dart';
import 'package:re_highlight/languages/xml.dart';
import 'package:re_highlight/languages/yaml.dart';

import '../theme.dart';

Highlight? _hl;

Highlight get _highlighter => _hl ??= Highlight()
  ..registerLanguages({
    'arduino': langArduino,
    'bash': langBash,
    'c': langC,
    'cpp': langCpp,
    'csharp': langCsharp,
    'css': langCss,
    'diff': langDiff,
    'go': langGo,
    'graphql': langGraphql,
    'ini': langIni,
    'java': langJava,
    'javascript': langJavascript,
    'json': langJson,
    'kotlin': langKotlin,
    'less': langLess,
    'lua': langLua,
    'makefile': langMakefile,
    'markdown': langMarkdown,
    'objectivec': langObjectivec,
    'perl': langPerl,
    'php': langPhp,
    'php-template': langPhpTemplate,
    'plaintext': langPlaintext,
    'python': langPython,
    'python-repl': langPythonRepl,
    'r': langR,
    'ruby': langRuby,
    'rust': langRust,
    'scss': langScss,
    'shell': langShell,
    'sql': langSql,
    'swift': langSwift,
    'typescript': langTypescript,
    'vbnet': langVbnet,
    'wasm': langWasm,
    'xml': langXml,
    'yaml': langYaml,
  });

/// One highlighted run: [scope] is the hljs class without the prefix (null = plain text).
typedef HlToken = ({String text, String? scope});

class _Collect implements HighlightRenderer {
  final out = <HlToken>[];
  final _stack = <String?>[];
  @override
  void addText(String text) => out.add((text: text, scope: _stack.isEmpty ? null : _stack.last));
  @override
  void openNode(DataNode node) => _stack.add(node.scope ?? (_stack.isEmpty ? null : _stack.last));
  @override
  void closeNode(DataNode node) {
    if (_stack.isNotEmpty) _stack.removeLast();
  }
}

/// Whether [language] is known (aliases such as ts / py / sh / yml / html included).
bool canHighlight(String language) {
  final l = language.trim().toLowerCase();
  if (l.isEmpty || l == 'no-highlight' || l == 'nohighlight' || l == 'plaintext' || l == 'text') return false;
  return _highlighter.getLanguage(l) != null;
}

final _cache = <String, List<HlToken>>{};
var _cacheChars = 0;
const _cacheBudget = 300000;

/// Tokens for a fenced block, or null when it should stay plain. Cached by language + code.
List<HlToken>? highlightTokens(String language, String code) {
  if (!canHighlight(language)) return null;
  final key = '${language.toLowerCase()}\u0000$code';
  final hit = _cache.remove(key);
  if (hit != null) return _cache[key] = hit;
  final List<HlToken> tokens;
  try {
    final r = _highlighter.highlight(code: code, language: language.toLowerCase());
    final c = _Collect();
    r.render(c);
    tokens = c.out;
  } on Object {
    return null;
  }
  if (code.length <= _cacheBudget ~/ 4) {
    _cache[key] = tokens;
    _cacheChars += key.length;
    while (_cacheChars > _cacheBudget || _cache.length > 400) {
      final k = _cache.keys.first;
      _cache.remove(k);
      _cacheChars -= k.length;
    }
  }
  return tokens;
}

/// Token colours from the theme, same grouping and tokens as the desktop's .hljs-* rules
/// (Markdown.module.css), so they follow light / dark like the desktop:
/// comments muted italic, keywords accent, strings / titles green, numbers / built-ins amber.
TextStyle? hlStyle(NomiColors c, String? scope) {
  if (scope == null) return null;
  final s = scope.split(' ').first;
  final head = s.split('.').first;
  // Straight desktop tokens: success / warning / accent-strong / text-muted / danger.
  final green = c.success;
  final amber = c.warning;
  if (s == 'title.class_' || s == 'title.class') return TextStyle(color: amber);
  switch (head) {
    case 'comment':
    case 'quote':
    case 'meta':
      return TextStyle(color: c.textSecondary, fontStyle: FontStyle.italic);
    case 'keyword':
    case 'selector-tag':
    case 'literal':
    case 'section':
    case 'link':
    case 'doctag':
      return TextStyle(color: c.accentText, fontWeight: FontWeight.w600);
    case 'string':
    case 'title':
    case 'name':
    case 'type':
    case 'attribute':
    case 'attr':
    case 'symbol':
    case 'bullet':
    case 'addition':
    case 'variable':
    case 'template-tag':
    case 'template-variable':
    case 'selector-class':
    case 'selector-id':
      return TextStyle(color: green);
    case 'number':
    case 'regexp':
    case 'built_in':
    case 'params':
      return TextStyle(color: amber);
    case 'deletion':
      return TextStyle(color: c.danger);
    case 'emphasis':
      return const TextStyle(fontStyle: FontStyle.italic);
    case 'strong':
      return const TextStyle(fontWeight: FontWeight.w700);
  }
  return null;
}
