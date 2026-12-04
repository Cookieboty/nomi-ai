import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/errors.dart';
import '../core/models.dart';
import '../core/session_stream.dart';
import 'chrome.dart';
import 'folder_browser_sheet.dart';
import 'haptics.dart';
import 'icons.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

const subscriptionQuotaBackends = {'antigravity', 'claude', 'codex', 'grok'};

bool supportsSubscriptionQuota(String backend) => subscriptionQuotaBackends.contains(backend);

/// 打开一体化的《底座 · 文件夹 · 供应商 · 模型 · 思考深度》工作台抽屉。
Future<void> showModelSheet(
  BuildContext context, {
  required NomiClient client,
  required String sessionId,
  SessionModelState? initialState,
  SessionSummary? summary,
  SessionStream? stream,
  ValueChanged<SessionModelState>? onChanged,
  VoidCallback? onProjectChanged,
  ValueChanged<SessionSummary>? onCreatedSession,
}) async {
  await showModalBottomSheet<void>(
    context: context,
    backgroundColor: Colors.transparent,
    barrierColor: context.colors.text.withValues(alpha: 0.35),
    isScrollControlled: true,
    builder: (_) => _ModelSelectorSheet(
      client: client,
      sessionId: sessionId,
      initialState: initialState,
      summary: summary,
      stream: stream,
      onChanged: onChanged,
      onProjectChanged: onProjectChanged,
      onCreatedSession: onCreatedSession,
    ),
  );
}

/// 打开全局账号与订阅额度抽屉（Antigravity / Claude / Codex / Grok）。
Future<void> showQuotaSheet(
  BuildContext context, {
  required NomiClient client,
  String? focusBackend,
}) async {
  await showModalBottomSheet<void>(
    context: context,
    backgroundColor: Colors.transparent,
    barrierColor: context.colors.text.withValues(alpha: 0.35),
    isScrollControlled: true,
    builder: (_) => _QuotaSheet(
      client: client,
      focusBackend: focusBackend,
    ),
  );
}

class _ProviderGroup {
  _ProviderGroup({required this.id, required this.name});
  final String id;
  final String name;
  final List<ModelOption> models = [];
}

class _ModelSelectorSheet extends StatefulWidget {
  const _ModelSelectorSheet({
    required this.client,
    required this.sessionId,
    this.initialState,
    this.summary,
    this.stream,
    this.onChanged,
    this.onProjectChanged,
    this.onCreatedSession,
  });

  final NomiClient client;
  final String sessionId;
  final SessionModelState? initialState;
  final SessionSummary? summary;
  final SessionStream? stream;
  final ValueChanged<SessionModelState>? onChanged;
  final VoidCallback? onProjectChanged;
  final ValueChanged<SessionSummary>? onCreatedSession;

  @override
  State<_ModelSelectorSheet> createState() => _ModelSelectorSheetState();
}

class _ModelSelectorSheetState extends State<_ModelSelectorSheet> {
  static final Map<String, int> _lastAutoRefreshAt = {};

  final _searchCtrl = TextEditingController();
  bool _loading = true;
  bool _updating = false;
  bool _refreshingQuota = false;
  String _error = '';

  SessionRuntimes? _runtimes;
  String _sessionBackend = '';
  String _previewBackend = '';
  String _selectedProjectId = '';
  String _selectedProjectName = '';
  String? _selectedProviderId;
  SessionModelCatalog? _catalog;
  QuotaEntry? _quotaEntry;
  String _quotaNotice = '';

  @override
  void initState() {
    super.initState();
    _sessionBackend = widget.initialState?.backend.isNotEmpty == true
        ? widget.initialState!.backend
        : (widget.summary?.backend ?? '');
    _previewBackend = _sessionBackend;
    _selectedProjectId = widget.summary?.projectId ?? '';
    _selectedProjectName = widget.summary?.projectName ?? '';
    _searchCtrl.addListener(() => setState(() {}));
    WidgetsBinding.instance.addPostFrameCallback((_) => _initLoad());
  }

  @override
  void dispose() {
    _searchCtrl.dispose();
    super.dispose();
  }

  Future<void> _initLoad() async {
    await Future.wait([
      _loadRuntimes(),
      _loadCatalog(backendOverride: _previewBackend),
    ]);
  }

  Future<void> _loadRuntimes() async {
    try {
      final rt = await widget.client.getSessionRuntimes(widget.sessionId);
      if (!mounted) return;
      final projId = rt.projectId.isNotEmpty ? rt.projectId : _selectedProjectId;
      var projName = _selectedProjectName;
      if (projId.isNotEmpty) {
        final hit = rt.projects.where((p) => p.id == projId).firstOrNull;
        if (hit != null && hit.displayName.isNotEmpty) {
          projName = hit.displayName;
        }
      }
      setState(() {
        _runtimes = rt;
        if (rt.current.isNotEmpty) {
          if (_sessionBackend.isEmpty) _sessionBackend = rt.current;
          if (_previewBackend.isEmpty) _previewBackend = rt.current;
        }
        _selectedProjectId = projId;
        _selectedProjectName = projName;
      });
    } on Object {
      // Optional on older hosts or stubbed tests that do not handle sessions.runtimes.
    }
  }

  bool get _isPreviewingOtherRuntime =>
      _previewBackend.isNotEmpty && _sessionBackend.isNotEmpty && _previewBackend != _sessionBackend;

  RuntimeOption? get _previewRuntimeOption {
    final rt = _runtimes;
    if (rt == null || _previewBackend.isEmpty) return null;
    for (final r in rt.runtimes) {
      if (r.id == _previewBackend) return r;
    }
    return null;
  }

