import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/models.dart';
import '../core/store.dart';
import 'chrome.dart';
import 'features_screen.dart';
import 'pair_screen.dart';
import 'format.dart';
import 'scope.dart';
import 'session_screen.dart';
import 'sessions_screen.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// "Online · working" / "Online · idle" / "Offline" for the paired computer.
({String label, Color color}) computerState(S s, NomiColors c, NomiClient client) {
  final busy = client.sessions.any((x) => x.status == SessionStatus.running || x.needsYou);
  return switch (client.phase) {
    Phase.online => (label: busy ? s.onlineWorking : s.onlineIdle, color: c.success),
    Phase.offline => (label: s.offlineShort, color: c.textSecondary),
    _ => (label: s.connectingShort, color: c.textSecondary),
  };
}

/// Last activity we really know about: now when connected, else the newest session update.
String lastActiveText(S s, NomiClient client) {
  if (client.phase == Phase.online) return s.justNow;
  final newest = client.sessions.fold<int>(0, (a, x) => x.updatedAt > a ? x.updatedAt : a);
  return newest > 0 ? ago(s, newest) : '—';
}

Future<void> forgetComputer(BuildContext context) async {
  final s = S.of(context);
  final c = AppScope.of(context).client;
  final nav = Navigator.of(context);
  if (!await confirmAction(context, title: s.forget, body: s.forgetBody, action: s.forgetAction)) return;
  await c.forget();
  nav.popUntil((r) => r.isFirst);
}

/// The paired computer as a card: drawn laptop, name, state, optional last-active, "⋯".
class ComputerCard extends StatelessWidget {
  const ComputerCard({super.key, this.showLastActive = false});
  final bool showLastActive;
  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return SignalBuilder(
      signal: client.changed,
      builder: (context) {
        final st = computerState(s, c, client);
        final name = client.conn?.hostname.isNotEmpty == true ? client.conn!.hostname : s.computer;
        return AppCard(
          key: const Key('computer-card'),
          onTap: () => push(context, const DeviceDetailScreen()),
          padding: const EdgeInsets.fromLTRB(Space.x4, Space.x4, Space.x1, Space.x4),
          child: Row(
            children: [
              Container(
                width: 76,
                height: 60,
                decoration: BoxDecoration(color: c.surfaceSunken, borderRadius: BorderRadius.circular(Radii.md)),
                alignment: Alignment.center,
                child: LaptopArt(width: 56, lit: client.phase == Phase.online),
              ),
              const SizedBox(width: Space.x3),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(name, maxLines: 1, overflow: TextOverflow.ellipsis, style: t.bodyStrong),
                    const SizedBox(height: 3),
                    Row(
                      children: [
                        Dot(color: st.color, size: 7),
                        const SizedBox(width: 6),
                        Flexible(
                          child: Text(
                            st.label,
                            key: const Key('computer-state'),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: t.footnote.copyWith(color: st.color, fontWeight: FontWeight.w600),
                          ),
                        ),
                      ],
                    ),
                    const SizedBox(height: 3),
                    if (showLastActive)
                      Text(s.lastActive(lastActiveText(s, client)), style: t.caption.copyWith(color: c.textSecondary))
                    else
                      const StatusLine(compact: true),
                  ],
                ),
              ),
              IconButton(
                key: const Key('computer-more'),
                icon: Icon(Icons.more_horiz_rounded, color: c.textSecondary),
                onPressed: () => _more(context),
              ),
            ],
          ),
        );
      },
    );
  }

  Future<void> _more(BuildContext context) async {
    final s = S.of(context);
    final c = context.colors;
    final pick = await showModalBottomSheet<String>(
      context: context,
      builder: (context) => SafeArea(
        child: Padding(
          padding: const EdgeInsets.only(bottom: Space.x2),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              ListTile(
                leading: Icon(Icons.info_outline_rounded, color: c.accent),
                title: Text(s.viewDetails),
                onTap: () => Navigator.pop(context, 'details'),
              ),
              ListTile(
                key: const Key('sheet-forget'),
                leading: Icon(Icons.link_off_rounded, color: c.danger),
                title: Text(s.forget, style: TextStyle(color: c.danger)),
                onTap: () => Navigator.pop(context, 'forget'),
              ),
            ],
          ),
        ),
      ),
    );
    if (!context.mounted) return;
    if (pick == 'details') {
      await push(context, const DeviceDetailScreen());
    } else if (pick == 'forget') {
      await forgetComputer(context);
    }
  }
}

