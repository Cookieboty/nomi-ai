import 'dart:async';

import 'package:flutter/rendering.dart';
import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/errors.dart';
import '../core/models.dart';
import '../core/session_stream.dart';
import 'chrome.dart';
import 'markdown.dart';
import 'runtime_sheet.dart';
import 'scope.dart';
import 'sessions_screen.dart' show sessionIcon;
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// Offset (px from the newest message) within which the transcript follows new output.
const _followSlack = 40.0;

/// One session: reading-style transcript, the pinned approval card, and the capsule composer
/// with send / stop (principles 4–6 and 8).
class SessionScreen extends StatefulWidget {
  const SessionScreen({super.key, required this.summary});
  final SessionSummary summary;
  @override
  State<SessionScreen> createState() => _SessionScreenState();
}

class _SessionScreenState extends State<SessionScreen> {
  SessionStream? _stream;
  NomiClient? _client;
  final _scroll = ScrollController();
  final _text = TextEditingController();
  bool _showLatest = false;
  bool _answering = false;
  bool _sending = false;
  Object _shape = const Object();
  String? _lastId;
  String? _pendingBottom;
  final _anchor = _Anchor();

  @override
  void initState() {
    super.initState();
    _scroll.addListener(_onScroll);
    _text.addListener(() => setState(() {}));
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (_client != null) return;
    _client = AppScope.of(context).client;
    unawaited(
      _client!.openSession(widget.summary.id).then((s) {
        if (!mounted) {
          _client!.closeSession(s);
          return;
        }
        s.changed.listen(_onStream);
        setState(() {
          _stream = s;
          _shape = _shapeOf(s);
          _lastId = s.messages.isEmpty ? null : s.messages.last.id;
        });
      }),
    );
  }

  @override
  void dispose() {
    final s = _stream;
    if (s != null) {
      s.changed.unlisten(_onStream);
      _client?.closeSession(s);
    }
    _scroll.dispose();
    _text.dispose();
    super.dispose();
  }

  /// What the list itself depends on. When only a message's text changes the list does not
  /// rebuild; that row repaints alone through its revision (principle 8).
  static Object _shapeOf(SessionStream s) {
    final last = s.messages.isEmpty ? null : s.messages.last;
    return Object.hash(
      s.messages.length,
      last?.id.isEmpty == true ? identityHashCode(last) : last?.id,
      s.messages.isEmpty ? null : s.messages.first.id,
      Object.hashAll(s.approvals.map((a) => a.id)),
      s.summary?.status,
      s.summary?.backend,
      s.more,
      s.live,
      s.lastError,
    );
  }