  Future<void> _loadCatalog({
    String? backendOverride,
    String? previewSource,
    bool refresh = false,
    bool resetProvider = false,
  }) async {
    if (!mounted) return;
    setState(() {
      _loading = true;
      _error = '';
      if (resetProvider) _selectedProviderId = null;
    });
    final targetBackend = (backendOverride != null && backendOverride.isNotEmpty)
        ? backendOverride
        : _previewBackend;
    final useSessionScope = targetBackend.isEmpty ||
        _sessionBackend.isEmpty ||
        targetBackend == _sessionBackend;

    try {
      final cat = await widget.client.getSessionModelCatalog(
        sessionId: useSessionScope ? widget.sessionId : null,
        backend: useSessionScope ? null : targetBackend,
        source: previewSource,
        refresh: refresh,
      );
      if (!mounted) return;
      final resolvedBackend = cat.state.backend.isNotEmpty ? cat.state.backend : targetBackend;
      if (useSessionScope && resolvedBackend.isNotEmpty) {
        _sessionBackend = resolvedBackend;
        if (_previewBackend.isEmpty) _previewBackend = resolvedBackend;
      }
      final groups = _buildProviderGroups(cat.models);
      String? nextProvider = _selectedProviderId;
      if (nextProvider == null ||
          (nextProvider != '__all__' && !groups.any((g) => g.id == nextProvider))) {
        final activeOpt = _activeModelOption(cat);
        if (activeOpt != null && groups.any((g) => g.id == activeOpt.effectiveProviderId)) {
          nextProvider = activeOpt.effectiveProviderId;
        } else if (groups.isNotEmpty) {
          nextProvider = groups.first.id;
        } else {
          nextProvider = '__all__';
        }
      }
      setState(() {
        _catalog = cat;
        _selectedProviderId = nextProvider;
        _loading = false;
      });
      if (useSessionScope) {
        widget.onChanged?.call(cat.state);
      }
      if (supportsSubscriptionQuota(resolvedBackend) && cat.state.source != 'thirdParty') {
        unawaited(_loadBackendQuota(resolvedBackend));
      } else if (_quotaEntry != null) {
        setState(() => _quotaEntry = null);
      }
    } on RpcError catch (e) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = e.message.isNotEmpty ? e.message : e.code;
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = S.of(context).runtimeLoadFailed;
      });
    }
  }

  Future<void> _loadBackendQuota(String backend) async {
    try {
      final list = await widget.client.listQuotas();
      if (!mounted) return;
      final hit = list.where((e) => e.id == backend).firstOrNull;
      setState(() => _quotaEntry = hit);

      final nowMs = DateTime.now().millisecondsSinceEpoch;
      final stale = hit == null ||
          hit.updatedAtMs == null ||
          (nowMs - hit.updatedAtMs! > 5 * 60 * 1000);
      final lastAuto = _lastAutoRefreshAt[backend] ?? 0;
      if (stale && nowMs - lastAuto >= 60 * 1000) {
        _lastAutoRefreshAt[backend] = nowMs;
        await _refreshBackendQuota(backend);
      }
    } on Object {
      // Optional on older hosts.
    }
  }

  Future<void> _refreshBackendQuota(String backend) async {
    if (_refreshingQuota || !mounted) return;
    setState(() {
      _refreshingQuota = true;
      _quotaNotice = '';
    });
    try {
      final rep = await widget.client.refreshQuota(tool: backend);
      if (!mounted) return;
      final hit = rep.entries.where((e) => e.id == backend).firstOrNull;
      final tr = rep.tools[backend];
      var notice = '';
      if (tr != null && tr.state == 'throttled') {
        notice = S.of(context).quotaThrottled(tr.retryInSec);
      } else if (tr != null && tr.state == 'auth' && tr.reason == 'not-signed-in') {
        notice = S.of(context).localNotSignedIn;
      }
      setState(() {
        _quotaEntry = hit ?? _quotaEntry;
        _quotaNotice = notice;
        _refreshingQuota = false;
      });
    } on Object {
      if (mounted) setState(() => _refreshingQuota = false);
    }
  }

  Future<bool> _pickFolder({bool applyToSessionIfSameBackend = true}) async {
    final targetBackend = _previewBackend.isNotEmpty ? _previewBackend : _sessionBackend;
    final allowClear = targetBackend == 'api';
    final outcome = await showFolderBrowserSheet(
      context,
      client: widget.client,
      sessionId: applyToSessionIfSameBackend ? widget.sessionId : null,
      currentProjectId: _selectedProjectId,
      allowClear: allowClear,
      onSessionUpdated: (sum) {
        if (widget.stream != null) {
          widget.stream!.summary = sum;
          widget.stream!.changed.notify();
        }
        widget.onProjectChanged?.call();
      },
      onCreateSessionWithProject: (proj) async {
        final created = await widget.client.createSession(
          backend: targetBackend.isNotEmpty ? targetBackend : 'api',
          projectId: proj.id,
        );
        if (!mounted) return;
        Navigator.of(context).pop();
        widget.onCreatedSession?.call(created);
      },
    );
    if (!mounted || outcome == null) return false;
    setState(() {
      if (outcome.cleared) {
        _selectedProjectId = '';
        _selectedProjectName = '';
      } else if (outcome.project != null) {
        _selectedProjectId = outcome.project!.id;
        _selectedProjectName = outcome.project!.displayName;
      } else if (outcome.updatedSession != null) {
        _selectedProjectId = outcome.updatedSession!.projectId;
        _selectedProjectName = outcome.updatedSession!.projectName;
      }
    });
    if (outcome.updatedSession != null) {
      unawaited(_loadRuntimes());
      unawaited(_loadCatalog(backendOverride: _previewBackend));
    }
    return outcome.project != null || outcome.updatedSession != null;
  }

  Future<void> _switchRuntimeOnly() async {
    if (_updating || !_isPreviewingOtherRuntime) return;
    final rtOpt = _previewRuntimeOption;
    if (rtOpt != null && rtOpt.requiresProject && _selectedProjectId.isEmpty) {
      final picked = await _pickFolder(applyToSessionIfSameBackend: false);
      if (!picked || _selectedProjectId.isEmpty || !mounted) return;
    }
    unawaited(NomiHaptics.selection());
    setState(() {
      _updating = true;
      _error = '';
    });
    try {
      final sum = await widget.client.switchRuntime(
        widget.sessionId,
        backend: _previewBackend,
        projectId: _selectedProjectId.isEmpty ? null : _selectedProjectId,
      );
      if (!mounted) return;
      if (widget.stream != null) {
        widget.stream!.summary = sum;
        widget.stream!.changed.notify();
      }
      _sessionBackend = sum.backend.isNotEmpty ? sum.backend : _previewBackend;
      if (sum.projectId.isNotEmpty) {
        _selectedProjectId = sum.projectId;
        _selectedProjectName = sum.projectName;
      }
      setState(() => _updating = false);
      widget.onProjectChanged?.call();
      unawaited(_loadRuntimes());
      await _loadCatalog(backendOverride: _sessionBackend);
    } on RpcError catch (e) {
      if (!mounted) return;
      setState(() {
        _updating = false;
        _error = e.message.isNotEmpty ? e.message : e.code;
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _updating = false;
        _error = S.of(context).runtimeLoadFailed;
      });
    }
  }

  Future<void> _applyUpdate({
    String? source,
    String? model,
    String? effort,
    String? accountId,
  }) async {
    if (_updating) return;
    final targetBackend = _previewBackend.isNotEmpty
        ? _previewBackend
        : (_catalog?.state.backend ?? widget.initialState?.backend ?? _sessionBackend);
    final switchingBackend = _sessionBackend.isNotEmpty &&
        targetBackend.isNotEmpty &&
        targetBackend != _sessionBackend;

    if (switchingBackend) {
      final rtOpt = _previewRuntimeOption;
      if (rtOpt != null && rtOpt.requiresProject && _selectedProjectId.isEmpty) {
        final picked = await _pickFolder(applyToSessionIfSameBackend: false);
        if (!picked || _selectedProjectId.isEmpty || !mounted) return;
      }
    }

    unawaited(NomiHaptics.selection());
    setState(() {
      _updating = true;
      _error = '';
    });
    try {
      final st = await widget.client.setSessionModel(
        sessionId: widget.sessionId,
        backend: targetBackend,
        source: source,
        model: model,
        effort: effort,
        accountId: accountId,
        projectId: _selectedProjectId.isNotEmpty ? _selectedProjectId : null,
      );
      if (!mounted) return;
      if (st.backend.isNotEmpty) {
        _sessionBackend = st.backend;
        _previewBackend = st.backend;
      } else if (targetBackend.isNotEmpty) {
        _sessionBackend = targetBackend;
      }
      final refreshed = await widget.client.getSessionModelCatalog(sessionId: widget.sessionId);
      if (!mounted) return;
      setState(() {
        _catalog = refreshed;
        _updating = false;
      });
      widget.onChanged?.call(st);
      if (switchingBackend) {
        unawaited(_loadRuntimes());
        widget.onProjectChanged?.call();
      }
      if (supportsSubscriptionQuota(refreshed.state.backend) && refreshed.state.source != 'thirdParty') {
        unawaited(_loadBackendQuota(refreshed.state.backend));
      } else {
        setState(() => _quotaEntry = null);
      }
    } on RpcError catch (e) {
      if (!mounted) return;
      setState(() {
        _updating = false;
        _error = e.message.isNotEmpty ? e.message : e.code;
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _updating = false;
        _error = S.of(context).runtimeLoadFailed;
      });
    }
  }

  String _sourceLabel(S s, String src) {
    switch (src) {
      case 'official':
        return s.sourceOfficial;
      case 'local':
        return s.sourceLocal;
      case 'thirdParty':
        return s.sourceThirdParty;
      default:
        return src;
    }
  }

  List<_ProviderGroup> _buildProviderGroups(List<ModelOption> models) {
    final map = <String, _ProviderGroup>{};
    final ordered = <_ProviderGroup>[];
    for (final m in models) {
      final pid = m.effectiveProviderId;
      final existing = map[pid];
      if (existing != null) {
        existing.models.add(m);
      } else {
        final g = _ProviderGroup(
          id: pid,
          name: m.effectiveProviderName,
        );
        g.models.add(m);
        map[pid] = g;
        ordered.add(g);
      }
    }
    return ordered;
  }

  ModelOption? _activeModelOption(SessionModelCatalog cat) {
    final cur = cat.state.model;
    if (cur.isNotEmpty) {
      for (final m in cat.models) {
        if (m.id == cur) return m;
      }
    }
    if (cat.defaultModelId.isNotEmpty) {
      for (final m in cat.models) {
        if (m.id == cat.defaultModelId) return m;
      }
    }
    return null;
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final cat = _catalog;
    final st = cat?.state ?? widget.initialState ?? const SessionModelState();
    final activeBackend = _previewBackend.isNotEmpty
        ? _previewBackend
        : (st.backend.isNotEmpty ? st.backend : _sessionBackend);
    final query = _searchCtrl.text.trim().toLowerCase();

    final allModels = cat?.models ?? const <ModelOption>[];
    final groups = _buildProviderGroups(allModels);
    final useTwoPane = query.isEmpty && groups.length >= 2;

    final filteredModels = allModels.where((m) {
      if (query.isNotEmpty) {
        return m.label.toLowerCase().contains(query) ||
            m.id.toLowerCase().contains(query) ||
            m.effectiveProviderName.toLowerCase().contains(query) ||
            m.description.toLowerCase().contains(query);
      }
      if (useTwoPane && _selectedProviderId != null && _selectedProviderId != '__all__') {
        return m.effectiveProviderId == _selectedProviderId;
      }
      return true;
    }).toList();

    final activeOpt = cat == null ? null : _activeModelOption(cat);
    final efforts = activeOpt != null
        ? (activeOpt.lockedAuto ? const <String>[] : activeOpt.efforts)
        : st.supportedEfforts;
    final showEffortBar = efforts.length >= 2 && !(activeOpt?.lockedAuto ?? false);
    final activeEffort = st.effort.isNotEmpty
        ? st.effort
        : (activeOpt?.defaultEffort ?? '');

    final previewOpt = _previewRuntimeOption;
    final needsFolderHint = _isPreviewingOtherRuntime &&
        (previewOpt?.requiresProject == true) &&
        _selectedProjectId.isEmpty;
    final canSwitchModel = (st.canSwitchModel || _isPreviewingOtherRuntime) &&
        (_runtimes?.canSwitch ?? true);

    final media = MediaQuery.of(context);
    final sheetHeight = (media.size.height - media.viewInsets.bottom - 20)
        .clamp(320.0, media.size.height * 0.88);
    final tightHeight = sheetHeight < 460;

    return Padding(
      padding: EdgeInsets.only(bottom: media.viewInsets.bottom),
      child: SizedBox(
        height: sheetHeight,
        child: Container(
          key: const Key('model-selector-sheet'),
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
                const SizedBox(height: Space.x2),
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
                // 顶栏：关闭 + 标题 + 内嵌文件夹胶囊 + 刷新
                Padding(
                  padding: const EdgeInsets.fromLTRB(Space.x3, Space.x2, Space.x2, Space.x1_5),
                  child: Row(
                    children: [
                      RoundIconButton(
                        key: const Key('model-sheet-close'),
                        icon: NomiIconData.x,
                        tooltip: s.back,
                        onPressed: () => Navigator.of(context).maybePop(),
                      ),
                      const SizedBox(width: Space.x2),
                      Expanded(
                        child: Text(
                          _runtimes != null ? s.runtimeAndModelTitle : s.modelSelectTitle,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: t.headline,
                        ),
                      ),
                      Pressable(
                        onTap: () => unawaited(_pickFolder(applyToSessionIfSameBackend: !_isPreviewingOtherRuntime)),
                        borderRadius: BorderRadius.circular(Radii.pill),
                        child: Container(
                          key: const Key('model-sheet-folder-btn'),
                          constraints: const BoxConstraints(maxWidth: 132),
                          padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: 5),
                          decoration: BoxDecoration(
                            color: _selectedProjectId.isNotEmpty ? c.accentSoft : c.surfaceMuted,
                            borderRadius: BorderRadius.circular(Radii.pill),
                            border: Border.all(
                              color: _selectedProjectId.isNotEmpty ? c.accent.withValues(alpha: 0.45) : c.cardBorder,
                              width: 0.75,
                            ),
                          ),
                          child: Row(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              NomiIcon(
                                NomiIconData.folder,
                                size: 13,
                                color: _selectedProjectId.isNotEmpty ? c.accentText : c.textSecondary,
                              ),
                              const SizedBox(width: 4),
                              Flexible(
                                child: Text(
                                  _selectedProjectName.isNotEmpty ? _selectedProjectName : s.folderUnbound,
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  style: t.caption.copyWith(
                                    color: _selectedProjectId.isNotEmpty ? c.accentText : c.textSecondary,
                                    fontWeight: FontWeight.w600,
                                  ),
                                ),
                              ),
                            ],
                          ),
                        ),
                      ),
                      if (_updating || _loading)
                        const Padding(
                          padding: EdgeInsets.only(left: Space.x2),
                          child: SizedBox(width: 15, height: 15, child: CircularProgressIndicator(strokeWidth: 2)),
                        ),
                      IconButton(
                        key: const Key('model-catalog-refresh'),
                        tooltip: s.quotaRefresh,
                        onPressed: _loading
                            ? null
                            : () => unawaited(
                                  _loadCatalog(
                                    backendOverride: activeBackend,
                                    previewSource: st.source,
                                    refresh: true,
                                  ),
                                ),
                        icon: NomiIcon(NomiIconData.refresh, size: IconSizes.md, color: c.textSecondary),
                      ),
                    ],
                  ),
                ),

                // 横向底座切换胶带（Runtime Strip）
                if (_runtimes != null && _runtimes!.runtimes.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                    child: SingleChildScrollView(
                      scrollDirection: Axis.horizontal,
                      child: Row(
                        children: [
                          for (var i = 0; i < _runtimes!.runtimes.length; i++) ...[
                            if (i > 0) const SizedBox(width: Space.x1_5),
                            _RuntimeChip(
                              key: Key('model-runtime-chip-${_runtimes!.runtimes[i].id}'),
                              option: _runtimes!.runtimes[i],
                              selected: activeBackend == _runtimes!.runtimes[i].id,
                              isCurrentSession: _sessionBackend == _runtimes!.runtimes[i].id,
                              onTap: () {
                                final r = _runtimes!.runtimes[i];
                                if (!r.available && r.id != _sessionBackend) return;
                                setState(() {
                                  _previewBackend = r.id;
                                  _searchCtrl.clear();
                                });
                                unawaited(_loadCatalog(backendOverride: r.id, resetProvider: true));
                              },
                            ),
                          ],
                        ],
                      ),
                    ),
                  ),

                // 跨底座操作 / 绑定目录提示条
                if (needsFolderHint)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                    child: Container(
                      padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2),
                      decoration: BoxDecoration(
                        color: c.accentSoft,
                        borderRadius: BorderRadius.circular(Radii.md),
                        border: Border.all(color: c.accent.withValues(alpha: 0.4), width: 0.75),
                      ),
                      child: Row(
                        children: [
                          NomiIcon(NomiIconData.folderOpen, size: IconSizes.sm, color: c.accentText),
                          const SizedBox(width: Space.x2),
                          Expanded(
                            child: Text(
                              s.bindFolderToUseCli,
                              style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w500),
                            ),
                          ),
                          const SizedBox(width: Space.x2),
                          Pressable(
                            onTap: () => unawaited(_pickFolder(applyToSessionIfSameBackend: false)),
                            borderRadius: BorderRadius.circular(Radii.pill),
                            child: Container(
                              key: const Key('model-runtime-pick-folder'),
                              padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: 5),
                              decoration: BoxDecoration(
                                color: c.accent,
                                borderRadius: BorderRadius.circular(Radii.pill),
                              ),
                              child: Text(
                                s.pickFolderAction,
                                style: t.caption.copyWith(color: c.onAccent, fontWeight: FontWeight.w600),
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  )
                else if (_isPreviewingOtherRuntime && (previewOpt?.available ?? true) && (_runtimes?.canSwitch ?? true))
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                    child: Row(
                      children: [
                        Expanded(
                          child: Text(
                            s.switchRuntimeSub,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: t.caption.copyWith(color: c.textSecondary),
                          ),
                        ),
                        const SizedBox(width: Space.x2),
                        Pressable(
                          onTap: _updating ? () {} : () => unawaited(_switchRuntimeOnly()),
                          borderRadius: BorderRadius.circular(Radii.pill),
                          child: Container(
                            key: const Key('model-switch-runtime-only'),
                            padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: 5),
                            decoration: BoxDecoration(
                              color: c.surfaceMuted,
                              borderRadius: BorderRadius.circular(Radii.pill),
                              border: Border.all(color: c.accent.withValues(alpha: 0.45), width: 0.75),
                            ),
                            child: Text(
                              s.switchToRuntimeBtn(
                                backendName(activeBackend).isNotEmpty ? backendName(activeBackend) : activeBackend,
                              ),
                              style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
                            ),
                          ),
                        ),
                      ],
                    ),
                  ),

                // 来源切换 + 多账号选择
                if (st.availableSources.length > 1)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                    child: SingleChildScrollView(
                      scrollDirection: Axis.horizontal,
                      child: Row(
                        children: [
                          for (var i = 0; i < st.availableSources.length; i++) ...[
                            if (i > 0) const SizedBox(width: Space.x1_5),
                            _SheetFilterChip(
                              key: Key('source-chip-${st.availableSources[i]}'),
                              label: _sourceLabel(s, st.availableSources[i]),
                              selected: st.source == st.availableSources[i],
                              onTap: () => unawaited(_applyUpdate(source: st.availableSources[i])),
                            ),
                          ],
                        ],
                      ),
                    ),
                  ),

                if ((cat?.accounts ?? const <AccountOption>[]).isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                    child: SingleChildScrollView(
                      scrollDirection: Axis.horizontal,
                      child: Row(
                        children: [
                          for (var i = 0; i < cat!.accounts.length; i++) ...[
                            if (i > 0) const SizedBox(width: Space.x1_5),
                            _SheetFilterChip(
                              key: Key('account-chip-${cat.accounts[i].id}'),
                              label: cat.accounts[i].plan.isNotEmpty
                                  ? '${cat.accounts[i].displayLabel} (${cat.accounts[i].plan})'
                                  : cat.accounts[i].displayLabel,
                              selected: st.accountId.isNotEmpty
                                  ? st.accountId == cat.accounts[i].id
                                  : cat.accounts[i].active,
                              onTap: () => unawaited(_applyUpdate(accountId: cat.accounts[i].id)),
                            ),
                          ],
                        ],
                      ),
                    ),
                  ),

                // 订阅额度卡（大屏展开 / 小屏键盘弹出时折叠为紧凑提示条以免挤压列表）
                if (_quotaEntry != null && _quotaEntry!.isSubscription && st.source != 'thirdParty' && !tightHeight)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                    child: _QuotaCardWidget(
                      entry: _quotaEntry!,
                      refreshing: _refreshingQuota,
                      notice: _quotaNotice,
                      compact: true,
                      onRefresh: () => unawaited(_refreshBackendQuota(_quotaEntry!.id)),
                    ),
                  ),

                if (cat?.localAuthLoggedIn == false && st.source == 'local')
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x1_5),
                    child: Notice(text: s.localNotSignedIn),
                  ),

                if (_error.isNotEmpty || (cat?.error.isNotEmpty ?? false))
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x1_5),
                    child: Notice(
                      text: _error.isNotEmpty ? _error : cat!.error,
                      danger: _error.isNotEmpty,
                    ),
                  ),

                if (st.lockReason.isNotEmpty && !_isPreviewingOtherRuntime)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x1_5),
                    child: Notice(text: st.lockReason),
                  ),

                // 常驻搜索框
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
                            key: const Key('model-search-field'),
                            controller: _searchCtrl,
                            style: t.body.copyWith(fontSize: 13.5),
                            decoration: InputDecoration(
                              hintText: s.modelSearchHint,
                              hintStyle: t.body.copyWith(fontSize: 13.5, color: c.textTertiary),
                              border: InputBorder.none,
                              isDense: true,
                              contentPadding: const EdgeInsets.symmetric(vertical: 9),
                            ),
                          ),
                        ),
                        if (_searchCtrl.text.isNotEmpty)
                          Pressable(
                            onTap: _searchCtrl.clear,
                            borderRadius: BorderRadius.circular(Radii.pill),
                            child: Padding(
                              key: const Key('model-search-clear'),
                              padding: const EdgeInsets.all(4),
                              child: NomiIcon(NomiIconData.x, size: IconSizes.xs, color: c.textTertiary),
                            ),
                          ),
                      ],
                    ),
                  ),
                ),

                // 核心区：自适应「左供应商窄栏 + 右模型列表」Master-Detail
                Expanded(
                  child: _loading && cat == null
                      ? Center(
                          child: Text(s.modelLoading, style: t.footnote.copyWith(color: c.textSecondary)),
                        )
                      : allModels.isEmpty
                          ? Center(
                              child: Padding(
                                padding: const EdgeInsets.symmetric(horizontal: Space.page),
                                child: Text(
                                  s.modelEmpty,
                                  textAlign: TextAlign.center,
                                  style: t.footnote.copyWith(color: c.textSecondary),
                                ),
                              ),
                            )
                          : useTwoPane
                              ? Row(
                                  crossAxisAlignment: CrossAxisAlignment.stretch,
                                  children: [
                                    SizedBox(
                                      width: 108,
                                      child: Container(
                                        decoration: BoxDecoration(
                                          color: c.surfaceMuted.withValues(alpha: 0.55),
                                          border: Border(
                                            top: BorderSide(color: c.cardBorder, width: 0.75),
                                            right: BorderSide(color: c.cardBorder, width: 0.75),
                                          ),
                                        ),
                                        child: ListView(
                                          padding: const EdgeInsets.symmetric(vertical: Space.x1_5, horizontal: Space.x1_5),
                                          children: [
                                            _ProviderNavItem(
                                              key: const Key('model-provider-__all__'),
                                              name: s.allProvidersLabel,
                                              count: allModels.length,
                                              selected: _selectedProviderId == '__all__',
                                              onTap: () => setState(() => _selectedProviderId = '__all__'),
                                            ),
                                            const SizedBox(height: Space.x1),
                                            for (final g in groups) ...[
                                              _ProviderNavItem(
                                                key: Key('model-provider-${g.id}'),
                                                name: g.name.isNotEmpty ? g.name : (g.id == '_default' ? s.allProvidersLabel : g.id),
                                                count: g.models.length,
                                                selected: _selectedProviderId == g.id,
                                                onTap: () => setState(() => _selectedProviderId = g.id),
                                              ),
                                              const SizedBox(height: Space.x1),
                                            ],
                                          ],
                                        ),
                                      ),
                                    ),
                                    Expanded(
                                      child: Container(
                                        decoration: BoxDecoration(
                                          border: Border(top: BorderSide(color: c.cardBorder, width: 0.75)),
                                        ),
                                        child: _buildModelList(
                                          context,
                                          cat: cat!,
                                          st: st,
                                          activeBackend: activeBackend,
                                          models: filteredModels,
                                          query: query,
                                          canSwitchModel: canSwitchModel,
                                          showProviderInSubtitle: _selectedProviderId == '__all__',
                                          padding: const EdgeInsets.fromLTRB(Space.x2_5, Space.x2, Space.page, Space.x3),
                                        ),
                                      ),
                                    ),
                                  ],
                                )
                              : _buildModelList(
                                  context,
                                  cat: cat!,
                                  st: st,
                                  activeBackend: activeBackend,
                                  models: filteredModels,
                                  query: query,
                                  canSwitchModel: canSwitchModel,
                                  showProviderInSubtitle: true,
                                  padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x3),
                                ),
                ),

                // 底部常驻思考深度栏
                if (activeOpt?.lockedAuto == true)
                  Container(
                    padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x2_5),
                    decoration: BoxDecoration(
                      color: c.surfaceMuted,
                      border: Border(top: BorderSide(color: c.cardBorder, width: 0.75)),
                    ),
                    child: Row(
                      children: [
                        NomiIcon(NomiIconData.sparkles, size: IconSizes.sm, color: c.accentText),
                        const SizedBox(width: Space.x2),
                        Expanded(
                          child: Text(s.modelAutoEffortNote, style: t.caption.copyWith(color: c.textSecondary)),
                        ),
                      ],
                    ),
                  )
                else if (showEffortBar)
                  Container(
                    key: const Key('thinking-depth-bar'),
                    padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x2_5),
                    decoration: BoxDecoration(
                      color: c.surfaceMuted,
                      border: Border(top: BorderSide(color: c.cardBorder, width: 0.75)),
                    ),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Row(
                          children: [
                            NomiIcon(NomiIconData.bulb, size: IconSizes.xs, color: c.textSecondary),
                            const SizedBox(width: Space.x1_5),
                            Text(
                              s.thinkingDepthLabel,
                              style: t.caption.copyWith(color: c.textSecondary, fontWeight: FontWeight.w600),
                            ),
                          ],
                        ),
                        const SizedBox(height: Space.x1_5),
                        SingleChildScrollView(
                          scrollDirection: Axis.horizontal,
                          child: Row(
                            children: [
                              for (var i = 0; i < efforts.length; i++) ...[
                                if (i > 0) const SizedBox(width: Space.x1_5),
                                _SheetFilterChip(
                                  key: Key('effort-chip-${efforts[i]}'),
                                  label: s.effortLabel(efforts[i]),
                                  selected: activeEffort == efforts[i],
                                  onTap: _updating
                                      ? () {}
                                      : () => unawaited(_applyUpdate(effort: efforts[i])),
                                ),
                              ],
                            ],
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

  Widget _buildModelList(
    BuildContext context, {
    required SessionModelCatalog cat,
    required SessionModelState st,
    required String activeBackend,
    required List<ModelOption> models,
    required String query,
    required bool canSwitchModel,
    required bool showProviderInSubtitle,
    required EdgeInsets padding,
  }) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    if (models.isEmpty) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(Space.x4),
          child: Text(
            s.modelEmpty,
            textAlign: TextAlign.center,
            style: t.footnote.copyWith(color: c.textSecondary),
          ),
        ),
      );
    }
    final hasDefaultRow = activeBackend != 'api' && query.isEmpty && cat.defaultModelId.isEmpty;
    return ListView.separated(
      padding: padding,
      itemCount: models.length + (hasDefaultRow ? 1 : 0),
      separatorBuilder: (_, _) => const SizedBox(height: Space.x1_5),
      itemBuilder: (context, idx) {
        if (hasDefaultRow && idx == 0) {
          final selected = !_isPreviewingOtherRuntime && st.model.isEmpty;
          return _ModelOptionTile(
            key: const Key('model-option-cli-default'),
            title: s.modelFollowDefault,
            subtitle: s.modelFollowDefaultSub,
            selected: selected,
            enabled: canSwitchModel && !_updating,
            onTap: () => unawaited(_applyUpdate(model: 'cli-default')),
          );
        }
        final m = models[hasDefaultRow ? idx - 1 : idx];
        final selected = !_isPreviewingOtherRuntime && st.model == m.id;
        final subParts = <String>[
          if (showProviderInSubtitle && m.effectiveProviderName.isNotEmpty) m.effectiveProviderName,
          if (m.description.isNotEmpty) m.description,
        ];
        return _ModelOptionTile(
          key: Key('model-option-${m.id}'),
          title: m.displayLabel,
          subtitle: subParts.join(' · '),
          reasoning: m.reasoning,
          vision: m.vision,
          selected: selected,
          enabled: canSwitchModel && !_updating,
          onTap: () => unawaited(_applyUpdate(model: m.id)),
        );
      },
    );
  }
}

