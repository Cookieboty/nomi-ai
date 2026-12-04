import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:flutter/rendering.dart';
import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/errors.dart';
import '../core/files.dart';
import '../core/models.dart';
import '../core/session_stream.dart';
import '../platform/live_activity.dart';
import '../platform/speech.dart';
import '../platform/transfer_picker.dart';
import 'chrome.dart';
import 'diff_sheet.dart';
import 'folder_browser_sheet.dart';
import 'haptics.dart';
import 'icons.dart';
import 'markdown.dart';
import 'model_sheet.dart';
import 'question_card.dart';
import 'scope.dart';
import 'sessions_screen.dart' show sessionIcon;
import 'strings.dart';
import 'theme.dart';
import 'transfer_scope.dart';
import 'widgets.dart';

/// Offset (px from the newest message) within which the transcript follows new output.
const _followSlack = 40.0;

const _quickCommands = ['/compact', '/review', '/plan', '/status', '/diff'];

typedef ApprovalAnswerCallback = void Function(
  PendingApproval a,
  bool approve, {
  String? optionId,
  String? choice,
  String? feedback,
});

/// One session: reading-style transcript, the pinned approval card, and the capsule composer
/// with send / stop, image attachments, slash commands, and voice dictation.
class SessionScreen extends StatefulWidget {
  const SessionScreen({super.key, required this.summary});
  final SessionSummary summary;
  @override
  State<SessionScreen> createState() => _SessionScreenState();
}

class _SessionScreenState extends State<SessionScreen> {
  SessionStream? _stream;
  NomiClient? _client;
  LiveActivityController? _liveActivity;
  SpeechInputController? _speech;
  final _scroll = ScrollController();
  final _text = TextEditingController();
  final List<PendingImageAttachment> _attachments = [];
  bool _showLatest = false;
  bool _answering = false;
  bool _sending = false;
  bool _loadingOlder = false;
  bool _showSlash = false;
  SessionChanges? _changes;
  SessionModelState? _modelState;
  QuotaEntry? _backendQuota;
  String _lastStatus = '';
  String _speechBaseText = '';
  Object _shape = const Object();
  String? _lastId;
  String? _pendingBottom;
  final _anchor = _Anchor();

  @override
  void initState() {
    super.initState();
    _lastStatus = widget.summary.status;
    _scroll.addListener(_onScroll);
    _text.addListener(_onTextChanged);
  }

  void _onTextChanged() {
    final trimmedLeft = _text.text.trimLeft();
    final slashCandidate = trimmedLeft.startsWith('/') && !trimmedLeft.contains(' ') && !trimmedLeft.contains('\n');
    if (slashCandidate != _showSlash) {
      _showSlash = slashCandidate;
    }
    setState(() {});
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    final scope = AppScope.of(context);
    _liveActivity = scope.liveActivity;
    _liveActivity?.setActiveSession(widget.summary.id);
    if (_speech != scope.speech) {
      _speech?.changed.unlisten(_onSpeechChanged);
      _speech = scope.speech;
      _speech?.changed.listen(_onSpeechChanged);
    }
    if (_client != null) return;
    _client = scope.client;
    unawaited(
      _client!.openSession(widget.summary.id).then((s) {
        if (!mounted) {
          _client!.closeSession(s);
          return;
        }
        s.changed.listen(_onStream);
        setState(() {
          _stream = s;
          _lastStatus = s.summary?.status ?? widget.summary.status;
          _shape = _shapeOf(s);
          _lastId = s.messages.isEmpty ? null : s.messages.last.id;
        });
        unawaited(_refreshChanges());
        unawaited(_refreshModelAndQuota());
      }),
    );
  }

  @override
  void dispose() {
    if (_liveActivity?.activeSessionId == widget.summary.id) {
      _liveActivity?.setActiveSession(null);
    }
    _speech?.changed.unlisten(_onSpeechChanged);
    if (_speech?.listening == true) {
      unawaited(_speech!.stop());
    }
    final s = _stream;
    if (s != null) {
      s.changed.unlisten(_onStream);
      _client?.closeSession(s);
    }
    _scroll.dispose();
    _text.dispose();
    super.dispose();
  }

  void _onSpeechChanged() {
    if (mounted) setState(() {});
  }

  /// What the list itself depends on. When only a message's text changes the list does not
  /// rebuild; that row repaints alone through its revision (principle 8).
  static Object _shapeOf(SessionStream s) {
    final last = s.messages.isEmpty ? null : s.messages.last;
    return Object.hash(
      s.messages.length,
      last?.id.isEmpty == true ? identityHashCode(last) : last?.id,
      s.messages.isEmpty ? null : s.messages.first.id,
      Object.hashAll(s.approvals.map((a) => '${a.id}:${a.canApprovePlan}:${a.canAllowSession}')),
      Object.hashAll(s.questions.map((q) => q.id)),
      s.summary?.status,
      s.summary?.backend,
      s.summary?.projectId,
      s.more,
      s.live,
      s.lastError,
    );
  }

  void _onStream() {
    final s = _stream;
    if (s == null || !mounted) return;
    final nextStatus = s.summary?.status ?? _lastStatus;
    if (_lastStatus == SessionStatus.running &&
        (nextStatus == SessionStatus.idle || nextStatus == SessionStatus.error)) {
      unawaited(_refreshChanges());
    }
    _lastStatus = nextStatus;

    final shape = _shapeOf(s);
    if (shape == _shape) return;
    final last = s.messages.isEmpty ? null : s.messages.last.id;
    if (last != _lastId && _away) {
      // A new newest row: when it lays out, shift the offset by its height so what the reader
      // is looking at stays put.
      _pendingBottom = last;
      WidgetsBinding.instance.addPostFrameCallback((_) => _pendingBottom = null);
    }
    _lastId = last;
    setState(() => _shape = shape);
  }

  bool get _away => _scroll.hasClients && _scroll.position.pixels > _followSlack;

  void _onScroll() {
    // The list is reversed: offset 0 is the newest message, so it follows new output only while
    // the reader is already at the bottom.
    final away = _away;
    if (away != _showLatest) setState(() => _showLatest = away);

    if (_scroll.hasClients &&
        _scroll.position.maxScrollExtent > 0 &&
        _scroll.position.pixels >= _scroll.position.maxScrollExtent - 160 &&
        _stream?.more == true &&
        !_loadingOlder &&
        _client?.phase == Phase.online) {
      unawaited(_loadOlder());
    }
  }

  Future<void> _loadOlder() async {
    final s = _stream;
    final c = _client;
    if (s == null || c == null || !s.more || _loadingOlder) return;
    setState(() => _loadingOlder = true);
    try {
      await c.loadOlderHistory(s);
    } on Object {
      // Older history stays loadable on manual tap.
    } finally {
      if (mounted) setState(() => _loadingOlder = false);
    }
  }

  Future<void> _refreshChanges() async {
    final c = _client;
    if (c == null || c.phase != Phase.online) return;
    try {
      final ch = await c.getSessionChanges(widget.summary.id);
      if (mounted) setState(() => _changes = ch);
    } on Object {
      // Optional capability on older hosts: keep silent.
    }
  }

  Future<void> _refreshModelAndQuota() async {
    final c = _client;
    if (c == null || c.phase != Phase.online) return;
    try {
      final cat = await c.getSessionModelCatalog(sessionId: widget.summary.id);
      if (!mounted) return;
      setState(() => _modelState = cat.state);
      if (supportsSubscriptionQuota(cat.state.backend) && cat.state.source != 'thirdParty') {
        final quotas = await c.listQuotas();
        if (!mounted) return;
        setState(() {
          _backendQuota = quotas.where((e) => e.id == cat.state.backend).firstOrNull;
        });
      } else if (_backendQuota != null) {
        setState(() => _backendQuota = null);
      }
    } on Object {
      // Optional on older hosts: keep silent.
    }
  }

  /// Called during layout when the newest row's height changes. Away from the bottom, the
  /// offset absorbs the growth in the same frame, so the text being read does not drift.
  void _onBottomHeight(String id, double? old, double now) {
    if (!_scroll.hasClients) return;
    double delta;
    if (old == null) {
      if (_pendingBottom != id) return;
      _pendingBottom = null;
      delta = now;
    } else {
      delta = now - old;
    }
    final p = _scroll.position;
    if (delta == 0 || p.pixels <= _followSlack) return;
    _anchor.pending += delta;
    // Flags the position so the viewport re-checks its dimensions this frame; the physics
    // then applies [_anchor.pending] and the viewport lays out again before painting.
    p.correctBy(0);
  }

  void _toLatest() {
    if (MediaQuery.disableAnimationsOf(context)) {
      _scroll.jumpTo(0);
    } else {
      _scroll.animateTo(0, duration: Motion.slow, curve: Motion.curve);
    }
  }

  static String _mimeForName(String name) {
    final lower = name.toLowerCase();
    if (lower.endsWith('.png')) return 'image/png';
    if (lower.endsWith('.webp')) return 'image/webp';
    if (lower.endsWith('.gif')) return 'image/gif';
    return 'image/jpeg';
  }

  Future<void> _pickImages() async {
    final str = S.of(context);
    final picker = TransferScope.maybeOf(context)?.picker ?? FilePickerTransferPicker();
    try {
      final picked = await picker.pick(photos: true);
      if (!mounted || picked.isEmpty) return;
      final added = <PendingImageAttachment>[];
      for (final f in picked) {
        if (f.size > fileMaxBytes) {
          _snack(str.transferTooLarge);
          continue;
        }
        final bytes = await f.read();
        if (!mounted) return;
        if (bytes.length > fileMaxBytes) {
          _snack(str.transferTooLarge);
          continue;
        }
        if (bytes.isEmpty) continue;
        added.add(PendingImageAttachment(name: f.name, mime: f.mime ?? _mimeForName(f.name), bytes: bytes));
      }
      if (added.isNotEmpty) {
        unawaited(NomiHaptics.selection());
        setState(() => _attachments.addAll(added));
      }
    } on Object catch (e) {
      if (mounted) _snack(str.sendError(e));
    }
  }

