import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/errors.dart';
import '../core/models.dart';
import '../core/session_stream.dart';
import 'scope.dart';
import 'status_line.dart';
import 'strings.dart';

/// One session: transcript, the pinned approval card, and the composer with send and stop
/// (principles 4–6 and 8).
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
    unawaited(_client!.openSession(widget.summary.id).then((s) {
      if (!mounted) {
        _client!.closeSession(s);
        return;
      }
      s.changed.listen(_onStream);
      setState(() {
        _stream = s;
        _shape = _shapeOf(s);
      });
    }));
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
    return Object.hash(s.messages.length, last?.id.isEmpty == true ? identityHashCode(last) : last?.id,
        s.messages.isEmpty ? null : s.messages.first.id, Object.hashAll(s.approvals.map((a) => a.id)), s.summary?.status,
        s.more, s.live, s.lastError);
  }

  void _onStream() {
    final s = _stream;
    if (s == null || !mounted) return;
    final shape = _shapeOf(s);
    if (shape != _shape) setState(() => _shape = shape);
  }

  void _onScroll() {
    // The list is reversed: offset 0 is the newest message, so it follows new output only while
    // the reader is already at the bottom.
    final away = _scroll.hasClients && _scroll.offset > 40;
    if (away != _showLatest) setState(() => _showLatest = away);
  }

  void _toLatest() {
    _scroll.animateTo(0, duration: const Duration(milliseconds: 250), curve: Curves.easeOut);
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
    } on Object {
      if (_text.text.isEmpty) _text.text = text;
      _snack(str.sendFailed);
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
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(msg), behavior: SnackBarBehavior.floating));
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = Theme.of(context);
    final stream = _stream;
    final summary = stream?.summary ?? widget.summary;
    return Scaffold(
      appBar: AppBar(
        toolbarHeight: 60,
        title: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(summary.title.isEmpty ? s.untitled : summary.title,
              maxLines: 1, overflow: TextOverflow.ellipsis, style: t.textTheme.titleMedium),
          const SizedBox(height: 2),
          const StatusLine(),
        ]),
      ),
      body: SafeArea(
        top: false,
        child: Column(children: [
          Expanded(
            child: Stack(children: [
              if (stream == null)
                const SizedBox.expand()
              else if (stream.messages.isEmpty)
                Center(
                    child: SignalBuilder(
                        signal: _client!.changed,
                        builder: (context) => Text(_client!.phase == Phase.offline && !stream.live ? s.noCache : s.emptySession,
                            style: t.textTheme.bodySmall)))
              else
                _Transcript(stream: stream, controller: _scroll),
              if (_showLatest)
                Positioned(
                  bottom: 12,
                  left: 0,
                  right: 0,
                  child: Center(
                    child: ActionChip(
                      key: const Key('back-to-latest'),
                      avatar: const Icon(Icons.arrow_downward, size: 16),
                      label: Text(s.backToLatest),
                      onPressed: _toLatest,
                      shape: const StadiumBorder(),
                      backgroundColor: t.colorScheme.surface,
                      side: BorderSide(color: t.colorScheme.outline),
                    ),
                  ),
                ),
            ]),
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
            builder: (context) => _Composer(
              controller: _text,
              online: _client!.phase == Phase.online,
              running: summary.status == SessionStatus.running || summary.status == SessionStatus.waitingApproval,
              sending: _sending,
              onSend: _send,
              onStop: _stop,
            ),
          ),
        ]),
      ),
    );
  }
}

class _Transcript extends StatelessWidget {
  const _Transcript({required this.stream, required this.controller});
  final SessionStream stream;
  final ScrollController controller;

  @override
  Widget build(BuildContext context) {
    final msgs = stream.messages;
    final extra = stream.more ? 1 : 0;
    return SelectionArea(
      child: ListView.builder(
        key: const Key('transcript'),
        controller: controller,
        reverse: true,
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
        itemCount: msgs.length + extra,
        itemBuilder: (context, i) {
          if (i == msgs.length) {
            return Padding(
              padding: const EdgeInsets.symmetric(vertical: 16),
              child: Center(child: Text(S.of(context).earlierOnComputer, style: Theme.of(context).textTheme.bodySmall)),
            );
          }
          final m = msgs[msgs.length - 1 - i];
          return RepaintBoundary(
            child: MessageTile(key: ValueKey(m.id.isEmpty ? 'i${msgs.length - 1 - i}' : m.id), stream: stream, message: m),
          );
        },
      ),
    );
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
    final t = Theme.of(context);
    final m = _m;
    final imgs = m.images > 0 ? s.images(m.images) : '';
    switch (m.role) {
      case 'user':
        return Padding(
          padding: const EdgeInsets.symmetric(vertical: 6),
          child: Align(
            alignment: Alignment.centerRight,
            child: ConstrainedBox(
              constraints: BoxConstraints(maxWidth: MediaQuery.sizeOf(context).width * 0.8),
              child: Opacity(
                opacity: m.pending ? 0.55 : 1,
                child: DecoratedBox(
                  decoration: BoxDecoration(color: t.colorScheme.surfaceContainerHighest, borderRadius: BorderRadius.circular(18)),
                  child: Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
                    child: Text([m.text, if (imgs.isNotEmpty) imgs].join('\n'), style: t.textTheme.bodyLarge),
                  ),
                ),
              ),
            ),
          ),
        );
      case 'assistant':
        return Padding(
          padding: const EdgeInsets.symmetric(vertical: 8),
          child: Text([m.partial ? '${m.text} ▍' : m.text, if (imgs.isNotEmpty) imgs].join('\n'), style: t.textTheme.bodyLarge),
        );
      default:
        // Tool and system lines: one quiet gray line, never a card (principle 5).
        return Padding(
          padding: const EdgeInsets.symmetric(vertical: 4),
          child: Text(m.text.replaceAll('\n', ' '), maxLines: 2, overflow: TextOverflow.ellipsis, style: t.textTheme.bodySmall),
        );
    }
  }
}