class _RuntimeChip extends StatelessWidget {
  const _RuntimeChip({
    super.key,
    required this.option,
    required this.selected,
    required this.isCurrentSession,
    required this.onTap,
  });

  final RuntimeOption option;
  final bool selected;
  final bool isCurrentSession;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final name = backendName(option.id).isNotEmpty ? backendName(option.id) : option.id;
    final enabled = option.available || isCurrentSession;
    return Opacity(
      opacity: enabled ? 1 : 0.45,
      child: Pressable(
        onTap: enabled ? onTap : () {},
        borderRadius: BorderRadius.circular(Radii.pill),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: 6),
          decoration: BoxDecoration(
            color: selected ? c.accentSoft : c.surfaceMuted,
            borderRadius: BorderRadius.circular(Radii.pill),
            border: Border.all(
              color: selected ? c.accent : c.cardBorder,
              width: selected ? 1.1 : 0.75,
            ),
          ),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              AgentIcon(backend: option.id, fallback: NomiIconData.robot, size: 16),
              const SizedBox(width: 5),
              Text(
                name,
                style: t.caption.copyWith(
                  color: selected ? c.accentText : c.text,
                  fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
                ),
              ),
              if (isCurrentSession) ...[
                const SizedBox(width: 4),
                Container(
                  width: 5,
                  height: 5,
                  decoration: BoxDecoration(color: c.success, shape: BoxShape.circle),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

class _ProviderNavItem extends StatelessWidget {
  const _ProviderNavItem({
    super.key,
    required this.name,
    required this.count,
    required this.selected,
    required this.onTap,
  });

  final String name;
  final int count;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Pressable(
      onTap: onTap,
      borderRadius: BorderRadius.circular(Radii.sm),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: 8),
        decoration: BoxDecoration(
          color: selected ? c.surface : Colors.transparent,
          borderRadius: BorderRadius.circular(Radii.sm),
          border: Border.all(
            color: selected ? c.accent.withValues(alpha: 0.45) : Colors.transparent,
            width: 0.75,
          ),
        ),
        child: Row(
          children: [
            Expanded(
              child: Text(
                name,
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: t.caption.copyWith(
                  fontSize: 11.5,
                  color: selected ? c.accentText : c.text,
                  fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
                  height: 1.25,
                ),
              ),
            ),
            const SizedBox(width: 3),
            Text(
              '$count',
              style: t.caption.copyWith(
                fontSize: 10,
                color: selected ? c.accentText : c.textTertiary,
                fontWeight: FontWeight.w600,
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _ModelOptionTile extends StatelessWidget {
  const _ModelOptionTile({
    super.key,
    required this.title,
    this.subtitle = '',
    this.reasoning = false,
    this.vision = false,
    this.selected = false,
    this.enabled = true,
    required this.onTap,
  });

  final String title;
  final String subtitle;
  final bool reasoning;
  final bool vision;
  final bool selected;
  final bool enabled;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Pressable(
      onTap: enabled ? onTap : () {},
      borderRadius: BorderRadius.circular(Radii.md),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2),
        decoration: BoxDecoration(
          color: selected ? c.accentSoft : c.surfaceMuted.withValues(alpha: 0.65),
          borderRadius: BorderRadius.circular(Radii.md),
          border: Border.all(
            color: selected ? c.accent : c.cardBorder,
            width: selected ? 1.0 : 0.75,
          ),
        ),
        child: Row(
          children: [
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      Flexible(
                        child: Text(
                          title,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: t.body.copyWith(
                            fontSize: 13.5,
                            fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
                            color: selected ? c.accentText : (enabled ? c.text : c.textTertiary),
                          ),
                        ),
                      ),
                      if (reasoning) ...[
                        const SizedBox(width: 5),
                        NomiIcon(NomiIconData.sparkles, size: 12.5, color: selected ? c.accentText : c.textSecondary),
                      ],
                      if (vision) ...[
                        const SizedBox(width: 4),
                        NomiIcon(NomiIconData.photo, size: 12.5, color: c.textSecondary),
                      ],
                    ],
                  ),
                  if (subtitle.isNotEmpty) ...[
                    const SizedBox(height: 1.5),
                    Text(
                      subtitle,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: t.caption.copyWith(color: c.textSecondary, fontSize: 11),
                    ),
                  ],
                ],
              ),
            ),
            if (selected)
              NomiIcon(NomiIconData.check, size: IconSizes.sm, color: c.accentText),
          ],
        ),
      ),
    );
  }
}

class _SheetFilterChip extends StatelessWidget {
  const _SheetFilterChip({
    super.key,
    required this.label,
    required this.selected,
    required this.onTap,
  });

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
        padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x1_5),
        decoration: BoxDecoration(
          color: selected ? c.accent : c.surface,
          borderRadius: BorderRadius.circular(Radii.pill),
          border: Border.all(color: selected ? c.accent : c.cardBorder, width: 0.75),
        ),
        child: Text(
          label,
          style: t.caption.copyWith(
            color: selected ? c.onAccent : c.text,
            fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
          ),
        ),
      ),
    );
  }
}

