import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/errors.dart';
import '../core/models.dart';
import '../core/session_stream.dart';
import 'chrome.dart';
import 'folder_browser_sheet.dart';
import 'icons.dart';
import 'scope.dart';
import 'session_screen.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// Opens a bottom sheet to switch the current session's backend runtime (and bind a project if needed).
Future<bool> showSwitchRuntimeSheet(
  BuildContext context, {
  required SessionSummary summary,
  SessionStream? stream,
}) async {
  final s = S.of(context);
  final result = await showModalBottomSheet<Object?>(
    context: context,
    backgroundColor: Colors.transparent,
    barrierColor: context.colors.text.withValues(alpha: 0.35),
    isScrollControlled: true,
    builder: (_) => _RuntimePickerSheet(
      sheetKey: const Key('runtime-switch-sheet'),
      sessionId: summary.id,
      initialBackend: summary.backend,
    ),
  );
  if (result == 'not_found' && context.mounted) {
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(s.runtimeNeedsDesktopUpgrade)));
    return false;
  }
  if (result is SessionSummary && context.mounted) {
    if (stream != null) {
      stream.summary = result;
      stream.changed.notify();
    }
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(s.runtimeSwitchedNotice)));
    return true;
  }
  return false;
}

/// Opens a bottom sheet to pick a runtime and project to create a new session;
/// falls back to [ComingSoonScreen] when talking to an older desktop without `sessions.runtimes`.
Future<void> showNewSessionSheet(BuildContext context) async {
  final s = S.of(context);
  final result = await showModalBottomSheet<Object?>(
    context: context,
    backgroundColor: Colors.transparent,
    barrierColor: context.colors.text.withValues(alpha: 0.35),
    isScrollControlled: true,
    builder: (_) => const _RuntimePickerSheet(
      sheetKey: Key('new-session-sheet'),
    ),
  );
  if (!context.mounted) return;
  if (result == 'not_found') {
    await push(
      context,
      ComingSoonScreen(
        title: s.newSession,
        icon: NomiIconData.messagePlus,
        body: s.newSessionSoon,
      ),
    );
    return;
  }
  if (result is SessionSummary) {
    await push(context, SessionScreen(summary: result));
  }
}

class _RuntimePickerSheet extends StatefulWidget {
  const _RuntimePickerSheet({
    required this.sheetKey,
    this.sessionId,
    this.initialBackend = '',
  });
  final Key sheetKey;
  final String? sessionId;
  final String initialBackend;

  bool get isCreate => sessionId == null || sessionId!.isEmpty;

  @override
  State<_RuntimePickerSheet> createState() => _RuntimePickerSheetState();
}

