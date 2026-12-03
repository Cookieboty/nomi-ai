import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/discovery.dart';
import '../core/errors.dart';
import '../core/short_code.dart';
import 'format.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// Welcome, then pairing. The welcome page (logo, headline, hero art, "Get started →") is only
/// shown to someone who has never paired; anyone sent back here (revoked, forgotten) lands on
/// the pairing step directly. Deep links arrive through app.dart, which calls [pairWith].
class PairScreen extends StatefulWidget {
  const PairScreen({super.key});
  @override
  State<PairScreen> createState() => PairScreenState();
}

class PairScreenState extends State<PairScreen> {
  final _paste = TextEditingController();
  final _code = TextEditingController();
  bool _showPaste = false;
  bool _showCode = false;
  bool? _welcome;
  bool _busy = false;
  bool _waiting = false;
  String _error = '';
  List<DiscoveryCandidate> _found = [];
  DiscoveryCandidate? _picked;

  @override
  void dispose() {
    _paste.dispose();
    _code.dispose();
    super.dispose();
  }

  Future<void> pairWith(String raw) async {
    final s = S.of(context);
    final link = tryPairLink(raw);
    if (link == null) {
      setState(() {
        _welcome = false;
        _error = s.badLink;
      });
      return;
    }
    setState(() {
      _welcome = false;
      _busy = true;
      _error = '';
    });
    try {
      await AppScope.of(context).client.pair(link);
    } on RpcError catch (e) {
      if (mounted) setState(() => _error = s.error(e.code));
    } on Object {
      if (mounted) setState(() => _error = s.error('UNREACHABLE'));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _scan() async {
    final scope = AppScope.of(context);
    final raw = await Navigator.of(context)
        .push<String>(MaterialPageRoute(fullscreenDialog: true, builder: scope.scanner));
    if (raw != null && mounted) await pairWith(raw);
  }

  Future<void> _fromClipboard() async {
    final d = await Clipboard.getData(Clipboard.kTextPlain);
    final v = d?.text?.trim() ?? '';
    if (v.isNotEmpty) setState(() => _paste.text = v);
  }

  void _togglePaste() => setState(() {
        _showPaste = !_showPaste;
        _showCode = false;
        _error = '';
        _waiting = false;
        _found = [];
        _picked = null;
      });

  void _toggleCode() => setState(() {
        _showCode = !_showCode;
        _showPaste = false;
        _error = '';
        _waiting = false;
        _found = [];
        _picked = null;
      });

  String _codeError(S s, RpcError e) => switch (e.code) {
        'NOT_FOUND' => s.codeNotFound,
        'FORBIDDEN' => s.codeRejected,
        'UNAUTHORIZED' => s.codeExpired,
        'UNAVAILABLE' => s.codeUnavailable,
        'BAD_INPUT' => s.badCode,
        _ => s.error(e.code),
      };

  Future<void> _submitCode() async {
    final s = S.of(context);
    final code = normalizeShortCode(_code.text);
    if (code == null) {
      setState(() => _error = s.badCode);
      return;
    }
    setState(() {
      _busy = true;
      _error = '';
    });
    final client = AppScope.of(context).client;
    try {
      var found = _found;
      if (_picked == null) {
        found = await client.discover();
        final seen = <String>{};
        found = [
          for (final c in found)
            if (c.pin.isNotEmpty && c.host.isNotEmpty && c.port > 0 && seen.add('${c.pin}:${c.host}:${c.port}')) c
        ];
      }
      if (found.isEmpty) {
        if (mounted) setState(() { _found = const []; _picked = null; _error = s.codeNotFound; });
        return;
      }
      if (found.length > 1 && _picked == null) {
        if (mounted) {
          setState(() {
            _found = found;
            _error = s.codePick;
          });
        }
        return;
      }
      final host = _picked ?? found.first;
      if (mounted) setState(() => _waiting = true);
      await client.pairWithShortCode(_code.text, host: host);
    } on RpcError catch (e) {
      if (mounted) {
        setState(() {
          _found = const [];
          _picked = null;
          _error = e.code == 'CANCELLED' ? '' : _codeError(s, e);
        });
      }
    } on Object {
      if (mounted) {
        setState(() {
          _found = const [];
          _picked = null;
          _error = s.error('UNREACHABLE');
        });
      }
    } finally {
      if (mounted) {
        setState(() {
          _busy = false;
          _waiting = false;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final reason = AppScope.of(context).client.unpairedReason;
    final welcome = _welcome ??= reason.isEmpty;
    return WarmScaffold(
      body: AnimatedSwitcher(
        duration: Motion.normal,
        switchInCurve: Motion.curve,
        child: welcome ? _welcomePage(context) : _pairPage(context, reason),
      ),
    );
  }

  Widget _welcomePage(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final h = MediaQuery.sizeOf(context).height;
    return SafeArea(
      key: const ValueKey('welcome'),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(Space.x6, Space.x4, Space.x6, Space.x4),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            const NomiLogo(height: 38),
            SizedBox(height: h < 700 ? Space.x5 : Space.x8),
            Text(s.welcomeTitle, key: const Key('welcome-title'), style: t.display.copyWith(fontSize: 30, height: 1.3)),
            const SizedBox(height: Space.x3),
            Text(s.welcomeSub, style: t.callout.copyWith(color: c.textSecondary, letterSpacing: 0.2)),
            Expanded(
              child: Center(
                child: Padding(
                  padding: const EdgeInsets.symmetric(vertical: Space.x4),
                  child: AspectRatio(
                    aspectRatio: 284 / 384,
                    child: Container(
                      decoration: BoxDecoration(
                        borderRadius: BorderRadius.circular(Radii.xl + 6),
                        boxShadow: [
                          BoxShadow(color: c.shadow, blurRadius: 40, spreadRadius: -15, offset: const Offset(0, 16)),
                        ],
                      ),
                      child: const ArtImage(Art.hero, radius: Radii.xl + 6),
                    ),
                  ),
                ),
              ),
            ),
            PrimaryButton(
              key: const Key('welcome-start'),
              label: s.getStarted,
              arrow: true,
              onPressed: () => setState(() => _welcome = false),
            ),
            const SizedBox(height: Space.x3),
          ],
        ),
      ),
    );
  }

  Widget _pairPage(BuildContext context, String reason) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final top = <Widget>[
      Padding(
        padding: const EdgeInsets.only(top: Space.x2),
        child: Row(
          children: [
            if (reason.isEmpty)
              Padding(
                padding: const EdgeInsets.only(right: Space.x3),
                child: RoundIconButton(
                  key: const Key('pair-back'),
                  icon: Icons.arrow_back_rounded,
                  tooltip: s.back,
                  onPressed: _busy ? null : () => setState(() => _welcome = true),
                ),
              ),
            const NomiLogo(height: 34),
          ],
        ),
      ),
      SizedBox(height: MediaQuery.sizeOf(context).height < 700 ? Space.x6 : Space.x10),
      Text(s.pairTitle, style: t.display),
      const SizedBox(height: Space.x2),
      Text(s.pairTagline, style: t.body.copyWith(color: c.textSecondary)),
      const SizedBox(height: Space.x6),
      PairSteps(steps: [s.pairStep1, s.pairStep2, s.pairStep3]),
      const SizedBox(height: Space.x6),
    ];
    final bottom = <Widget>[
      if (reason == 'revoked' && _error.isEmpty) ...[Notice(text: s.revokedNotice), const SizedBox(height: Space.x4)],
      if (_error.isNotEmpty) ...[
        Notice(key: const Key('pair-error'), text: _error, danger: true),
        const SizedBox(height: Space.x4),
      ],
      AnimatedSize(
        duration: Motion.normal,
        curve: Motion.curve,
        alignment: Alignment.topCenter,
        child: _showPaste ? _pasteField(s, c, t) : const SizedBox(width: double.infinity),
      ),
      if (_showCode) ...[
        ShortCodeField(controller: _code, enabled: !_busy, onSubmitted: _busy ? null : (_) => _submitCode()),
        if (_found.length > 1) ...[
          const SizedBox(height: Space.x3),
          for (final c in _found)
            ListTile(
              key: Key('pair-host-${c.host}-${c.port}'),
              title: Text(c.label),
              subtitle: Text('${c.host}:${c.port}'),
              selected: _picked == c,
              onTap: _busy ? null : () => setState(() => _picked = c),
            ),
        ],
        if (_waiting) ...[
          const SizedBox(height: Space.x3),
          Notice(key: const Key('pair-code-wait'), text: _picked != null ? s.codeWaitingFor(_picked!.label) : s.codeWaiting),
          TextButton(
            key: const Key('pair-code-cancel'),
            onPressed: () => unawaited(AppScope.of(context).client.cancelShortCodePairing()),
            child: Text(s.cancel),
          ),
        ],
        const SizedBox(height: Space.x3),
        PrimaryButton(key: const Key('pair-code-submit'), label: s.codeSubmit, busy: _busy, onPressed: _submitCode),
      ] else if (_showPaste)
        PrimaryButton(key: const Key('pair-submit'), label: s.pair, busy: _busy, onPressed: () => pairWith(_paste.text))
      else
        PrimaryButton(
          key: const Key('pair-scan'),
          label: s.scan,
          icon: Icons.qr_code_scanner_rounded,
          busy: _busy,
          onPressed: _scan,
        ),
      const SizedBox(height: Space.x2),
      if (!_showCode)
        TextButton(
          key: Key(_showPaste ? 'pair-use-scan' : 'pair-paste'),
          onPressed: _busy ? null : _togglePaste,
          child: Text(_showPaste ? s.scanInstead : s.paste),
        ),
      TextButton(
        key: Key(_showCode ? 'pair-use-scan' : 'pair-code'),
        onPressed: _busy ? null : (_showCode ? () => setState(() { _showCode = false; _error = ''; _waiting = false; }) : _toggleCode),
        child: Text(_showCode ? s.scanInstead : s.enterCode),
      ),
      const SizedBox(height: Space.x2),
      Text(s.pairFootnote, textAlign: TextAlign.center, style: t.caption),
      const SizedBox(height: Space.x4),
    ];
    return SafeArea(
      key: const ValueKey('pair'),
      child: LayoutBuilder(
        builder: (context, box) => SingleChildScrollView(
          padding: const EdgeInsets.symmetric(horizontal: Space.x6),
          child: ConstrainedBox(
            // No intrinsics: the two halves are pushed apart by spaceBetween inside a box at
            // least as tall as the screen.
            constraints: BoxConstraints(minHeight: box.maxHeight),
            child: Column(
              mainAxisAlignment: MainAxisAlignment.spaceBetween,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: top),
                Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: bottom),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _pasteField(S s, NomiColors c, NomiType t) => Padding(
    padding: const EdgeInsets.only(bottom: Space.x3),
    child: Container(
      padding: const EdgeInsets.fromLTRB(Space.x4, Space.x1, Space.x1, Space.x1),
      decoration: BoxDecoration(
        color: c.surface,
        borderRadius: BorderRadius.circular(Radii.pill),
        boxShadow: c.cardShadow,
      ),
      child: Row(
        children: [
          Expanded(
            child: TextField(
              key: const Key('pair-field'),
              controller: _paste,
              autofocus: true,
              autocorrect: false,
              enableSuggestions: false,
              keyboardType: TextInputType.url,
              style: t.callout,
              decoration: InputDecoration(
                hintText: s.pasteHint,
                contentPadding: const EdgeInsets.symmetric(vertical: Space.x3),
              ),
              onSubmitted: _busy ? null : pairWith,
            ),
          ),
          IconButton(
            tooltip: s.pasteFromClipboard,
            onPressed: _fromClipboard,
            icon: Icon(Icons.content_paste_rounded, size: IconSizes.md, color: c.textSecondary),
          ),
        ],
      ),
    ),
  );
}

/// Numbered steps on a white card with orange step numbers (pairing page and the guide).
class PairSteps extends StatelessWidget {
  const PairSteps({super.key, required this.steps});
  final List<String> steps;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return AppCard(
      padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x2),
      child: Column(
        children: [
          for (var i = 0; i < steps.length; i++)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: Space.x3),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Container(
                    width: Space.x6,
                    height: Space.x6,
                    alignment: Alignment.center,
                    decoration: BoxDecoration(color: c.accentSoft, shape: BoxShape.circle),
                    child: Text(
                      '${i + 1}',
                      style: t.footnote.copyWith(color: c.accentText, fontWeight: FontWeight.w700, height: 1),
                    ),
                  ),
                  const SizedBox(width: Space.x3),
                  Expanded(
                    child: Padding(
                      padding: const EdgeInsets.only(top: 1),
                      child: Text(steps[i], style: t.callout),
                    ),
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }
}


/// Pair an additional computer without leaving the current pairings.
class AddComputerScreen extends StatefulWidget {
  const AddComputerScreen({super.key});
  @override
  State<AddComputerScreen> createState() => _AddComputerScreenState();
}

class _AddComputerScreenState extends State<AddComputerScreen> {
  final _paste = TextEditingController();
  final _code = TextEditingController();
  bool _showPaste = false;
  bool _showCode = false;
  bool _busy = false;
  bool _waiting = false;
  String _error = '';
  List<DiscoveryCandidate> _found = [];
  DiscoveryCandidate? _picked;

  @override
  void dispose() {
    _paste.dispose();
    _code.dispose();
    super.dispose();
  }

  Future<void> _pairWith(String raw) async {
    final s = S.of(context);
    final link = tryPairLink(raw);
    if (link == null) {
      setState(() => _error = s.badLink);
      return;
    }
    setState(() {
      _busy = true;
      _error = '';
    });
    try {
      await AppScope.of(context).client.pair(link);
      if (mounted) Navigator.of(context).pop();
    } on RpcError catch (e) {
      if (mounted) setState(() => _error = s.error(e.code));
    } on Object {
      if (mounted) setState(() => _error = s.error('UNREACHABLE'));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _scan() async {
    final scope = AppScope.of(context);
    final raw = await Navigator.of(context)
        .push<String>(MaterialPageRoute(fullscreenDialog: true, builder: scope.scanner));
    if (raw != null && mounted) await _pairWith(raw);
  }

  String _codeError(S s, RpcError e) => switch (e.code) {
        'NOT_FOUND' => s.codeNotFound,
        'FORBIDDEN' => s.codeRejected,
        'UNAUTHORIZED' => s.codeExpired,
        'UNAVAILABLE' => s.codeUnavailable,
        'BAD_INPUT' => s.badCode,
        _ => s.error(e.code),
      };

  Future<void> _submitCode() async {
    final s = S.of(context);
    final code = normalizeShortCode(_code.text);
    if (code == null) {
      setState(() => _error = s.badCode);
      return;
    }
    setState(() {
      _busy = true;
      _error = '';
    });
    final client = AppScope.of(context).client;
    try {
      var found = _found;
      if (_picked == null) {
        found = await client.discover();
        final seen = <String>{};
        found = [
          for (final c in found)
            if (c.pin.isNotEmpty && c.host.isNotEmpty && c.port > 0 && seen.add('${c.pin}:${c.host}:${c.port}')) c
        ];
      }
      if (found.isEmpty) {
        if (mounted) setState(() { _found = const []; _picked = null; _error = s.codeNotFound; });
        return;
      }
      if (found.length > 1 && _picked == null) {
        if (mounted) setState(() { _found = found; _error = s.codePick; });
        return;
      }
      final host = _picked ?? found.first;
      if (mounted) setState(() => _waiting = true);
      await client.pairWithShortCode(_code.text, host: host);
      if (mounted) Navigator.of(context).pop();
    } on RpcError catch (e) {
      if (mounted) {
        setState(() {
          _found = const [];
          _picked = null;
          _error = e.code == 'CANCELLED' ? '' : _codeError(s, e);
        });
      }
    } on Object {
      if (mounted) {
        setState(() {
          _found = const [];
          _picked = null;
          _error = s.error('UNREACHABLE');
        });
      }
    } finally {
      if (mounted) setState(() { _busy = false; _waiting = false; });
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = context.type;
    return WarmScaffold(
      body: SafeArea(
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: Space.page),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              PageHeader(title: s.addComputer, back: true),
              Expanded(
                child: SingleChildScrollView(
                  padding: const EdgeInsets.only(bottom: Space.x6),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      const SizedBox(height: Space.x3),
                      Text(s.addDeviceBody, style: t.body),
                      const SizedBox(height: Space.x5),
                      if (_error.isNotEmpty) ...[
                        Notice(key: const Key('pair-error'), text: _error, danger: true),
                        const SizedBox(height: Space.x4),
                      ],
                      if (_showPaste)
                        Padding(
                          padding: const EdgeInsets.only(bottom: Space.x3),
                          child: TextField(
                            key: const Key('pair-field'),
                            controller: _paste,
                            autofocus: true,
                            autocorrect: false,
                            enableSuggestions: false,
                            keyboardType: TextInputType.url,
                            style: t.callout,
                            decoration: InputDecoration(hintText: s.pasteHint),
                            onSubmitted: _busy ? null : _pairWith,
                          ),
                        ),
                      if (_showCode) ...[
                        ShortCodeField(controller: _code, enabled: !_busy, onSubmitted: _busy ? null : (_) => _submitCode()),
                        if (_found.length > 1) ...[
                          const SizedBox(height: Space.x3),
                          for (final c in _found)
                            ListTile(
                              key: Key('pair-host-${c.host}-${c.port}'),
                              title: Text(c.label),
                              subtitle: Text('${c.host}:${c.port}'),
                              selected: _picked == c,
                              onTap: _busy ? null : () => setState(() => _picked = c),
                            ),
                        ],
                        if (_waiting) ...[
                          const SizedBox(height: Space.x3),
                          Notice(key: const Key('pair-code-wait'), text: _picked != null ? s.codeWaitingFor(_picked!.label) : s.codeWaiting),
                          TextButton(
                            key: const Key('pair-code-cancel'),
                            onPressed: () => unawaited(AppScope.of(context).client.cancelShortCodePairing()),
                            child: Text(s.cancel),
                          ),
                        ],
                        const SizedBox(height: Space.x3),
                        PrimaryButton(key: const Key('pair-code-submit'), label: s.codeSubmit, busy: _busy, onPressed: _submitCode),
                      ] else if (_showPaste)
                        PrimaryButton(key: const Key('pair-submit'), label: s.pair, busy: _busy, onPressed: () => _pairWith(_paste.text))
                      else
                        PrimaryButton(
                          key: const Key('pair-scan'),
                          label: s.scan,
                          icon: Icons.qr_code_scanner_rounded,
                          busy: _busy,
                          onPressed: _scan,
                        ),
                      if (!_showCode)
                        TextButton(
                          key: Key(_showPaste ? 'pair-use-scan' : 'pair-paste'),
                          onPressed: _busy ? null : () => setState(() { _showPaste = !_showPaste; _showCode = false; }),
                          child: Text(_showPaste ? s.scanInstead : s.paste),
                        ),
                      TextButton(
                        key: Key(_showCode ? 'pair-use-scan' : 'pair-code'),
                        onPressed: _busy ? null : () => setState(() { _showCode = !_showCode; _showPaste = false; _waiting = false; _error = ''; }),
                        child: Text(_showCode ? s.scanInstead : s.enterCode),
                      ),
                    ],
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}


class ShortCodeField extends StatelessWidget {
  const ShortCodeField({super.key, required this.controller, required this.enabled, this.onSubmitted});
  final TextEditingController controller;
  final bool enabled;
  final ValueChanged<String>? onSubmitted;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x1),
      decoration: BoxDecoration(
        color: c.surface,
        borderRadius: BorderRadius.circular(Radii.pill),
        boxShadow: c.cardShadow,
      ),
      child: TextField(
        key: const Key('pair-code-field'),
        controller: controller,
        enabled: enabled,
        autofocus: true,
        autocorrect: false,
        enableSuggestions: false,
        textAlign: TextAlign.center,
        textCapitalization: TextCapitalization.characters,
        style: t.mono.copyWith(fontSize: 22, letterSpacing: 4, color: t.title.color, fontWeight: FontWeight.w600),
        decoration: InputDecoration(hintText: s.codeHint, contentPadding: const EdgeInsets.symmetric(vertical: Space.x3)),
        onSubmitted: onSubmitted,
      ),
    );
  }
}