class _QuotaSheet extends StatefulWidget {
  const _QuotaSheet({required this.client, this.focusBackend});

  final NomiClient client;
  final String? focusBackend;

  @override
  State<_QuotaSheet> createState() => _QuotaSheetState();
}

class _QuotaSheetState extends State<_QuotaSheet> {
  bool _loading = true;
  bool _refreshingAll = false;
  final Set<String> _refreshingTools = {};
  final Map<String, String> _notices = {};
  List<QuotaEntry> _entries = const [];
  String _error = '';

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) => _load());
  }

  Future<void> _load() async {
    if (!mounted) return;
    setState(() {
      _loading = true;
      _error = '';
    });
    try {
      final list = await widget.client.listQuotas();
      if (!mounted) return;
      setState(() {
        _entries = _sortEntries(list);
        _loading = false;
      });
    } on RpcError catch (e) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = e.message.isNotEmpty ? e.message : e.code;
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = S.of(context).runtimeLoadFailed;
      });
    }
  }

  List<QuotaEntry> _sortEntries(List<QuotaEntry> raw) {
    final copy = List<QuotaEntry>.from(raw);
    final focus = widget.focusBackend;
    if (focus != null && focus.isNotEmpty) {
      copy.sort((a, b) {
        if (a.id == focus && b.id != focus) return -1;
        if (b.id == focus && a.id != focus) return 1;
        return 0;
      });
    }
    return copy;
  }

  Future<void> _refresh({String? tool}) async {
    if (!mounted) return;
    final s = S.of(context);
    setState(() {
      if (tool == null) {
        _refreshingAll = true;
      } else {
        _refreshingTools.add(tool);
      }
      _error = '';
    });
    try {
      final rep = await widget.client.refreshQuota(tool: tool);
      if (!mounted) return;
      for (final item in rep.tools.entries) {
        final tr = item.value;
        if (tr.state == 'throttled') {
          _notices[item.key] = s.quotaThrottled(tr.retryInSec);
        } else if (tr.state == 'auth' && tr.reason == 'not-signed-in') {
          _notices[item.key] = s.localNotSignedIn;
        } else if (tr.state == 'ok') {
          _notices.remove(item.key);
        }
      }
      setState(() {
        _entries = _sortEntries(rep.entries);
        _refreshingAll = false;
        if (tool != null) _refreshingTools.remove(tool);
      });
    } on RpcError catch (e) {
      if (!mounted) return;
      setState(() {
        _refreshingAll = false;
        if (tool != null) _refreshingTools.remove(tool);
        _error = e.message.isNotEmpty ? e.message : e.code;
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _refreshingAll = false;
        if (tool != null) _refreshingTools.remove(tool);
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;

    return ConstrainedBox(
      constraints: BoxConstraints(maxHeight: MediaQuery.sizeOf(context).height * 0.82),
      child: Container(
        key: const Key('quota-sheet'),
        decoration: BoxDecoration(
          color: c.surface,
          borderRadius: const BorderRadius.vertical(top: Radius.circular(Radii.xl)),
          border: Border(top: BorderSide(color: c.cardBorder, width: 0.75)),
        ),
        child: SafeArea(
          top: false,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              const SizedBox(height: Space.x2_5),
              Center(
                child: Container(
                  width: 36,
                  height: 4,
                  decoration: BoxDecoration(color: c.border, borderRadius: BorderRadius.circular(Radii.pill)),
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(Space.page, Space.x3, Space.x3, Space.x2),
                child: Row(
                  children: [
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(s.quotaTitle, style: t.headline),
                          const SizedBox(height: 2),
                          Text(s.quotaSub, style: t.caption.copyWith(color: c.textSecondary)),
                        ],
                      ),
                    ),
                    Pressable(
                      onTap: _refreshingAll ? () {} : () => unawaited(_refresh()),
                      borderRadius: BorderRadius.circular(Radii.pill),
                      child: Container(
                        key: const Key('quota-refresh-all'),
                        padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x1_5),
                        decoration: BoxDecoration(
                          color: c.accentSoft,
                          borderRadius: BorderRadius.circular(Radii.pill),
                          border: Border.all(color: c.accent.withValues(alpha: 0.35), width: 0.75),
                        ),
                        child: Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            if (_refreshingAll)
                              SizedBox(
                                width: 12,
                                height: 12,
                                child: CircularProgressIndicator(strokeWidth: 1.8, color: c.accentText),
                              )
                            else
                              NomiIcon(NomiIconData.refresh, size: IconSizes.xs, color: c.accentText),
                            const SizedBox(width: 5),
                            Text(
                              _refreshingAll ? s.quotaRefreshing : s.quotaRefresh,
                              style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
                            ),
                          ],
                        ),
                      ),
                    ),
                  ],
                ),
              ),
              if (_error.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x2),
                  child: Notice(text: _error, danger: true),
                ),
              Flexible(
                child: _loading && _entries.isEmpty
                    ? const Padding(
                        padding: EdgeInsets.all(Space.x6),
                        child: Center(child: CircularProgressIndicator(strokeWidth: 2)),
                      )
                    : _entries.isEmpty
                        ? Padding(
                            padding: const EdgeInsets.all(Space.x6),
                            child: Center(
                              child: Text(
                                s.quotaEmpty,
                                textAlign: TextAlign.center,
                                style: t.footnote.copyWith(color: c.textSecondary),
                              ),
                            ),
                          )
                        : ListView.separated(
                            shrinkWrap: true,
                            padding: const EdgeInsets.fromLTRB(Space.page, Space.x1, Space.page, Space.x4),
                            itemCount: _entries.length,
                            separatorBuilder: (_, _) => const SizedBox(height: Space.x2_5),
                            itemBuilder: (context, i) {
                              final e = _entries[i];
                              return _QuotaCardWidget(
                                entry: e,
                                refreshing: _refreshingAll || _refreshingTools.contains(e.id),
                                notice: _notices[e.id] ?? '',
                                onRefresh: () => unawaited(_refresh(tool: e.id)),
                              );
                            },
                          ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _QuotaCardWidget extends StatelessWidget {
  const _QuotaCardWidget({
    required this.entry,
    required this.refreshing,
    required this.onRefresh,
    this.notice = '',
    this.compact = false,
  });

  final QuotaEntry entry;
  final bool refreshing;
  final VoidCallback onRefresh;
  final String notice;
  final bool compact;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final name = entry.label.isNotEmpty
        ? entry.label
        : (backendName(entry.id).isNotEmpty ? backendName(entry.id) : entry.id);
    final ago = s.quotaUpdatedAgo(entry.updatedAtMs);

    return Container(
      key: Key('quota-card-${entry.id}'),
      padding: EdgeInsets.all(compact ? Space.x3 : Space.x3_5),
      decoration: BoxDecoration(
        color: c.surfaceMuted,
        borderRadius: BorderRadius.circular(Radii.lg),
        border: Border.all(color: c.cardBorder, width: 0.75),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              AgentIcon(backend: entry.id, fallback: NomiIconData.sparkles, size: compact ? 22 : 26),
              const SizedBox(width: Space.x2),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        Flexible(
                          child: Text(
                            name,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: t.body.copyWith(fontSize: 13.5, fontWeight: FontWeight.w600),
                          ),
                        ),
                        if (entry.plan.isNotEmpty) ...[
                          const SizedBox(width: Space.x1_5),
                          Container(
                            padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1.5),
                            decoration: BoxDecoration(
                              color: c.accentSoft,
                              borderRadius: BorderRadius.circular(Radii.xs),
                            ),
                            child: Text(
                              entry.plan,
                              style: t.caption.copyWith(
                                fontSize: 10.5,
                                color: c.accentText,
                                fontWeight: FontWeight.w600,
                              ),
                            ),
                          ),
                        ],
                        if (entry.anyExhausted) ...[
                          const SizedBox(width: Space.x1_5),
                          Container(
                            padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1.5),
                            decoration: BoxDecoration(
                              color: c.danger.withValues(alpha: 0.14),
                              borderRadius: BorderRadius.circular(Radii.xs),
                            ),
                            child: Text(
                              s.quotaExhausted,
                              style: t.caption.copyWith(
                                fontSize: 10.5,
                                color: c.danger,
                                fontWeight: FontWeight.w600,
                              ),
                            ),
                          ),
                        ],
                      ],
                    ),
                    if (ago.isNotEmpty) ...[
                      const SizedBox(height: 1),
                      Text(ago, style: t.caption.copyWith(color: c.textTertiary, fontSize: 11)),
                    ],
                  ],
                ),
              ),
              Pressable(
                onTap: refreshing ? () {} : onRefresh,
                borderRadius: BorderRadius.circular(Radii.pill),
                child: Container(
                  key: Key('quota-refresh-${entry.id}'),
                  padding: const EdgeInsets.all(6),
                  child: refreshing
                      ? const SizedBox(width: 14, height: 14, child: CircularProgressIndicator(strokeWidth: 1.8))
                      : NomiIcon(NomiIconData.refresh, size: IconSizes.sm, color: c.textSecondary),
                ),
              ),
            ],
          ),
          if (notice.isNotEmpty) ...[
            const SizedBox(height: Space.x1_5),
            Text(notice, style: t.caption.copyWith(color: c.textSecondary)),
          ],
          if (entry.windows.isNotEmpty) ...[
            const SizedBox(height: Space.x2_5),
            for (var i = 0; i < entry.windows.length; i++) ...[
              if (i > 0) const SizedBox(height: Space.x2),
              _QuotaWindowRow(window: entry.windows[i]),
            ],
          ] else if (entry.status == 'unavailable') ...[
            const SizedBox(height: Space.x2),
            Text(
              entry.id == 'antigravity' ? s.localNotSignedIn : s.quotaEmpty,
              style: t.caption.copyWith(color: c.textSecondary),
            ),
          ],
        ],
      ),
    );
  }
}