/// Pinned above the composer while the session waits on the user (principle 6). Plans can only
/// be rejected from the phone; they are approved on the computer.
class ApprovalCard extends StatelessWidget {
  const ApprovalCard(
      {super.key, required this.approval, required this.more, required this.busy, this.offline = false, required this.onAnswer});
  final PendingApproval approval;
  final int more;
  final bool busy;
  final bool offline;
  final void Function(PendingApproval a, bool approve) onAnswer;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = Theme.of(context);
    final a = approval;
    final head = a.toolName.isNotEmpty ? s.toolWants(a.toolName) : s.approvalNeeded;
    return Container(
      key: const Key('approval-card'),
      width: double.infinity,
      decoration: BoxDecoration(border: Border(top: BorderSide(color: t.colorScheme.outline))),
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          Expanded(child: Text(head, style: t.textTheme.bodyMedium?.copyWith(fontWeight: FontWeight.w600))),
          if (more > 0) Text(s.moreApprovals(more), key: const Key('approval-more'), style: t.textTheme.bodySmall),
        ]),
        if (a.summary.isNotEmpty) ...[
          const SizedBox(height: 4),
          Text(a.summary, maxLines: 4, overflow: TextOverflow.ellipsis, style: t.textTheme.bodyMedium),
        ],
        if (a.isPlan) ...[
          const SizedBox(height: 4),
          Text(s.planOnComputer, style: t.textTheme.bodySmall),
        ],
        if (offline) ...[
          const SizedBox(height: 4),
          Text(s.answerNeedsOnline, key: const Key('approval-offline'), style: t.textTheme.bodySmall),
        ],
        const SizedBox(height: 10),
        Row(children: [
          Expanded(
            child: OutlinedButton(
              key: const Key('approval-reject'),
              onPressed: busy ? null : () => onAnswer(a, false),
              child: Text(s.reject),
            ),
          ),
          if (!a.isPlan) ...[
            const SizedBox(width: 12),
            Expanded(
              child: FilledButton(
                key: const Key('approval-approve'),
                onPressed: busy ? null : () => onAnswer(a, true),
                child: Text(s.approve),
              ),
            ),
          ],
        ]),
      ]),
    );
  }
}

class _Composer extends StatelessWidget {
  const _Composer(
      {required this.controller,
      required this.online,
      required this.running,
      required this.sending,
      required this.onSend,
      required this.onStop});
  final TextEditingController controller;
  final bool online;
  final bool running;
  final bool sending;
  final VoidCallback onSend;
  final VoidCallback onStop;

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = Theme.of(context);
    final canSend = online && !sending && controller.text.trim().isNotEmpty;
    return Container(
      decoration: BoxDecoration(border: Border(top: BorderSide(color: t.colorScheme.outline))),
      padding: const EdgeInsets.fromLTRB(12, 8, 8, 8),
      child: Row(crossAxisAlignment: CrossAxisAlignment.end, children: [
        Expanded(
          child: TextField(
            key: const Key('composer'),
            controller: controller,
            enabled: online,
            minLines: 1,
            maxLines: 5,
            textInputAction: TextInputAction.newline,
            decoration: InputDecoration(
              hintText: online ? s.composerHint : s.composerOffline,
              border: InputBorder.none,
              isDense: true,
              contentPadding: const EdgeInsets.symmetric(horizontal: 4, vertical: 12),
            ),
          ),
        ),
        if (running && online)
          IconButton(
            key: const Key('composer-stop'),
            tooltip: s.stop,
            onPressed: onStop,
            icon: const Icon(Icons.stop_rounded),
            style: IconButton.styleFrom(side: BorderSide(color: t.colorScheme.onSurfaceVariant)),
          ),
        const SizedBox(width: 4),
        IconButton.filled(
          key: const Key('composer-send'),
          tooltip: s.send,
          onPressed: canSend ? onSend : null,
          icon: const Icon(Icons.arrow_upward_rounded),
        ),
      ]),
    );
  }
}
