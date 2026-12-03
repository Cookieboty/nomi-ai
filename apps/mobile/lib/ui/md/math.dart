// Lightweight LaTeX math block/inline parsing and Unicode formatting for Markdown.
import 'package:markdown/markdown.dart' as md;

final _fenceOpenLine = RegExp(r'^\s*(?:`{3,}|~{3,})');

/// Strips desktop internal `<nomi-report>` / `</nomi-report>` tags outside fenced code blocks.
String stripReportTags(String src) {
  if (!src.contains('nomi-report')) return src;
  final lines = src.split('\n');
  final out = <String>[];
  var inFence = false;
  for (final line in lines) {
    if (_fenceOpenLine.hasMatch(line)) inFence = !inFence;
    if (inFence) {
      out.add(line);
      continue;
    }
    final trimmed = line.trim();
    if (trimmed == '<nomi-report>' ||
        trimmed == '</nomi-report>' ||
        trimmed == '[nomi-report]' ||
        trimmed == '[/nomi-report]') {
      continue;
    }
    out.add(line);
  }
  return out.join('\n');
}

/// Parses `$$ ... $$` display math blocks (single-line or multi-line).
class MathBlockSyntax extends md.BlockSyntax {
  const MathBlockSyntax();

  @override
  RegExp get pattern => RegExp(r'^ {0,3}\$\$');

  @override
  md.Node? parse(md.BlockParser parser) {
    final first = parser.current.content.trimLeft();
    final rest = first.substring(2).trim();
    if (rest.endsWith(r'$$') && rest.length >= 2) {
      final inner = rest.substring(0, rest.length - 2).trim();
      parser.advance();
      return md.Element('math-block', [md.Text(inner)]);
    }
    final buf = <String>[];
    if (rest.isNotEmpty) buf.add(rest);
    parser.advance();
    while (!parser.isDone) {
      final line = parser.current.content;
      final t = line.trimRight();
      if (t.endsWith(r'$$')) {
        final before = t.substring(0, t.length - 2).trim();
        if (before.isNotEmpty) buf.add(before);
        parser.advance();
        break;
      }
      buf.add(line);
      parser.advance();
    }
    return md.Element('math-block', [md.Text(buf.join('\n').trim())]);
  }
}

/// Parses inline `$...$` math while rejecting currency values like `$100 to $200`.
class InlineMathSyntax extends md.InlineSyntax {
  InlineMathSyntax() : super(r'\$(?!\s)([^$\n]+?)(?<!\s)\$(?![\dA-Za-z])', startCharacter: 0x24);

  static final _mathOperator = RegExp(r'[\\^_=+*/<>|∑∏∫√]');
  static final _startsWithCurrency = RegExp(r'^\d[\d,.]*(?:\s|$)');