/// "My devices": the one paired computer, "+ Add device" (switches computer), and the guide.
class MyDevicesScreen extends StatelessWidget {
  const MyDevicesScreen({super.key});

  Future<void> _add(BuildContext context) async {
    final s = S.of(context);
    if (!await confirmAction(
      context,
      title: s.addDeviceTitle,
      body: s.addDeviceBody,
      action: s.continueAction,
      danger: false,
    )) {
      return;
    }
    if (!context.mounted) return;
    await push(context, const AddComputerScreen());
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(
              title: s.myDevices,
              back: true,
              actions: [
                FilledButton.icon(
                  key: const Key('add-device'),
                  onPressed: () => _add(context),
                  style: FilledButton.styleFrom(
                    minimumSize: const Size(0, 36),
                    padding: const EdgeInsets.symmetric(horizontal: Space.x4),
                    textStyle: t.subhead.copyWith(fontWeight: FontWeight.w600),
                  ),
                  icon: const Icon(Icons.add_rounded, size: IconSizes.sm),
                  label: Text(s.addDevice),
                ),
              ],
            ),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x8),
                children: [
                  const ComputerCard(showLastActive: true),
                  SignalBuilder(
                    signal: AppScope.of(context).client.changed,
                    builder: (context) {
                      final client = AppScope.of(context).client;
                      final others = client.pairedHosts.where((h) => client.conn == null || hostId(h) != hostId(client.conn!)).toList();
                      if (others.isEmpty) return const SizedBox.shrink();
                      final s = S.of(context);
                      final c = context.colors;
                      final t = context.type;
                      return Padding(
                        padding: const EdgeInsets.only(top: Space.x3),
                        child: Column(
                          children: [
                            for (final h in others)
                              Padding(
                                padding: const EdgeInsets.only(bottom: Space.x3),
                                child: AppCard(
                                  key: Key('paired-host-${hostId(h)}'),
                                  padding: const EdgeInsets.fromLTRB(Space.x4, Space.x4, Space.x2, Space.x4),
                                  child: Row(
                                    children: [
                                      Expanded(
                                        child: Column(
                                          crossAxisAlignment: CrossAxisAlignment.start,
                                          children: [
                                            Text(hostLabel(client, s, h), style: t.bodyStrong),
                                            const SizedBox(height: 2),
                                            Text(
                                              switch (client.hostReach[hostId(h)]) {
                                                'online' => s.onlineShort,
                                                'relay' => s.viaRelayShort,
                                                'offline' => s.offlineShort,
                                                _ => s.connectingShort,
                                              },
                                              style: t.footnote,
                                            ),
                                          ],
                                        ),
                                      ),
                                      TextButton(
                                        onPressed: () async {
                                          if (!await confirmAction(
                                            context,
                                            title: s.forget,
                                            body: s.forgetBody,
                                            action: s.forgetAction,
                                          )) {
                                            return;
                                          }
                                          await client.forget('forgotten', hostId(h));
                                        },
                                        child: Text(s.forget, style: TextStyle(color: c.danger)),
                                      ),
                                    ],
                                  ),
                                ),
                              ),
                          ],
                        ),
                      );
                    },
                  ),
                  const SizedBox(height: Space.x6),
                  Container(
                    key: const Key('guide-card'),
                    padding: const EdgeInsets.fromLTRB(Space.x5, Space.x5, Space.x3, Space.x4),
                    decoration: BoxDecoration(
                      color: c.surface, // flat like the desktop's cards (no accent wash)
                      borderRadius: BorderRadius.circular(Radii.lg),
                      boxShadow: c.cardShadow,
                    ),
                    child: Row(
                      children: [
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(s.guideTitle, style: t.headline),
                              const SizedBox(height: Space.x1),
                              Text(s.guideBody, style: t.footnote),
                              const SizedBox(height: Space.x4),
                              FilledButton(
                                key: const Key('view-guide'),
                                onPressed: () => push(context, const GuideScreen()),
                                style: FilledButton.styleFrom(
                                  minimumSize: const Size(0, 36),
                                  padding: const EdgeInsets.only(left: Space.x4, right: Space.x2),
                                  textStyle: t.subhead.copyWith(fontWeight: FontWeight.w600),
                                ),
                                child: Row(
                                  mainAxisSize: MainAxisSize.min,
                                  children: [
                                    Text(s.viewGuide),
                                    const Icon(Icons.chevron_right_rounded, size: IconSizes.md),
                                  ],
                                ),
                              ),
                            ],
                          ),
                        ),
                        if (mascotOn(context))
                          const ArtImage(Art.devicesMascot, width: 104, height: 118, radius: Radii.lg, feather: 0.1)
                        else
                          Container(
                            width: 52,
                            height: 52,
                            decoration: BoxDecoration(
                              color: c.surface,
                              borderRadius: BorderRadius.circular(Radii.md),
                              boxShadow: c.cardShadow,
                            ),
                            child: Icon(Icons.menu_book_rounded, color: c.accent, size: IconSizes.lg),
                          ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// One computer in detail: state, metrics (not available yet), quick actions (coming soon),
/// recent sessions, connection facts, paired phones and "Forget".
class DeviceDetailScreen extends StatefulWidget {
  const DeviceDetailScreen({super.key});
  @override
  State<DeviceDetailScreen> createState() => _DeviceDetailScreenState();
}

class _DeviceDetailScreenState extends State<DeviceDetailScreen> {
  bool _started = false;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (_started) return;
    _started = true;
    final c = AppScope.of(context).client;
    if (c.phase == Phase.online) unawaited(c.refreshDevices().catchError((Object _) {}));
  }

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return WarmScaffold(
      body: SafeArea(
        child: SignalBuilder(
          signal: client.changed,
          builder: (context) {
            final conn = client.conn;
            final st = computerState(s, c, client);
            final recent = [...client.sessions]..sort((a, b) => b.updatedAt.compareTo(a.updatedAt));
            return Column(
              children: [
                PageHeader(title: conn?.hostname ?? s.computer, back: true),
                Expanded(
                  child: ListView(
                    key: const Key('device-detail'),
                    padding: const EdgeInsets.only(bottom: Space.x8),
                    children: [
                      Center(
                        child: Container(
                          width: 200,
                          height: 132,
                          decoration: BoxDecoration(
                            gradient: RadialGradient(colors: [c.surface, c.surface.withValues(alpha: 0)]),
                          ),
                          alignment: Alignment.center,
                          child: LaptopArt(width: 150, lit: client.phase == Phase.online),
                        ),
                      ),
                      const SizedBox(height: Space.x3),
                      Center(child: Text(conn?.hostname ?? s.computer, style: t.title)),
                      const SizedBox(height: Space.x1),
                      Center(
                        child: Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Dot(color: st.color, size: 7),
                            const SizedBox(width: 6),
                            Text(
                              st.label,
                              style: t.subhead.copyWith(color: st.color, fontWeight: FontWeight.w600),
                            ),
                          ],
                        ),
                      ),
                      const SizedBox(height: Space.x6),
                      Padding(
                        padding: const EdgeInsets.symmetric(horizontal: Space.page),
                        child: Row(
                          key: const Key('metrics'),
                          children: [
                            Expanded(
                              child: _Metric(icon: Icons.memory_rounded, label: 'CPU'),
                            ),
                            const SizedBox(width: Space.x3),
                            Expanded(
                              child: _Metric(icon: Icons.storage_rounded, label: s.memory),
                            ),
                            const SizedBox(width: Space.x3),
                            Expanded(
                              child: _Metric(icon: Icons.wifi_rounded, label: s.network),
                            ),
                          ],
                        ),
                      ),
                      const SizedBox(height: Space.x6),
                      Padding(
                        padding: const EdgeInsets.symmetric(horizontal: Space.page),
                        child: SectionHeader(title: s.quickActions),
                      ),
                      Padding(
                        padding: const EdgeInsets.symmetric(horizontal: Space.page),
                        child: Row(
                          children: [
                            Expanded(
                              child: _Action(
                                key: const Key('action-send-file'),
                                icon: Icons.upload_file_rounded,
                                label: s.sendFile,
                                onTap: () => push(context, const FileTransferScreen()),
                              ),
                            ),
                            const SizedBox(width: Space.x3),
                            Expanded(
                              child: _Action(
                                icon: Icons.support_agent_rounded,
                                label: s.quickAssist,
                                comingSoon: true,
                                onTap: () => push(
                                  context,
                                  ComingSoonScreen(title: s.quickAssist, icon: Icons.support_agent_rounded),
                                ),
                              ),
                            ),
                            const SizedBox(width: Space.x3),
                            Expanded(
                              child: _Action(
                                icon: Icons.desktop_windows_outlined,
                                label: s.viewScreen,
                                comingSoon: true,
                                onTap: () => push(
                                  context,
                                  ComingSoonScreen(title: s.viewScreen, icon: Icons.desktop_windows_outlined),
                                ),
                              ),
                            ),
                          ],
                        ),
                      ),
                      const SizedBox(height: Space.x6),
                      GroupedSection(
                        header: s.recentActivity,
                        inset: Space.x4 + 36 + Space.x3,
                        children: [
                          if (recent.isEmpty) GroupedRow(title: s.noActivity, enabled: false),
                          for (final x in recent.take(4))
                            _ActivityRow(
                              key: Key('activity-${x.id}'),
                              session: x,
                              onTap: () => push(context, SessionScreen(summary: x)),
                            ),
                        ],
                      ),
                      GroupedSection(
                        header: s.connectionInfo,
                        footer: s.fingerprintFooter,
                        children: [
                          GroupedRow(title: s.route, valueWidget: const StatusLine()),
                          Padding(
                            padding: const EdgeInsets.fromLTRB(Space.x4, Space.x3, Space.x4, Space.x3),
                            child: Row(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Expanded(child: Text(s.fingerprint, style: t.body.copyWith(height: 1.3))),
                                Text(
                                  shortPin(conn?.tlsPin ?? ''),
                                  textAlign: TextAlign.right,
                                  style: t.mono.copyWith(color: c.textSecondary, fontSize: 12.5, letterSpacing: 0.3),
                                ),
                              ],
                            ),
                          ),
                        ],
                      ),
                      GroupedSection(
                        header: s.pairedPhones,
                        footer: s.devicesFooter,
                        inset: GroupedRow.iconInset,
                        children: [
                          if (client.devices.isEmpty)
                            GroupedRow(title: s.noDevices, icon: Icons.smartphone_rounded, enabled: false),
                          for (final d in client.devices)
                            GroupedRow(
                              key: Key('device-${d.id}'),
                              icon: Icons.smartphone_rounded,
                              title: d.name.isEmpty ? d.id : d.name,
                              valueWidget: d.id == conn?.deviceId
                                  ? Container(
                                      key: const Key('this-phone'),
                                      padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: 2),
                                      decoration: BoxDecoration(
                                        color: c.accentSoft,
                                        borderRadius: BorderRadius.circular(Radii.pill),
                                      ),
                                      child: Text(
                                        s.thisPhone,
                                        style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
                                      ),
                                    )
                                  : Text(ago(s, d.lastSeenAt), style: t.callout.copyWith(color: c.textSecondary)),
                            ),
                        ],
                      ),
                      GroupedSection(
                        inset: GroupedRow.iconInset,
                        children: [
                          GroupedRow(
                            key: const Key('forget'),
                            icon: Icons.link_off_rounded,
                            title: s.forget,
                            destructive: true,
                            onTap: () => forgetComputer(context),
                          ),
                        ],
                      ),
                    ],
                  ),
                ),
              ],
            );
          },
        ),
      ),
    );
  }
}

