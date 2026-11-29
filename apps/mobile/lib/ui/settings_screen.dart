import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'format.dart';
import 'scope.dart';
import 'status_line.dart';
import 'strings.dart';

/// Computer, connection, fingerprint, paired devices, language, revoke and forget (principle 9).
class SettingsScreen extends StatefulWidget {
  const SettingsScreen({super.key});
  @override
  State<SettingsScreen> createState() => _SettingsScreenState();
}

class _SettingsScreenState extends State<SettingsScreen> {
  bool _started = false;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (_started) return;
    _started = true;
    final c = AppScope.of(context).client;
    if (c.phase == Phase.online) unawaited(c.refreshDevices().catchError((Object _) {}));
  }

  Future<bool> _confirm(String title, String body, String action) async {
    final s = S.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(title),
        content: Text(body),
        actions: [
          TextButton(onPressed: () => Navigator.pop(context, false), child: Text(s.cancel)),
          TextButton(
            key: const Key('confirm-action'),
            onPressed: () => Navigator.pop(context, true),
            style: TextButton.styleFrom(foregroundColor: Theme.of(context).colorScheme.error),
            child: Text(action),
          ),
        ],
      ),
    );
    return ok == true;
  }

  Future<void> _revoke() async {
    final s = S.of(context);
    final c = AppScope.of(context).client;
    final nav = Navigator.of(context);
    final messenger = ScaffoldMessenger.of(context);
    if (!await _confirm(s.revoke, s.revokeBody, s.revoke)) return;
    try {
      await c.revokeSelf();
      nav.popUntil((r) => r.isFirst);
    } on Object {
      messenger.showSnackBar(SnackBar(content: Text(s.answerFailed)));
    }
  }

  Future<void> _forget() async {
    final s = S.of(context);
    final c = AppScope.of(context).client;
    final nav = Navigator.of(context);
    if (!await _confirm(s.forget, s.forgetBody, s.forget)) return;
    await c.forget();
    nav.popUntil((r) => r.isFirst);
  }

  @override
  Widget build(BuildContext context) {
    final scope = AppScope.of(context);
    final c = scope.client;
    final s = S.of(context);
    final t = Theme.of(context);
    Widget header(String text) => Padding(
          padding: const EdgeInsets.fromLTRB(20, 24, 20, 6),
          child: Text(text, style: t.textTheme.bodySmall?.copyWith(fontWeight: FontWeight.w600)),
        );
    Widget row(String label, Widget value, {Key? key}) => Padding(
          key: key,
          padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 10),
          child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
            SizedBox(width: 96, child: Text(label, style: t.textTheme.bodyMedium?.copyWith(color: t.colorScheme.onSurfaceVariant))),
            Expanded(child: value),
          ]),
        );
    return Scaffold(
      appBar: AppBar(title: Text(s.settings, style: t.textTheme.titleMedium)),
      body: SignalBuilder(
        signal: c.changed,
        builder: (context) {
          final conn = c.conn;
          final online = c.phase == Phase.online;
          return ListView(children: [
            header(s.computer),
            row(s.name, Text(conn?.hostname.isNotEmpty == true ? conn!.hostname : (conn?.host ?? ''))),
            row(s.route, const Align(alignment: Alignment.centerLeft, child: StatusLine())),
            row(s.fingerprint, Text(shortPin(conn?.tlsPin ?? ''), style: t.textTheme.bodyMedium?.copyWith(fontFeatures: const [FontFeature.tabularFigures()]))),
            header(s.devices),
            if (c.devices.isEmpty)
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 10),
                child: Text(online ? '—' : s.noDevices, style: t.textTheme.bodySmall),
              )
            else
              for (final d in c.devices)
                Padding(
                  key: Key('device-${d.id}'),
                  padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 10),
                  child: Row(children: [
                    Expanded(child: Text(d.name.isEmpty ? d.id : d.name, style: t.textTheme.bodyMedium)),
                    if (d.id == conn?.deviceId)
                      Text(s.thisPhone, key: const Key('this-phone'), style: t.textTheme.bodySmall)
                    else if (d.lastSeenAt > 0)
                      Text(ago(s, d.lastSeenAt), style: t.textTheme.bodySmall),
                  ]),
                ),
            header(s.language),
            SignalBuilder(
              signal: scope.prefs.changed,
              builder: (context) => Padding(
                padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 6),
                child: SegmentedButton<String>(
                  key: const Key('language'),
                  showSelectedIcon: false,
                  segments: [
                    ButtonSegment(value: '', label: Text(s.followSystem)),
                    const ButtonSegment(value: 'zh', label: Text('中文')),
                    const ButtonSegment(value: 'en', label: Text('English')),
                  ],
                  selected: {scope.prefs.language},
                  onSelectionChanged: (v) => scope.prefs.setLanguage(v.first),
                ),
              ),
            ),
            const SizedBox(height: 24),
            const Divider(),
            ListTile(
              key: const Key('revoke'),
              enabled: online,
              contentPadding: const EdgeInsets.symmetric(horizontal: 20),
              title: Text(s.revoke, style: TextStyle(color: online ? t.colorScheme.error : null)),
              subtitle: online ? null : Text(s.revokeNeedsOnline, style: t.textTheme.bodySmall),
              onTap: _revoke,
            ),
            ListTile(
              key: const Key('forget'),
              contentPadding: const EdgeInsets.symmetric(horizontal: 20),
              title: Text(s.forget),
              onTap: _forget,
            ),
            const SizedBox(height: 32),
          ]);
        },
      ),
    );
  }
}