  void _onStream() {
    final s = _stream;
    if (s == null || !mounted) return;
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

  Future<void> _send() async {
    final s = _stream;
    final text = _text.text.trim();
    if (s == null || text.isEmpty || _sending) return;
    final str = S.of(context);
    setState(() => _sending = true);
    _text.clear();
    try {
      await _client!.send(s, text);
      if (_scroll.hasClients) _toLatest();
    } on Object catch (e) {
      if (_text.text.isEmpty) _text.text = text;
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
      await _client!.cancel(s);
    } on Object {
      _snack(str.stopFailed);
    }
  }

  Future<void> _answer(PendingApproval a, bool approve) async {
    final s = _stream;
    if (s == null || _answering) return;
    final str = S.of(context);
    setState(() => _answering = true);
    try {
      await _client!.answer(s, a, approve: approve);
    } on RpcError {
      _snack(str.answerFailed);
    } on Object {
      _snack(str.answerFailed);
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
            icon: const Icon(Icons.arrow_back_rounded),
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
            Padding(
              padding: const EdgeInsets.only(right: Space.x3),
              child: SignalBuilder(
                signal: _client!.changed,
                builder: (context) {
                  final online = _client!.phase == Phase.online;
                  final activeBackend = summary.backend.isNotEmpty ? summary.backend : widget.summary.backend;
                  final label = backendName(activeBackend).isNotEmpty ? backendName(activeBackend) : 'Nomi';
                  return Pressable(
                    onTap: () {
                      if (!online) {
                        _snack(s.runtimeOnlineRequired);
                        return;
                      }
                      unawaited(showSwitchRuntimeSheet(context, summary: summary, stream: stream));
                    },
                    borderRadius: BorderRadius.circular(Radii.pill),
                    child: Container(
                      key: const Key('runtime-switch-chip'),
                      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
                      decoration: BoxDecoration(
                        color: context.colors.surface,
                        borderRadius: BorderRadius.circular(Radii.pill),
                        border: Border.all(color: context.colors.border),
                      ),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(
                            label,
                            style: t.caption.copyWith(color: context.colors.text, fontWeight: FontWeight.w700),
                          ),
                          const SizedBox(width: 2),
                          Icon(Icons.expand_more_rounded, size: 15, color: context.colors.textSecondary),
                        ],
                      ),
                    ),
                  );
                },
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
                            ? EmptyState(icon: Icons.cloud_off_rounded, title: s.noCache, body: s.noCacheBody)
                            : EmptyState(
                                icon: Icons.chat_bubble_outline_rounded,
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
              SignalBuilder(
                signal: _client!.changed,
                builder: (context) => Composer(
                  controller: _text,
                  online: _client!.phase == Phase.online,
                  running: summary.status == SessionStatus.running || summary.status == SessionStatus.waitingApproval,
                  sending: _sending,
                  onSend: _send,
                  onStop: _stop,
                ),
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
              Icon(Icons.arrow_downward_rounded, size: IconSizes.sm, color: c.text),
              const SizedBox(width: Space.x1 + 2),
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
  });
  final SessionStream stream;
  final ScrollController controller;
  final ScrollPhysics physics;
  final void Function(String id, double? old, double now) onBottomHeight;
  final bool typing;

  @override
  Widget build(BuildContext context) {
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
              padding: const EdgeInsets.symmetric(vertical: Space.x5),
              child: Center(child: Text(S.of(context).earlierOnComputer, style: context.type.caption)),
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
    final imgs = m.images > 0 ? s.images(m.images) : '';
    switch (m.role) {
      case 'user':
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
                      padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x2 + 2),
                      child: LinkifiedText(
                        [m.text, if (imgs.isNotEmpty) imgs].join('\n'),
                        style: t.body.copyWith(height: 1.45),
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
        return Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            MarkdownView(text: m.text, streaming: m.partial),
            if (imgs.isNotEmpty) ...[const SizedBox(height: Space.x2), Text(imgs, style: t.footnote)],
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
}

IconData toolIcon(String name) {
  final n = name.toLowerCase();
  if (n.startsWith('bash') || n.startsWith('shell') || n.startsWith('run')) return Icons.terminal_rounded;
  if (n.startsWith('read') || n.startsWith('view') || n.startsWith('open')) return Icons.description_outlined;
  if (n.startsWith('edit') || n.startsWith('write') || n.startsWith('patch')) return Icons.edit_outlined;
  if (n.startsWith('grep') || n.startsWith('search') || n.startsWith('find') || n.startsWith('glob')) {
    return Icons.search_rounded;
  }
  if (n.startsWith('web') || n.startsWith('fetch')) return Icons.public_rounded;
  return Icons.build_outlined;
}

/// One quiet line per tool call (principle 6); tap to see the full text.
class ToolRow extends StatefulWidget {
  const ToolRow({super.key, required this.text});
  final String text;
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
        rest.trim().isNotEmpty && RegExp(r'^\W*(task|agent|subagent)\b', caseSensitive: false).hasMatch(first);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        InkWell(
          borderRadius: BorderRadius.circular(Radii.sm),
          onTap: more ? () => setState(() => _open = !_open) : null,
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x1 + 2),
            decoration: BoxDecoration(
              color: c.surface.withValues(alpha: 0.7),
              borderRadius: BorderRadius.circular(Radii.sm),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(toolIcon(first), size: IconSizes.sm, color: c.accent),
                const SizedBox(width: Space.x2),
                Flexible(
                  child: Text(first, maxLines: 1, overflow: TextOverflow.ellipsis, style: t.footnote),
                ),
                if (more)
                  AnimatedRotation(
                    turns: _open ? 0.5 : 0,
                    duration: Motion.fast,
                    child: Icon(Icons.expand_more_rounded, size: IconSizes.sm, color: c.textTertiary),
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
                  decoration: BoxDecoration(color: c.surface, borderRadius: BorderRadius.circular(Radii.sm)),
                  child: markdown
                      ? Column(
                          crossAxisAlignment: CrossAxisAlignment.stretch,
                          spacing: Space.x2,
                          children: [
                            Text(first, style: t.mono.copyWith(color: c.textSecondary)),
                            MarkdownView(text: rest, style: t.callout),
                          ],
                        )
                      : Text(widget.text, style: t.mono.copyWith(color: c.textSecondary)),
                )
              : const SizedBox(width: double.infinity),
        ),
      ],
    );
  }
}

/// Pinned above the composer while the session waits on the user (principle 5). Visible but
/// calm: a raised card with an accent hairline, not a coloured slab. Plans are only rejected
/// from the phone.
class ApprovalCard extends StatelessWidget {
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
  final void Function(PendingApproval a, bool approve) onAnswer;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final a = approval;
    final head = a.isPlan ? s.planTitle : (a.toolName.isNotEmpty ? s.toolWants(a.toolName) : s.approvalNeeded);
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
                  width: 36,
                  height: 36,
                  decoration: BoxDecoration(color: c.accentSoft, borderRadius: BorderRadius.circular(Radii.sm)),
                  child: Icon(
                    a.isPlan ? Icons.checklist_rounded : toolIcon(a.toolName),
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
                padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x2 + 2),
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
                        style: t.mono.copyWith(fontSize: 13.5),
                      ),
              ),
            ],
            if (a.isPlan || offline) ...[
              const SizedBox(height: Space.x2),
              Text(
                offline ? s.answerNeedsOnline : s.planOnComputer,
                key: offline ? const Key('approval-offline') : null,
                style: t.footnote,
              ),
            ],
            if (a.id != 'pending-plan') ...[
              const SizedBox(height: Space.x4),
              Row(
                children: [
                  Expanded(
                    child: OutlinedButton(
                      key: const Key('approval-reject'),
                      style: OutlinedButton.styleFrom(minimumSize: const Size(0, Sizes.buttonSm + 4)),
                      onPressed: busy ? null : () => onAnswer(a, false),
                      child: Text(s.reject),
                    ),
                  ),
                  if (!a.isPlan) ...[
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
                          onPressed: busy ? null : () => onAnswer(a, true),
                          child: Text(s.approve),
                        ),
                      ),
                    ),
                  ],
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }
}