class _Metric extends StatelessWidget {
  const _Metric({required this.icon, required this.label});
  final IconData icon;
  final String label;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return AppCard(
      padding: const EdgeInsets.fromLTRB(Space.x3, Space.x3, Space.x3, Space.x3),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(icon, size: IconSizes.sm, color: c.accent),
              const SizedBox(width: Space.x1),
              Flexible(
                child: Text(
                  label,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: t.caption.copyWith(color: c.textSecondary),
                ),
              ),
            ],
          ),
          const SizedBox(height: Space.x2),
          Text('—', style: t.title.copyWith(color: c.textTertiary)),
          const SizedBox(height: 2),
          Text(S.of(context).comingSoon, style: t.caption),
        ],
      ),
    );
  }
}

class _Action extends StatelessWidget {
  const _Action({super.key, required this.icon, required this.label, required this.onTap, this.comingSoon = false});
  final IconData icon;
  final String label;
  final VoidCallback onTap;
  final bool comingSoon;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return AppCard(
      onTap: onTap,
      padding: const EdgeInsets.symmetric(vertical: Space.x3 + 2, horizontal: Space.x2),
      child: Column(
        children: [
          Container(
            width: 40,
            height: 40,
            decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.md)),
            child: Icon(icon, size: IconSizes.md, color: c.textTertiary),
          ),
          const SizedBox(height: Space.x2),
          Text(
            label,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: t.subhead.copyWith(color: c.text, fontWeight: FontWeight.w500),
          ),
          if (comingSoon) ...[
            const SizedBox(height: 2),
            Text(S.of(context).comingSoon, style: t.caption),
          ],
        ],
      ),
    );
  }
}

