import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/models.dart';
import 'chrome.dart';
import 'devices_screen.dart';
import 'format.dart';
import 'home_screen.dart';
import 'runtime_sheet.dart';
import 'scope.dart';
import 'session_screen.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

enum AgentFilter { all, running, confirm, done }

/// The "Chats" tab: device capsule, new-session entry, pinned-in-progress + recent timeline.
class SessionsTab extends StatelessWidget {
  const SessionsTab({super.key});

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    return SafeArea(
      bottom: false,
      child: Column(
        children: [
          ShellHeader(
            title: s.sessions,
            subtitle: Text(s.sessionsSubtitle, style: context.type.footnote),
            onDeviceTap: () => showDeviceSheet(context),
            action: HeaderAction(
              key: const Key('new-session'),
              icon: Icons.add_rounded,
              label: s.newSession,
              onTap: () {
                if (client.phase != Phase.online) {
                  ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(s.newSessionOnlineRequired)));
                  return;
                }
                showNewSessionSheet(context);
              },
            ),
          ),
          const Padding(
            padding: EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
            child: StatusLine(),
          ),
          Expanded(
            child: SignalBuilder(
              signal: client.changed,
              builder: (context) {
                final all = client.sessions;
                if (all.isEmpty) {
                  if (client.phase == Phase.connecting || client.phase == Phase.loading) return const _ListSkeleton();
                  return RefreshIndicator(
                    onRefresh: () => refreshAll(client),
                    color: c.accent,
                    backgroundColor: c.surface,
                    child: LayoutBuilder(
                      builder: (context, box) => ListView(
                        children: [
                          SizedBox(
                            height: box.maxHeight * 0.85,
                            child: client.phase == Phase.offline
                                ? EmptyState(
                                    icon: Icons.wifi_off_rounded,
                                    title: s.cannotReach,
                                    body: s.cannotReachBody,
                                    action: OutlinedButton(onPressed: client.resume, child: Text(s.retryNow)),
                                  )
                                : EmptyState(
                                    icon: Icons.forum_outlined,
                                    title: s.noSessions,
                                    body: s.noSessionsBody,
                                    art: Art.homeMascot,
                                  ),
                          ),
                        ],
                      ),
                    ),
                  );
                }
                // "Pinned" is in-progress (running or waiting on you). There is no pin in the protocol.
                final pinned = all.where((x) => x.needsYou || x.status == SessionStatus.running).toList();
                final recent = all.where((x) => !(x.needsYou || x.status == SessionStatus.running)).toList();
                return RefreshIndicator(
                  onRefresh: () => refreshAll(client),
                  color: c.accent,
                  backgroundColor: c.surface,
                  child: ListView(
                    key: const Key('session-list'),
                    padding: const EdgeInsets.fromLTRB(Space.page, Space.x1, Space.page, Space.x8),
                    children: [
                      if (pinned.isNotEmpty) ...[
                        _SectionBar(title: s.pinnedSection, trailing: s.runningNow(pinned.length), accent: true),
                        for (final x in pinned) ...[
                          _PinnedCard(session: x),
                          const SizedBox(height: Space.x2),
                        ],
                        const SizedBox(height: Space.x3),
                      ],
                      _SectionBar(title: s.recentTimeline, trailing: s.sessionCount(all.length)),
                      if (recent.isNotEmpty) _Timeline(sessions: recent),
                      if (client.sessionsFromCache) const _CacheNote(),
                    ],
                  ),
                );
              },
            ),
          ),
        ],
      ),
    );
  }
}

class _SectionBar extends StatelessWidget {
  const _SectionBar({required this.title, this.trailing, this.accent = false});
  final String title;
  final String? trailing;
  final bool accent;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Padding(
      padding: const EdgeInsets.fromLTRB(Space.x1, 0, Space.x1, Space.x2),
      child: Row(
        children: [
          Expanded(
            child: Text(
              title,
              style: t.caption.copyWith(color: c.textSecondary, fontWeight: FontWeight.w800, letterSpacing: 0.6),
            ),
          ),
          if (trailing != null)
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
              decoration: BoxDecoration(
                color: accent ? c.accentSoft : Colors.transparent,
                borderRadius: BorderRadius.circular(Radii.pill),
              ),
              child: Text(
                trailing!,
                style: t.caption.copyWith(color: accent ? c.accentText : c.textTertiary, fontWeight: FontWeight.w700),
              ),
            ),
        ],
      ),
    );
  }
}