  Future<void> _toggleVoice() async {
    final sp = _speech;
    final str = S.of(context);
    if (sp == null) {
      _snack(str.voiceUnavailable);
      return;
    }
    if (sp.listening) {
      await sp.stop();
      return;
    }
    _speechBaseText = _text.text;
    final ok = await sp.start(
      locale: str.zh ? 'zh-CN' : 'en-US',
      onResult: (recognized, _) {
        if (!mounted) return;
        final trimmed = recognized.trim();
        final base = _speechBaseText;
        final combined = base.isEmpty ? trimmed : (trimmed.isEmpty ? base : '$base $trimmed');
        _text.value = TextEditingValue(
          text: combined,
          selection: TextSelection.collapsed(offset: combined.length),
        );
      },
    );
    if (!ok && mounted) {
      _snack(str.voiceUnavailable);
    } else {
      unawaited(NomiHaptics.light());
    }
  }

  void _pickCommand(String cmd) {
    unawaited(NomiHaptics.selection());
    final value = '$cmd ';
    _text.value = TextEditingValue(
      text: value,
      selection: TextSelection.collapsed(offset: value.length),
    );
    setState(() => _showSlash = false);
  }

  Future<void> _send() async {
    final s = _stream;
    final text = _text.text.trim();
    final images = List<PendingImageAttachment>.from(_attachments);
    if (s == null || (text.isEmpty && images.isEmpty) || _sending) return;
    final str = S.of(context);
    if (_speech?.listening == true) {
      await _speech!.stop();
    }
    setState(() {
      _sending = true;
      _attachments.clear();
      _showSlash = false;
    });
    _text.clear();
    try {
      unawaited(NomiHaptics.light());
      await _client!.send(s, text, images: images);
      if (_scroll.hasClients) _toLatest();
    } on Object catch (e) {
      if (_text.text.isEmpty) _text.text = text;
      if (_attachments.isEmpty && images.isNotEmpty) _attachments.addAll(images);
      _snack(str.sendError(e));
    } finally {
      if (mounted) setState(() => _sending = false);
    }
  }

  Future<void> _stop() async {
    final s = _stream;
    if (s == null) return;
    final str = S.of(context);
    try {
      unawaited(NomiHaptics.medium());
      await _client!.cancel(s);
    } on Object {
      _snack(str.stopFailed);
    }
  }

  Future<void> _answer(
    PendingApproval a,
    bool approve, {
    String? optionId,
    String? choice,
    String? feedback,
  }) async {
    final s = _stream;
    if (s == null || _answering) return;
    final str = S.of(context);
    setState(() => _answering = true);
    try {
      unawaited(NomiHaptics.medium());
      await _client!.answer(s, a, approve: approve, optionId: optionId, choice: choice, feedback: feedback);
      unawaited(_refreshChanges());
    } on RpcError {
      _snack(str.answerFailed);
    } on Object {
      _snack(str.answerFailed);
    } finally {
      if (mounted) setState(() => _answering = false);
    }
  }

  Future<void> _answerQuestion(
    PendingQuestion q, {
    required String action,
    required List<QuestionAnswerPick> answers,
    String? details,
  }) async {
    final s = _stream;
    if (s == null || _answering) return;
    final str = S.of(context);
    setState(() => _answering = true);
    try {
      unawaited(NomiHaptics.medium());
      await _client!.answerQuestion(s, q, action: action, answers: answers, details: details);
      unawaited(_refreshChanges());
    } on Object catch (e) {
      _snack(e is RpcError && e.message.isNotEmpty ? e.message : str.questionFailed);
    } finally {
      if (mounted) setState(() => _answering = false);
    }
  }

  void _snack(String msg) {
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(msg)));
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = context.type;
    final stream = _stream;
    final summary = stream?.summary ?? widget.summary;
    return WarmBackground(
      child: Scaffold(
        backgroundColor: Colors.transparent,
        appBar: AppBar(
          toolbarHeight: 60,
          titleSpacing: 0,
          leading: IconButton(
            key: const Key('page-back'),
            tooltip: s.back,
            icon: NomiIcon(NomiIconData.arrowLeft, size: IconSizes.lg, color: context.colors.text),
            onPressed: () => Navigator.of(context).maybePop(),
          ),
          title: Row(
            children: [
              AgentIcon(
                backend: summary.backend.isNotEmpty ? summary.backend : widget.summary.backend,
                fallback: sessionIcon(widget.summary),
                size: 36,
              ),
              const SizedBox(width: Space.x3),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      summary.title.isEmpty ? s.untitled : summary.title,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: t.headline,
                    ),
                    const SizedBox(height: 2),
                    const StatusLine(),
                  ],
                ),
              ),
            ],
          ),
          actions: [
            if (_changes != null && _changes!.available && (_changes!.files.isNotEmpty || _changes!.branch.isNotEmpty))
              Padding(
                padding: const EdgeInsets.only(right: Space.x3),
                child: Pressable(
                  onTap: () => unawaited(showSessionDiffSheet(context, sessionId: widget.summary.id, initial: _changes)),
                  borderRadius: BorderRadius.circular(Radii.pill),
                  child: Container(
                    key: const Key('session-diff-chip'),
                    padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: Space.x1_5),
                    decoration: BoxDecoration(
                      color: context.colors.surface,
                      borderRadius: BorderRadius.circular(Radii.pill),
                      border: Border.all(
                        color: _changes!.files.isNotEmpty
                            ? context.colors.accent.withValues(alpha: 0.4)
                            : context.colors.cardBorder,
                        width: 0.75,
                      ),
                    ),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        NomiIcon(
                          NomiIconData.gitBranch,
                          size: IconSizes.xs,
                          color: _changes!.files.isNotEmpty ? context.colors.accentText : context.colors.textSecondary,
                        ),
                        const SizedBox(width: 4),
                        Text(
                          _changes!.files.isNotEmpty ? '${_changes!.files.length}' : s.diffChipLabel,
                          style: t.caption.copyWith(
                            color: _changes!.files.isNotEmpty ? context.colors.accentText : context.colors.text,
                            fontWeight: FontWeight.w600,
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
          ],
        ),
        body: SafeArea(
          top: false,
          child: Column(
            children: [
              if (stream?.lastError case final err? when err.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, 0),
                  child: Notice(key: const Key('session-error'), text: s.error(err), danger: true),
                ),
              Expanded(
                child: Stack(
                  children: [
                    if (stream == null)
                      const _TranscriptSkeleton()
                    else if (stream.messages.isEmpty)
                      SignalBuilder(
                        signal: _client!.changed,
                        builder: (context) => _client!.phase == Phase.offline && !stream.live
                            ? EmptyState(icon: NomiIconData.cloudOff, title: s.noCache, body: s.noCacheBody)
                            : EmptyState(
                                icon: NomiIconData.messageCircle,
                                title: s.emptySession,
                                body: s.emptySessionBody,
                              ),
                      )
                    else
                      _Transcript(
                        stream: stream,
                        controller: _scroll,
                        physics: _AnchorPhysics(_anchor),
                        onBottomHeight: _onBottomHeight,
                        typing: _showTyping(stream, summary) && !_away,
                        loadingOlder: _loadingOlder,
                        onLoadOlder: _loadOlder,
                      ),
                    Positioned(
                      bottom: Space.x3,
                      left: 0,
                      right: 0,
                      child: Center(
                        child: IgnorePointer(
                          ignoring: !_showLatest,
                          child: AnimatedOpacity(
                            duration: MediaQuery.disableAnimationsOf(context) ? Duration.zero : Motion.normal,
                            opacity: _showLatest ? 1 : 0,
                            child: AnimatedScale(
                              duration: MediaQuery.disableAnimationsOf(context) ? Duration.zero : Motion.normal,
                              curve: Motion.curve,
                              scale: _showLatest ? 1 : 0.9,
                              child: _showLatest ? _BackToLatest(onTap: _toLatest) : const SizedBox.shrink(),
                            ),
                          ),
                        ),
                      ),
                    ),
                  ],
                ),
              ),
              if (stream != null && stream.approvals.isNotEmpty)
                SignalBuilder(
                  signal: _client!.changed,
                  builder: (context) => ApprovalCard(
                    approval: stream.approvals.first,
                    more: stream.approvals.length - 1,
                    busy: _answering || _client!.phase != Phase.online,
                    offline: _client!.phase != Phase.online,
                    onAnswer: _answer,
                  ),
                ),
              if (stream != null && stream.questions.isNotEmpty)
                SignalBuilder(
                  signal: _client!.changed,
                  builder: (context) => QuestionCard(
                    question: stream.questions.first,
                    busy: _answering || _client!.phase != Phase.online,
                    offline: _client!.phase != Phase.online,
                    onSubmit: _answerQuestion,
                  ),
                ),
              SignalBuilder(
                signal: _client!.changed,
                builder: (context) {
                  final online = _client!.phase == Phase.online;
                  final activeBackend = (_modelState?.backend.isNotEmpty == true)
                      ? _modelState!.backend
                      : (summary.backend.isNotEmpty ? summary.backend : widget.summary.backend);
                  final modelDisplay = (_modelState?.displayModel.isNotEmpty == true)
                      ? _modelState!.displayModel
                      : (summary.modelLabel.isNotEmpty
                          ? summary.modelLabel
                          : (summary.model.isNotEmpty ? summary.model : ''));
                  final effortVal = (_modelState?.effort.isNotEmpty == true)
                      ? _modelState!.effort
                      : summary.effort;
                  final projectLabel = summary.projectName;
                  final showQuotaPill = supportsSubscriptionQuota(activeBackend) &&
                      _modelState?.source != 'thirdParty' &&
                      online;
                  return Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      _SessionControlsBar(
                        backend: activeBackend,
                        modelDisplay: modelDisplay,
                        effort: effortVal,
                        projectLabel: projectLabel,
                        hasProject: summary.projectId.isNotEmpty,
                        quota: _backendQuota,
                        showQuota: showQuotaPill,
                        onTapModel: () {
                          if (!online) {
                            _snack(s.runtimeOnlineRequired);
                            return;
                          }
                          unawaited(
                            showModelSheet(
                              context,
                              client: _client!,
                              sessionId: widget.summary.id,
                              initialState: _modelState,
                              summary: summary,
                              stream: stream,
                              onChanged: (st) {
                                if (mounted) setState(() => _modelState = st);
                                unawaited(_refreshModelAndQuota());
                              },
                              onProjectChanged: () {
                                if (mounted) setState(() {});
                                unawaited(_refreshChanges());
                                unawaited(_refreshModelAndQuota());
                              },
                              onCreatedSession: (created) {
                                if (!mounted) return;
                                unawaited(
                                  Navigator.of(context).pushReplacement(
                                    MaterialPageRoute<void>(
                                      builder: (_) => SessionScreen(summary: created),
                                    ),
                                  ),
                                );
                              },
                            ),
                          );
                        },
                        onTapFolder: () async {
                          if (!online) {
                            _snack(s.runtimeOnlineRequired);
                            return;
                          }
                          final outcome = await showFolderBrowserSheet(
                            context,
                            client: _client!,
                            sessionId: widget.summary.id,
                            currentProjectId: summary.projectId,
                            allowClear: activeBackend == 'api',
                            onSessionUpdated: (sum) {
                              if (stream != null) {
                                stream.summary = sum;
                                stream.changed.notify();
                              }
                            },
                            onCreateSessionWithProject: (proj) async {
                              final created = await _client!.createSession(
                                backend: activeBackend.isNotEmpty ? activeBackend : 'api',
                                projectId: proj.id,
                              );
                              if (!context.mounted) return;
                              await Navigator.of(context).pushReplacement(
                                MaterialPageRoute<void>(
                                  builder: (_) => SessionScreen(summary: created),
                                ),
                              );
                            },
                          );
                          if (!mounted || outcome == null) return;
                          if (outcome.updatedSession != null) {
                            setState(() {});
                            unawaited(_refreshChanges());
                            unawaited(_refreshModelAndQuota());
                            _snack(s.folderSwitchedNotice);
                          }
                        },
                        onTapQuota: () => unawaited(
                          showQuotaSheet(
                            context,
                            client: _client!,
                            focusBackend: activeBackend,
                          ),
                        ),
                      ),
                      Composer(
                        controller: _text,
                        online: online,
                        running: summary.status == SessionStatus.running || summary.status == SessionStatus.waitingApproval,
                        sending: _sending,
                        onSend: _send,
                        onStop: _stop,
                        attachments: _attachments,
                        onPickImages: _pickImages,
                        onRemoveAttachment: (i) => setState(() => _attachments.removeAt(i)),
                        showSlash: _showSlash,
                        onToggleSlash: () => setState(() => _showSlash = !_showSlash),
                        onPickCommand: _pickCommand,
                        listening: _speech?.listening == true,
                        onToggleVoice: _toggleVoice,
                      ),
                    ],
                  );
                },
              ),
            ],
          ),
        ),
      ),
    );
  }

  /// Breathing dots after a send / while a run has started, before the first streamed token.
  bool _showTyping(SessionStream stream, SessionSummary summary) {
    final running = summary.status == SessionStatus.running || summary.status == SessionStatus.waitingApproval;
    if (!_sending && !running) return false;
    final msgs = stream.messages;
    if (msgs.isEmpty) return true;
    final last = msgs.last;
    if (last.role == 'assistant' && last.partial) return false;
    // Only the gap after a user message (or the local echo), before the first assistant token.
    return last.role == 'user' || last.pending;
  }
}

