import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'devices_screen.dart';
import 'features_screen.dart';
import 'format.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// The "Me" tab. There is no account system, so the profile card is this phone and the
/// computer it is paired with. Revoking this phone is the one way out at the bottom.
class MeTab extends StatelessWidget {
  const MeTab({super.key});

  Future<void> _revoke(BuildContext context) async {
    final s = S.of(context);
    final c = AppScope.of(context).client;
    final nav = Navigator.of(context);
    final messenger = ScaffoldMessenger.of(context);
    if (!await confirmAction(context, title: s.revoke, body: s.revokeBody, action: s.revokeAction)) return;
    try {
      await c.revokeSelf();
      nav.popUntil((r) => r.isFirst);
    } on Object {
      messenger.showSnackBar(SnackBar(content: Text(s.answerFailed)));
    }
  }

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return SafeArea(
      bottom: false,
      child: SignalBuilder(
        signal: client.changed,
        builder: (context) {
          final conn = client.conn;
          final online = client.phase == Phase.online;
          final host = conn?.hostname.isNotEmpty == true ? conn!.hostname : s.computer;
          return ListView(
            key: const Key('me'),
            padding: const EdgeInsets.only(bottom: Space.x8),
            children: [
              PageHeader(title: s.tabMe, large: true, actions: const [ScanButton()]),
              Padding(
                padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x6),
                child: AppCard(
                  key: const Key('profile-card'),
                  padding: const EdgeInsets.all(Space.x4),
                  child: Row(
                    children: [
                      MeAvatar(
                        size: 60,
                        initial: initialOf(conn?.deviceName.isNotEmpty == true ? conn!.deviceName : client.deviceName),
                      ),
                      const SizedBox(width: Space.x4),
                      Expanded(
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(
                              conn?.deviceName.isNotEmpty == true ? conn!.deviceName : client.deviceName,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: t.headline,
                            ),
                            const SizedBox(height: 3),
                            Text(s.pairedWith(host), maxLines: 1, overflow: TextOverflow.ellipsis, style: t.footnote),
                            if ((conn?.pairedAt ?? 0) > 0) ...[
                              const SizedBox(height: 2),
                              Text(ago(s, conn!.pairedAt), style: t.caption),
                            ],
                          ],
                        ),
                      ),
                      Container(
                        padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: 3),
                        decoration: BoxDecoration(color: c.accentSoft, borderRadius: BorderRadius.circular(Radii.pill)),
                        child: Text(
                          s.thisPhone,
                          style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
              GroupedSection(
                inset: GroupedRow.iconInset,
                children: [
                  GroupedRow(
                    key: const Key('open-devices'),
                    icon: Icons.laptop_mac_rounded,
                    title: s.myComputer,
                    value: host,
                    onTap: () => push(context, const MyDevicesScreen()),
                  ),
                  GroupedRow(
                    key: const Key('open-notifications'),
                    icon: Icons.notifications_none_rounded,
                    title: s.notifications,
                    valueWidget: const SoonBadge(),
                    onTap: () =>
                        push(context, ComingSoonScreen(title: s.notifications, icon: Icons.notifications_none_rounded)),
                  ),
                  GroupedRow(
                    key: const Key('open-general'),
                    icon: Icons.tune_rounded,
                    title: s.general,
                    onTap: () => push(context, const GeneralScreen()),
                  ),
                ],
              ),
              GroupedSection(
                inset: GroupedRow.iconInset,
                children: [
                  GroupedRow(
                    key: const Key('open-about'),
                    icon: Icons.info_outline_rounded,
                    title: s.aboutNomi,
                    onTap: () => push(context, const AboutScreen()),
                  ),
                  GroupedRow(
                    key: const Key('open-help'),
                    icon: Icons.help_outline_rounded,
                    title: s.help,
                    onTap: () => push(context, const GuideScreen()),
                  ),
                ],
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(Space.page, Space.x3, Space.page, 0),
                child: OutlinedButton.icon(
                  key: const Key('revoke'),
                  onPressed: online ? () => _revoke(context) : null,
                  style: OutlinedButton.styleFrom(
                    foregroundColor: c.danger,
                    side: BorderSide(color: online ? c.danger.withValues(alpha: 0.35) : c.border),
                    minimumSize: const Size(double.infinity, Sizes.button),
                  ),
                  icon: const Icon(Icons.phonelink_erase_rounded, size: IconSizes.md),
                  label: Text(s.revokeThisPhone),
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(Space.x8, Space.x2, Space.x8, 0),
                child: Text(
                  online ? s.revokeMeFooter : s.revokeNeedsOnline,
                  textAlign: TextAlign.center,
                  style: t.caption.copyWith(color: c.textSecondary),
                ),
              ),
            ],
          );
        },
      ),
    );
  }
}
