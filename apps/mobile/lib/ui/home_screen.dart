import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/models.dart';
import 'devices_screen.dart';
import 'features_screen.dart';
import 'scope.dart';
import 'sessions_screen.dart';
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

/// Three tabs on the warm background: Home, Tasks (agents), Me. The user asked for bottom
/// navigation on 11/29 (design draft); sessions themselves still open full screen.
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
    // Status changes arrive as session.update events; a slow poll catches new sessions.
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
      body: IndexedStack(
        index: _tab,
        children: [
          HomeTab(onOpenTasks: () => _go(1)),
          const AgentsTab(),
          const MeTab(),
        ],
      ),
      bottom: BottomTabs(
        index: _tab,
        onTap: _go,
        items: [
          (key: 'tab-home', label: s.tabHome, icon: Icons.home_outlined, selected: Icons.home_rounded),
          (key: 'tab-tasks', label: s.tabTasks, icon: Icons.view_agenda_outlined, selected: Icons.view_agenda_rounded),
          (key: 'tab-me', label: s.tabMe, icon: Icons.person_outline_rounded, selected: Icons.person_rounded),
        ],
      ),
    );
  }
}

class HomeTab extends StatelessWidget {
  const HomeTab({super.key, required this.onOpenTasks});
  final VoidCallback onOpenTasks;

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
          final online = client.phase == Phase.online;
          return RefreshIndicator(
            onRefresh: () => refreshAll(client),
            color: c.accent,
            backgroundColor: c.surface,
            child: ListView(
              key: const Key('home'),
              padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x8),
              children: [
                PageHeader(
                  title: s.appName,
                  leading: const MeAvatar(size: 40),
                  actions: const [ScanButton()],
                  padded: false,
                ),
                const SizedBox(height: Space.x2),
                if (mascotOn(context)) ...[
                  _Greeting(key: const Key('home-greeting'), text: s.greeting),
                  const SizedBox(height: Space.x6),
                ],
                SectionHeader(
                  title: s.myAgents,
                  trailing: LinkText(key: const Key('view-all'), label: s.viewAll, onTap: onOpenTasks),
                ),
                _AgentsCard(
                  sessions: client.sessions,
                  cached: !online && client.sessions.isNotEmpty,
                  onTap: onOpenTasks,
                ),
                const SizedBox(height: Space.x6),
                SectionHeader(
                  title: s.connectedComputers,
                  trailing: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Dot(color: online ? c.success : c.textTertiary, size: 7),
                      const SizedBox(width: 6),
                      Text(
                        s.devicesOnline(online ? 1 : 0),
                        style: t.footnote.copyWith(
                          color: online ? c.success : c.textSecondary,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                    ],
                  ),
                ),
                const ComputerCard(),
                const SizedBox(height: Space.x6),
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
                        icon: Icons.support_agent_rounded,
                        label: s.quickAssist,
                        soon: true,
                        onTap: () =>
                            push(context, ComingSoonScreen(title: s.quickAssist, icon: Icons.support_agent_rounded)),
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
          );
        },
      ),
    );
  }
}

/// Mascot on the right with a speech bubble to its left.
class _Greeting extends StatelessWidget {
  const _Greeting({super.key, required this.text});
  final String text;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return SizedBox(
      height: 132,
      child: Stack(
        children: [
          Positioned(
            right: 0,
            top: 0,
            child: Container(
              padding: const EdgeInsets.all(3),
              decoration: BoxDecoration(color: c.surface.withValues(alpha: 0.7), shape: BoxShape.circle),
              child: const ArtImage(
                Art.homeMascot,
                width: 124,
                height: 124,
                circle: true,
                alignment: Alignment(0.3, 0),
              ),
            ),
          ),
          Positioned(
            left: 0,
            right: 120,
            top: 28,
            child: Align(
              alignment: Alignment.centerLeft,
              child: Container(
                padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x3),
                decoration: BoxDecoration(
                  color: c.surface,
                  borderRadius: const BorderRadius.only(
                    topLeft: Radius.circular(Radii.lg),
                    topRight: Radius.circular(Radii.lg),
                    bottomLeft: Radius.circular(Radii.lg),
                    bottomRight: Radius.circular(Radii.xs),
                  ),
                  boxShadow: c.cardShadow,
                ),
                child: Text(text, style: context.type.callout.copyWith(fontWeight: FontWeight.w500)),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _AgentsCard extends StatelessWidget {
  const _AgentsCard({required this.sessions, required this.onTap, this.cached = false});
  final List<SessionSummary> sessions;
  final bool cached;
  final VoidCallback onTap;
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final running = sessions.where((x) => x.status == SessionStatus.running || x.needsYou).length;
    final waiting = sessions.where((x) => x.needsYou).length;
    return AppCard(
      key: const Key('agents-card'),
      onTap: onTap,
      padding: const EdgeInsets.all(Space.x4),
      child: Row(
        children: [
          const NomiTile(size: 48),
          const SizedBox(width: Space.x3),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(s.tasksRunning(running), key: const Key('running-count'), style: t.bodyStrong),
                const SizedBox(height: 3),
                Text(
                  cached ? s.fromCache : (waiting > 0 ? s.waitingCount(waiting) : s.sessionsTotal(sessions.length)),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: t.footnote.copyWith(
                    color: waiting > 0 && !cached ? c.accentText : c.textSecondary,
                    fontWeight: waiting > 0 && !cached ? FontWeight.w600 : FontWeight.w400,
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(width: Space.x2),
          Column(
            crossAxisAlignment: CrossAxisAlignment.end,
            children: [
              Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  for (var i = 0; i < 5; i++)
                    Padding(
                      padding: const EdgeInsets.only(left: 4),
                      child: Dot(color: i < running.clamp(0, 5) ? c.accent : c.skeleton, size: 6),
                    ),
                ],
              ),
              const SizedBox(height: Space.x2),
              Waveform(width: 64, height: 22, active: running > 0 && !cached),
            ],
          ),
        ],
      ),
    );
  }
}

class _Quick extends StatelessWidget {
  const _Quick({super.key, required this.icon, required this.label, required this.onTap, this.soon = false});
  final IconData icon;
  final String label;
  final VoidCallback onTap;
  final bool soon;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return AppCard(
      onTap: onTap,
      padding: const EdgeInsets.symmetric(vertical: Space.x4, horizontal: Space.x2),
      child: Column(
        children: [
          Container(
            width: 44,
            height: 44,
            decoration: BoxDecoration(
              color: soon ? c.surfaceMuted : c.accentSoft,
              borderRadius: BorderRadius.circular(Radii.md),
            ),
            child: Icon(icon, size: IconSizes.lg, color: soon ? c.textTertiary : c.accent),
          ),
          const SizedBox(height: Space.x2),
          Text(
            label,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: context.type.subhead.copyWith(color: c.text, fontWeight: FontWeight.w500),
          ),
        ],
      ),
    );
  }
}
