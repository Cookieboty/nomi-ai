import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'format.dart';
import 'pair_screen.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// File transfer, drawn as designed but honest: the backend has no transfer yet, so the drop
/// zone and the list say "Coming soon" and nothing pretends to upload.
class FileTransferScreen extends StatefulWidget {
  const FileTransferScreen({super.key});
  @override
  State<FileTransferScreen> createState() => _FileTransferScreenState();
}

class _FileTransferScreenState extends State<FileTransferScreen> {
  int _dir = 0;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(title: s.fileTransfer, back: true),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x8),
                children: [
                  _Segmented(
                    labels: [s.sendToComputer, s.receiveFromComputer],
                    value: _dir,
                    onChanged: (v) => setState(() => _dir = v),
                  ),
                  const SizedBox(height: Space.x5),
                  AppCard(
                    key: const Key('transfer-drop'),
                    padding: const EdgeInsets.all(Space.x3),
                    onTap: () => push(
                      context,
                      ComingSoonScreen(title: s.fileTransfer, icon: Icons.folder_open_rounded, body: s.transferSoon),
                    ),
                    child: CustomPaint(
                      painter: _DashedBorder(color: c.border, radius: Radii.md),
                      child: SizedBox(
                        height: 210,
                        child: Stack(
                          children: [
                            Positioned(top: Space.x3, right: Space.x3, child: const SoonBadge()),
                            Center(
                              child: Column(
                                mainAxisSize: MainAxisSize.min,
                                children: [
                                  Container(
                                    width: 72,
                                    height: 72,
                                    decoration: BoxDecoration(color: c.accentSoft, shape: BoxShape.circle),
                                    child: Icon(
                                      _dir == 0 ? Icons.folder_rounded : Icons.download_rounded,
                                      size: 38,
                                      color: Color.lerp(c.brand, c.accent, 0.35),
                                    ),
                                  ),
                                  const SizedBox(height: Space.x4),
                                  Text(_dir == 0 ? s.pickFile : s.receiveFromComputer, style: t.headline),
                                  const SizedBox(height: Space.x1),
                                  Text(
                                    _dir == 0 ? s.orDrop : s.comingSoonBody,
                                    textAlign: TextAlign.center,
                                    style: t.footnote,
                                  ),
                                  const SizedBox(height: Space.x3),
                                  Text(s.manyTypes, style: t.caption),
                                ],
                              ),
                            ),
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
                          decoration: BoxDecoration(
                            color: c.surfaceMuted,
                            borderRadius: BorderRadius.circular(Radii.md),
                          ),
                          child: Icon(Icons.history_rounded, size: IconSizes.md, color: c.textTertiary),
                        ),
                        const SizedBox(width: Space.x3),
                        Expanded(child: Text(s.transferSoon, style: t.footnote)),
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

class _Segmented extends StatelessWidget {
  const _Segmented({required this.labels, required this.value, required this.onChanged});
  final List<String> labels;
  final int value;
  final ValueChanged<int> onChanged;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Container(
      padding: const EdgeInsets.all(4),
      decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.pill)),
      child: Row(
        children: [
          for (var i = 0; i < labels.length; i++)
            Expanded(
              child: GestureDetector(
                key: Key('segment-$i'),
                onTap: () => onChanged(i),
                child: AnimatedContainer(
                  duration: Motion.normal,
                  curve: Motion.curve,
                  height: 38,
                  alignment: Alignment.center,
                  decoration: BoxDecoration(
                    color: i == value ? c.surface : c.surfaceMuted.withValues(alpha: 0),
                    borderRadius: BorderRadius.circular(Radii.pill),
                    boxShadow: i == value ? c.cardShadow : null,
                  ),
                  child: Text(
                    labels[i],
                    style: t.subhead.copyWith(
                      color: i == value ? c.text : c.textSecondary,
                      fontWeight: i == value ? FontWeight.w600 : FontWeight.w400,
                    ),
                  ),
                ),
              ),
            ),
        ],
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

/// Task sync. What works today is real: pulling the session list and status from the computer
/// (history syncs whenever a session opens). Files and assets are marked "Coming soon".
class TaskSyncScreen extends StatefulWidget {
  const TaskSyncScreen({super.key});
  @override
  State<TaskSyncScreen> createState() => _TaskSyncScreenState();
}

class _TaskSyncScreenState extends State<TaskSyncScreen> {
  bool _busy = false;
  String _result = '';
  bool _failed = false;

  Future<void> _sync() async {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    setState(() {
      _busy = true;
      _result = '';
    });
    try {
      await client.refreshSessions();
      try {
        await client.refreshDevices();
      } on Object {
        // Devices are a nicety here; the task list is what this page promises.
      }
      if (mounted) {
        setState(() {
          _failed = false;
          _result = '${s.synced(client.sessions.length)} · ${listTime(s, DateTime.now().millisecondsSinceEpoch)}';
        });
      }
    } on Object {
      if (mounted) {
        setState(() {
          _failed = true;
          _result = s.syncFailed;
        });
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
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
            final online = client.phase == Phase.online;
            return Column(
              children: [
                PageHeader(title: s.quickSync, back: true),
                Expanded(
                  child: ListView(
                    padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x6),
                    children: [
                      const _SyncArt(),
                      const SizedBox(height: Space.x6),
                      Text(s.syncTitle, textAlign: TextAlign.center, style: t.title),
                      const SizedBox(height: Space.x1),
                      Text(s.syncSub, textAlign: TextAlign.center, style: t.subhead),
                      const SizedBox(height: Space.x6),
                      AppCard(
                        padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x2),
                        child: Column(
                          children: [
                            _SyncItem(title: s.syncTasks, note: s.syncTasksNote, ok: true),
                            Container(
                              height: Sizes.hairline,
                              color: c.separator,
                              margin: const EdgeInsets.only(left: 36),
                            ),
                            _SyncItem(title: s.syncHistory, note: s.syncHistoryNote, ok: true),
                            Container(
                              height: Sizes.hairline,
                              color: c.separator,
                              margin: const EdgeInsets.only(left: 36),
                            ),
                            _SyncItem(key: const Key('sync-files'), title: s.syncFiles, ok: false),
                          ],
                        ),
                      ),
                    ],
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x4),
                  child: Column(
                    children: [
                      if (!online || _result.isNotEmpty)
                        Padding(
                          padding: const EdgeInsets.only(bottom: Space.x3),
                          child: Text(
                            !online ? s.syncNeedsOnline : _result,
                            key: const Key('sync-result'),
                            style: t.footnote.copyWith(color: online && !_failed ? c.success : c.textSecondary),
                          ),
                        ),
                      GradientButton(
                        key: const Key('start-sync'),
                        label: s.startSync,
                        icon: Icons.sync_rounded,
                        busy: _busy,
                        onPressed: online ? _sync : null,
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

class _SyncItem extends StatelessWidget {
  const _SyncItem({super.key, required this.title, this.note, required this.ok});
  final String title;
  final String? note;
  final bool ok;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: Space.x3),
      child: Row(
        children: [
          Container(
            width: 24,
            height: 24,
            decoration: BoxDecoration(color: ok ? c.success : c.surfaceMuted, shape: BoxShape.circle),
            child: Icon(
              ok ? Icons.check_rounded : Icons.schedule_rounded,
              size: 16,
              color: ok ? c.onAccent : c.textTertiary,
            ),
          ),
          const SizedBox(width: Space.x3),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  title,
                  style: t.callout.copyWith(color: ok ? c.text : c.textSecondary, fontWeight: FontWeight.w500),
                ),
                if (note != null) ...[
                  const SizedBox(height: 2),
                  Text(note!, style: t.caption.copyWith(color: c.textSecondary)),
                ],
              ],
            ),
          ),
          if (!ok) const SoonBadge(),
        ],
      ),
    );
  }
}

/// Laptop ⇄ phone with an orange arrow, on a soft white glow.
class _SyncArt extends StatelessWidget {
  const _SyncArt();
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return SizedBox(
      height: 190,
      child: Stack(
        alignment: Alignment.center,
        children: [
          Container(
            width: 250,
            height: 190,
            decoration: BoxDecoration(gradient: RadialGradient(colors: [c.surface, c.surface.withValues(alpha: 0)])),
          ),
          Row(
            mainAxisAlignment: MainAxisAlignment.center,
            crossAxisAlignment: CrossAxisAlignment.end,
            children: [
              const LaptopArt(width: 132),
              const SizedBox(width: Space.x3),
              Padding(
                padding: const EdgeInsets.only(bottom: 34),
                child: Container(
                  width: 44,
                  height: 44,
                  decoration: BoxDecoration(
                    gradient: c.accentGradient,
                    shape: BoxShape.circle,
                    boxShadow: [
                      BoxShadow(
                        color: c.accent.withValues(alpha: 0.35),
                        blurRadius: 14,
                        spreadRadius: -4,
                        offset: const Offset(0, 5),
                      ),
                    ],
                  ),
                  child: Icon(Icons.sync_alt_rounded, color: c.onAccent, size: IconSizes.lg),
                ),
              ),
              const SizedBox(width: Space.x3),
              const PhoneArt(height: 86),
            ],
          ),
        ],
      ),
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
