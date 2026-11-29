import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/models.dart';
import 'format.dart';
import 'scope.dart';
import 'session_screen.dart';
import 'settings_screen.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// Home: computer name + thin status line, then the sessions — waiting-on-you first, in their
/// own short section (principles 1, 2 and 4).
class SessionsScreen extends StatefulWidget {
  const SessionsScreen({super.key});
  @override
  State<SessionsScreen> createState() => _SessionsScreenState();
}

class _SessionsScreenState extends State<SessionsScreen> {
  Timer? _poll;

  @override
  void initState() {
    super.initState();
    // Status changes arrive as session.update events; a slow poll catches new sessions.
    _poll = Timer.periodic(const Duration(seconds: 20), (_) => _refresh(quiet: true));
  }

  @override
  void dispose() {
    _poll?.cancel();
    super.dispose();
  }

  Future<void> _refresh({bool quiet = false}) async {
    final c = AppScope.of(context).client;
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

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final t = context.type;
    return Scaffold(
      appBar: AppBar(
        toolbarHeight: 60,
        title: SignalBuilder(
          signal: client.changed,
          builder: (context) => Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text(client.conn?.hostname.isNotEmpty == true ? client.conn!.hostname : s.sessions,
                maxLines: 1, overflow: TextOverflow.ellipsis, style: t.headline),
            const SizedBox(height: 2),
            const StatusLine(),
          ]),
        ),
        actions: [
          IconButton(
            key: const Key('open-settings'),
            tooltip: s.settings,
            icon: const Icon(Icons.settings_outlined),
            onPressed: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => const SettingsScreen())),
          ),
          const SizedBox(width: Space.x1),
        ],
      ),
      body: SignalBuilder(
        signal: client.changed,
        builder: (context) {
          final list = client.sessions;
          if (list.isEmpty) {
            if (client.phase == Phase.connecting || client.phase == Phase.loading) return const _ListSkeleton();
            return RefreshIndicator(
              onRefresh: _refresh,
              color: context.colors.accent,
              backgroundColor: context.colors.surface,
              child: LayoutBuilder(
                builder: (context, box) => ListView(children: [
                  SizedBox(
                    height: box.maxHeight * 0.85,
                    child: client.phase == Phase.offline
                        ? EmptyState(
                            icon: Icons.wifi_off_rounded,
                            title: s.cannotReach,
                            body: s.cannotReachBody,
                            action: OutlinedButton(onPressed: client.resume, child: Text(s.retryNow)),
                          )
                        : EmptyState(icon: Icons.forum_outlined, title: s.noSessions, body: s.noSessionsBody),
                  ),
                ]),
              ),
            );
          }
          final waiting = list.where((x) => x.needsYou).toList();
          final rest = list.where((x) => !x.needsYou).toList();
          final items = <Object>[
            if (waiting.isNotEmpty) ...[s.sectionWaiting, ...waiting],
            if (waiting.isNotEmpty && rest.isNotEmpty) s.sectionRecent,
            ...rest,
            if (client.sessionsFromCache) const _CacheNote(),
          ];
          return RefreshIndicator(
            onRefresh: _refresh,
            color: context.colors.accent,
            backgroundColor: context.colors.surface,
            child: ListView.builder(
              key: const Key('session-list'),
              padding: const EdgeInsets.only(bottom: Space.x8),
              itemCount: items.length,
              itemBuilder: (context, i) {
                final it = items[i];
                if (it is String) return _SectionHeader(it, first: i == 0);
                if (it is _CacheNote) return it;
                final x = it as SessionSummary;
                final next = i + 1 < items.length ? items[i + 1] : null;
                return SessionRow(session: x, divider: next is SessionSummary);
              },
            ),
          );
        },
      ),
    );
  }
}

class _SectionHeader extends StatelessWidget {
  const _SectionHeader(this.text, {this.first = false});
  final String text;
  final bool first;
  @override
  Widget build(BuildContext context) => Padding(
        padding: EdgeInsets.fromLTRB(Space.page, first ? Space.x2 : Space.x5, Space.page, Space.x1),
        child: Text(text, style: context.type.footnote.copyWith(fontWeight: FontWeight.w600)),
      );
}

class _CacheNote extends StatelessWidget {
  const _CacheNote();
  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.all(Space.x6),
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
          padding: const EdgeInsets.only(top: Space.x2),
          itemCount: 6,
          itemBuilder: (context, i) => Padding(
            padding: const EdgeInsets.symmetric(horizontal: Space.page, vertical: Space.x3),
            child: Row(children: [
              const Bone(width: Sizes.avatar, height: Sizes.avatar, radius: Radii.pill),
              const SizedBox(width: Space.x3),
              Expanded(
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Bone(width: 120.0 + (i % 3) * 40, height: 14),
                  const SizedBox(height: Space.x2),
                  Bone(width: 80.0 + (i % 2) * 50, height: 11),
                ]),
              ),
              const Bone(width: 32, height: 10),
            ]),
          ),
        ),
      );
}

IconData sessionIcon(SessionSummary x) => x.id.startsWith('t:') ? Icons.terminal_rounded : Icons.chat_bubble_outline_rounded;

class SessionRow extends StatelessWidget {
  const SessionRow({super.key, required this.session, this.divider = true});
  final SessionSummary session;
  final bool divider;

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
    final status = statusLabel(s, x);
    return InkWell(
      key: Key('session-${x.id}'),
      onTap: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => SessionScreen(summary: x))),
      child: ConstrainedBox(
        constraints: const BoxConstraints(minHeight: Sizes.rowMin),
        child: Padding(
          padding: const EdgeInsets.only(left: Space.page),
          child: Row(children: [
            SessionAvatar(
              icon: sessionIcon(x),
              dot: dot,
              dotKey: x.needsYou ? Key('needs-you-${x.id}') : null,
            ),
            const SizedBox(width: Space.x3),
            Expanded(
              child: Container(
                padding: const EdgeInsets.fromLTRB(0, Space.x3, Space.page, Space.x3),
                constraints: const BoxConstraints(minHeight: Sizes.rowMin),
                decoration: BoxDecoration(
                  border: divider ? Border(bottom: BorderSide(color: c.separator, width: Sizes.hairline)) : null,
                ),
                child: Column(mainAxisAlignment: MainAxisAlignment.center, crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Row(children: [
                    Expanded(
                      child: Text(x.title.isEmpty ? s.untitled : x.title,
                          maxLines: 1, overflow: TextOverflow.ellipsis, style: t.rowTitle),
                    ),
                    const SizedBox(width: Space.x2),
                    Text(listTime(s, x.updatedAt), style: t.footnote.copyWith(color: c.textTertiary)),
                  ]),
                  const SizedBox(height: 3),
                  Text.rich(
                    TextSpan(children: [
                      TextSpan(
                        text: status,
                        style: x.needsYou ? TextStyle(color: c.accentText, fontWeight: FontWeight.w600) : null,
                      ),
                      if (x.backend.isNotEmpty) TextSpan(text: ' · ${x.backend}'),
                    ]),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: t.subhead,
                  ),
                ]),
              ),
            ),
          ]),
        ),
      ),
    );
  }
}