class _BackToLatest extends StatelessWidget {
  const _BackToLatest({required this.onTap});
  final VoidCallback onTap;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Material(
      key: const Key('back-to-latest'),
      color: c.surface,
      elevation: 0,
      shape: StadiumBorder(
        side: BorderSide(color: c.border, width: Sizes.hairline * 2),
      ),
      shadowColor: c.shadow,
      child: InkWell(
        customBorder: const StadiumBorder(),
        onTap: onTap,
        child: Container(
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(Radii.pill),
            boxShadow: [BoxShadow(color: c.shadow, blurRadius: 16, spreadRadius: -3, offset: const Offset(0, 4))],
          ),
          padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x2),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              NomiIcon(NomiIconData.arrowDown, size: IconSizes.sm, color: c.text),
              const SizedBox(width: Space.x1_5),
              Text(
                S.of(context).backToLatest,
                style: t.footnote.copyWith(color: c.text, fontWeight: FontWeight.w600),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _TranscriptSkeleton extends StatelessWidget {
  const _TranscriptSkeleton();
  @override
  Widget build(BuildContext context) => Skeleton(
    child: ListView(
      key: const Key('transcript-skeleton'),
      reverse: true,
      physics: const NeverScrollableScrollPhysics(),
      padding: const EdgeInsets.all(Space.page),
      children: const [
        Bone(height: 12, width: 260),
        SizedBox(height: Space.x2),
        Bone(height: 12),
        SizedBox(height: Space.x2),
        Bone(height: 12),
        SizedBox(height: Space.x6),
        Align(
          alignment: Alignment.centerRight,
          child: Bone(width: 180, height: 40, radius: Radii.lg),
        ),
        SizedBox(height: Space.x6),
        Bone(height: 12, width: 200),
        SizedBox(height: Space.x2),
        Bone(height: 12),
      ],
    ),
  );
}

class _Transcript extends StatelessWidget {
  const _Transcript({
    required this.stream,
    required this.controller,
    required this.physics,
    required this.onBottomHeight,
    this.typing = false,
    this.loadingOlder = false,
    this.onLoadOlder,
  });
  final SessionStream stream;
  final ScrollController controller;
  final ScrollPhysics physics;
  final void Function(String id, double? old, double now) onBottomHeight;
  final bool typing;
  final bool loadingOlder;
  final VoidCallback? onLoadOlder;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final msgs = stream.messages;
    final extra = stream.more ? 1 : 0;
    final lead = typing ? 1 : 0;
    final indexOf = <String, int>{
      for (var i = 0; i < msgs.length; i++)
        if (msgs[i].id.isNotEmpty) msgs[i].id: msgs.length - 1 - i + lead,
    };
    if (typing) indexOf['typing'] = 0;
    return SelectionArea(
      child: ListView.builder(
        key: const Key('transcript'),
        controller: controller,
        physics: physics,
        reverse: true,
        padding: const EdgeInsets.fromLTRB(Space.page, Space.x3, Space.page, Space.x4),
        itemCount: msgs.length + extra + lead,
        findChildIndexCallback: (key) {
          final v = key is ValueKey<String> ? key.value : null;
          return v == null ? null : indexOf[v];
        },
        itemBuilder: (context, i) {
          if (typing && i == 0) {
            return const Padding(
              padding: EdgeInsets.only(top: Space.x3, bottom: Space.x2),
              child: Align(alignment: Alignment.centerLeft, child: TypingDots()),
            );
          }
          final iMsg = i - lead;
          if (iMsg == msgs.length) {
            return Padding(
              padding: const EdgeInsets.symmetric(vertical: Space.x4),
              child: Center(
                child: Pressable(
                  onTap: loadingOlder ? () {} : (onLoadOlder ?? () {}),
                  borderRadius: BorderRadius.circular(Radii.pill),
                  child: Container(
                    key: const Key('load-older-history'),
                    padding: const EdgeInsets.symmetric(horizontal: Space.x3_5, vertical: Space.x1_5),
                    decoration: BoxDecoration(
                      color: c.surfaceMuted,
                      borderRadius: BorderRadius.circular(Radii.pill),
                      border: Border.all(color: c.cardBorder, width: 0.75),
                    ),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        NomiIcon(NomiIconData.history, size: IconSizes.xs, color: c.textSecondary),
                        const SizedBox(width: Space.x1_5),
                        Text(
                          loadingOlder ? s.loadingOlder : s.loadOlder,
                          style: t.caption.copyWith(color: c.textSecondary, fontWeight: FontWeight.w600),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            );
          }
          final at = msgs.length - 1 - iMsg;
          final m = msgs[at];
          final prev = at > 0 ? msgs[at - 1] : null;
          final id = m.id.isEmpty ? 'i$at' : m.id;
          return KeyedSubtree(
            key: ValueKey(id),
            child: _MeasureHeight(
              onHeight: iMsg == 0 ? (old, now) => onBottomHeight(m.id, old, now) : null,
              child: RepaintBoundary(
                child: Padding(
                  padding: EdgeInsets.only(top: _gapBefore(prev, m)),
                  child: MessageTile(key: ValueKey('m:$id'), stream: stream, message: m),
                ),
              ),
            ),
          );
        },
      ),
    );
  }

  static double _gapBefore(HistoryMessage? prev, HistoryMessage m) {
    if (prev == null) return 0;
    bool quiet(String r) => r != 'user' && r != 'assistant';
    if (quiet(prev.role) && quiet(m.role)) return Space.x1;
    if (prev.role == m.role) return Space.x3;
    return Space.x5;
  }
}

/// Growth of the newest row that the offset still has to absorb.
class _Anchor {
  double pending = 0;
}

/// Keeps the reader's place: when the newest row grew while they are scrolled up, the new
/// offset is the old one plus that growth (applied during layout, so nothing jumps).
class _AnchorPhysics extends ScrollPhysics {
  const _AnchorPhysics(this.anchor, {super.parent});
  final _Anchor anchor;

  @override
  _AnchorPhysics applyTo(ScrollPhysics? ancestor) => _AnchorPhysics(anchor, parent: buildParent(ancestor));

  @override
  double adjustPositionForNewDimensions({
    required ScrollMetrics oldPosition,
    required ScrollMetrics newPosition,
    required bool isScrolling,
    required double velocity,
  }) {
    final d = anchor.pending;
    if (d != 0) {
      anchor.pending = 0;
      return newPosition.pixels + d;
    }
    return super.adjustPositionForNewDimensions(
      oldPosition: oldPosition,
      newPosition: newPosition,
      isScrolling: isScrolling,
      velocity: velocity,
    );
  }
}

/// Reports its child's height after every layout (used on the newest row only).
class _MeasureHeight extends SingleChildRenderObjectWidget {
  const _MeasureHeight({required this.onHeight, super.child});
  final void Function(double? old, double now)? onHeight;
  @override
  RenderObject createRenderObject(BuildContext context) => _RenderMeasure(onHeight);
  @override
  void updateRenderObject(BuildContext context, _RenderMeasure r) => r.onHeight = onHeight;
}

class _RenderMeasure extends RenderProxyBox {
  _RenderMeasure(this.onHeight);
  void Function(double? old, double now)? onHeight;
  double? _last;
  @override
  void performLayout() {
    super.performLayout();
    final h = size.height;
    if (_last == h) return;
    final old = _last;
    _last = h;
    onHeight?.call(old, h);
  }
}

/// A transcript row that repaints on its own when its message's revision changes.
class MessageTile extends StatefulWidget {
  const MessageTile({super.key, required this.stream, required this.message});
  final SessionStream stream;
  final HistoryMessage message;
  @override
  State<MessageTile> createState() => _MessageTileState();
}

class _MessageTileState extends State<MessageTile> {
  late HistoryMessage _m = widget.message;
  int _rev = 0;

  @override
  void initState() {
    super.initState();
    _rev = widget.stream.messageRevision[_m.id] ?? 0;
    widget.stream.changed.listen(_on);
  }

  @override
  void didUpdateWidget(MessageTile old) {
    super.didUpdateWidget(old);
    _m = widget.message;
    _rev = widget.stream.messageRevision[_m.id] ?? 0;
    if (old.stream != widget.stream) {
      old.stream.changed.unlisten(_on);
      widget.stream.changed.listen(_on);
    }
  }

  @override
  void dispose() {
    widget.stream.changed.unlisten(_on);
    super.dispose();
  }

  void _on() {
    if (_m.id.isEmpty || !mounted) return;
    final rev = widget.stream.messageRevision[_m.id] ?? 0;
    if (rev == _rev) return;
    final msgs = widget.stream.messages;
    for (var i = msgs.length - 1; i >= 0; i--) {
      if (msgs[i].id == _m.id) {
        setState(() {
          _m = msgs[i];
          _rev = rev;
        });
        return;
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final m = _m;
    final imgs = (m.imageItems.isEmpty && m.images > 0) ? s.images(m.images) : '';
    switch (m.role) {
      case 'user':
        final textPart = [if (m.text.isNotEmpty) m.text, if (imgs.isNotEmpty) imgs].join('\n');
        return Align(
          alignment: Alignment.centerRight,
          child: ConstrainedBox(
            constraints: BoxConstraints(maxWidth: MediaQuery.sizeOf(context).width * 0.8),
            child: AnimatedOpacity(
              duration: Motion.normal,
              opacity: m.pending ? 0.6 : 1,
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.end,
                children: [
                  if (m.imageItems.isNotEmpty) ...[
                    _MessageImagesStrip(images: m.imageItems),
                    if (textPart.isNotEmpty) const SizedBox(height: Space.x1_5),
                  ],
                  if (textPart.isNotEmpty)
                    DecoratedBox(
                      decoration: BoxDecoration(
                        color: c.bubble,
                        borderRadius: const BorderRadius.only(
                          topLeft: Radius.circular(Radii.lg),
                          topRight: Radius.circular(Radii.lg),
                          bottomLeft: Radius.circular(Radii.lg),
                          bottomRight: Radius.circular(Radii.xs),
                        ),
                      ),
                      child: Padding(
                        padding: const EdgeInsets.symmetric(horizontal: Space.x3_5, vertical: Space.x2_5),
                        child: LinkifiedText(
                          textPart,
                          style: t.body.copyWith(height: 1.52),
                        ),
                      ),
                    ),
                  if (m.pending)
                    Padding(
                      padding: const EdgeInsets.only(top: Space.x1, right: Space.x1),
                      child: Text(s.sending, style: t.caption),
                    ),
                ],
              ),
            ),
          ),
        );
      case 'assistant':
        if (m.trace.isNotEmpty) {
          final showMetaLine = m.stopped;
          return Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              _MinimalStepsCard(
                structuredTraces: m.trace,
                durationMs: m.durationMs,
                streaming: m.partial,
                stopped: m.stopped,
                buildStructuredTrace: (tr) => _buildStructuredTrace(tr, settled: !m.partial, stopped: m.stopped),
              ),
              if (m.text.isNotEmpty) ...[
                const SizedBox(height: Space.x2_5),
                MarkdownView(text: m.text, streaming: m.partial),
              ],
              if (m.imageItems.isNotEmpty) ...[
                const SizedBox(height: Space.x2),
                _MessageImagesStrip(images: m.imageItems),
              ],
              if (imgs.isNotEmpty) ...[const SizedBox(height: Space.x2), Text(imgs, style: t.footnote)],
              if (showMetaLine) ...[
                const SizedBox(height: Space.x1_5),
                _AssistantMetaLine(stopped: m.stopped, durationMs: 0),
              ],
            ],
          );
        }
        final (:body, :traces) = splitAssistantTrace(m.text);
        final hasLegacyTraces = traces.isNotEmpty;
        final showLegacyMeta = m.stopped || (!hasLegacyTraces && m.durationMs >= 1000);
        return Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            if (hasLegacyTraces) ...[
              _MinimalStepsCard(
                legacyTraces: traces,
                durationMs: m.durationMs,
                streaming: m.partial,
                stopped: m.stopped,
                buildStructuredTrace: (tr) => _buildStructuredTrace(tr, settled: !m.partial, stopped: m.stopped),
              ),
              if (body.isNotEmpty) const SizedBox(height: Space.x2_5),
            ],
            if (body.isNotEmpty) MarkdownView(text: body, streaming: m.partial),
            if (m.imageItems.isNotEmpty) ...[
              const SizedBox(height: Space.x2),
              _MessageImagesStrip(images: m.imageItems),
            ],
            if (imgs.isNotEmpty) ...[const SizedBox(height: Space.x2), Text(imgs, style: t.footnote)],
            if (showLegacyMeta) ...[
              const SizedBox(height: Space.x1_5),
              _AssistantMetaLine(
                stopped: m.stopped,
                durationMs: hasLegacyTraces ? 0 : m.durationMs,
              ),
            ],
          ],
        );
      case 'tool':
        return ToolRow(text: m.text);
      default:
        return Center(
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x1),
            decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.pill)),
            child: Text(m.text.replaceAll('\n', ' '), maxLines: 2, overflow: TextOverflow.ellipsis, style: t.caption),
          ),
        );
    }
  }

  Widget _buildStructuredTrace(TraceItem tr, {bool settled = false, bool stopped = false}) {
    final effStatus = (settled && tr.status == 'running')
        ? (stopped ? 'error' : 'done')
        : tr.status;
    if (tr.kind == 'thinking') {
      return ThinkingTile(text: tr.detail.isNotEmpty ? tr.detail : tr.title);
    }
    if (tr.kind == 'plan') {
      final header = tr.title.isNotEmpty ? tr.title : S.of(context).planTitle;
      final body = tr.detail.isNotEmpty ? tr.detail : tr.output;
      return ToolRow(
        text: body.isEmpty ? header : '$header\n$body',
        status: effStatus,
        durationMs: tr.durationMs,
        isAgent: true,
      );
    }
    final title = tr.title.isNotEmpty ? tr.title : tr.name;
    final detail = [
      if (tr.input.isNotEmpty) tr.input,
      if (tr.output.isNotEmpty) tr.output,
      if (tr.input.isEmpty && tr.output.isEmpty && tr.detail.isNotEmpty) tr.detail,
    ].join('\n');
    return ToolRow(
      text: detail.isEmpty ? title : '$title\n$detail',
      status: effStatus,
      durationMs: tr.durationMs,
      isAgent: tr.kind == 'agent',
    );
  }
}

