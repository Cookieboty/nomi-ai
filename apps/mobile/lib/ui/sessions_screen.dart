import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/models.dart';
import 'format.dart';
import 'home_screen.dart';
import 'scope.dart';
import 'session_screen.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

enum _Filter { all, running, done }

/// The "Tasks" tab: every session on the computer as a card, filterable All / Running /
/// Finished. Waiting-on-you sessions come first and are the only ones in orange.
class AgentsTab extends StatefulWidget {
  const AgentsTab({super.key});
  @override
  State<AgentsTab> createState() => _AgentsTabState();
}

class _AgentsTabState extends State<AgentsTab> {
  _Filter _filter = _Filter.all;

  bool _keep(SessionSummary x) => switch (_filter) {
    _Filter.all => true,
    _Filter.running => x.status == SessionStatus.running || x.needsYou,
    _Filter.done => !(x.status == SessionStatus.running || x.needsYou),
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
          PageHeader(title: s.agents, large: true, subtitle: const StatusLine(), actions: const [ScanButton()]),
          _FilterTabs(
            value: _filter,
            labels: {_Filter.all: s.filterAll, _Filter.running: s.filterRunning, _Filter.done: s.filterDone},
            onChanged: (f) => setState(() => _filter = f),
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
                final waiting = _filter == _Filter.all
                    ? list.where((x) => x.needsYou).toList()
                    : const <SessionSummary>[];
                final rest = _filter == _Filter.all ? list.where((x) => !x.needsYou).toList() : list;
                final items = <Object>[
                  if (waiting.isNotEmpty) ...[s.sectionWaiting, ...waiting],
                  if (waiting.isNotEmpty && rest.isNotEmpty) s.sectionRecent,
                  ...rest,
                  if (list.isEmpty) _FilterEmpty(_filter == _Filter.done ? s.noDone : s.noRunning),
                  if (client.sessionsFromCache) const _CacheNote(),
                  const _Promo(),
                ];
                return RefreshIndicator(
                  onRefresh: () => refreshAll(client),
                  color: c.accent,
                  backgroundColor: c.surface,
                  child: ListView.builder(
                    key: const Key('session-list'),
                    padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x8),
                    itemCount: items.length,
                    itemBuilder: (context, i) {
                      final it = items[i];
                      if (it is String) return _SectionLabel(it, first: i == 0);
                      if (it is Widget) return it;
                      return Padding(
                        padding: const EdgeInsets.only(bottom: Space.x3),
                        child: SessionRow(session: it as SessionSummary),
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

class _FilterTabs extends StatelessWidget {
  const _FilterTabs({required this.value, required this.labels, required this.onChanged});
  final _Filter value;
  final Map<_Filter, String> labels;
  final ValueChanged<_Filter> onChanged;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Padding(
      padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
      child: Row(
        children: [
          for (final e in labels.entries)
            Padding(
              padding: const EdgeInsets.only(right: Space.x6),
              child: InkWell(
                key: Key('filter-${e.key.name}'),
                onTap: () => onChanged(e.key),
                borderRadius: BorderRadius.circular(Radii.xs),
                child: Padding(
                  padding: const EdgeInsets.symmetric(vertical: Space.x2),
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Text(
                        e.value,
                        style: t.callout.copyWith(
                          color: e.key == value ? c.text : c.textSecondary,
                          fontWeight: e.key == value ? FontWeight.w600 : FontWeight.w400,
                        ),
                      ),
                      const SizedBox(height: 6),
                      AnimatedContainer(
                        duration: Motion.normal,
                        curve: Motion.curve,
                        width: e.key == value ? 20 : 0,
                        height: 3,
                        decoration: BoxDecoration(color: c.accent, borderRadius: BorderRadius.circular(Radii.pill)),
                      ),
                    ],
                  ),
                ),
              ),
            ),
        ],
      ),
    );
  }
}

class _SectionLabel extends StatelessWidget {
  const _SectionLabel(this.text, {this.first = false});
  final String text;
  final bool first;
  @override
  Widget build(BuildContext context) => Padding(
    padding: EdgeInsets.fromLTRB(Space.x1, first ? 0 : Space.x3, Space.x1, Space.x2),
    child: Text(text, style: context.type.footnote.copyWith(fontWeight: FontWeight.w600)),
  );
}

class _FilterEmpty extends StatelessWidget {
  const _FilterEmpty(this.text);
  final String text;
  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.symmetric(vertical: Space.x10),
    child: Center(child: Text(text, style: context.type.subhead)),
  );
}

class _CacheNote extends StatelessWidget {
  const _CacheNote();
  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.all(Space.x4),
    child: Center(child: Text(S.of(context).fromCache, style: context.type.caption)),
  );
}

/// "Agents in parallel" card with the mascot, closing the list.
class _Promo extends StatelessWidget {
  const _Promo();
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return Padding(
      padding: const EdgeInsets.only(top: Space.x3),
      child: Container(
        key: const Key('agents-promo'),
        padding: const EdgeInsets.fromLTRB(Space.x5, Space.x4, Space.x3, Space.x4),
        decoration: BoxDecoration(
          gradient: LinearGradient(
            begin: Alignment.centerLeft,
            end: Alignment.centerRight,
            colors: [c.surface, c.accentSoft],
          ),
          borderRadius: BorderRadius.circular(Radii.lg),
          boxShadow: c.cardShadow,
        ),
        child: Row(
          children: [
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(s.promoTitle, style: t.bodyStrong),
                  const SizedBox(height: Space.x1),
                  Text(s.promoBody, style: t.footnote),
                ],
              ),
            ),
            if (mascotOn(context))
              const ArtImage(Art.agentsMascot, width: 76, height: 76, circle: true)
            else
              const NomiTile(size: 48),
          ],
        ),
      ),
    );
  }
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
  const SessionRow({super.key, required this.session});
  final SessionSummary session;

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
    return AppCard(
      key: Key('session-${x.id}'),
      onTap: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => SessionScreen(summary: x))),
      padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x3 + 2),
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
                        text: statusLabel(s, x),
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
          Text(
            listTime(s, x.updatedAt),
            style: t.caption.copyWith(color: c.textTertiary, fontFeatures: const [FontFeature.tabularFigures()]),
          ),
        ],
      ),
    );
  }
}