/// Rounded capsule: text field plus one round action that morphs between send and stop.
class Composer extends StatelessWidget {
  const Composer({
    super.key,
    required this.controller,
    required this.online,
    required this.running,
    required this.sending,
    required this.onSend,
    required this.onStop,
  });
  final TextEditingController controller;
  final bool online;
  final bool running;
  final bool sending;
  final VoidCallback onSend;
  final VoidCallback onStop;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final hasText = controller.text.trim().isNotEmpty;
    final canSend = online && !sending && hasText;
    final showStop = online && running && !hasText;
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
            icon: const Icon(Icons.stop_rounded, size: IconSizes.md),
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
            icon: const Icon(Icons.arrow_upward_rounded, size: IconSizes.md),
          );
    return Padding(
      padding: const EdgeInsets.fromLTRB(Space.x3, Space.x1, Space.x3, Space.x3),
      child: Container(
        constraints: const BoxConstraints(minHeight: Space.x12),
        padding: const EdgeInsets.fromLTRB(Space.x4, Space.x1 + 2, Space.x1 + 2, Space.x1 + 2),
        decoration: BoxDecoration(
          color: c.surface,
          borderRadius: BorderRadius.circular(Radii.xl),
          boxShadow: c.cardShadow,
        ),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.end,
          children: [
            Expanded(
              child: Padding(
                padding: const EdgeInsets.only(bottom: Space.x2 - 1),
                child: TextField(
                  key: const Key('composer'),
                  controller: controller,
                  enabled: online,
                  minLines: 1,
                  maxLines: 6,
                  style: t.body.copyWith(height: 1.4),
                  textInputAction: TextInputAction.newline,
                  decoration: InputDecoration(
                    hintText: online ? s.composerHint : s.composerOffline,
                    contentPadding: EdgeInsets.zero,
                  ),
                ),
              ),
            ),
            const SizedBox(width: Space.x2),
            AnimatedSwitcher(
              duration: Motion.fast,
              transitionBuilder: (child, a) => ScaleTransition(scale: a, child: child),
              child: KeyedSubtree(key: ValueKey(showStop), child: action),
            ),
          ],
        ),
      ),
    );
  }
}
