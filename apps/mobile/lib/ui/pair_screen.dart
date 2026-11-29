import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/errors.dart';
import 'format.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// Welcome + pairing: brand, three short steps, one primary action (scan), paste as the quiet
/// alternative. Deep links arrive through app.dart, which calls [pairWith].
class PairScreen extends StatefulWidget {
  const PairScreen({super.key});
  @override
  State<PairScreen> createState() => PairScreenState();
}

class PairScreenState extends State<PairScreen> {
  final _paste = TextEditingController();
  bool _showPaste = false;
  bool _busy = false;
  String _error = '';

  @override
  void dispose() {
    _paste.dispose();
    super.dispose();
  }

  Future<void> pairWith(String raw) async {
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

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final reason = AppScope.of(context).client.unpairedReason;
    final top = <Widget>[
      SizedBox(height: MediaQuery.sizeOf(context).height < 700 ? Space.x8 : Space.x16),
      const Align(alignment: Alignment.centerLeft, child: BrandMark(size: 56)),
      const SizedBox(height: Space.x6),
      Text(s.pairTitle, style: t.display),
      const SizedBox(height: Space.x2),
      Text(s.pairTagline, style: t.body.copyWith(color: c.textSecondary)),
      const SizedBox(height: Space.x8),
      _Steps(steps: [s.pairStep1, s.pairStep2, s.pairStep3]),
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
      if (_showPaste)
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
      TextButton(
        key: Key(_showPaste ? 'pair-use-scan' : 'pair-paste'),
        onPressed: _busy
            ? null
            : () => setState(() {
                _showPaste = !_showPaste;
                _error = '';
              }),
        child: Text(_showPaste ? s.scanInstead : s.paste),
      ),
      const SizedBox(height: Space.x2),
      Text(s.pairFootnote, textAlign: TextAlign.center, style: t.caption),
      const SizedBox(height: Space.x4),
    ];
    return Scaffold(
      body: SafeArea(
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
      ),
    );
  }

  Widget _pasteField(S s, NomiColors c, NomiType t) => Padding(
        padding: const EdgeInsets.only(bottom: Space.x3),
        child: Container(
          padding: const EdgeInsets.fromLTRB(Space.x4, Space.x1, Space.x1, Space.x1),
          decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.pill)),
          child: Row(children: [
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
          ]),
        ),
      );
}

class _Steps extends StatelessWidget {
  const _Steps({required this.steps});
  final List<String> steps;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x2),
      decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.lg)),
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
                    decoration: BoxDecoration(color: c.surface, shape: BoxShape.circle),
                    child: Text(
                      '${i + 1}',
                      style: t.footnote.copyWith(color: c.text, fontWeight: FontWeight.w600, height: 1),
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
