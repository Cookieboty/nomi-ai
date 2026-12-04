import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/errors.dart';
import '../core/models.dart';
import 'chrome.dart';
import 'haptics.dart';
import 'icons.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

class FolderPickOutcome {
  const FolderPickOutcome({this.project, this.updatedSession, this.cleared = false});
  final ProjectOption? project;
  final SessionSummary? updatedSession;
  final bool cleared;
}

/// 打开电脑文件夹浏览器：可快速选已添加项目，也可浏览电脑本地子目录新增项目并绑定到会话。
Future<FolderPickOutcome?> showFolderBrowserSheet(
  BuildContext context, {
  required NomiClient client,
  String? sessionId,
  String currentProjectId = '',
  bool allowClear = false,
  ValueChanged<SessionSummary>? onSessionUpdated,
  ValueChanged<ProjectOption>? onCreateSessionWithProject,
}) async {
  return showModalBottomSheet<FolderPickOutcome>(
    context: context,
    backgroundColor: Colors.transparent,
    barrierColor: context.colors.text.withValues(alpha: 0.35),
    isScrollControlled: true,
    builder: (_) => _FolderBrowserSheet(
      client: client,
      sessionId: sessionId,
      currentProjectId: currentProjectId,
      allowClear: allowClear,
      onSessionUpdated: onSessionUpdated,
      onCreateSessionWithProject: onCreateSessionWithProject,
    ),
  );
}

class _FolderBrowserSheet extends StatefulWidget {
  const _FolderBrowserSheet({
    required this.client,
    this.sessionId,
    this.currentProjectId = '',
    this.allowClear = false,
    this.onSessionUpdated,
    this.onCreateSessionWithProject,
  });

  final NomiClient client;
  final String? sessionId;
  final String currentProjectId;
  final bool allowClear;
  final ValueChanged<SessionSummary>? onSessionUpdated;
  final ValueChanged<ProjectOption>? onCreateSessionWithProject;

  @override
  State<_FolderBrowserSheet> createState() => _FolderBrowserSheetState();
}

class _FolderBrowserSheetState extends State<_FolderBrowserSheet> {
  final _filterCtrl = TextEditingController();
  bool _loading = true;
  bool _submitting = false;
  String _error = '';
  WorkspaceDirsResult? _dirs;
  ProjectOption? _blockedNewProject;

  @override
  void initState() {
    super.initState();
    _filterCtrl.addListener(() => setState(() {}));
    WidgetsBinding.instance.addPostFrameCallback((_) => _loadDir(''));
  }

  @override
  void dispose() {
    _filterCtrl.dispose();
    super.dispose();
  }

