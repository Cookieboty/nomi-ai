import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'chrome.dart';
import 'pair_screen.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';


/// File transfer structure aligned with the v2 artboard. The protocol is not connected in this
/// slice, so picks, lists and progress are clearly marked "coming soon" and never invent files.
class FileTransferScreen extends StatefulWidget {
  const FileTransferScreen({super.key});
  @override
  State<FileTransferScreen> createState() => _FileTransferScreenState();
}

class _FileTransferScreenState extends State<FileTransferScreen> {
  int _dir = 0;
  double? _demo; // null = idle; 0..1 = demo in flight; 1 = demo finished

  Future<void> _runDemo() async {
    if (_demo != null && _demo! < 1) return;
    final reduce = MediaQuery.disableAnimationsOf(context);
    setState(() => _demo = 0);
    if (reduce) {
      setState(() => _demo = 1);
      return;
    }
    const steps = 20;
    for (var i = 1; i <= steps; i++) {
      await Future<void>.delayed(const Duration(milliseconds: 40));
      if (!mounted) return;
      setState(() => _demo = i / steps);
    }
  }

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final host = hostLabel(client, s);
    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(
              title: s.fileTransfer,
              back: true,
              subtitle: Text('${s.transferTarget} · $host', style: t.footnote),
            ),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x8),
                children: [
                  SlidingSegmented(
                    labels: [s.sendToComputer, s.receiveFromComputer],
                    index: _dir,
                    onChanged: (v) => setState(() {
                      _dir = v;
                      _demo = null;
                    }),
                  ),
                  const SizedBox(height: Space.x5),
                  AppCard(
                    key: const Key('transfer-drop'),
                    padding: const EdgeInsets.all(Space.x5),
                    onTap: _runDemo,
                    child: CustomPaint(
                      painter: _DashedBorder(color: c.border, radius: Radii.md),
                      child: Padding(
                        padding: const EdgeInsets.symmetric(vertical: Space.x6, horizontal: Space.x3),
                        child: Column(
                          children: [
                            const Align(alignment: Alignment.topRight, child: SoonBadge()),
                            const SizedBox(height: Space.x2),
                            Container(
                              width: 56,
                              height: 56,
                              decoration: BoxDecoration(color: c.accentSoft, shape: BoxShape.circle),
                              child: Icon(
                                _dir == 0 ? Icons.file_present_rounded : Icons.download_rounded,
                                size: 28,
                                color: c.accent,
                              ),
                            ),
                            const SizedBox(height: Space.x3),
                            Text(_dir == 0 ? s.pickFile : s.receiveFromComputer, style: t.headline),
                            const SizedBox(height: Space.x1),
                            Text(_dir == 0 ? s.orDrop : s.receiveHint, textAlign: TextAlign.center, style: t.footnote),
                            const SizedBox(height: Space.x2),
                            Text(s.pickPhoto, style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w700)),
                            if (_demo != null) ...[
                              const SizedBox(height: Space.x4),
                              ClipRRect(
                                borderRadius: BorderRadius.circular(Radii.pill),
                                child: LinearProgressIndicator(
                                  key: const Key('transfer-demo-progress'),
                                  value: _demo,
                                  minHeight: 8,
                                  color: c.accent,
                                  backgroundColor: c.surfaceMuted,
                                ),
                              ),
                              const SizedBox(height: Space.x2),
                              Text(s.transferDemo, textAlign: TextAlign.center, style: t.caption),
                            ],
                          ],
                        ),
                      ),
                    ),
                  ),
                  const SizedBox(height: Space.x6),
                  SectionHeader(title: s.recentTransfers, trailing: const SoonBadge()),
                  AppCard(
                    child: Row(
                      children: [
                        Container(
                          width: 40,
                          height: 40,
                          decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.md)),
                          child: Icon(Icons.history_rounded, size: IconSizes.md, color: c.textTertiary),
                        ),
                        const SizedBox(width: Space.x3),
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(s.transferNone, style: t.footnote.copyWith(color: c.text)),
                              const SizedBox(height: 2),
                              Text(s.transferSoon, style: t.caption),
                            ],
                          ),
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

class _DashedBorder extends CustomPainter {
  _DashedBorder({required this.color, required this.radius});
  final Color color;
  final double radius;
  @override
  void paint(Canvas canvas, Size size) {
    final p = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.5;
    final path = Path()..addRRect(RRect.fromRectAndRadius(Offset.zero & size, Radius.circular(radius)));
    for (final m in path.computeMetrics()) {
      for (double d = 0; d < m.length; d += 10) {
        canvas.drawPath(m.extractPath(d, d + 5), p);
      }
    }
  }

  @override
  bool shouldRepaint(_DashedBorder old) => old.color != color;
}

/// Task sync structure. The dedicated sync protocol is not connected; the button only plays
/// the "spin → check → rest" motion on placeholder state and never claims a real sync.
class TaskSyncScreen extends StatefulWidget {
  const TaskSyncScreen({super.key});
  @override
  State<TaskSyncScreen> createState() => _TaskSyncScreenState();
}