/// 移动端默认极简模式的过程折叠条：默认收起为单行横条（「已处理 · N 步」），点开后限高内滚查看完整思考与工具调用。
class _MinimalStepsCard extends StatefulWidget {
  const _MinimalStepsCard({
    this.structuredTraces = const [],
    this.legacyTraces = const [],
    required this.durationMs,
    required this.streaming,
    required this.stopped,
    required this.buildStructuredTrace,
  });

  final List<TraceItem> structuredTraces;
  final List<AssistantTraceItem> legacyTraces;
  final int durationMs;
  final bool streaming;
  final bool stopped;
  final Widget Function(TraceItem) buildStructuredTrace;

  @override
  State<_MinimalStepsCard> createState() => _MinimalStepsCardState();
}

class _MinimalStepsCardState extends State<_MinimalStepsCard> {
  bool _open = false;

  String _formatDuration(int ms) {
    if (ms >= 60000) {
      final secs = (ms / 1000).floor();
      final m = secs ~/ 60;
      final rem = secs % 60;
      return '${m}m ${rem}s';
    }
    return '${(ms / 1000).toStringAsFixed(1)}s';
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final settled = !widget.streaming;

    var stepCount = 0;
    var errorCount = 0;
    var activeAction = '';

    if (widget.structuredTraces.isNotEmpty) {
      stepCount = widget.structuredTraces.length;
      for (final tr in widget.structuredTraces) {
        final st = (settled && tr.status == 'running')
            ? (widget.stopped ? 'error' : 'done')
            : tr.status;
        if (st == 'error') errorCount++;
        if (widget.streaming) {
          if (st == 'running' && tr.kind == 'tool') {
            final label = tr.title.isNotEmpty ? tr.title : tr.name;
            activeAction = label.isNotEmpty ? s.minimalStepTool(label) : s.minimalStepThinking;
          } else if (tr.kind == 'thinking' && activeAction.isEmpty) {
            activeAction = s.minimalStepThinking;
          }
        }
      }
    } else {
      stepCount = widget.legacyTraces.length;
      for (final tr in widget.legacyTraces) {
        switch (tr) {
          case AssistantThinkingTrace():
            if (widget.streaming && activeAction.isEmpty) activeAction = s.minimalStepThinking;
          case AssistantToolTrace(:final header, :final status):
            final eff = (settled && status == 'running')
                ? (widget.stopped ? 'error' : 'done')
                : status;
            if (eff == 'error') errorCount++;
            if (widget.streaming && eff == 'running') {
              activeAction = s.minimalStepTool(header);
            }
        }
      }
    }

    if (stepCount == 0) return const SizedBox.shrink();

    final summaryText = widget.streaming
        ? s.minimalStepsRunning(stepCount, activeAction)
        : [
            if (widget.durationMs >= 1000)
              s.minimalStepsWorked(_formatDuration(widget.durationMs), stepCount)
            else
              s.minimalStepsDone(stepCount),
            if (errorCount > 0) s.minimalStepsErrors(errorCount),
          ].join(' · ');

    final hasWarn = errorCount > 0 && !widget.streaming;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        InkWell(
          key: const Key('minimal-steps-toggle'),
          borderRadius: BorderRadius.circular(Radii.md),
          onTap: () => setState(() => _open = !_open),
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: 7),
            decoration: BoxDecoration(
              color: c.surfaceMuted.withValues(alpha: 0.72),
              borderRadius: BorderRadius.circular(Radii.md),
              border: Border.all(
                color: hasWarn ? c.danger.withValues(alpha: 0.32) : c.cardBorder,
                width: 0.65,
              ),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (widget.streaming)
                  SizedBox(
                    width: 12,
                    height: 12,
                    child: CircularProgressIndicator(strokeWidth: 1.6, color: c.accent),
                  )
                else
                  NomiIcon(
                    hasWarn ? NomiIconData.alertCircle : NomiIconData.sparkles,
                    size: 13,
                    color: hasWarn ? c.danger : c.textSecondary,
                  ),
                const SizedBox(width: Space.x2),
                Flexible(
                  child: Text(
                    summaryText,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: t.caption.copyWith(
                      color: hasWarn ? c.danger : c.textSecondary,
                      fontWeight: FontWeight.w500,
                    ),
                  ),
                ),
                const SizedBox(width: Space.x1_5),
                AnimatedRotation(
                  turns: _open ? 0.25 : 0,
                  duration: Motion.fast,
                  child: NomiIcon(NomiIconData.chevronRight, size: 13, color: c.textTertiary),
                ),
              ],
            ),
          ),
        ),
        AnimatedSize(
          duration: Motion.normal,
          curve: Motion.curve,
          alignment: Alignment.topLeft,
          child: _open
              ? Container(
                  key: const Key('minimal-steps-body'),
                  width: double.infinity,
                  margin: const EdgeInsets.only(top: Space.x1_5),
                  padding: const EdgeInsets.all(Space.x2_5),
                  constraints: const BoxConstraints(maxHeight: 280),
                  decoration: BoxDecoration(
                    color: c.surfaceSunken.withValues(alpha: 0.8),
                    borderRadius: BorderRadius.circular(Radii.md),
                    border: Border.all(color: c.cardBorder, width: 0.6),
                  ),
                  child: SingleChildScrollView(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        if (widget.structuredTraces.isNotEmpty)
                          for (var i = 0; i < widget.structuredTraces.length; i++) ...[
                            if (i > 0) const SizedBox(height: Space.x1_5),
                            widget.buildStructuredTrace(widget.structuredTraces[i]),
                          ]
                        else
                          for (var i = 0; i < widget.legacyTraces.length; i++) ...[
                            if (i > 0) const SizedBox(height: Space.x1_5),
                            switch (widget.legacyTraces[i]) {
                              AssistantThinkingTrace(:final text) => ThinkingTile(text: text),
                              AssistantToolTrace(:final header, :final status, :final output) => ToolRow(
                                  text: output.isEmpty ? header : '$header\n$output',
                                  status: (settled && status == 'running')
                                      ? (widget.stopped ? 'error' : 'done')
                                      : status,
                                ),
                            },
                          ],
                      ],
                    ),
                  ),
                )
              : const SizedBox(width: double.infinity),
        ),
      ],
    );
  }
}

