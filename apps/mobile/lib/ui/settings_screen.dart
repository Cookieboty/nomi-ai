import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'chrome.dart';
import 'devices_screen.dart';
import 'features_screen.dart';
import 'prefs.dart';
import 'push_settings_screen.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// The Settings tab: appearance, pairing, optional reminders, this phone.
class SettingsTab extends StatelessWidget {
  const SettingsTab({super.key});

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
    final scope = AppScope.of(context);
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return SafeArea(
      bottom: false,
      child: SignalBuilder(
        signal: client.changed,
        builder: (context) {
          final online = client.phase == Phase.online;
          final host = hostLabel(client, s);
          return ListView(
            key: const Key('settings'),
            padding: const EdgeInsets.only(bottom: Space.x8),
            children: [
              ShellHeader(
                title: s.settings,
                subtitle: Text(s.settingsSubtitle, style: t.footnote),
                onDeviceTap: () => showDeviceSheet(context),
              ),
              if (mascotOn(context))
                const Padding(
                  padding: EdgeInsets.only(bottom: Space.x3),
                  child: Center(child: ArtImage(Art.homeMascot, width: 88, height: 88, circle: true)),
                ),
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: Space.page),
                child: SignalBuilder(
                  signal: scope.prefs.changed,
                  builder: (context) => Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(s.appearanceTheme, style: t.caption.copyWith(fontWeight: FontWeight.w800, letterSpacing: 0.4)),
                      const SizedBox(height: Space.x2),
                      _ThemeGrid(prefs: scope.prefs),
                      const SizedBox(height: Space.x5),
                      Text(s.preferences, style: t.caption.copyWith(fontWeight: FontWeight.w800, letterSpacing: 0.4)),
                      const SizedBox(height: Space.x2),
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
                    title: s.connectedComputers,
                    value: host,
                    subtitle: online ? '${routeText(s, client, short: true)} · ${s.managePairing}' : s.managePairing,
                    onTap: () => push(context, const MyDevicesScreen()),
                  ),
                ],
              ),
              GroupedSection(
                inset: GroupedRow.iconInset,
                footer: s.taskRemindersFooter,
                children: [
                  SignalBuilder(
                    signal: scope.prefs.changed,
                    builder: (context) => GroupedRow(
                      key: const Key('reminders-row'),
                      icon: Icons.notifications_none_rounded,
                      title: s.taskReminders,
                      subtitle: s.taskRemindersSub,
                      onTap: () => scope.prefs.setTaskReminders(!scope.prefs.taskReminders),
                      trailing: Switch.adaptive(
                        key: const Key('reminders-switch'),
                        value: scope.prefs.taskReminders,
                        activeTrackColor: c.accent,
                        onChanged: scope.prefs.setTaskReminders,
                      ),
                    ),
                  ),
                  GroupedRow(
                    key: const Key('open-push-settings'),
                    icon: Icons.cloud_outlined,
                    title: s.pushSettingsTitle,
                    subtitle: s.pushSettingsSub,
                    onTap: () => push(context, const PushSettingsScreen()),
                  ),
                ],
              ),
              GroupedSection(
                inset: GroupedRow.iconInset,
                children: [
                  SignalBuilder(
                    signal: scope.prefs.changed,
                    builder: (context) => GroupedRow(
                      key: const Key('mascot-row'),
                      icon: Icons.face_retouching_natural_outlined,
                      title: s.showMascot,
                      trailing: Switch.adaptive(
                        key: const Key('mascot-switch'),
                        value: scope.prefs.showMascot,
                        activeTrackColor: c.accent,
                        onChanged: scope.prefs.setShowMascot,
                      ),
                      onTap: () => scope.prefs.setShowMascot(!scope.prefs.showMascot),
                    ),
                  ),
                  GroupedRow(
                    key: const Key('open-general'),
                    icon: Icons.translate_rounded,
                    title: s.language,
                    value: scope.prefs.language.isEmpty
                        ? s.followSystem
                        : (scope.prefs.language == 'zh' ? '中文' : 'English'),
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

class _ThemeGrid extends StatelessWidget {
  const _ThemeGrid({required this.prefs});
  final Prefs prefs;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    return Column(
      children: [
        Row(
          children: [
            Expanded(
              child: _ThemeTile(
                key: const Key('theme-light'),
                mode: 'light',
                title: s.themeLight,
                subtitle: s.themeLightSub,
                badge: prefs.themeMode == 'light' ? s.themeCurrent : null,
                selected: prefs.themeMode == 'light',
                icon: Icons.light_mode_outlined,
                onTap: () => prefs.setThemeMode('light'),
              ),
            ),
            const SizedBox(width: Space.x3),
            Expanded(
              child: _ThemeTile(
                key: const Key('theme-dark'),
                mode: 'dark',
                title: s.themeDark,
                subtitle: s.themeDarkSub,
                badge: prefs.themeMode == 'dark' ? s.themeCurrent : null,
                selected: prefs.themeMode == 'dark',
                icon: Icons.dark_mode_outlined,
                onTap: () => prefs.setThemeMode('dark'),
              ),
            ),
          ],
        ),
        const SizedBox(height: Space.x3),
        _ThemeTile(
          key: const Key('theme-system'),
          mode: '',
          title: s.themeSystem,
          subtitle: s.themeSystemSub,
          badge: prefs.themeMode.isEmpty ? s.themeCurrent : null,
          selected: prefs.themeMode.isEmpty,
          icon: Icons.smartphone_rounded,
          wide: true,
          onTap: () => prefs.setThemeMode(''),
        ),
      ],
    );
  }
}

class _ThemeTile extends StatelessWidget {
  const _ThemeTile({
    super.key,
    required this.mode,
    required this.title,
    required this.subtitle,
    required this.badge,
    required this.selected,
    required this.icon,
    required this.onTap,
    this.wide = false,
  });
  final String mode;
  final String title;
  final String subtitle;
  final String? badge;
  final bool selected;
  final IconData icon;
  final VoidCallback onTap;
  final bool wide;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Pressable(
      onTap: onTap,
      borderRadius: BorderRadius.circular(Radii.md),
      child: AnimatedContainer(
        duration: Motion.of(context, Motion.fast),
        curve: Motion.fluid,
        padding: const EdgeInsets.all(Space.x3 + 2),
        decoration: BoxDecoration(
          color: c.surface,
          borderRadius: BorderRadius.circular(Radii.md),
          border: Border.all(color: selected ? c.accent : c.border, width: selected ? 2 : 1),
          boxShadow: c.cardShadow,
        ),
        child: wide
            ? Row(
                children: [
                  _orb(c, icon),
                  const SizedBox(width: Space.x3),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(title, style: t.rowTitle.copyWith(fontWeight: FontWeight.w700)),
                        const SizedBox(height: 2),
                        Text(subtitle, style: t.footnote),
                      ],
                    ),
                  ),
                  _badge(c, t, badge, selected),
                ],
              )
            : Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      _orb(c, icon),
                      const Spacer(),
                      _badge(c, t, badge, selected),
                    ],
                  ),
                  const SizedBox(height: Space.x3),
                  Text(title, style: t.rowTitle.copyWith(fontWeight: FontWeight.w800)),
                  const SizedBox(height: 2),
                  Text(subtitle, style: t.footnote, maxLines: 2),
                ],
              ),
      ),
    );
  }

  Widget _orb(NomiColors c, IconData icon) => Container(
    width: 28,
    height: 28,
    decoration: BoxDecoration(color: c.surfaceMuted, shape: BoxShape.circle),
    child: Icon(icon, size: 16, color: c.text),
  );

  Widget _badge(NomiColors c, NomiType t, String? text, bool on) {
    if (text == null || text.isEmpty) return const SizedBox.shrink();
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
      decoration: BoxDecoration(color: on ? c.accentSoft : c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.pill)),
      child: Text(text, style: t.caption.copyWith(color: on ? c.accentText : c.textTertiary, fontWeight: FontWeight.w700)),
    );
  }
}