class _PinnedCard extends StatelessWidget {
  const _PinnedCard({required this.session});
  final SessionSummary session;
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final x = session;
    return AppCard(
      key: Key('session-${x.id}'),
      color: c.accentSoft,
      onTap: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => SessionScreen(summary: x))),
      padding: const EdgeInsets.all(Space.x3 + 2),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Container(
            key: x.needsYou ? Key('needs-you-${x.id}') : null,
            width: 40,
            height: 40,
            decoration: BoxDecoration(color: c.accent, borderRadius: BorderRadius.circular(Radii.xs + 2)),
            child: Icon(Icons.push_pin_rounded, color: c.onAccent, size: IconSizes.md),
          ),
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
                        style: t.rowTitle.copyWith(fontWeight: FontWeight.w800),
                      ),
                    ),
                    Text(listTime(s, x.updatedAt), style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w700)),
                  ],
                ),
                const SizedBox(height: 4),
                Text(
                  statusLabel(s, x),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: t.footnote.copyWith(color: x.needsYou ? c.accentText : c.textSecondary, fontWeight: x.needsYou ? FontWeight.w600 : FontWeight.w400),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _Timeline extends StatelessWidget {
  const _Timeline({required this.sessions});
  final List<SessionSummary> sessions;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return Padding(
      padding: const EdgeInsets.only(left: 6),
      child: IntrinsicHeight(
        child: Stack(
          children: [
            Positioned(
              left: 0,
              top: 18,
              bottom: 18,
              child: Container(width: 2, color: c.border),
            ),
            Column(
              children: [
                for (var i = 0; i < sessions.length; i++) ...[
                  if (i > 0) const SizedBox(height: Space.x2),
                  _TimelineRow(session: sessions[i], active: i == 0),
                ],
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _TimelineRow extends StatelessWidget {
  const _TimelineRow({required this.session, required this.active});
  final SessionSummary session;
  final bool active;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return Stack(
      children: [
        Padding(
          padding: const EdgeInsets.only(left: 14),
          child: SessionRow(session: session),
        ),
        Positioned(
          left: 0,
          top: 22,
          child: Container(
            width: 8,
            height: 8,
            decoration: BoxDecoration(
              shape: BoxShape.circle,
              color: active ? c.accent : c.border,
              border: Border.all(color: c.surface, width: 1.5),
            ),
          ),
        ),
      ],
    );
  }
}

/// The Agents tab: every session as a card, filterable All / Running / Needs you / Finished.
class AgentsTab extends StatefulWidget {
  const AgentsTab({super.key});
  @override
  State<AgentsTab> createState() => _AgentsTabState();
}

class _AgentsTabState extends State<AgentsTab> {
  AgentFilter _filter = AgentFilter.all;

  bool _keep(SessionSummary x) => switch (_filter) {
    AgentFilter.all => true,
    AgentFilter.running => x.status == SessionStatus.running && !x.needsYou,
    AgentFilter.confirm => x.needsYou,
    AgentFilter.done => !(x.status == SessionStatus.running || x.needsYou),
  };

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    return SafeArea(
      bottom: false,
      child: Column(
        children: [
          ShellHeader(
            title: s.agents,
            subtitle: Text(s.agentsSubtitle, style: context.type.footnote),
            onDeviceTap: () => showDeviceSheet(context),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
            child: SlidingSegmented(
              labels: [s.filterAll, s.filterRunning, s.filterConfirm, s.filterDone],
              index: _filter.index,
              keys: const [Key('filter-all'), Key('filter-running'), Key('filter-confirm'), Key('filter-done')],
              onChanged: (i) => setState(() => _filter = AgentFilter.values[i]),
            ),
          ),
          const Padding(
            padding: EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
            child: StatusLine(),
          ),
          Expanded(
            child: SignalBuilder(
              signal: client.changed,
              builder: (context) {
                final all = client.sessions;
                if (all.isEmpty) {
                  if (client.phase == Phase.connecting || client.phase == Phase.loading) return const _ListSkeleton();
                  return RefreshIndicator(
                    onRefresh: () => refreshAll(client),
                    color: c.accent,
                    backgroundColor: c.surface,
                    child: LayoutBuilder(
                      builder: (context, box) => ListView(
                        children: [
                          SizedBox(
                            height: box.maxHeight * 0.85,
                            child: client.phase == Phase.offline
                                ? EmptyState(
                                    icon: Icons.wifi_off_rounded,
                                    title: s.cannotReach,
                                    body: s.cannotReachBody,
                                    action: OutlinedButton(onPressed: client.resume, child: Text(s.retryNow)),
                                  )
                                : EmptyState(
                                    icon: Icons.forum_outlined,
                                    title: s.noSessions,
                                    body: s.noSessionsBody,
                                    art: Art.homeMascot,
                                  ),
                          ),
                        ],
                      ),
                    ),
                  );
                }
                final list = all.where(_keep).toList();
                return RefreshIndicator(
                  onRefresh: () => refreshAll(client),
                  color: c.accent,
                  backgroundColor: c.surface,
                  child: ListView.builder(
                    key: const Key('agents-list'),
                    padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x8),
                    itemCount: list.isEmpty ? 1 : list.length + (client.sessionsFromCache ? 1 : 0),
                    itemBuilder: (context, i) {
                      if (list.isEmpty) {
                        final empty = switch (_filter) {
                          AgentFilter.done => s.noDone,
                          AgentFilter.confirm => s.noConfirm,
                          _ => s.noRunning,
                        };
                        return Padding(
                          padding: const EdgeInsets.only(top: Space.x8),
                          child: Text(empty, textAlign: TextAlign.center, style: context.type.footnote),
                        );
                      }
                      if (i == list.length) return const _CacheNote();
                      return Padding(
                        padding: const EdgeInsets.only(bottom: Space.x3),
                        child: SessionRow(session: list[i], badge: true),
                      );
                    },
                  ),
                );
              },
            ),
          ),
        ],
      ),
    );
  }
}

class _CacheNote extends StatelessWidget {
  const _CacheNote();
  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.symmetric(vertical: Space.x3),
    child: Center(child: Text(S.of(context).fromCache, style: context.type.caption)),
  );
}

class _ListSkeleton extends StatelessWidget {
  const _ListSkeleton();
  @override
  Widget build(BuildContext context) => Skeleton(
    child: ListView.builder(
      key: const Key('session-skeleton'),
      physics: const NeverScrollableScrollPhysics(),
      padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, 0),
      itemCount: 6,
      itemBuilder: (context, i) => Padding(
        padding: const EdgeInsets.only(bottom: Space.x3),
        child: AppCard(
          child: Row(
            children: [
              const Bone(width: Sizes.avatar, height: Sizes.avatar, radius: Radii.md),
              const SizedBox(width: Space.x3),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Bone(width: 120.0 + (i % 3) * 40, height: 14),
                    const SizedBox(height: Space.x2),
                    Bone(width: 80.0 + (i % 2) * 50, height: 11),
                  ],
                ),
              ),
              const Bone(width: 36, height: 10),
            ],
          ),
        ),
      ),
    ),
  );
}