sealed class AssistantTraceItem {
  const AssistantTraceItem();
}

final class AssistantThinkingTrace extends AssistantTraceItem {
  const AssistantThinkingTrace(this.text);
  final String text;
}

final class AssistantToolTrace extends AssistantTraceItem {
  const AssistantToolTrace({required this.header, required this.status, this.output = ''});
  final String header;
  final String status; // 'running' | 'error' | 'done'
  final String output;
}

final _fenceRe = RegExp(r'^ {0,3}(`{3,}|~{3,})');
final _toolTraceRe = RegExp(r'^🔧\s+(.+?)\s+(…|✓|✗)\s*$');
final _thinkingTraceRe = RegExp(r'^💭\s+(.+)$');

/// Splits trailing CLI thinking (`💭 ...`) and tool (`🔧 ... ✓/✗/…`) trace blocks emitted
/// by the desktop adapter out of an assistant message body for collapsible rendering.
({String body, List<AssistantTraceItem> traces}) splitAssistantTrace(String raw) {
  if (!raw.contains('🔧') && !raw.contains('💭')) {
    return (body: raw, traces: const []);
  }
  final lines = raw.replaceAll(RegExp(r'\r\n?'), '\n').split('\n');
  var inFence = false;
  var firstTraceLine = -1;
  for (var i = 0; i < lines.length; i++) {
    final l = lines[i];
    if (_fenceRe.hasMatch(l)) {
      inFence = !inFence;
      continue;
    }
    if (inFence) continue;
    if (_toolTraceRe.hasMatch(l) || _thinkingTraceRe.hasMatch(l)) {
      firstTraceLine = i;
      break;
    }
  }
  if (firstTraceLine < 0) return (body: raw, traces: const []);

  final items = <AssistantTraceItem>[];
  var i = firstTraceLine;
  while (i < lines.length) {
    final l = lines[i];
    if (l.trim().isEmpty) {
      i++;
      continue;
    }
    final tm = _thinkingTraceRe.firstMatch(l);
    if (tm != null) {
      items.add(AssistantThinkingTrace(tm[1]!.trim()));
      i++;
      continue;
    }
    final toolM = _toolTraceRe.firstMatch(l);
    if (toolM != null) {
      final header = toolM[1]!.trim();
      final mark = toolM[2]!;
      final status = switch (mark) {
        '…' => 'running',
        '✗' => 'error',
        _ => 'done',
      };
      i++;
      final outLines = <String>[];
      while (i < lines.length) {
        final next = lines[i];
        if (_toolTraceRe.hasMatch(next) || _thinkingTraceRe.hasMatch(next)) break;
        outLines.add(next);
        i++;
      }
      final output = outLines.join('\n').trim();
      items.add(AssistantToolTrace(header: header, status: status, output: output));
      continue;
    }
    // Unexpected non-trace block after a marker: keep raw text untouched to avoid dropping prose.
    return (body: raw, traces: const []);
  }
  if (items.isEmpty) return (body: raw, traces: const []);
  final body = lines.sublist(0, firstTraceLine).join('\n').trimRight();
  return (body: body, traces: items);
}

NomiIconData toolIcon(String name) {
  final n = name.toLowerCase();
  if (n.startsWith('bash') || n.startsWith('shell') || n.startsWith('run')) return NomiIconData.terminal2;
  if (n.startsWith('read') || n.startsWith('view') || n.startsWith('open')) return NomiIconData.fileText;
  if (n.startsWith('edit') || n.startsWith('write') || n.startsWith('patch')) return NomiIconData.pencil;
  if (n.startsWith('grep') || n.startsWith('search') || n.startsWith('find') || n.startsWith('glob')) {
    return NomiIconData.search;
  }
  if (n.startsWith('web') || n.startsWith('fetch')) return NomiIconData.world;
  return NomiIconData.tool;
}

/// Collapsible thinking trace pill from CLI sessions.
class ThinkingTile extends StatefulWidget {
  const ThinkingTile({super.key, required this.text});
  final String text;
  @override
  State<ThinkingTile> createState() => _ThinkingTileState();
}

class _ThinkingTileState extends State<ThinkingTile> {
  bool _open = false;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final s = S.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        InkWell(
          key: const Key('thinking-tile'),
          borderRadius: BorderRadius.circular(Radii.sm),
          onTap: () => setState(() => _open = !_open),
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: Space.x1_5),
            decoration: BoxDecoration(
              color: c.surfaceMuted.withValues(alpha: 0.75),
              borderRadius: BorderRadius.circular(Radii.sm),
              border: Border.all(color: c.cardBorder, width: 0.6),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                NomiIcon(NomiIconData.bulb, size: IconSizes.xs, color: c.textSecondary),
                const SizedBox(width: Space.x1_5),
                Text(s.thinkingLabel, style: t.caption.copyWith(color: c.textSecondary, fontWeight: FontWeight.w600)),
                const SizedBox(width: Space.x1_5),
                Flexible(
                  child: Text(
                    widget.text,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: t.caption.copyWith(color: c.textTertiary),
                  ),
                ),
                const SizedBox(width: Space.x1),
                AnimatedRotation(
                  turns: _open ? 0.5 : 0,
                  duration: Motion.fast,
                  child: NomiIcon(NomiIconData.chevronDown, size: IconSizes.xs, color: c.textTertiary),
                ),
              ],
            ),
          ),
        ),
        AnimatedSize(
          duration: Motion.normal,
          curve: Motion.curve,
          alignment: Alignment.topLeft,
          child: _open
              ? Container(
                  width: double.infinity,
                  margin: const EdgeInsets.only(top: Space.x1, bottom: Space.x1),
                  padding: const EdgeInsets.all(Space.x3),
                  decoration: BoxDecoration(
                    color: c.surfaceSunken,
                    borderRadius: BorderRadius.circular(Radii.sm),
                    border: Border.all(color: c.cardBorder, width: 0.6),
                  ),
                  child: Text(widget.text, style: t.footnote.copyWith(color: c.textSecondary)),
                )
              : const SizedBox(width: double.infinity),
        ),
      ],
    );
  }
}