class _ActivityRow extends StatelessWidget {
  const _ActivityRow({super.key, required this.session, required this.onTap});
  final SessionSummary session;
  final VoidCallback onTap;
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final x = session;
    final agent = backendName(x.backend);
    return InkWell(
      onTap: onTap,
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x3),
        child: Row(
          children: [
            AgentIcon(backend: x.backend, fallback: sessionIcon(x), size: 36),
            const SizedBox(width: Space.x3),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    x.title.isEmpty ? s.untitled : x.title,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: t.callout,
                  ),
                  const SizedBox(height: 2),
                  Text(
                    agent.isEmpty ? statusLabel(s, x) : '${statusLabel(s, x)} · $agent',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: t.caption.copyWith(color: x.needsYou ? c.accentText : c.textSecondary),
                  ),
                ],
              ),
            ),
            Text(listTime(s, x.updatedAt), style: t.caption),
          ],
        ),
      ),
    );
  }
}

/// Bottom sheet: switch the computer linked to this workspace. Only real pairings, only online selectable.
Future<void> showDeviceSheet(BuildContext context) {
  return showModalBottomSheet<void>(
    context: context,
    backgroundColor: Colors.transparent,
    barrierColor: context.colors.text.withValues(alpha: 0.35),
    isScrollControlled: true,
    builder: (context) => const DeviceSheet(),
  );
}