  Future<void> _loadDir(String path) async {
    if (!mounted) return;
    setState(() {
      _loading = true;
      _error = '';
      _blockedNewProject = null;
    });
    try {
      final res = await widget.client.listWorkspaceDirs(path: path);
      if (!mounted) return;
      _filterCtrl.clear();
      setState(() {
        _dirs = res;
        _loading = false;
      });
    } on RpcError catch (e) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = e.message.isNotEmpty ? e.message : S.of(context).folderLoadFailed;
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = S.of(context).folderLoadFailed;
      });
    }
  }

  Future<void> _selectProject(ProjectOption? proj) async {
    if (_submitting) return;
    unawaited(NomiHaptics.selection());
    setState(() {
      _submitting = true;
      _error = '';
      _blockedNewProject = null;
    });
    try {
      if (widget.sessionId != null && widget.sessionId!.isNotEmpty) {
        final updated = await widget.client.setSessionProject(
          sessionId: widget.sessionId!,
          projectId: proj?.id ?? '',
        );
        if (!mounted) return;
        widget.onSessionUpdated?.call(updated);
        Navigator.of(context).pop(
          FolderPickOutcome(project: proj, updatedSession: updated, cleared: proj == null),
        );
        return;
      }
      if (!mounted) return;
      Navigator.of(context).pop(FolderPickOutcome(project: proj, cleared: proj == null));
    } on RpcError catch (e) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _error = e.message.isNotEmpty ? e.message : S.of(context).folderLoadFailed;
        if (proj != null && widget.onCreateSessionWithProject != null) {
          _blockedNewProject = proj;
        }
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _error = S.of(context).folderLoadFailed;
      });
    }
  }

  Future<void> _selectCurrentFolder() async {
    final dirs = _dirs;
    if (dirs == null || !dirs.canSelect || dirs.currentPath.isEmpty || _submitting) return;
    unawaited(NomiHaptics.medium());
    setState(() {
      _submitting = true;
      _error = '';
      _blockedNewProject = null;
    });
    try {
      final proj = await widget.client.pickWorkspaceDir(path: dirs.currentPath);
      if (!mounted) return;
      if (widget.sessionId != null && widget.sessionId!.isNotEmpty) {
        try {
          final updated = await widget.client.setSessionProject(
            sessionId: widget.sessionId!,
            projectId: proj.id,
          );
          if (!mounted) return;
          widget.onSessionUpdated?.call(updated);
          Navigator.of(context).pop(FolderPickOutcome(project: proj, updatedSession: updated));
          return;
        } on RpcError catch (e) {
          if (!mounted) return;
          setState(() {
            _submitting = false;
            _error = e.message.isNotEmpty ? e.message : S.of(context).folderLoadFailed;
            if (widget.onCreateSessionWithProject != null) {
              _blockedNewProject = proj;
            }
          });
          return;
        }
      }
      Navigator.of(context).pop(FolderPickOutcome(project: proj));
    } on RpcError catch (e) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _error = e.message.isNotEmpty ? e.message : S.of(context).folderLoadFailed;
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _error = S.of(context).folderLoadFailed;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final dirs = _dirs;
    final q = _filterCtrl.text.trim().toLowerCase();
    final entries = (dirs?.entries ?? const <WorkspaceDirEntry>[]).where((e) {
      if (q.isEmpty) return true;
      return e.name.toLowerCase().contains(q);
    }).toList();
    final savedProjects = dirs?.projects ?? const <ProjectOption>[];
    final height = MediaQuery.sizeOf(context).height * 0.86;

    return Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: SizedBox(
        height: height,
        child: Container(
          key: const Key('folder-browser-sheet'),
          decoration: BoxDecoration(
            color: c.surface,
            borderRadius: const BorderRadius.vertical(top: Radius.circular(Radii.xl)),
            border: Border(top: BorderSide(color: c.cardBorder, width: 0.75)),
          ),
          child: SafeArea(
            top: false,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                const SizedBox(height: Space.x2_5),
                Center(
                  child: Container(
                    width: 36,
                    height: 4,
                    decoration: BoxDecoration(
                      color: c.border,
                      borderRadius: BorderRadius.circular(Radii.pill),
                    ),
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(Space.page, Space.x3, Space.x3, Space.x2),
                  child: Row(
                    children: [
                      NomiIcon(NomiIconData.deviceLaptop, size: IconSizes.md, color: c.accentText),
                      const SizedBox(width: Space.x2),
                      Expanded(child: Text(s.folderPickerTitle, style: t.headline)),
                      if (_loading || _submitting)
                        const Padding(
                          padding: EdgeInsets.only(right: Space.x2),
                          child: SizedBox(width: 16, height: 16, child: CircularProgressIndicator(strokeWidth: 2)),
                        ),
                      RoundIconButton(
                        key: const Key('folder-browser-close'),
                        icon: NomiIconData.x,
                        tooltip: s.back,
                        onPressed: () => Navigator.of(context).maybePop(),
                      ),
                    ],
                  ),
                ),
                if (savedProjects.isNotEmpty || widget.allowClear) ...[
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          s.folderSavedProjects,
                          style: t.caption.copyWith(color: c.textSecondary, fontWeight: FontWeight.w600),
                        ),
                        const SizedBox(height: Space.x1_5),
                        SingleChildScrollView(
                          scrollDirection: Axis.horizontal,
                          child: Row(
                            children: [
                              if (widget.allowClear) ...[
                                _MiniChoiceChip(
                                  key: const Key('folder-clear-project'),
                                  icon: NomiIconData.messageCircle,
                                  label: s.noProjectOption,
                                  selected: widget.currentProjectId.isEmpty,
                                  onTap: () => unawaited(_selectProject(null)),
                                ),
                                const SizedBox(width: Space.x1_5),
                              ],
                              for (var i = 0; i < savedProjects.length; i++) ...[
                                if (i > 0) const SizedBox(width: Space.x1_5),
                                _MiniChoiceChip(
                                  key: Key('folder-saved-${savedProjects[i].id}'),
                                  icon: NomiIconData.folder,
                                  label: savedProjects[i].displayName,
                                  selected: widget.currentProjectId == savedProjects[i].id,
                                  onTap: () => unawaited(_selectProject(savedProjects[i])),
                                ),
                              ],
                            ],
                          ),
                        ),
                      ],
                    ),
                  ),
                ],
                if (dirs != null && dirs.shortcuts.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                    child: SingleChildScrollView(
                      scrollDirection: Axis.horizontal,
                      child: Row(
                        children: [
                          for (var i = 0; i < dirs.shortcuts.length; i++) ...[
                            if (i > 0) const SizedBox(width: Space.x1_5),
                            _MiniChoiceChip(
                              key: Key('folder-shortcut-${dirs.shortcuts[i].name}'),
                              icon: NomiIconData.folderOpen,
                              label: dirs.shortcuts[i].name,
                              selected: dirs.currentPath == dirs.shortcuts[i].path,
                              onTap: () => unawaited(_loadDir(dirs.shortcuts[i].path)),
                            ),
                          ],
                        ],
                      ),
                    ),
                  ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                  child: Row(
                    children: [
                      Pressable(
                        onTap: (dirs != null && dirs.parentPath.isNotEmpty && !_loading)
                            ? () => unawaited(_loadDir(dirs.parentPath))
                            : () {},
                        borderRadius: BorderRadius.circular(Radii.md),
                        child: Container(
                          key: const Key('folder-up-btn'),
                          padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: Space.x2),
                          decoration: BoxDecoration(
                            color: c.surfaceMuted,
                            borderRadius: BorderRadius.circular(Radii.md),
                            border: Border.all(color: c.cardBorder, width: 0.75),
                          ),
                          child: Row(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              NomiIcon(
                                NomiIconData.chevronLeft,
                                size: IconSizes.sm,
                                color: (dirs?.parentPath.isNotEmpty == true) ? c.text : c.textTertiary,
                              ),
                              const SizedBox(width: 2),
                              Text(
                                s.folderUpLevel,
                                style: t.caption.copyWith(
                                  color: (dirs?.parentPath.isNotEmpty == true) ? c.text : c.textTertiary,
                                  fontWeight: FontWeight.w600,
                                ),
                              ),
                            ],
                          ),
                        ),
                      ),
                      const SizedBox(width: Space.x2),
                      Expanded(
                        child: Container(
                          padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: 7),
                          decoration: BoxDecoration(
                            color: c.surfaceMuted.withValues(alpha: 0.65),
                            borderRadius: BorderRadius.circular(Radii.md),
                            border: Border.all(color: c.cardBorder, width: 0.75),
                          ),
                          child: Text(
                            dirs?.displayPath.isNotEmpty == true ? dirs!.displayPath : '…',
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: t.mono.copyWith(fontSize: 12.5, color: c.text),
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                  child: Container(
                    padding: const EdgeInsets.symmetric(horizontal: Space.x3),
                    decoration: BoxDecoration(
                      color: c.surfaceMuted,
                      borderRadius: BorderRadius.circular(Radii.md),
                      border: Border.all(color: c.cardBorder, width: 0.75),
                    ),
                    child: Row(
                      children: [
                        NomiIcon(NomiIconData.search, size: IconSizes.sm, color: c.textTertiary),
                        const SizedBox(width: Space.x2),
                        Expanded(
                          child: TextField(
                            key: const Key('folder-filter-field'),
                            controller: _filterCtrl,
                            style: t.callout,
                            decoration: InputDecoration(
                              hintText: s.folderSearchHint,
                              hintStyle: t.callout.copyWith(color: c.textTertiary),
                              border: InputBorder.none,
                              isDense: true,
                              contentPadding: const EdgeInsets.symmetric(vertical: 9),
                            ),
                          ),
                        ),
                        if (_filterCtrl.text.isNotEmpty)
                          GestureDetector(
                            onTap: _filterCtrl.clear,
                            child: NomiIcon(NomiIconData.x, size: IconSizes.xs, color: c.textTertiary),
                          ),
                      ],
                    ),
                  ),
                ),
                if (_error.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: [
                        Notice(text: _error, danger: true),
                        if (_blockedNewProject != null && widget.onCreateSessionWithProject != null) ...[
                          const SizedBox(height: Space.x1_5),
                          OutlinedButton.icon(
                            key: const Key('folder-create-session-fallback'),
                            onPressed: () {
                              final proj = _blockedNewProject!;
                              Navigator.of(context).pop();
                              widget.onCreateSessionWithProject!(proj);
                            },
                            icon: NomiIcon(NomiIconData.messagePlus, size: IconSizes.sm, color: c.accentText),
                            label: Text(s.folderCreateNewSession),
                          ),
                        ],
                      ],
                    ),
                  ),
                Expanded(
                  child: _loading && dirs == null
                      ? const Center(child: CircularProgressIndicator())
                      : entries.isEmpty
                          ? Center(
                              child: Text(
                                s.folderEmpty,
                                style: t.footnote.copyWith(color: c.textSecondary),
                              ),
                            )
                          : ListView.separated(
                              padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x3),
                              itemCount: entries.length,
                              separatorBuilder: (_, _) => const SizedBox(height: Space.x1_5),
                              itemBuilder: (context, idx) {
                                final e = entries[idx];
                                return Pressable(
                                  onTap: _loading ? () {} : () => unawaited(_loadDir(e.path)),
                                  borderRadius: BorderRadius.circular(Radii.md),
                                  child: Container(
                                    key: Key('folder-entry-${e.name}'),
                                    padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2_5),
                                    decoration: BoxDecoration(
                                      color: c.surfaceMuted.withValues(alpha: 0.55),
                                      borderRadius: BorderRadius.circular(Radii.md),
                                      border: Border.all(color: c.cardBorder, width: 0.75),
                                    ),
                                    child: Row(
                                      children: [
                                        NomiIcon(
                                          e.isGit ? NomiIconData.gitBranch : NomiIconData.folder,
                                          size: IconSizes.md,
                                          color: e.isGit ? c.accentText : c.textSecondary,
                                        ),
                                        const SizedBox(width: Space.x2_5),
                                        Expanded(
                                          child: Text(
                                            e.name,
                                            maxLines: 1,
                                            overflow: TextOverflow.ellipsis,
                                            style: t.body.copyWith(fontSize: 14, fontWeight: FontWeight.w500),
                                          ),
                                        ),
                                        if (e.isSavedProject) ...[
                                          Container(
                                            padding: const EdgeInsets.symmetric(horizontal: Space.x1_5, vertical: 2),
                                            decoration: BoxDecoration(
                                              color: c.accentSoft,
                                              borderRadius: BorderRadius.circular(Radii.pill),
                                            ),
                                            child: Text(
                                              s.folderAddedBadge,
                                              style: t.caption.copyWith(
                                                color: c.accentText,
                                                fontSize: 10.5,
                                                fontWeight: FontWeight.w600,
                                              ),
                                            ),
                                          ),
                                          const SizedBox(width: Space.x1_5),
                                        ],
                                        NomiIcon(NomiIconData.chevronRight, size: IconSizes.sm, color: c.textTertiary),
                                      ],
                                    ),
                                  ),
                                );
                              },
                            ),
                ),
                Container(
                  padding: const EdgeInsets.fromLTRB(Space.page, Space.x2_5, Space.page, Space.x3),
                  decoration: BoxDecoration(
                    color: c.surfaceMuted,
                    border: Border(top: BorderSide(color: c.cardBorder, width: 0.75)),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      if (dirs != null && !dirs.canSelect)
                        Padding(
                          padding: const EdgeInsets.only(bottom: Space.x2),
                          child: Text(
                            dirs.selectReason.isNotEmpty ? dirs.selectReason : s.folderSelectPrompt,
                            style: t.caption.copyWith(color: c.textSecondary),
                          ),
                        ),
                      FilledButton(
                        key: const Key('folder-confirm-select'),
                        onPressed: (dirs != null && dirs.canSelect && !_submitting && !_loading)
                            ? () => unawaited(_selectCurrentFolder())
                            : null,
                        child: Text(
                          (dirs != null && dirs.canSelect && dirs.currentFolderName.isNotEmpty)
                              ? s.folderSelectCurrent(dirs.currentFolderName)
                              : s.folderSelectPrompt,
                        ),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _MiniChoiceChip extends StatelessWidget {
  const _MiniChoiceChip({
    super.key,
    required this.icon,
    required this.label,
    required this.selected,
    required this.onTap,
  });

  final NomiIconData icon;
  final String label;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Pressable(
      onTap: onTap,
      borderRadius: BorderRadius.circular(Radii.pill),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: Space.x1_5),
        decoration: BoxDecoration(
          color: selected ? c.accentSoft : c.surfaceMuted,
          borderRadius: BorderRadius.circular(Radii.pill),
          border: Border.all(color: selected ? c.accent : c.cardBorder, width: 0.75),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            NomiIcon(icon, size: IconSizes.xs, color: selected ? c.accentText : c.textSecondary),
            const SizedBox(width: 5),
            Text(
              label,
              style: t.caption.copyWith(
                color: selected ? c.accentText : c.text,
                fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
              ),
            ),
          ],
        ),
      ),
    );
  }
}