/// One quiet line per tool call (principle 6); tap to see the full text.
class ToolRow extends StatefulWidget {
  const ToolRow({super.key, required this.text, this.status, this.durationMs = 0, this.isAgent = false});
  final String text;
  final String? status;
  final int durationMs;
  final bool isAgent;
  @override
  State<ToolRow> createState() => _ToolRowState();
}

class _ToolRowState extends State<ToolRow> {
  bool _open = false;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final first = widget.text.split('\n').first;
    final more = widget.text.contains('\n') || first.length > 48;
    // Like the desktop, only a subagent's (Task / Agent) result is Markdown; other output is raw.
    final rest = widget.text.contains('\n') ? widget.text.substring(widget.text.indexOf('\n') + 1) : '';
    final markdown =
        rest.trim().isNotEmpty &&
        (widget.isAgent || RegExp(r'^\W*(task|agent|subagent)\b', caseSensitive: false).hasMatch(first));
    final durLabel = widget.durationMs >= 1000
        ? '${(widget.durationMs / 1000).toStringAsFixed(1)}s'
        : (widget.durationMs > 0 ? '${widget.durationMs}ms' : '');
    final statusGlyph = switch (widget.status) {
      'running' => SizedBox(
          width: 12,
          height: 12,
          child: CircularProgressIndicator(strokeWidth: 1.6, color: c.accent),
        ),
      'error' => NomiIcon(NomiIconData.x, size: IconSizes.xs, color: c.danger),
      'done' => NomiIcon(NomiIconData.check, size: IconSizes.xs, color: c.success),
      _ => null,
    };
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        InkWell(
          borderRadius: BorderRadius.circular(Radii.sm),
          onTap: more ? () => setState(() => _open = !_open) : null,
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: Space.x1_5),
            decoration: BoxDecoration(
              color: c.surface,
              borderRadius: BorderRadius.circular(Radii.sm),
              border: Border.all(color: c.cardBorder, width: 0.6),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                NomiIcon(
                  widget.isAgent ? NomiIconData.sparkles : toolIcon(first),
                  size: IconSizes.xs,
                  color: c.accent,
                ),
                const SizedBox(width: Space.x2),
                Flexible(
                  child: Text(first, maxLines: 1, overflow: TextOverflow.ellipsis, style: t.footnote),
                ),
                if (durLabel.isNotEmpty) ...[
                  const SizedBox(width: Space.x1_5),
                  Text(durLabel, style: t.caption.copyWith(color: c.textTertiary)),
                ],
                if (statusGlyph != null) ...[const SizedBox(width: Space.x1_5), statusGlyph],
                if (more) ...[
                  const SizedBox(width: Space.x1),
                  AnimatedRotation(
                    turns: _open ? 0.5 : 0,
                    duration: Motion.fast,
                    child: NomiIcon(NomiIconData.chevronDown, size: IconSizes.xs, color: c.textTertiary),
                  ),
                ],
              ],
            ),
          ),
        ),
        AnimatedSize(
          duration: Motion.normal,
          curve: Motion.curve,
          alignment: Alignment.topLeft,
          child: _open
              ? Container(
                  width: double.infinity,
                  margin: const EdgeInsets.only(top: Space.x1, bottom: Space.x1),
                  padding: const EdgeInsets.all(Space.x3),
                  decoration: BoxDecoration(
                    color: c.surfaceSunken,
                    borderRadius: BorderRadius.circular(Radii.sm),
                    border: Border.all(color: c.cardBorder, width: 0.6),
                  ),
                  child: markdown
                      ? Column(
                          crossAxisAlignment: CrossAxisAlignment.stretch,
                          spacing: Space.x2,
                          children: [
                            Text(first, style: t.mono.copyWith(color: c.textSecondary)),
                            MarkdownView(text: rest, style: t.callout),
                          ],
                        )
                      : Text(rest.trim().isNotEmpty ? rest : widget.text, style: t.mono.copyWith(color: c.textSecondary)),
                )
              : const SizedBox(width: double.infinity),
        ),
      ],
    );
  }
}

/// Pinned above the composer while the session waits on the user (principle 5). Visible but
/// calm: a raised card with an accent hairline, not a coloured slab.
class ApprovalCard extends StatefulWidget {
  const ApprovalCard({
    super.key,
    required this.approval,
    required this.more,
    required this.busy,
    this.offline = false,
    required this.onAnswer,
  });
  final PendingApproval approval;
  final int more;
  final bool busy;
  final bool offline;
  final ApprovalAnswerCallback onAnswer;

  @override
  State<ApprovalCard> createState() => _ApprovalCardState();
}

class _ApprovalCardState extends State<ApprovalCard> {
  String _planChoice = 'manual';
  bool _showFeedback = false;
  final _feedbackCtrl = TextEditingController();

  @override
  void didUpdateWidget(ApprovalCard old) {
    super.didUpdateWidget(old);
    if (widget.approval.id != old.approval.id) {
      _planChoice = 'manual';
      _showFeedback = false;
      _feedbackCtrl.clear();
    }
  }

  @override
  void dispose() {
    _feedbackCtrl.dispose();
    super.dispose();
  }

  String _sessionOptionId(PendingApproval a) {
    for (final opt in a.options) {
      if (opt.kind == 'allow_always' || opt.id == 'allow_session') {
        return opt.id;
      }
    }
    return 'allow_session';
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final a = widget.approval;
    final more = widget.more;
    final busy = widget.busy;
    final offline = widget.offline;
    final head = a.isPlan ? s.planTitle : (a.toolName.isNotEmpty ? s.toolWants(a.toolName) : s.approvalNeeded);
    final canApprove = a.isPlan ? a.canApprovePlan : true;

    return Padding(
      padding: const EdgeInsets.fromLTRB(Space.x3, Space.x1, Space.x3, Space.x2),
      child: Container(
        key: const Key('approval-card'),
        width: double.infinity,
        padding: const EdgeInsets.all(Space.x4),
        decoration: BoxDecoration(
          color: c.surface,
          borderRadius: BorderRadius.circular(Radii.lg),
          border: Border.all(color: c.accent.withValues(alpha: 0.28)),
          boxShadow: [
            BoxShadow(
              color: c.accent.withValues(alpha: 0.14),
              blurRadius: 28,
              spreadRadius: -7,
              offset: const Offset(0, 8),
            ),
          ],
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Container(
                  width: 34,
                  height: 34,
                  decoration: BoxDecoration(color: c.accentSoft, borderRadius: BorderRadius.circular(Radii.sm)),
                  alignment: Alignment.center,
                  child: NomiIcon(
                    a.isPlan ? NomiIconData.listCheck : toolIcon(a.toolName),
                    size: IconSizes.md,
                    color: c.accent,
                  ),
                ),
                const SizedBox(width: Space.x3),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        s.approvalEyebrow,
                        style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
                      ),
                      const SizedBox(height: 2),
                      Text(head, style: t.headline),
                    ],
                  ),
                ),
                if (more > 0)
                  Container(
                    key: const Key('approval-more'),
                    padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: 3),
                    decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.pill)),
                    child: Text(s.moreApprovals(more), style: t.caption.copyWith(color: c.textSecondary)),
                  ),
              ],
            ),
            if (a.summary.isNotEmpty) ...[
              const SizedBox(height: Space.x3),
              Container(
                width: double.infinity,
                padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2_5),
                decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.sm)),
                child: a.isPlan
                    ? ConstrainedBox(
                        constraints: const BoxConstraints(maxHeight: 220),
                        child: SingleChildScrollView(
                          key: const ValueKey('plan-markdown'),
                          child: MarkdownView(text: a.summary, style: t.callout),
                        ),
                      )
                    : Text(
                        a.summary,
                        maxLines: 4,
                        overflow: TextOverflow.ellipsis,
                        style: t.mono.copyWith(fontSize: 13),
                      ),
              ),
            ],
            if (offline) ...[
              const SizedBox(height: Space.x2),
              Text(s.answerNeedsOnline, key: const Key('approval-offline'), style: t.footnote),
            ] else if (a.isPlan) ...[
              const SizedBox(height: Space.x2),
              Text(
                a.canApprovePlan ? s.planApproveReady : s.planOnComputer,
                style: t.footnote,
              ),
              if (a.canApprovePlan) ...[
                const SizedBox(height: Space.x2),
                Wrap(
                  spacing: Space.x2,
                  children: [
                    _PlanModeChip(
                      key: const Key('plan-mode-manual'),
                      label: s.planModeManual,
                      selected: _planChoice == 'manual',
                      onTap: busy ? null : () => setState(() => _planChoice = 'manual'),
                    ),
                    _PlanModeChip(
                      key: const Key('plan-mode-auto'),
                      label: s.planModeAuto,
                      selected: _planChoice == 'acceptEdits',
                      onTap: busy ? null : () => setState(() => _planChoice = 'acceptEdits'),
                    ),
                  ],
                ),
              ],
            ],
            if (a.id != 'pending-plan') ...[
              if (_showFeedback) ...[
                const SizedBox(height: Space.x2_5),
                TextField(
                  key: const Key('approval-feedback-input'),
                  controller: _feedbackCtrl,
                  enabled: !busy,
                  maxLines: 2,
                  minLines: 1,
                  style: t.callout,
                  decoration: InputDecoration(
                    hintText: s.rejectFeedbackHint,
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
                const SizedBox(height: Space.x2),
                Row(
                  children: [
                    TextButton(
                      onPressed: busy ? null : () => setState(() => _showFeedback = false),
                      child: Text(s.cancel),
                    ),
                    const Spacer(),
                    FilledButton(
                      key: const Key('approval-reject-with-feedback'),
                      style: FilledButton.styleFrom(
                        backgroundColor: c.danger,
                        foregroundColor: Colors.white,
                        minimumSize: const Size(0, Sizes.buttonSm),
                      ),
                      onPressed: busy
                          ? null
                          : () => widget.onAnswer(a, false, feedback: _feedbackCtrl.text),
                      child: Text(s.sendRejection),
                    ),
                  ],
                ),
              ] else ...[
                const SizedBox(height: Space.x3_5),
                Row(
                  children: [
                    Expanded(
                      child: OutlinedButton(
                        key: const Key('approval-reject'),
                        style: OutlinedButton.styleFrom(minimumSize: const Size(0, Sizes.buttonSm + 4)),
                        onPressed: busy ? null : () => widget.onAnswer(a, false),
                        child: Text(s.reject),
                      ),
                    ),
                    if (canApprove) ...[
                      const SizedBox(width: Space.x3),
                      Expanded(
                        child: DecoratedBox(
                          decoration: BoxDecoration(
                            gradient: busy ? null : c.accentGradient,
                            borderRadius: BorderRadius.circular(Radii.pill),
                          ),
                          child: FilledButton(
                            key: const Key('approval-approve'),
                            style: FilledButton.styleFrom(
                              minimumSize: const Size(0, Sizes.buttonSm + 4),
                              backgroundColor: Colors.transparent,
                              foregroundColor: c.onAccent,
                              disabledBackgroundColor: c.surfaceMuted,
                            ),
                            onPressed: busy
                                ? null
                                : () => widget.onAnswer(
                                    a,
                                    true,
                                    choice: a.isPlan ? _planChoice : null,
                                  ),
                            child: Text(s.approve),
                          ),
                        ),
                      ),
                    ],
                  ],
                ),
                if (!a.isPlan && a.canAllowSession) ...[
                  const SizedBox(height: Space.x2),
                  SizedBox(
                    width: double.infinity,
                    child: OutlinedButton(
                      key: const Key('approval-allow-session'),
                      style: OutlinedButton.styleFrom(
                        minimumSize: const Size(0, Sizes.buttonSm),
                        side: BorderSide(color: c.accent.withValues(alpha: 0.4)),
                        foregroundColor: c.accentText,
                      ),
                      onPressed: busy
                          ? null
                          : () => widget.onAnswer(a, true, optionId: _sessionOptionId(a)),
                      child: Text(s.allowForSession),
                    ),
                  ),
                ],
                const SizedBox(height: Space.x1),
                Align(
                  alignment: Alignment.centerRight,
                  child: TextButton(
                    key: const Key('approval-feedback-toggle'),
                    style: TextButton.styleFrom(
                      padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: 2),
                      minimumSize: const Size(0, 28),
                      tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                    ),
                    onPressed: busy ? null : () => setState(() => _showFeedback = true),
                    child: Text(s.rejectWithFeedback, style: t.caption.copyWith(color: c.textSecondary)),
                  ),
                ),
              ],
            ],
          ],
        ),
      ),
    );
  }
}