class _RuntimePickerSheetState extends State<_RuntimePickerSheet> {
  final _title = TextEditingController();
  bool _loading = true;
  bool _submitting = false;
  String _error = '';
  SessionRuntimes? _info;
  String _selectedBackend = 'api';
  String _selectedProject = '';
  final List<ProjectOption> _extraProjects = [];

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) => _load());
  }

  @override
  void dispose() {
    _title.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    if (!mounted) return;
    final client = AppScope.of(context).client;
    final s = S.of(context);
    setState(() {
      _loading = true;
      _error = '';
    });
    try {
      final info = await client.getSessionRuntimes(widget.sessionId);
      if (!mounted) return;
      final cur = info.current.isNotEmpty
          ? info.current
          : (widget.initialBackend.isNotEmpty ? widget.initialBackend : 'api');
      final firstAvailable = info.runtimes.where((r) => r.available).firstOrNull?.id;
      final selectedBackend = info.runtimes.any((r) => r.id == cur) ? cur : (firstAvailable ?? cur);
      final selectedOpt = info.runtimes.where((r) => r.id == selectedBackend).firstOrNull;
      final mustPickProject = !widget.isCreate || (selectedOpt?.requiresProject == true);
      setState(() {
        _info = info;
        _selectedBackend = selectedBackend;
        _selectedProject = info.projectId.isNotEmpty
            ? info.projectId
            : (mustPickProject && info.projects.isNotEmpty ? info.projects.first.id : '');
        _loading = false;
      });
    } on RpcError catch (e) {
      if (!mounted) return;
      if (e.code == 'NOT_FOUND') {
        Navigator.of(context).pop('not_found');
        return;
      }
      setState(() {
        _loading = false;
        _error = e.message.isNotEmpty ? e.message : s.runtimeLoadFailed;
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = s.runtimeLoadFailed;
      });
    }
  }

  RuntimeOption? get _selectedOption {
    final info = _info;
    if (info == null) return null;
    for (final r in info.runtimes) {
      if (r.id == _selectedBackend) return r;
    }
    return null;
  }

  Future<void> _submit() async {
    final info = _info;
    if (info == null || _submitting) return;
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final opt = _selectedOption;
    final proj = (opt?.requiresProject == true && info.projectId.isEmpty)
        ? _selectedProject
        : (info.projectId.isNotEmpty ? info.projectId : _selectedProject);
    setState(() {
      _submitting = true;
      _error = '';
    });
    try {
      final SessionSummary res;
      if (widget.isCreate) {
        res = await client.createSession(
          backend: _selectedBackend,
          projectId: _selectedProject.isEmpty ? null : _selectedProject,
          title: _title.text.trim(),
        );
      } else {
        res = await client.switchRuntime(
          widget.sessionId!,
          backend: _selectedBackend,
          projectId: proj.isEmpty ? null : proj,
        );
      }
      if (!mounted) return;
      Navigator.of(context).pop(res);
    } on Object catch (e) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _error = s.sendError(e);
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final info = _info;
    final opt = _selectedOption;
    final projects = info == null
        ? const <ProjectOption>[]
        : <ProjectOption>[
            ..._extraProjects.where((e) => !info.projects.any((p) => p.id == e.id)),
            ...info.projects,
          ];
    final needsProject = info != null && (opt?.requiresProject == true) && info.projectId.isEmpty;
    final showProjects = info != null && (needsProject || widget.isCreate);
    final hasValidProject = !needsProject || _selectedProject.isNotEmpty;
    final isChanged = widget.isCreate ||
        (info != null && (_selectedBackend != info.current || (needsProject && _selectedProject.isNotEmpty)));
    final canConfirm = info != null &&
        !_loading &&
        !_submitting &&
        info.canSwitch &&
        (opt?.available == true) &&
        hasValidProject &&
        isChanged;

    final maxHeight = MediaQuery.sizeOf(context).height * 0.82;
    return SafeArea(
      top: false,
      child: Container(
        key: widget.sheetKey,
        margin: EdgeInsets.fromLTRB(
          Space.x3,
          0,
          Space.x3,
          Space.x3 + MediaQuery.viewInsetsOf(context).bottom,
        ),
        constraints: BoxConstraints(maxHeight: maxHeight),
        padding: const EdgeInsets.fromLTRB(Space.x4, Space.x3, Space.x4, Space.x4),
        decoration: BoxDecoration(
          color: c.surface,
          borderRadius: BorderRadius.circular(Radii.xl),
          border: Border.all(color: c.cardBorder, width: 0.75),
          boxShadow: c.cardShadow,
        ),
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  RoundIconButton(
                    key: const Key('runtime-sheet-close'),
                    icon: NomiIconData.x,
                    tooltip: s.back,
                    onPressed: () => Navigator.of(context).maybePop(),
                  ),
                  const SizedBox(width: Space.x3),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          widget.isCreate ? s.newSession : s.switchRuntimeTitle,
                          style: t.headline,
                        ),
                        const SizedBox(height: 2),
                        Text(
                          widget.isCreate ? s.newSessionSub : s.switchRuntimeSub,
                          style: t.footnote,
                        ),
                      ],
                    ),
                  ),
                ],
              ),
              const SizedBox(height: Space.x4),
              if (_loading)
                Padding(
                  padding: const EdgeInsets.symmetric(vertical: Space.x6),
                  child: Row(
                    mainAxisAlignment: MainAxisAlignment.center,
                    children: [
                      SizedBox(
                        width: 16,
                        height: 16,
                        child: CircularProgressIndicator(strokeWidth: 2, color: c.accent),
                      ),
                      const SizedBox(width: Space.x3),
                      Text(s.runtimeLoading, style: t.footnote),
                    ],
                  ),
                )
              else if (info != null) ...[
                if (widget.isCreate) ...[
                  TextField(
                    key: const Key('new-session-title'),
                    controller: _title,
                    textInputAction: TextInputAction.done,
                    decoration: InputDecoration(
                      hintText: s.runtimeSessionTitleHint,
                      isDense: true,
                      filled: true,
                      fillColor: c.surfaceMuted,
                      border: OutlineInputBorder(
                        borderRadius: BorderRadius.circular(Radii.md),
                        borderSide: BorderSide(color: c.border),
                      ),
                      enabledBorder: OutlineInputBorder(
                        borderRadius: BorderRadius.circular(Radii.md),
                        borderSide: BorderSide(color: c.border),
                      ),
                    ),
                  ),
                  const SizedBox(height: Space.x3),
                ],
                if (!info.canSwitch && info.lockReason.isNotEmpty) ...[
                  Notice(text: info.lockReason, danger: true),
                  const SizedBox(height: Space.x3),
                ],
                for (final r in info.runtimes) ...[
                  _RuntimeRow(
                    option: r,
                    selected: _selectedBackend == r.id,
                    isCurrent: !widget.isCreate && r.id == info.current,
                    enabled: info.canSwitch && r.available && !_submitting,
                    onTap: () => setState(() {
                      _selectedBackend = r.id;
                      if (r.requiresProject && _selectedProject.isEmpty && info.projects.isNotEmpty) {
                        _selectedProject = info.projects.first.id;
                      }
                    }),
                  ),
                  const SizedBox(height: Space.x2),
                ],
                if (showProjects) ...[
                  const SizedBox(height: Space.x2),
                  Row(
                    children: [
                      Expanded(
                        child: Text(
                          s.runtimeProjectTitle,
                          style: t.caption.copyWith(fontWeight: FontWeight.w600, color: c.textSecondary),
                        ),
                      ),
                      Pressable(
                        onTap: _submitting
                            ? () {}
                            : () async {
                                final outcome = await showFolderBrowserSheet(
                                  context,
                                  client: AppScope.of(context).client,
                                  currentProjectId: _selectedProject,
                                );
                                if (!mounted || outcome?.project == null) return;
                                final p = outcome!.project!;
                                setState(() {
                                  _extraProjects.removeWhere((x) => x.id == p.id);
                                  _extraProjects.insert(0, p);
                                  _selectedProject = p.id;
                                });
                              },
                        borderRadius: BorderRadius.circular(Radii.pill),
                        child: Container(
                          key: const Key('runtime-browse-folder-btn'),
                          padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: 5),
                          decoration: BoxDecoration(
                            color: c.accentSoft,
                            borderRadius: BorderRadius.circular(Radii.pill),
                            border: Border.all(color: c.accent.withValues(alpha: 0.4), width: 0.75),
                          ),
                          child: Row(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              NomiIcon(NomiIconData.folderOpen, size: 13, color: c.accentText),
                              const SizedBox(width: 4),
                              Text(
                                s.folderBrowseComputer,
                                style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
                              ),
                            ],
                          ),
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: Space.x2),
                  if (!needsProject && projects.isNotEmpty) ...[
                    _NoProjectRow(
                      selected: _selectedProject.isEmpty,
                      onTap: _submitting ? null : () => setState(() => _selectedProject = ''),
                    ),
                    const SizedBox(height: Space.x2),
                  ],
                  if (projects.isEmpty)
                    Notice(key: const Key('runtime-no-project'), text: s.bindFolderToUseCli)
                  else
                    for (final p in projects) ...[
                      _ProjectRow(
                        project: p,
                        selected: _selectedProject == p.id,
                        onTap: _submitting ? null : () => setState(() => _selectedProject = p.id),
                      ),
                      const SizedBox(height: Space.x2),
                    ],
                ],
              ],
              if (_error.isNotEmpty) ...[
                const SizedBox(height: Space.x2),
                Notice(key: const Key('runtime-sheet-error'), text: _error, danger: true),
              ],
              const SizedBox(height: Space.x3),
              SizedBox(
                width: double.infinity,
                child: FilledButton(
                  key: const Key('runtime-confirm'),
                  onPressed: canConfirm ? _submit : null,
                  child: _submitting
                      ? SizedBox(
                          width: 18,
                          height: 18,
                          child: CircularProgressIndicator(strokeWidth: 2, color: c.onAccent),
                        )
                      : Text(widget.isCreate ? s.runtimeConfirmCreate : s.runtimeConfirmSwitch),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _RuntimeRow extends StatelessWidget {
  const _RuntimeRow({
    required this.option,
    required this.selected,
    required this.isCurrent,
    required this.enabled,
    required this.onTap,
  });
  final RuntimeOption option;
  final bool selected;
  final bool isCurrent;
  final bool enabled;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final s = S.of(context);
    final label = backendName(option.id).isNotEmpty ? backendName(option.id) : option.id;
    final sub = option.lockedReason.isNotEmpty
        ? option.lockedReason
        : (isCurrent ? s.runtimeCurrent : option.detail);
    return Opacity(
      opacity: enabled || isCurrent ? 1 : 0.55,
      child: Material(
        color: selected ? c.accentSoft : c.surfaceMuted,
        borderRadius: BorderRadius.circular(Radii.md),
        child: InkWell(
          key: Key('runtime-option-${option.id}'),
          onTap: enabled ? onTap : null,
          borderRadius: BorderRadius.circular(Radii.md),
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2),
            decoration: BoxDecoration(
              borderRadius: BorderRadius.circular(Radii.md),
              border: Border.all(color: selected ? c.accent : c.border),
            ),
            child: Row(
              children: [
                AgentIcon(
                  backend: option.id,
                  fallback: NomiIconData.robot,
                  size: 36,
                ),
                const SizedBox(width: Space.x3),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(label, style: t.bodyStrong),
                      if (sub.isNotEmpty) ...[
                        const SizedBox(height: 2),
                        Text(
                          sub,
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: t.caption.copyWith(color: option.lockedReason.isNotEmpty ? c.danger : c.textSecondary),
                        ),
                      ],
                    ],
                  ),
                ),
                if (selected) NomiIcon(NomiIconData.circleCheck, color: c.accent, size: IconSizes.lg),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _ProjectRow extends StatelessWidget {
  const _ProjectRow({required this.project, required this.selected, required this.onTap});
  final ProjectOption project;
  final bool selected;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Material(
      color: selected ? c.accentSoft : c.surfaceMuted,
      borderRadius: BorderRadius.circular(Radii.md),
      child: InkWell(
        key: Key('project-option-${project.id}'),
        onTap: onTap,
        borderRadius: BorderRadius.circular(Radii.md),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2),
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(Radii.md),
            border: Border.all(color: selected ? c.accent : c.border),
          ),
          child: Row(
            children: [
              NomiIcon(NomiIconData.folder, size: IconSizes.md, color: selected ? c.accentText : c.textSecondary),
              const SizedBox(width: Space.x3),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(project.displayName, maxLines: 1, overflow: TextOverflow.ellipsis, style: t.bodyStrong),
                    if (project.folder.isNotEmpty && project.folder != project.displayName) ...[
                      const SizedBox(height: 1),
                      Text(project.folder, maxLines: 1, overflow: TextOverflow.ellipsis, style: t.caption),
                    ],
                  ],
                ),
              ),
              if (selected) NomiIcon(NomiIconData.check, color: c.accent, size: IconSizes.md, strokeWidth: 2.0),
            ],
          ),
        ),
      ),
    );
  }
}

class _NoProjectRow extends StatelessWidget {
  const _NoProjectRow({required this.selected, required this.onTap});
  final bool selected;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final s = S.of(context);
    return Material(
      color: selected ? c.accentSoft : c.surfaceMuted,
      borderRadius: BorderRadius.circular(Radii.md),
      child: InkWell(
        key: const Key('project-option-none'),
        onTap: onTap,
        borderRadius: BorderRadius.circular(Radii.md),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2),
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(Radii.md),
            border: Border.all(color: selected ? c.accent : c.border),
          ),
          child: Row(
            children: [
              NomiIcon(NomiIconData.messageCircle, size: IconSizes.md, color: selected ? c.accentText : c.textSecondary),
              const SizedBox(width: Space.x3),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(s.noProjectOption, maxLines: 1, overflow: TextOverflow.ellipsis, style: t.bodyStrong),
                    const SizedBox(height: 1),
                    Text(s.noProjectOptionSub, maxLines: 1, overflow: TextOverflow.ellipsis, style: t.caption),
                  ],
                ),
              ),
              if (selected) NomiIcon(NomiIconData.check, color: c.accent, size: IconSizes.md, strokeWidth: 2.0),
            ],
          ),
        ),
      ),
    );
  }
}
