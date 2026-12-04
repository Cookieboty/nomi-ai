import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/models.dart';
import 'icons.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

Future<void> showSessionDiffSheet(
  BuildContext context, {
  required String sessionId,
  SessionChanges? initial,
}) {
  return showModalBottomSheet<void>(
    context: context,
    isScrollControlled: true,
    useSafeArea: true,
    backgroundColor: Colors.transparent,
    builder: (ctx) => SessionDiffSheet(sessionId: sessionId, initial: initial),
  );
}

class SessionDiffSheet extends StatefulWidget {
  const SessionDiffSheet({super.key, required this.sessionId, this.initial});
  final String sessionId;
  final SessionChanges? initial;

  @override
  State<SessionDiffSheet> createState() => _SessionDiffSheetState();
}

class _SessionDiffSheetState extends State<SessionDiffSheet> {
  SessionChanges? _changes;
  bool _loading = false;
  String _error = '';
  final Set<String> _expanded = {};

  @override
  void initState() {
    super.initState();
    _changes = widget.initial;
    if (_changes != null && _changes!.files.isNotEmpty) {
      _expanded.add(_changes!.files.first.path);
    }
    WidgetsBinding.instance.addPostFrameCallback((_) => _refresh());
  }

  Future<void> _refresh() async {
    if (!mounted) return;
    final client = AppScope.of(context).client;
    setState(() {
      _loading = true;
      _error = '';
    });
    try {
      final res = await client.getSessionChanges(widget.sessionId);
      if (!mounted) return;
      setState(() {
        _changes = res;
        if (_expanded.isEmpty && res.files.isNotEmpty) {
          _expanded.add(res.files.first.path);
        }
        _loading = false;
      });
    } on Object catch (e) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = S.of(context).sendError(e);
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final s = S.of(context);
    final ch = _changes;
    final maxHeight = MediaQuery.sizeOf(context).height * 0.86;

    return SafeArea(
      top: false,
      child: Container(
        key: const Key('session-diff-sheet'),
        margin: const EdgeInsets.fromLTRB(Space.x3, 0, Space.x3, Space.x3),
        constraints: BoxConstraints(maxHeight: maxHeight),
        padding: const EdgeInsets.fromLTRB(Space.x4, Space.x3, Space.x4, Space.x4),
        decoration: BoxDecoration(
          color: c.surface,
          borderRadius: BorderRadius.circular(Radii.xl),
          border: Border.all(color: c.cardBorder, width: 0.75),
          boxShadow: c.cardShadow,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                RoundIconButton(
                  key: const Key('diff-sheet-close'),
                  icon: NomiIconData.x,
                  tooltip: s.back,
                  onPressed: () => Navigator.of(context).maybePop(),
                ),
                const SizedBox(width: Space.x3),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(s.diffTitle, style: t.headline),
                      if (ch != null && ch.available) ...[
                        const SizedBox(height: 2),
                        Row(
                          children: [
                            if (ch.branch.isNotEmpty) ...[
                              NomiIcon(NomiIconData.gitBranch, size: IconSizes.xs, color: c.accentText),
                              const SizedBox(width: Space.x1),
                              Flexible(
                                child: Text(
                                  ch.branch,
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
                                ),
                              ),
                              const SizedBox(width: Space.x2),
                            ],
                            Text(
                              s.diffFilesCount(ch.files.length),
                              style: t.caption.copyWith(color: c.textSecondary),
                            ),
                            if (ch.additions > 0 || ch.deletions > 0) ...[
                              const SizedBox(width: Space.x2),
                              Text(
                                '+${ch.additions}',
                                style: t.caption.copyWith(color: c.success, fontWeight: FontWeight.w700),
                              ),
                              const SizedBox(width: Space.x1),
                              Text(
                                '-${ch.deletions}',
                                style: t.caption.copyWith(color: c.danger, fontWeight: FontWeight.w700),
                              ),
                            ],
                          ],
                        ),
                      ],
                    ],
                  ),
                ),
                RoundIconButton(
                  key: const Key('session-diff-refresh'),
                  icon: NomiIconData.refresh,
                  tooltip: s.refreshList,
                  onPressed: _loading ? () {} : () => unawaited(_refresh()),
                ),
              ],
            ),
            const SizedBox(height: Space.x3),
            if (_error.isNotEmpty) ...[
              Notice(text: _error, danger: true),
              const SizedBox(height: Space.x2),
            ],
            Flexible(
              child: _loading && ch == null
                  ? const Padding(
                      padding: EdgeInsets.symmetric(vertical: Space.x8),
                      child: Center(child: CircularProgressIndicator()),
                    )
                  : ch == null || !ch.available
                  ? Padding(
                      padding: const EdgeInsets.symmetric(vertical: Space.x6),
                      child: Center(
                        child: Text(
                          ch?.reason.isNotEmpty == true ? ch!.reason : s.diffUnavailable,
                          style: t.subhead,
                          textAlign: TextAlign.center,
                        ),
                      ),
                    )
                  : ch.files.isEmpty
                  ? Padding(
                      padding: const EdgeInsets.symmetric(vertical: Space.x6),
                      child: Center(child: Text(s.diffEmpty, style: t.subhead)),
                    )
                  : ListView(
                      shrinkWrap: true,
                      children: [
                        if (ch.truncated) ...[
                          Notice(text: s.diffTruncatedNotice),
                          const SizedBox(height: Space.x2_5),
                        ],
                        for (final f in ch.files) ...[
                          _ChangedFileCard(
                            file: f,
                            expanded: _expanded.contains(f.path),
                            onToggle: () => setState(() {
                              if (_expanded.contains(f.path)) {
                                _expanded.remove(f.path);
                              } else {
                                _expanded.add(f.path);
                              }
                            }),
                          ),
                          const SizedBox(height: Space.x2),
                        ],
                      ],
                    ),
            ),
          ],
        ),
      ),
    );
  }
}