enum _SyncPhase { idle, running, done }

class _TaskSyncScreenState extends State<TaskSyncScreen> {
  final _on = [true, true, true];
  _SyncPhase _phase = _SyncPhase.idle;
  String _label = '';
  Timer? _spin;
  Timer? _reset;

  @override
  void dispose() {
    _spin?.cancel();
    _reset?.cancel();
    super.dispose();
  }

  int get _selected => _on.where((v) => v).length;

  Future<void> _start() async {
    final s = S.of(context);
    if (_selected == 0) {
      setState(() {
        _phase = _SyncPhase.idle;
        _label = s.syncPickOne;
      });
      return;
    }
    final reduce = MediaQuery.disableAnimationsOf(context);
    _spin?.cancel();
    _reset?.cancel();
    setState(() {
      _phase = _SyncPhase.running;
      _label = s.syncing;
    });
    void finish() {
      if (!mounted) return;
      setState(() {
        _phase = _SyncPhase.done;
        _label = s.syncCompleted;
      });
      _reset = Timer(reduce ? Duration.zero : const Duration(milliseconds: 1600), () {
        if (!mounted) return;
        setState(() {
          _phase = _SyncPhase.idle;
          _label = '';
        });
      });
    }

    if (reduce) {
      finish();
    } else {
      _spin = Timer(const Duration(milliseconds: 650), finish);
    }
  }

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final host = hostLabel(client, s);
    final online = client.phase == Phase.online;
    final items = [
      (s.syncTasks, s.syncTasksNote, Icons.sync_rounded, const Key('sync-tasks')),
      (s.syncHistory, s.syncHistoryNote, Icons.chat_bubble_outline_rounded, const Key('sync-history')),
      (s.syncFiles, s.syncFilesNote, Icons.folder_open_rounded, const Key('sync-files')),
    ];
    final btnLabel = _label.isEmpty ? s.startSync : _label;
    return WarmScaffold(
      body: SafeArea(
        child: SignalBuilder(
          signal: client.changed,
          builder: (context) => Column(
            children: [
              PageHeader(
                title: s.quickSync,
                back: true,
                subtitle: Text('$host  →  ${s.thisPhone}', style: t.footnote),
              ),
              Expanded(
                child: ListView(
                  padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x6),
                  children: [
                    Row(
                      children: [
                        Text(s.syncScope, style: t.caption.copyWith(fontWeight: FontWeight.w800)),
                        const Spacer(),
                        const SoonBadge(),
                        const SizedBox(width: Space.x2),
                        Text(s.syncSelected(_selected, 3), style: t.caption),
                      ],
                    ),
                    const SizedBox(height: Space.x3),
                    for (var i = 0; i < items.length; i++) ...[
                      _SyncCard(
                        itemKey: items[i].$4,
                        title: items[i].$1,
                        note: items[i].$2,
                        icon: items[i].$3,
                        checked: _on[i],
                        soon: i == 2,
                        onTap: () => setState(() => _on[i] = !_on[i]),
                      ),
                      const SizedBox(height: Space.x2),
                    ],
                    const SizedBox(height: Space.x2),
                    Row(
                      children: [
                        Expanded(child: Text(s.lastSyncNever, key: const Key('last-sync'), style: t.footnote)),
                        Dot(color: online ? c.success : c.textTertiary, size: 7),
                        const SizedBox(width: 6),
                        Text(online ? s.channelOk : s.channelOff, style: t.caption.copyWith(color: online ? c.success : c.textSecondary)),
                      ],
                    ),
                    const SizedBox(height: Space.x2),
                    Text(s.syncDemo, style: t.caption),
                    const SizedBox(height: Space.x4),
                    Pressable(
                      onTap: _phase == _SyncPhase.running ? null : _start,
                      borderRadius: BorderRadius.circular(Radii.sm),
                      child: Container(
                        key: const Key('start-sync'),
                        width: double.infinity,
                        padding: const EdgeInsets.symmetric(vertical: 14),
                        decoration: BoxDecoration(color: c.accent, borderRadius: BorderRadius.circular(Radii.sm)),
                        child: Row(
                          mainAxisAlignment: MainAxisAlignment.center,
                          children: [
                            _SyncIcon(phase: _phase, color: c.onAccent),
                            const SizedBox(width: Space.x2),
                            Text(btnLabel, style: t.label.copyWith(color: c.onAccent)),
                          ],
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _SyncCard extends StatelessWidget {
  const _SyncCard({
    required this.itemKey,
    required this.title,
    required this.note,
    required this.icon,
    required this.checked,
    required this.onTap,
    this.soon = false,
  });
  final Key itemKey;
  final String title;
  final String note;
  final IconData icon;
  final bool checked;
  final bool soon;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return AppCard(
      key: itemKey,
      onTap: onTap,
      padding: const EdgeInsets.all(Space.x3 + 2),
      child: Row(
        children: [
          Container(
            width: 36,
            height: 36,
            decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.xs + 2)),
            child: Icon(icon, size: IconSizes.md, color: c.text),
          ),
          const SizedBox(width: Space.x3),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(title, style: t.rowTitle.copyWith(fontWeight: FontWeight.w700)),
                const SizedBox(height: 2),
                Text(note, style: t.footnote),
              ],
            ),
          ),
          const SizedBox(width: Space.x2),
          if (soon) ...[const SoonBadge(), const SizedBox(width: Space.x2)],
          Container(
            width: 22,
            height: 22,
            decoration: BoxDecoration(
              color: checked ? c.accent : Colors.transparent,
              borderRadius: BorderRadius.circular(6),
              border: checked ? null : Border.all(color: c.border, width: 1.4),
            ),
            child: checked ? Icon(Icons.check_rounded, size: 14, color: c.onAccent) : null,
          ),
        ],
      ),
    );
  }
}

class _SyncIcon extends StatelessWidget {
  const _SyncIcon({required this.phase, required this.color});
  final _SyncPhase phase;
  final Color color;
  @override
  Widget build(BuildContext context) {
    final reduce = MediaQuery.disableAnimationsOf(context);
    return SizedBox(
      width: 18,
      height: 18,
      child: switch (phase) {
        _SyncPhase.running => reduce
            ? Icon(Icons.sync_rounded, size: 16, color: color)
            : SizedBox(
                width: 16,
                height: 16,
                child: CircularProgressIndicator(strokeWidth: 2.2, color: color),
              ),
        _SyncPhase.done => Icon(Icons.check_rounded, size: 18, color: color, key: const Key('sync-check')),
        _SyncPhase.idle => Icon(Icons.sync_rounded, size: 16, color: color),
      },
    );
  }
}

/// How to connect a computer: the same three steps as the pairing page.
class GuideScreen extends StatelessWidget {
  const GuideScreen({super.key});
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = context.type;
    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(title: s.guideTitle, back: true),
            Expanded(
              child: ListView(
                key: const Key('guide'),
                padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x8),
                children: [
                  if (mascotOn(context)) ...[
                    const Center(
                      child: ArtImage(Art.devicesMascot, width: 120, height: 136, radius: Radii.xl, feather: 0.1),
                    ),
                    const SizedBox(height: Space.x5),
                  ],
                  Text(s.pairTitle, style: t.title),
                  const SizedBox(height: Space.x2),
                  Text(s.pairTagline, style: t.subhead),
                  const SizedBox(height: Space.x5),
                  PairSteps(steps: [s.pairStep1, s.pairStep2, s.pairStep3]),
                  const SizedBox(height: Space.x4),
                  Text(s.pairFootnote, style: t.caption),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// General settings: language and whether to show the Nomi character.
class GeneralScreen extends StatelessWidget {
  const GeneralScreen({super.key});
  @override
  Widget build(BuildContext context) {
    final scope = AppScope.of(context);
    final s = S.of(context);
    final c = context.colors;
    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(title: s.general, back: true),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.only(top: Space.x2),
                children: [
                  SignalBuilder(
                    signal: scope.prefs.changed,
                    builder: (context) => GroupedSection(
                      header: s.language,
                      children: [
                        for (final (value, label) in [('', s.followSystem), ('zh', '中文'), ('en', 'English')])
                          GroupedRow(
                            key: Key('language-${value.isEmpty ? 'system' : value}'),
                            title: label,
                            onTap: () => scope.prefs.setLanguage(value),
                            trailing: scope.prefs.language == value
                                ? Icon(Icons.check_rounded, size: IconSizes.md, color: c.accent)
                                : const SizedBox(width: IconSizes.md),
                          ),
                      ],
                    ),
                  ),
                  SignalBuilder(
                    signal: scope.prefs.changed,
                    builder: (context) => GroupedSection(
                      header: s.appearance,
                      footer: s.showMascotFooter,
                      children: [
                        GroupedRow(
                          key: const Key('mascot-row'),
                          title: s.showMascot,
                          onTap: () => scope.prefs.setShowMascot(!scope.prefs.showMascot),
                          trailing: Switch.adaptive(
                            key: const Key('mascot-switch'),
                            value: scope.prefs.showMascot,
                            activeTrackColor: c.accent,
                            onChanged: scope.prefs.setShowMascot,
                          ),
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

class AboutScreen extends StatelessWidget {
  const AboutScreen({super.key});
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = context.type;
    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(title: s.aboutNomi, back: true),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.only(top: Space.x6),
                children: [
                  const Center(child: NomiLogo(height: 60)),
                  const SizedBox(height: Space.x5),
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: Space.x8),
                    child: Text(s.aboutBody, textAlign: TextAlign.center, style: t.subhead),
                  ),
                  const SizedBox(height: Space.x6),
                  GroupedSection(
                    footer: s.placeholderArt,
                    children: [GroupedRow(title: s.version, value: '1.0.0')],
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