  @override
  bool tryMatch(md.InlineParser parser, [int? startMatchPos]) {
    final at = startMatchPos ?? parser.pos;
    if (at > 0 && parser.source[at - 1] == r'\') return false;
    if (at + 1 < parser.source.length && parser.source[at + 1] == r'$') return false;
    return super.tryMatch(parser, startMatchPos);
  }

  @override
  bool onMatch(md.InlineParser parser, Match match) {
    final inner = match[1]!;
    // Reject obvious currency / prose spans such as "$100 to $200" or "$100 等".
    if (_startsWithCurrency.hasMatch(inner) && !_mathOperator.hasMatch(inner)) {
      return false;
    }
    if (inner.contains(' ') && !_mathOperator.hasMatch(inner) && !RegExp(r'^[A-Za-z0-9\s,()]+$').hasMatch(inner)) {
      return false;
    }
    parser.addNode(md.Element('math-inline', [md.Text(inner)]));
    return true;
  }
}

const _texSymbols = <String, String>{
  'alpha': 'α',
  'beta': 'β',
  'gamma': 'γ',
  'delta': 'δ',
  'epsilon': 'ε',
  'varepsilon': 'ε',
  'zeta': 'ζ',
  'eta': 'η',
  'theta': 'θ',
  'vartheta': 'ϑ',
  'iota': 'ι',
  'kappa': 'κ',
  'lambda': 'λ',
  'mu': 'μ',
  'nu': 'ν',
  'xi': 'ξ',
  'pi': 'π',
  'rho': 'ρ',
  'sigma': 'σ',
  'tau': 'τ',
  'upsilon': 'υ',
  'phi': 'φ',
  'varphi': 'φ',
  'chi': 'χ',
  'psi': 'ψ',
  'omega': 'ω',
  'Gamma': 'Γ',
  'Delta': 'Δ',
  'Theta': 'Θ',
  'Lambda': 'Λ',
  'Xi': 'Ξ',
  'Pi': 'Π',
  'Sigma': 'Σ',
  'Phi': 'Φ',
  'Psi': 'Ψ',
  'Omega': 'Ω',
  'times': '×',
  'cdot': '·',
  'div': '÷',
  'pm': '±',
  'mp': '∓',
  'le': '≤',
  'leq': '≤',
  'ge': '≥',
  'geq': '≥',
  'ne': '≠',
  'neq': '≠',
  'approx': '≈',
  'equiv': '≡',
  'sim': '∼',
  'propto': '∝',
  'infty': '∞',
  'partial': '∂',
  'nabla': '∇',
  'forall': '∀',
  'exists': '∃',
  'in': '∈',
  'notin': '∉',
  'subset': '⊂',
  'subseteq': '⊆',
  'supset': '⊃',
  'supseteq': '⊇',
  'cup': '∪',
  'cap': '∩',
  'emptyset': '∅',
  'varnothing': '∅',
  'to': '→',
  'rightarrow': '→',
  'leftarrow': '←',
  'leftrightarrow': '↔',
  'Rightarrow': '⇒',
  'Leftarrow': '⇐',
  'Leftrightarrow': '⇔',
  'implies': '⇒',
  'iff': '⇔',
  'sum': '∑',
  'prod': '∏',
  'int': '∫',
  'oint': '∮',
  'cdots': '⋯',
  'ldots': '…',
  'dots': '…',
  'degree': '°',
  'circ': '∘',
  'angle': '∠',
  'perp': '⊥',
  'parallel': '∥',
  'neg': '¬',
  'land': '∧',
  'lor': '∨',
};

const _supChars = <String, String>{
  '0': '⁰',
  '1': '¹',
  '2': '²',
  '3': '³',
  '4': '⁴',
  '5': '⁵',
  '6': '⁶',
  '7': '⁷',
  '8': '⁸',
  '9': '⁹',
  '+': '⁺',
  '-': '⁻',
  '=': '⁼',
  '(': '⁽',
  ')': '⁾',
  'n': 'ⁿ',
  'i': 'ⁱ',
};

const _subChars = <String, String>{
  '0': '₀',
  '1': '₁',
  '2': '₂',
  '3': '₃',
  '4': '₄',
  '5': '₅',
  '6': '₆',
  '7': '₇',
  '8': '₈',
  '9': '₉',
  '+': '₊',
  '-': '₋',
  '=': '₌',
  '(': '₍',
  ')': '₎',
};

String? _mapScript(String s, Map<String, String> table) {
  final out = StringBuffer();
  for (var i = 0; i < s.length; i++) {
    final mapped = table[s[i]];
    if (mapped == null) return null;
    out.write(mapped);
  }
  return out.toString();
}

/// Converts common LaTeX tokens into readable Unicode mathematical notation.
String formatLatex(String tex) {
  var out = tex.trim();
  // Strip styling wrappers like \text{...}, \mathrm{...}, \mathbf{...}
  out = out.replaceAllMapped(RegExp(r'\\(?:text|mathrm|mathbf|mathit|operatorname)\{([^{}]*)\}'), (m) => m[1]!);
  out = out.replaceAll(r'\left', '').replaceAll(r'\right', '');
  // \frac{a}{b} -> a/b or (a)/(b)
  for (var i = 0; i < 3; i++) {
    final next = out.replaceAllMapped(RegExp(r'\\frac\{([^{}]+)\}\{([^{}]+)\}'), (m) {
      final a = m[1]!.trim();
      final b = m[2]!.trim();
      final sa = a.length <= 2 && !a.contains(' ') ? a : '($a)';
      final sb = b.length <= 2 && !b.contains(' ') ? b : '($b)';
      return '$sa/$sb';
    });
    if (next == out) break;
    out = next;
  }
  // \sqrt{x} -> √(x) or √x
  out = out.replaceAllMapped(RegExp(r'\\sqrt\{([^{}]+)\}'), (m) {
    final x = m[1]!.trim();
    return x.length == 1 ? '√$x' : '√($x)';
  });
  // Known symbols
  out = out.replaceAllMapped(RegExp(r'\\([A-Za-z]+)'), (m) => _texSymbols[m[1]!] ?? m[0]!);
  // Superscripts and subscripts
  out = out.replaceAllMapped(RegExp(r'\^\{([^{}]+)\}|\^([A-Za-z0-9])'), (m) {
    final body = m[1] ?? m[2]!;
    return _mapScript(body, _supChars) ?? (body.length == 1 ? '^$body' : '^($body)');
  });
  out = out.replaceAllMapped(RegExp(r'_\{([^{}]+)\}|_([A-Za-z0-9])'), (m) {
    final body = m[1] ?? m[2]!;
    return _mapScript(body, _subChars) ?? (body.length == 1 ? '_$body' : '_($body)');
  });
  // Clean remaining redundant braces around single tokens and collapse spacing
  out = out.replaceAll(RegExp(r'\\[,;!]'), ' ');
  return out.replaceAll(RegExp(r'[ \t]+'), ' ').trim();
}