class _PlanModeChip extends StatelessWidget {
  const _PlanModeChip({super.key, required this.label, required this.selected, this.onTap});
  final String label;
  final bool selected;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Pressable(
      onTap: onTap ?? () {},
      borderRadius: BorderRadius.circular(Radii.pill),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: Space.x1),
        decoration: BoxDecoration(
          color: selected ? c.accentSoft : c.surfaceMuted,
          borderRadius: BorderRadius.circular(Radii.pill),
          border: Border.all(color: selected ? c.accent : c.cardBorder, width: 0.8),
        ),
        child: Text(
          label,
          style: t.caption.copyWith(
            color: selected ? c.accentText : c.textSecondary,
            fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
          ),
        ),
      ),
    );
  }
}

/// Rounded capsule composer: multimodal attachments, quick slash commands, voice dictation, and send / stop.
class Composer extends StatelessWidget {
  const Composer({
    super.key,
    required this.controller,
    required this.online,
    required this.running,
    required this.sending,
    required this.onSend,
    required this.onStop,
    this.attachments = const [],
    this.onPickImages,
    this.onRemoveAttachment,
    this.showSlash = false,
    this.onToggleSlash,
    this.onPickCommand,
    this.listening = false,
    this.onToggleVoice,
  });
  final TextEditingController controller;
  final bool online;
  final bool running;
  final bool sending;
  final VoidCallback onSend;
  final VoidCallback onStop;
  final List<PendingImageAttachment> attachments;
  final VoidCallback? onPickImages;
  final ValueChanged<int>? onRemoveAttachment;
  final bool showSlash;
  final VoidCallback? onToggleSlash;
  final ValueChanged<String>? onPickCommand;
  final bool listening;
  final VoidCallback? onToggleVoice;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final hasText = controller.text.trim().isNotEmpty;
    final hasContent = hasText || attachments.isNotEmpty;
    final canSend = online && !sending && hasContent;
    final showStop = online && running && !hasContent;

    final Widget action = showStop
        ? IconButton(
            key: const Key('composer-stop'),
            tooltip: s.stop,
            onPressed: onStop,
            style: IconButton.styleFrom(
              backgroundColor: c.brand,
              foregroundColor: c.onBrand,
              fixedSize: const Size.square(Sizes.composerAction),
              minimumSize: const Size.square(Sizes.composerAction),
              padding: EdgeInsets.zero,
            ),
            icon: NomiIcon(NomiIconData.playerStop, size: IconSizes.sm, color: c.onBrand),
          )
        : IconButton(
            key: const Key('composer-send'),
            tooltip: s.send,
            onPressed: canSend ? onSend : null,
            style: IconButton.styleFrom(
              backgroundColor: c.accent,
              foregroundColor: c.onAccent,
              disabledBackgroundColor: c.border,
              disabledForegroundColor: c.surface,
              fixedSize: const Size.square(Sizes.composerAction),
              minimumSize: const Size.square(Sizes.composerAction),
              padding: EdgeInsets.zero,
            ),
            icon: NomiIcon(
              NomiIconData.arrowUp,
              size: IconSizes.md,
              color: canSend ? c.onAccent : c.surface,
              strokeWidth: 2.0,
            ),
          );

