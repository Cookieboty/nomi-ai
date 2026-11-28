// One open session: history first, then a subscription with after = the history watermark.
// Events carry a monotonically increasing seq; anything at or below what was already applied is a
// duplicate. While the subscribe call is in flight, live events are buffered and applied after the
// replay, in seq order, so nothing is lost or applied twice. Streaming updates of one message reuse
// its id and replace the text in place (only that row repaints).

import 'models.dart';
import 'rpc.dart';
import 'signal.dart';

class SessionStream {
  SessionStream(this.id);
  final String id;

  /// Fires when anything in the transcript or approvals changes.
  final changed = Signal();

  /// Per-message revision, so a list row can repaint alone while text streams in.
  final messageRevision = <String, int>{};

  SessionSummary? summary;
  final List<HistoryMessage> messages = [];
  final Map<String, int> _index = {};
  final List<PendingApproval> approvals = [];
  bool more = false;
  bool live = false;
  String? lastError;
  int _seq = 0;
  bool _buffering = false;
  final List<RpcEvent> _buffer = [];
  int _localSeq = 0;

  int get watermark => _seq;

  /// Replace everything from a sessions.history result.
  void applyHistory(Map<String, dynamic> h) {
    summary = SessionSummary.fromJson(h['session']) ?? summary;
    final pending = messages.where((m) => m.pending).toList();
    messages.clear();
    _index.clear();
    for (final e in (h['events'] as List? ?? const [])) {
      final m = HistoryMessage.fromJson(e);
      if (m != null) _put(m);
    }
    for (final p in pending) {
      if (!_echoed(p)) _put(p);
    }
    approvals
      ..clear()
      ..addAll((h['approvals'] as List? ?? const []).map(PendingApproval.fromJson).whereType<PendingApproval>());
    more = h['more'] == true;
    _seq = (h['watermark'] as num?)?.toInt() ?? 0;
    changed.notify();
  }

  void beginSubscribe() {
    _buffering = true;
    _buffer.clear();
  }

  void applySubscribe(Map<String, dynamic> r) {
    summary = SessionSummary.fromJson(r['session']) ?? summary;
    approvals
      ..clear()
      ..addAll((r['approvals'] as List? ?? const []).map(PendingApproval.fromJson).whereType<PendingApproval>());
    final replay = [
      for (final d in (r['replay'] as List? ?? const []))
        if (d is Map<String, dynamic>) RpcEvent('${d['type'] ?? ''}', d),
      ..._buffer,
    ]..sort((a, b) => _seqOf(a).compareTo(_seqOf(b)));
    _buffering = false;
    _buffer.clear();
    live = true;
    for (final e in replay) {
      _apply(e);
    }
    changed.notify();
  }

  void endLive() {
    live = false;
    _buffering = false;
    _buffer.clear();
    changed.notify();
  }

  /// A live event for this session.
  void onEvent(RpcEvent e) {
    if (_buffering) {
      _buffer.add(e);
      return;
    }
    if (_apply(e)) changed.notify();
  }

  /// Local echo while sessions.send is in flight.
  HistoryMessage addPending(String text) {
    final m = HistoryMessage(id: 'local-${++_localSeq}', role: 'user', text: text, pending: true);
    _put(m);
    changed.notify();
    return m;
  }

  void dropPending(HistoryMessage m) {
    final i = _index.remove(m.id);
    if (i == null) return;
    messages.removeAt(i);
    _reindex();
    changed.notify();
  }

  void removeApproval(String approvalId) {
    approvals.removeWhere((a) => a.id == approvalId);
    changed.notify();
  }

  static int _seqOf(RpcEvent e) => (e.data['seq'] as num?)?.toInt() ?? 0;

  bool _apply(RpcEvent e) {
    final seq = _seqOf(e);
    if (seq != 0 && seq <= _seq) return false; // already applied
    if (seq > _seq) _seq = seq;
    final d = e.data;
    switch (e.name) {
      case 'session.message':
        final m = HistoryMessage.fromJson(d['message']);
        if (m == null) return false;
        if (m.role == 'user') _dropEcho(m.text);
        _put(m);
        lastError = null;
        return true;
      case 'session.approval':
        final a = PendingApproval.fromJson(d['approval']);
        if (a == null || approvals.any((x) => x.id == a.id)) return false;
        approvals.add(a);
        return true;
      case 'session.approvalResolved':
        final id = d['approvalId'];
        final before = approvals.length;
        approvals.removeWhere((a) => a.id == id);
        return approvals.length != before;
      case 'session.update':
        summary = SessionSummary.fromJson(d) ?? summary;
        return true;
      case 'session.error':
        lastError = '${d['message'] ?? ''}';
        return true;
    }
    return false;
  }

  void _put(HistoryMessage m) {
    if (m.id.isNotEmpty && _index.containsKey(m.id)) {
      messages[_index[m.id]!] = m;
      messageRevision[m.id] = (messageRevision[m.id] ?? 0) + 1;
      return;
    }
    if (m.id.isNotEmpty) _index[m.id] = messages.length;
    messages.add(m);
  }

  bool _echoed(HistoryMessage p) => messages.any((m) => !m.pending && m.role == 'user' && m.text == p.text);

  void _dropEcho(String text) {
    final i = messages.indexWhere((m) => m.pending && m.text == text);
    if (i < 0) return;
    _index.remove(messages[i].id);
    messages.removeAt(i);
    _reindex();
  }

  void _reindex() {
    _index.clear();
    for (var i = 0; i < messages.length; i++) {
      if (messages[i].id.isNotEmpty) _index[messages[i].id] = i;
    }
  }
}
