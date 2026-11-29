import 'package:material_ui/material_ui.dart';

import '../core/errors.dart';
import 'format.dart';
import 'scope.dart';
import 'strings.dart';

/// Pairing: scan, paste, or arrive via a nomi-phone://pair deep link (handled in app.dart,
/// which calls [pairWith]). Principle 7: one screen, one primary action.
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
    final raw = await Navigator.of(context).push<String>(MaterialPageRoute(builder: scope.scanner));
    if (raw != null && mounted) await pairWith(raw);
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = Theme.of(context);
    final reason = AppScope.of(context).client.unpairedReason;
    return Scaffold(
      body: SafeArea(
        child: Center(
          child: SingleChildScrollView(
            padding: const EdgeInsets.symmetric(horizontal: 28, vertical: 24),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 420),
              child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
                Text(s.pairTitle, style: t.textTheme.headlineSmall?.copyWith(fontWeight: FontWeight.w600)),
                const SizedBox(height: 12),
                Text(s.pairBody, style: t.textTheme.bodyMedium?.copyWith(color: t.colorScheme.onSurfaceVariant)),
                if (reason == 'revoked') ...[
                  const SizedBox(height: 12),
                  Text(s.revokedNotice, style: t.textTheme.bodyMedium),
                ],
                const SizedBox(height: 32),
                FilledButton.icon(
                  key: const Key('pair-scan'),
                  onPressed: _busy ? null : _scan,
                  icon: const Icon(Icons.qr_code_scanner),
                  label: Text(s.scan),
                ),
                const SizedBox(height: 8),
                if (!_showPaste)
                  TextButton(
                    key: const Key('pair-paste'),
                    onPressed: _busy ? null : () => setState(() => _showPaste = true),
                    child: Text(s.paste),
                  )
                else ...[
                  const SizedBox(height: 8),
                  TextField(
                    key: const Key('pair-field'),
                    controller: _paste,
                    autofocus: true,
                    autocorrect: false,
                    enableSuggestions: false,
                    keyboardType: TextInputType.url,
                    decoration: InputDecoration(hintText: s.pasteHint, border: const OutlineInputBorder()),
                    onSubmitted: _busy ? null : pairWith,
                  ),
                  const SizedBox(height: 8),
                  OutlinedButton(
                    key: const Key('pair-submit'),
                    onPressed: _busy ? null : () => pairWith(_paste.text),
                    child: Text(_busy ? s.pairing : s.pair),
                  ),
                ],
                if (_busy && !_showPaste) ...[
                  const SizedBox(height: 16),
                  Center(child: Text(s.pairing, style: t.textTheme.bodySmall)),
                ],
                if (_error.isNotEmpty) ...[
                  const SizedBox(height: 16),
                  Text(_error, key: const Key('pair-error'), style: t.textTheme.bodyMedium?.copyWith(color: t.colorScheme.error)),
                ],
              ]),
            ),
          ),
        ),
      ),
    );
  }
}