IconData sessionIcon(SessionSummary x) =>
    x.id.startsWith('t:') ? Icons.terminal_rounded : Icons.chat_bubble_outline_rounded;

/// One session as a white card: agent tile with status dot, title, status · agent, time.
class SessionRow extends StatelessWidget {
  const SessionRow({super.key, required this.session, this.badge = false});
  final SessionSummary session;
  final bool badge;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final x = session;
    final dot = x.needsYou
        ? c.accent
        : switch (x.status) {
            SessionStatus.running => c.success,
            SessionStatus.error => c.danger,
            _ => null,
          };
    final agent = backendName(x.backend);
    final label = statusLabel(s, x);
    return AppCard(
      key: Key('session-${x.id}'),
      onTap: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => SessionScreen(summary: x))),
      padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x3 + 2),
      color: x.needsYou && badge ? c.accentSoft : null,
      child: Row(
        children: [
          AgentIcon(
            backend: x.backend,
            fallback: sessionIcon(x),
            dot: dot,
            dotKey: x.needsYou ? Key('needs-you-${x.id}') : null,
          ),
          const SizedBox(width: Space.x3),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  x.title.isEmpty ? s.untitled : x.title,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: t.rowTitle,
                ),
                const SizedBox(height: 3),
                Text.rich(
                  TextSpan(
                    children: [
                      TextSpan(
                        text: label,
                        style: x.needsYou ? TextStyle(color: c.accentText, fontWeight: FontWeight.w600) : null,
                      ),
                      if (agent.isNotEmpty) TextSpan(text: ' · $agent'),
                    ],
                  ),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: t.footnote,
                ),
              ],
            ),
          ),
          const SizedBox(width: Space.x2),
          if (badge)
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
              decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.pill)),
              child: Text(
                label,
                style: t.caption.copyWith(
                  color: x.needsYou ? c.accentText : c.textSecondary,
                  fontWeight: FontWeight.w700,
                ),
              ),
            )
          else
            Text(
              listTime(s, x.updatedAt),
              style: t.caption.copyWith(color: c.textTertiary, fontFeatures: const [FontFeature.tabularFigures()]),
            ),
        ],
      ),
    );
  }
}
