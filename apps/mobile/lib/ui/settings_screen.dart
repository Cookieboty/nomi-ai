import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'format.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// Grouped settings (principle 9): computer, paired devices, language, and the two ways out.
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
      builder: (context) {
        final c = context.colors;
        return AlertDialog(
          title: Text(title),
          content: Text(body),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context, false),
              style: TextButton.styleFrom(foregroundColor: c.text),
              child: Text(s.cancel),
            ),
            TextButton(
              key: const Key('confirm-action'),
              onPressed: () => Navigator.pop(context, true),
              style: TextButton.styleFrom(foregroundColor: c.danger),
              child: Text(action),
            ),
          ],
        );
      },
    );
    return ok == true;
  }

  Future<void> _revoke() async {
    final s = S.of(context);
    final c = AppScope.of(context).client;
    final nav = Navigator.of(context);
    final messenger = ScaffoldMessenger.of(context);
    if (!await _confirm(s.revoke, s.revokeBody, s.revokeAction)) return;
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
    if (!await _confirm(s.forget, s.forgetBody, s.forgetAction)) return;
    await c.forget();
    nav.popUntil((r) => r.isFirst);
  }

  @override
  Widget build(BuildContext context) {
    final scope = AppScope.of(context);
    final client = scope.client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    const iconInset = Space.x4 + IconSizes.md + Space.x3;
    return Scaffold(
      backgroundColor: c.bgGrouped,
      appBar: AppBar(backgroundColor: c.bgGrouped, title: Text(s.settings)),
      body: SignalBuilder(
        signal: client.changed,
        builder: (context) {
          final conn = client.conn;
          final online = client.phase == Phase.online;
          return ListView(padding: const EdgeInsets.only(top: Space.x2, bottom: Space.x10), children: [
            GroupedSection(header: s.computer, footer: s.fingerprintFooter, inset: iconInset, children: [
              GroupedRow(
                icon: Icons.laptop_mac_rounded,
                title: s.name,
                value: conn?.hostname.isNotEmpty == true ? conn!.hostname : (conn?.host ?? ''),
              ),
              GroupedRow(icon: Icons.wifi_tethering_rounded, title: s.route, valueWidget: const StatusLine()),
              Padding(
                padding: const EdgeInsets.fromLTRB(Space.x4, Space.x3, Space.x4, Space.x3),
                child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Icon(Icons.verified_user_outlined, size: IconSizes.md, color: c.textSecondary),
                  const SizedBox(width: Space.x3),
                  Expanded(
                    child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                      Text(s.fingerprint, style: t.body.copyWith(height: 1.3)),
                      const SizedBox(height: Space.x1),
                      Text(shortPin(conn?.tlsPin ?? ''), style: t.mono.copyWith(color: c.textSecondary, fontSize: 13, letterSpacing: 0.3)),
                    ]),
                  ),
                ]),
              ),
            ]),
            GroupedSection(
              header: s.devices,
              footer: s.devicesFooter,
              inset: iconInset,
              children: client.devices.isEmpty
                  ? [GroupedRow(title: online ? '—' : s.noDevices, enabled: false)]
                  : [
                      for (final d in client.devices)
                        GroupedRow(
                          key: Key('device-${d.id}'),
                          icon: Icons.smartphone_rounded,
                          title: d.name.isEmpty ? d.id : d.name,
                          valueWidget: d.id == conn?.deviceId
                              ? Container(
                                  key: const Key('this-phone'),
                                  padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: 2),
                                  decoration: BoxDecoration(color: c.accentSoft, borderRadius: BorderRadius.circular(Radii.pill)),
                                  child: Text(s.thisPhone, style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600)),
                                )
                              : (d.lastSeenAt > 0 ? Text(ago(s, d.lastSeenAt), style: t.subhead) : null),
                        ),
                    ],
            ),
            SignalBuilder(
              signal: scope.prefs.changed,
              builder: (context) => GroupedSection(header: s.language, children: [
                for (final (value, label) in [('', s.followSystem), ('zh', '中文'), ('en', 'English')])
                  GroupedRow(
                    key: Key('language-${value.isEmpty ? 'system' : value}'),
                    title: label,
                    onTap: () => scope.prefs.setLanguage(value),
                    trailing: scope.prefs.language == value
                        ? Icon(Icons.check_rounded, size: IconSizes.md, color: c.accent)
                        : const SizedBox(width: IconSizes.md),
                  ),
              ]),
            ),
            GroupedSection(footer: online ? s.revokeFooter : s.revokeNeedsOnline, inset: iconInset, children: [
              GroupedRow(
                key: const Key('revoke'),
                icon: Icons.phonelink_erase_rounded,
                title: s.revoke,
                destructive: true,
                enabled: online,
                onTap: _revoke,
              ),
              GroupedRow(
                key: const Key('forget'),
                icon: Icons.logout_rounded,
                title: s.forget,
                destructive: true,
                onTap: _forget,
              ),
            ]),
            Center(child: Text(s.about, style: t.caption)),
          ]);
        },
      ),
    );
  }
}