class _ChangedFileCard extends StatelessWidget {
  const _ChangedFileCard({required this.file, required this.expanded, required this.onToggle});
  final ChangedFile file;
  final bool expanded;
  final VoidCallback onToggle;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final statusColor = switch (file.status.toUpperCase()) {
      'A' || '?' => c.success,
      'D' => c.danger,
      _ => c.accentText,
    };

    return Container(
      key: Key('diff-file-${file.path}'),
      decoration: BoxDecoration(
        color: c.surfaceMuted.withValues(alpha: 0.6),
        borderRadius: BorderRadius.circular(Radii.md),
        border: Border.all(color: c.cardBorder, width: 0.75),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          InkWell(
            onTap: onToggle,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2_5),
              child: Row(
                children: [
                  Container(
                    width: 22,
                    height: 22,
                    alignment: Alignment.center,
                    decoration: BoxDecoration(
                      color: statusColor.withValues(alpha: 0.14),
                      borderRadius: BorderRadius.circular(Radii.xs),
                    ),
                    child: Text(
                      file.status.isEmpty ? 'M' : file.status,
                      style: t.caption.copyWith(color: statusColor, fontWeight: FontWeight.w700),
                    ),
                  ),
                  const SizedBox(width: Space.x2),
                  Expanded(
                    child: Text(
                      file.path,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: t.mono.copyWith(fontSize: 12.5, fontWeight: FontWeight.w600),
                    ),
                  ),
                  const SizedBox(width: Space.x2),
                  if (file.additions > 0)
                    Text('+${file.additions}', style: t.caption.copyWith(color: c.success, fontWeight: FontWeight.w700)),
                  if (file.deletions > 0) ...[
                    const SizedBox(width: Space.x1),
                    Text('-${file.deletions}', style: t.caption.copyWith(color: c.danger, fontWeight: FontWeight.w700)),
                  ],
                  const SizedBox(width: Space.x1),
                  NomiIcon(
                    expanded ? NomiIconData.chevronUp : NomiIconData.chevronDown,
                    size: IconSizes.xs,
                    color: c.textTertiary,
                  ),
                ],
              ),
            ),
          ),
          if (expanded && file.patch.isNotEmpty)
            Container(
              width: double.infinity,
              decoration: BoxDecoration(
                color: c.surfaceSunken,
                border: Border(top: BorderSide(color: c.separator, width: 0.6)),
              ),
              child: SingleChildScrollView(
                scrollDirection: Axis.horizontal,
                padding: const EdgeInsets.all(Space.x2_5),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    for (final line in file.patch.split('\n')) _patchLine(c, t, line),
                  ],
                ),
              ),
            ),
        ],
      ),
    );
  }

  Widget _patchLine(NomiColors c, NomiType t, String line) {
    final isAdd = line.startsWith('+') && !line.startsWith('+++');
    final isDel = line.startsWith('-') && !line.startsWith('---');
    final isHunk = line.startsWith('@@');
    final bg = isAdd
        ? c.success.withValues(alpha: 0.13)
        : isDel
        ? c.danger.withValues(alpha: 0.13)
        : isHunk
        ? c.accentSoft
        : null;
    final fg = isAdd
        ? c.success
        : isDel
        ? c.danger
        : isHunk
        ? c.accentText
        : c.text;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: Space.x1, vertical: 1),
      decoration: bg == null ? null : BoxDecoration(color: bg, borderRadius: BorderRadius.circular(3)),
      child: Text(line, style: t.mono.copyWith(fontSize: 12, color: fg)),
    );
  }
}
