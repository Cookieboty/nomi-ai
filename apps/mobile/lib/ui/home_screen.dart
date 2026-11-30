import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/models.dart';
import 'chrome.dart';
import 'devices_screen.dart';
import 'features_screen.dart';
import 'format.dart';
import 'scope.dart';
import 'sessions_screen.dart';
import 'session_screen.dart';
import 'settings_screen.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// Pull sessions (and quietly the device list) from the computer; offline it nudges a reconnect.
Future<void> refreshAll(NomiClient c, {bool quiet = false}) async {
  if (c.phase != Phase.online) {
    if (!quiet) c.resume();
    return;
  }
  try {
    await c.refreshSessions();
  } on Object {
    // The status line already says what went wrong.
  }
}

/// Four tabs: Chats, Workbench, Agents, Settings. Sessions still open full screen.
class HomeShell extends StatefulWidget {
  const HomeShell({super.key});
  @override
  State<HomeShell> createState() => _HomeShellState();
}

class _HomeShellState extends State<HomeShell> {
  int _tab = 0;
  Timer? _poll;

  @override
  void initState() {
    super.initState();
    _poll = Timer.periodic(const Duration(seconds: 20), (_) => refreshAll(AppScope.of(context).client, quiet: true));
  }

  @override
  void dispose() {
    _poll?.cancel();
    super.dispose();
  }

  void _go(int i) => setState(() => _tab = i);

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    return WarmScaffold(
      key: const Key('home'),
      body: IndexedStack(
        index: _tab,
        children: [
          const SessionsTab(),
          WorkbenchTab(onOpenAgents: () => _go(2), onOpenSessions: () => _go(0)),
          const AgentsTab(),
          const SettingsTab(),
        ],
      ),
      bottom: BottomTabs(
        index: _tab,
        onTap: _go,
        items: [
          (
            key: 'tab-sessions',
            label: s.tabSessions,
            icon: Icons.chat_bubble_outline_rounded,
            selected: Icons.chat_bubble_rounded,
          ),
          (
            key: 'tab-workbench',
            label: s.tabWorkbench,
            icon: Icons.home_outlined,
            selected: Icons.home_rounded,
          ),
          (
            key: 'tab-agents',
            label: s.tabAgents,
            icon: Icons.view_agenda_outlined,
            selected: Icons.view_agenda_rounded,
          ),
          (
            key: 'tab-settings',
            label: s.tabSettings,
            icon: Icons.tune_rounded,
            selected: Icons.tune_rounded,
          ),
        ],
      ),
    );
  }
}

class WorkbenchTab extends StatelessWidget {
  const WorkbenchTab({super.key, required this.onOpenAgents, required this.onOpenSessions});
  final VoidCallback onOpenAgents;
  final VoidCallback onOpenSessions;

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    return SafeArea(
      bottom: false,
      child: SignalBuilder(
        signal: client.changed,
        builder: (context) {
          final online = client.phase == Phase.online;
          final sessions = client.sessions;
          final running = sessions.where((x) => x.status == SessionStatus.running && !x.needsYou).length;
          final waiting = sessions.where((x) => x.needsYou).length;
          final done = sessions.where((x) => x.status != SessionStatus.running && !x.needsYou).length;
          final total = sessions.length;
          final progress = total == 0 ? 0.0 : done / total;
          final recent = [...sessions]..sort((a, b) => b.updatedAt.compareTo(a.updatedAt));
          return RefreshIndicator(
            onRefresh: () => refreshAll(client),
            color: c.accent,
            backgroundColor: c.surface,
            child: ListView(
              key: const Key('workbench'),
              padding: const EdgeInsets.only(bottom: Space.x8),
              children: [
                ShellHeader(
                  title: s.workbench,
                  onDeviceTap: () => showDeviceSheet(context),
                  subtitle: Text.rich(
                    TextSpan(
                      style: context.type.footnote,
                      children: [
                        TextSpan(text: hostLabel(client, s), style: TextStyle(fontWeight: FontWeight.w700, color: c.text)),
                        TextSpan(text: ' · ${s.mobileWorkspace}'),
                      ],
                    ),
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.symmetric(horizontal: Space.page),
                  child: Column(
                    children: [
                      if (mascotOn(context)) ...[
                        const _WorkbenchMascot(),
                        const SizedBox(height: Space.x4),
                      ],
                      _AgentsOverview(
                        running: running,
                        waiting: waiting,
                        progress: progress,
                        cached: !online && sessions.isNotEmpty,
                        onTap: onOpenAgents,
                      ),
                      const SizedBox(height: Space.x5),
                      SectionHeader(
                        title: s.recentSessions,
                        trailing: LinkText(key: const Key('view-all'), label: s.viewAll, onTap: onOpenSessions),
                      ),
                      if (recent.isEmpty)
                        AppCard(child: Text(online ? s.noSessions : s.cannotReach, style: context.type.footnote))
                      else
                        for (final x in recent.take(2)) ...[
                          _RecentRow(session: x),
                          const SizedBox(height: Space.x2),
                        ],
                      const SizedBox(height: Space.x3),
                      SectionHeader(title: s.quickActionsGrid),
                      Row(
                        children: [
                          Expanded(
                            child: _Quick(
                              key: const Key('quick-transfer'),
                              icon: Icons.drive_folder_upload_outlined,
                              label: s.quickTransfer,
                              onTap: () => push(context, const FileTransferScreen()),
                            ),
                          ),
                          const SizedBox(width: Space.x3),
                          Expanded(
                            child: _Quick(
                              key: const Key('quick-assist'),
                              icon: Icons.monitor_heart_outlined,
                              label: s.quickAssist,
                              onTap: () => showDeviceSheet(context),
                            ),
                          ),
                          const SizedBox(width: Space.x3),
                          Expanded(
                            child: _Quick(
                              key: const Key('quick-sync'),
                              icon: Icons.sync_rounded,
                              label: s.quickSync,
                              onTap: () => push(context, const TaskSyncScreen()),
                            ),
                          ),
                        ],
                      ),
                    ],
                  ),
                ),
              ],
            ),
          );
        },
      ),
    );
  }
}