class DeviceSheet extends StatefulWidget {
  const DeviceSheet({super.key});

  @override
  State<DeviceSheet> createState() => _DeviceSheetState();
}

class _DeviceSheetState extends State<DeviceSheet> {
  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) AppScope.of(context).client.refreshHostReach();
    });
  }

  String _subtitle(S s, NomiClient client, ConnInfo host, bool current) {
    final id = hostId(host);
    if (current) {
      if (client.phase == Phase.online) {
        return '${s.onlineCurrent} · ${routeText(s, client, short: true)}';
      }
      return s.offlineLastSeen(lastActiveText(s, client));
    }
    return switch (client.hostReach[id]) {
      'online' => s.onlineShort,
      'relay' => s.viaRelayShort,
      'offline' => s.deviceOfflineLocked,
      _ => s.connectingShort,
    };
  }

  bool _enabled(NomiClient client, ConnInfo host, bool current) {
    if (current) return client.phase == Phase.online;
    final reach = client.hostReach[hostId(host)];
    return reach == 'online' || reach == 'relay';
  }

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return SignalBuilder(
      signal: client.changed,
      builder: (context) {
        final hosts = client.pairedHosts;
        final currentId = client.conn != null ? hostId(client.conn!) : '';
        final selectable = hosts.where((h) => _enabled(client, h, hostId(h) == currentId)).length;
        return SafeArea(
          top: false,
          child: Container(
            key: const Key('device-sheet'),
            margin: const EdgeInsets.fromLTRB(Space.x3, 0, Space.x3, Space.x3),
            padding: const EdgeInsets.fromLTRB(Space.x4, Space.x3, Space.x4, Space.x4),
            decoration: BoxDecoration(
              color: c.surface,
              borderRadius: BorderRadius.circular(Radii.xl),
              boxShadow: c.cardShadow,
            ),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    RoundIconButton(
                      key: const Key('device-sheet-close'),
                      icon: Icons.close_rounded,
                      tooltip: s.back,
                      onPressed: () => Navigator.of(context).maybePop(),
                    ),
                    const SizedBox(width: Space.x3),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(s.selectDevice, style: t.headline.copyWith(fontWeight: FontWeight.w800)),
                          const SizedBox(height: 2),
                          Text(s.selectDeviceSub, style: t.footnote),
                        ],
                      ),
                    ),
                    Text(
                      s.devicesOnlineCount(selectable),
                      style: t.caption.copyWith(color: selectable > 0 ? c.success : c.textSecondary, fontWeight: FontWeight.w700),
                    ),
                  ],
                ),
                const SizedBox(height: Space.x4),
                for (final h in hosts) ...[
                  _DeviceOption(
                    optionKey: Key('device-option-${hostId(h)}'),
                    name: hostLabel(client, s, h),
                    subtitle: _subtitle(s, client, h, hostId(h) == currentId),
                    selected: hostId(h) == currentId,
                    enabled: _enabled(client, h, hostId(h) == currentId),
                    onTap: !_enabled(client, h, hostId(h) == currentId)
                        ? null
                        : () async {
                            if (hostId(h) != currentId) await client.switchTo(hostId(h));
                            if (context.mounted) Navigator.of(context).maybePop();
                          },
                  ),
                  const SizedBox(height: Space.x3),
                ],
                Text(s.onlyThisComputer, style: t.caption),
                const SizedBox(height: Space.x3),
                Pressable(
                  onTap: () {
                    Navigator.of(context).maybePop();
                    push(context, const MyDevicesScreen());
                  },
                  child: Padding(
                    padding: const EdgeInsets.symmetric(vertical: Space.x2),
                    child: Row(
                      children: [
                        Icon(Icons.tune_rounded, size: IconSizes.sm, color: c.accentText),
                        const SizedBox(width: Space.x2),
                        Expanded(child: Text(s.managePairing, style: t.footnote.copyWith(color: c.accentText))),
                        const ScanButton(),
                      ],
                    ),
                  ),
                ),
              ],
            ),
          ),
        );
      },
    );
  }
}