class _QuotaWindowRow extends StatelessWidget {
  const _QuotaWindowRow({required this.window});
  final QuotaWindow window;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final rem = window.remainingPercent;
    final barColor = window.isDanger
        ? c.danger
        : (window.isWarning ? const Color(0xFFD97706) : c.accent);
    final resetText = window.formatReset(zh: s.zh);

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Row(
          children: [
            Expanded(
              child: Text(
                window.displayTitle(zh: s.zh),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: t.caption.copyWith(color: c.text, fontWeight: FontWeight.w500),
              ),
            ),
            if (resetText.isNotEmpty) ...[
              Text(resetText, style: t.caption.copyWith(color: c.textTertiary, fontSize: 11)),
              const SizedBox(width: Space.x2),
            ],
            Text(
              s.quotaRemaining(rem),
              style: t.caption.copyWith(
                color: window.isDanger ? c.danger : c.text,
                fontWeight: FontWeight.w600,
              ),
            ),
          ],
        ),
        const SizedBox(height: 4),
        ClipRRect(
          borderRadius: BorderRadius.circular(Radii.pill),
          child: SizedBox(
            height: 5,
            child: Stack(
              fit: StackFit.expand,
              children: [
                Container(color: c.border.withValues(alpha: 0.45)),
                FractionallySizedBox(
                  alignment: Alignment.centerLeft,
                  widthFactor: rem / 100.0,
                  child: Container(color: barColor),
                ),
              ],
            ),
          ),
        ),
      ],
    );
  }
}