class _WorkbenchMascot extends StatelessWidget {
  const _WorkbenchMascot();
  @override
  Widget build(BuildContext context) {
    return const Align(
      alignment: Alignment.centerRight,
      child: ArtImage(Art.homeMascot, width: 96, height: 96, circle: true, alignment: Alignment(0.3, 0)),
    );
  }
}

class _AgentsOverview extends StatelessWidget {
  const _AgentsOverview({
    required this.running,
    required this.waiting,
    required this.progress,
    required this.onTap,
    this.cached = false,
  });
  final int running;
  final int waiting;
  final double progress;
  final bool cached;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return AppCard(
      key: const Key('agents-card'),
      onTap: onTap,
      padding: const EdgeInsets.all(Space.x4),
      color: c.surface,
      child: Row(
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text('Agents', style: t.bodyStrong.copyWith(fontWeight: FontWeight.w800)),
                const SizedBox(height: Space.x3),
                Row(
                  children: [
                    _Metric(key: const Key('wb-running-count'), value: running, label: s.runningLabel),
                    const SizedBox(width: Space.x6),
                    _Metric(key: const Key('wb-confirm-count'), value: waiting, label: s.confirmLabel),
                  ],
                ),
                if (cached) ...[
                  const SizedBox(height: Space.x2),
                  Text(s.fromCache, style: t.caption),
                ],
              ],
            ),
          ),
          CountRing(progress: progress),
        ],
      ),
    );
  }
}

class _Metric extends StatelessWidget {
  const _Metric({super.key, required this.value, required this.label});
  final int value;
  final String label;
  @override
  Widget build(BuildContext context) {
    final t = context.type;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text('$value', style: t.title.copyWith(fontWeight: FontWeight.w800)),
        const SizedBox(height: 2),
        Text(label, style: t.caption),
      ],
    );
  }
}

class _RecentRow extends StatelessWidget {
  const _RecentRow({required this.session});
  final SessionSummary session;
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final x = session;
    return AppCard(
      key: Key('wb-session-${x.id}'),
      onTap: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => SessionScreen(summary: x))),
      padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x3),
      child: Row(
        children: [
          AgentIcon(backend: x.backend, fallback: sessionIcon(x), size: 36),
          const SizedBox(width: Space.x3),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Expanded(
                      child: Text(
                        x.title.isEmpty ? s.untitled : x.title,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: t.rowTitle.copyWith(fontSize: 14, fontWeight: FontWeight.w700),
                      ),
                    ),
                    Text(listTime(s, x.updatedAt), style: t.caption.copyWith(color: c.accentText)),
                  ],
                ),
                const SizedBox(height: 2),
                Text(
                  statusLabel(s, x),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: t.footnote.copyWith(color: x.needsYou ? c.accentText : c.textSecondary),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _Quick extends StatelessWidget {
  const _Quick({super.key, required this.icon, required this.label, required this.onTap});
  final IconData icon;
  final String label;
  final VoidCallback onTap;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return AppCard(
      onTap: onTap,
      padding: const EdgeInsets.symmetric(vertical: Space.x3, horizontal: Space.x2),
      child: Column(
        children: [
          Container(
            width: 40,
            height: 40,
            decoration: BoxDecoration(color: c.accentSoft, borderRadius: BorderRadius.circular(Radii.sm)),
            child: Icon(icon, size: IconSizes.md, color: c.accent),
          ),
          const SizedBox(height: Space.x2),
          Text(
            label,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: context.type.caption.copyWith(color: c.text, fontWeight: FontWeight.w600),
          ),
        ],
      ),
    );
  }
}