class _DeviceOption extends StatelessWidget {
  const _DeviceOption({
    this.optionKey,
    required this.name,
    required this.subtitle,
    required this.selected,
    required this.enabled,
    this.onTap,
  });
  final Key? optionKey;
  final String name;
  final String subtitle;
  final bool selected;
  final bool enabled;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final s = S.of(context);
    return Opacity(
      opacity: enabled ? 1 : 0.65,
      child: Pressable(
        enabled: enabled,
        onTap: onTap,
        borderRadius: BorderRadius.circular(Radii.md),
        child: Container(
          key: optionKey ?? (selected ? const Key('device-option-current') : null),
          padding: const EdgeInsets.all(Space.x3 + 2),
          decoration: BoxDecoration(
            color: selected ? c.accentSoft : c.bg,
            borderRadius: BorderRadius.circular(Radii.md),
            border: Border.all(color: selected ? c.accent.withValues(alpha: 0.35) : c.border, width: selected ? 2 : 1),
          ),
          child: Row(
            children: [
              Container(
                width: 40,
                height: 40,
                decoration: BoxDecoration(
                  color: selected ? c.accent : c.surfaceMuted,
                  borderRadius: BorderRadius.circular(Radii.xs + 2),
                ),
                child: Icon(Icons.laptop_mac_rounded, color: selected ? c.onAccent : c.text, size: IconSizes.md),
              ),
              const SizedBox(width: Space.x3),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(name, maxLines: 1, overflow: TextOverflow.ellipsis, style: t.bodyStrong),
                    const SizedBox(height: 2),
                    Text(subtitle, maxLines: 1, overflow: TextOverflow.ellipsis, style: t.footnote),
                    if (!enabled) ...[
                      const SizedBox(height: 2),
                      Text(s.deviceOfflineLocked, style: t.caption),
                    ],
                  ],
                ),
              ),
              Container(
                width: 20,
                height: 20,
                decoration: BoxDecoration(
                  color: selected ? c.accent : Colors.transparent,
                  borderRadius: BorderRadius.circular(6),
                  border: selected ? null : Border.all(color: c.border),
                ),
                child: selected ? Icon(Icons.check_rounded, size: 14, color: c.onAccent) : null,
              ),
            ],
          ),
        ),
      ),
    );
  }
}