    return Padding(
      padding: const EdgeInsets.fromLTRB(Space.x3, Space.x1, Space.x3, Space.x3),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          if (showSlash && online)
            Container(
              key: const Key('composer-slash-panel'),
              margin: const EdgeInsets.only(bottom: Space.x1_5),
              padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: Space.x1_5),
              decoration: BoxDecoration(
                color: c.surface,
                borderRadius: BorderRadius.circular(Radii.md),
                border: Border.all(color: c.cardBorder, width: 0.75),
                boxShadow: c.subtleShadow,
              ),
              child: SingleChildScrollView(
                scrollDirection: Axis.horizontal,
                child: Row(
                  children: [
                    for (var i = 0; i < _quickCommands.length; i++) ...[
                      if (i > 0) const SizedBox(width: Space.x1_5),
                      ActionChip(
                        key: Key('slash-cmd-${_quickCommands[i].substring(1)}'),
                        label: Text(_quickCommands[i], style: t.mono.copyWith(fontSize: 12.5, color: c.accentText)),
                        backgroundColor: c.accentSoft,
                        side: BorderSide(color: c.accent.withValues(alpha: 0.25), width: 0.6),
                        materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
                        visualDensity: VisualDensity.compact,
                        onPressed: () => onPickCommand?.call(_quickCommands[i]),
                      ),
                    ],
                  ],
                ),
              ),
            ),
          if (attachments.isNotEmpty)
            Container(
              height: 68,
              margin: const EdgeInsets.only(bottom: Space.x1_5),
              child: ListView.separated(
                scrollDirection: Axis.horizontal,
                itemCount: attachments.length,
                separatorBuilder: (_, _) => const SizedBox(width: Space.x2),
                itemBuilder: (context, i) => Stack(
                  clipBehavior: Clip.none,
                  children: [
                    ClipRRect(
                      borderRadius: BorderRadius.circular(Radii.sm),
                      child: Image.memory(
                        Uint8List.fromList(attachments[i].bytes),
                        width: 60,
                        height: 60,
                        fit: BoxFit.cover,
                      ),
                    ),
                    Positioned(
                      top: -4,
                      right: -4,
                      child: InkWell(
                        key: Key('composer-remove-image-$i'),
                        onTap: () => onRemoveAttachment?.call(i),
                        child: Container(
                          width: 20,
                          height: 20,
                          decoration: BoxDecoration(
                            color: c.danger,
                            shape: BoxShape.circle,
                            border: Border.all(color: c.surface, width: 1.5),
                          ),
                          alignment: Alignment.center,
                          child: const NomiIcon(NomiIconData.x, size: 11, color: Colors.white),
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ),
          if (listening)
            Padding(
              padding: const EdgeInsets.only(left: Space.x2, bottom: Space.x1),
              child: Text(
                s.voiceListening,
                style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
              ),
            ),
          Container(
            constraints: const BoxConstraints(minHeight: Space.x12),
            padding: const EdgeInsets.fromLTRB(Space.x1_5, Space.x1_5, Space.x1_5, Space.x1_5),
            decoration: BoxDecoration(
              color: c.surface,
              borderRadius: BorderRadius.circular(Radii.xl),
              border: Border.all(color: listening ? c.accent : c.cardBorder, width: listening ? 1.1 : 0.75),
              boxShadow: c.cardShadow,
            ),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.end,
              children: [
                if (onPickImages != null)
                  IconButton(
                    key: const Key('composer-attach'),
                    tooltip: s.attachImage,
                    onPressed: online && !sending ? onPickImages : null,
                    visualDensity: VisualDensity.compact,
                    constraints: const BoxConstraints.tightFor(width: 34, height: 34),
                    padding: EdgeInsets.zero,
                    icon: NomiIcon(
                      NomiIconData.photo,
                      size: IconSizes.md,
                      color: online ? c.textSecondary : c.textTertiary,
                    ),
                  ),
                if (onToggleSlash != null)
                  IconButton(
                    key: const Key('composer-slash'),
                    tooltip: s.slashCommands,
                    onPressed: online ? onToggleSlash : null,
                    visualDensity: VisualDensity.compact,
                    constraints: const BoxConstraints.tightFor(width: 32, height: 34),
                    padding: EdgeInsets.zero,
                    icon: NomiIcon(
                      NomiIconData.command,
                      size: IconSizes.sm,
                      color: showSlash ? c.accentText : (online ? c.textSecondary : c.textTertiary),
                    ),
                  ),
                const SizedBox(width: Space.x1),
                Expanded(
                  child: Padding(
                    padding: const EdgeInsets.only(bottom: Space.x1_5),
                    child: TextField(
                      key: const Key('composer'),
                      controller: controller,
                      enabled: online,
                      minLines: 1,
                      maxLines: 6,
                      style: t.body.copyWith(height: 1.42),
                      textInputAction: TextInputAction.newline,
                      decoration: InputDecoration(
                        hintText: online ? s.composerHint : s.composerOffline,
                        contentPadding: EdgeInsets.zero,
                      ),
                    ),
                  ),
                ),
                if (onToggleVoice != null)
                  IconButton(
                    key: const Key('composer-voice'),
                    tooltip: s.voiceInput,
                    onPressed: online ? onToggleVoice : null,
                    visualDensity: VisualDensity.compact,
                    constraints: const BoxConstraints.tightFor(width: 34, height: 34),
                    padding: EdgeInsets.zero,
                    icon: NomiIcon(
                      NomiIconData.microphone,
                      size: IconSizes.md,
                      color: listening ? c.accent : (online ? c.textSecondary : c.textTertiary),
                    ),
                  ),
                const SizedBox(width: Space.x1),
                AnimatedSwitcher(
                  duration: Motion.fast,
                  transitionBuilder: (child, a) => ScaleTransition(scale: a, child: child),
                  child: KeyedSubtree(key: ValueKey(showStop), child: action),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _MessageImagesStrip extends StatelessWidget {
  const _MessageImagesStrip({required this.images});
  final List<MessageImage> images;

  @override
  Widget build(BuildContext context) {
    return Wrap(
      spacing: Space.x2,
      runSpacing: Space.x2,
      children: [
        for (final img in images) _MessageImageThumb(image: img),
      ],
    );
  }
}

class _MessageImageThumb extends StatelessWidget {
  const _MessageImageThumb({required this.image});
  final MessageImage image;

  @override
  Widget build(BuildContext context) {
    if (image.localBytes != null && image.localBytes!.isNotEmpty) {
      final bytes = Uint8List.fromList(image.localBytes!);
      return _wrapPreview(context, bytes, Image.memory(bytes, width: 120, height: 90, fit: BoxFit.cover));
    }
    if (image.thumb.startsWith('data:image/')) {
      try {
        final bytes = UriData.parse(image.thumb).contentAsBytes();
        return _wrapPreview(context, bytes, Image.memory(bytes, width: 120, height: 90, fit: BoxFit.cover));
      } on Object {
        // Fall through to remote asset URL.
      }
    }
    if (image.thumb.isNotEmpty) {
      try {
        final bytes = base64Decode(image.thumb);
        return _wrapPreview(context, bytes, Image.memory(bytes, width: 120, height: 90, fit: BoxFit.cover));
      } on Object {
        // Ignore invalid base64.
      }
    }
    if (image.url.isNotEmpty) {
      return SizedBox(
        width: 140,
        child: MarkdownImage(src: image.url),
      );
    }
    return const SizedBox.shrink();
  }

  Widget _wrapPreview(BuildContext context, Uint8List bytes, Widget child) {
    return GestureDetector(
      onTap: () => showDialog<void>(
        context: context,
        builder: (ctx) => GestureDetector(
          onTap: () => Navigator.of(ctx).pop(),
          child: InteractiveViewer(child: Center(child: Image.memory(bytes))),
        ),
      ),
      child: ClipRRect(
        borderRadius: BorderRadius.circular(Radii.sm),
        child: child,
      ),
    );
  }
}

class _AssistantMetaLine extends StatelessWidget {
  const _AssistantMetaLine({required this.stopped, required this.durationMs});
  final bool stopped;
  final int durationMs;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final s = S.of(context);
    final parts = <String>[
      if (stopped) s.stoppedTag,
      if (durationMs >= 1000) '${(durationMs / 1000).toStringAsFixed(1)}s',
    ];
    return Text(
      parts.join(' · '),
      style: t.caption.copyWith(color: c.textTertiary),
    );
  }
}

class _SessionControlsBar extends StatelessWidget {
  const _SessionControlsBar({
    required this.backend,
    required this.modelDisplay,
    required this.effort,
    required this.projectLabel,
    required this.hasProject,
    required this.quota,
    required this.showQuota,
    required this.onTapModel,
    required this.onTapFolder,
    required this.onTapQuota,
  });

  final String backend;
  final String modelDisplay;
  final String effort;
  final String projectLabel;
  final bool hasProject;
  final QuotaEntry? quota;
  final bool showQuota;
  final VoidCallback onTapModel;
  final VoidCallback onTapFolder;
  final VoidCallback onTapQuota;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final fallbackBackend = backendName(backend).isNotEmpty ? backendName(backend) : 'Nomi';
    final modelText = modelDisplay.isNotEmpty ? modelDisplay : fallbackBackend;
    final effortText = effort.isNotEmpty ? s.effortLabel(effort) : '';
    final fullLabel = effortText.isNotEmpty ? '$modelText · $effortText' : modelText;
    final folderText = projectLabel.isNotEmpty ? projectLabel : s.folderUnbound;
    final minRem = quota?.minRemainingPercent;
    final tight = quota?.tightestWindow;
    final quotaColor = (tight?.isDanger ?? false)
        ? c.danger
        : ((tight?.isWarning ?? false) ? const Color(0xFFD97706) : c.accentText);

    return Padding(
      padding: const EdgeInsets.fromLTRB(Space.x3_5, Space.x1, Space.x3_5, 0),
      child: SingleChildScrollView(
        scrollDirection: Axis.horizontal,
        child: Row(
          children: [
            Pressable(
              onTap: onTapModel,
              borderRadius: BorderRadius.circular(Radii.pill),
              child: Container(
                key: const Key('model-selector-pill'),
                constraints: const BoxConstraints(maxWidth: 210),
                padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: 5),
                decoration: BoxDecoration(
                  color: c.surface,
                  borderRadius: BorderRadius.circular(Radii.pill),
                  border: Border.all(color: c.cardBorder, width: 0.75),
                ),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    AgentIcon(backend: backend, fallback: NomiIconData.sparkles, size: 15),
                    const SizedBox(width: 5),
                    Flexible(
                      child: Text(
                        fullLabel,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: t.caption.copyWith(color: c.text, fontWeight: FontWeight.w600),
                      ),
                    ),
                    const SizedBox(width: 3),
                    NomiIcon(NomiIconData.chevronDown, size: 12, color: c.textSecondary),
                  ],
                ),
              ),
            ),
            const SizedBox(width: Space.x1_5),
            Pressable(
              onTap: onTapFolder,
              borderRadius: BorderRadius.circular(Radii.pill),
              child: Container(
                key: const Key('session-folder-pill'),
                constraints: const BoxConstraints(maxWidth: 132),
                padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: 5),
                decoration: BoxDecoration(
                  color: hasProject ? c.accentSoft : c.surface,
                  borderRadius: BorderRadius.circular(Radii.pill),
                  border: Border.all(
                    color: hasProject ? c.accent.withValues(alpha: 0.4) : c.cardBorder,
                    width: 0.75,
                  ),
                ),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    NomiIcon(
                      NomiIconData.folder,
                      size: 13,
                      color: hasProject ? c.accentText : c.textSecondary,
                    ),
                    const SizedBox(width: 4),
                    Flexible(
                      child: Text(
                        folderText,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: t.caption.copyWith(
                          color: hasProject ? c.accentText : c.textSecondary,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ),
            if (showQuota) ...[
              const SizedBox(width: Space.x1_5),
              Pressable(
                onTap: onTapQuota,
                borderRadius: BorderRadius.circular(Radii.pill),
                child: Container(
                  key: const Key('session-quota-pill'),
                  padding: const EdgeInsets.symmetric(horizontal: Space.x2_5, vertical: 5),
                  decoration: BoxDecoration(
                    color: c.surface,
                    borderRadius: BorderRadius.circular(Radii.pill),
                    border: Border.all(color: c.cardBorder, width: 0.75),
                  ),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Container(
                        width: 6,
                        height: 6,
                        decoration: BoxDecoration(
                          color: minRem != null ? quotaColor : c.textTertiary,
                          shape: BoxShape.circle,
                        ),
                      ),
                      const SizedBox(width: 5),
                      Text(
                        minRem != null ? s.quotaRemaining(minRem) : s.quotaRefresh,
                        style: t.caption.copyWith(
                          color: minRem != null ? quotaColor : c.textSecondary,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }
}
