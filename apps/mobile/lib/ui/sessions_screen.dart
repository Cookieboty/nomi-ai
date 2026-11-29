import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/models.dart';
import 'format.dart';
import 'scope.dart';
import 'session_screen.dart';
import 'settings_screen.dart';
import 'status_line.dart';
import 'strings.dart';
import 'theme.dart';

/// Home: the status line plus the session list, needs-you first (principles 1, 2 and 4).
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
    final c = AppScope.of(context).client;
    final s = S.of(context);
    final t = Theme.of(context);
    return Scaffold(
      appBar: AppBar(
        titleSpacing: 20,
        toolbarHeight: 64,
        title: SignalBuilder(
          signal: c.changed,
          builder: (context) => Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text(c.conn?.hostname.isNotEmpty == true ? c.conn!.hostname : s.sessions, style: t.textTheme.titleMedium),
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
          const SizedBox(width: 4),
        ],
      ),
      body: SignalBuilder(
        signal: c.changed,
        builder: (context) {
          final list = c.sessions;
          return RefreshIndicator(
            onRefresh: _refresh,
            child: list.isEmpty
                ? ListView(children: [
                    const SizedBox(height: 120),
                    Center(child: Text(c.phase == Phase.online ? s.noSessions : s.fromCache, style: t.textTheme.bodySmall)),
                  ])
                : ListView.separated(
                    key: const Key('session-list'),
                    itemCount: list.length + (c.sessionsFromCache ? 1 : 0),
                    separatorBuilder: (_, _) => const Divider(indent: 20),
                    itemBuilder: (context, i) {
                      if (i == list.length) {
                        return Padding(
                          padding: const EdgeInsets.all(20),
                          child: Center(child: Text(s.fromCache, style: t.textTheme.bodySmall)),
                        );
                      }
                      return SessionRow(session: list[i]);
                    },
                  ),
          );
        },
      ),
    );
  }
}

class SessionRow extends StatelessWidget {
  const SessionRow({super.key, required this.session});
  final SessionSummary session;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = Theme.of(context);
    final x = session;
    final meta = [statusLabel(s, x), if (x.backend.isNotEmpty) x.backend].join(' · ');
    return InkWell(
      key: Key('session-${x.id}'),
      onTap: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => SessionScreen(summary: x))),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(20, 14, 20, 14),
        child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Padding(
            padding: const EdgeInsets.only(top: 7, right: 10),
            child: Container(
              key: x.needsYou ? Key('needs-you-${x.id}') : null,
              width: 8,
              height: 8,
              decoration: BoxDecoration(shape: BoxShape.circle, color: x.needsYou ? accent : Colors.transparent),
            ),
          ),
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text(x.title.isEmpty ? s.untitled : x.title,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: t.textTheme.bodyLarge?.copyWith(fontWeight: FontWeight.w500)),
              const SizedBox(height: 2),
              Text(meta,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: t.textTheme.bodySmall?.copyWith(color: x.needsYou ? accent : null)),
            ]),
          ),
          const SizedBox(width: 12),
          Padding(
            padding: const EdgeInsets.only(top: 3),
            child: Text(ago(s, x.updatedAt), style: t.textTheme.bodySmall),
          ),
        ]),
      ),
    );
  }
}
