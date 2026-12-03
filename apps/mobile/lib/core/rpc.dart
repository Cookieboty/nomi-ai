// JSON-line RPC over a Link: {"v":1,"id","method","params"} → {"v":1,"id","result"|"error"};
// server events are {"v":1,"event","data"}.

import 'dart:async';
import 'dart:convert';

import 'errors.dart';
import 'transport.dart';

class RpcEvent {
  const RpcEvent(this.name, this.data);
  final String name;
  final Map<String, dynamic> data;
}

class Rpc {
  Rpc(this.link, {this.timeout = const Duration(seconds: 12)}) {
    _sub = link.messages.listen(_onText, onDone: _onDone);
  }
  final Link link;
  final Duration timeout;
  late final StreamSubscription<String> _sub;
  final _pending = <String, Completer<Map<String, dynamic>>>{};
  final _events = StreamController<RpcEvent>.broadcast(sync: true);
  final _closed = Completer<void>();
  var _next = 0;

  Stream<RpcEvent> get events => _events.stream;

  /// Completes when the link is gone.
  Future<void> get done => _closed.future;
  bool get isClosed => _closed.isCompleted;

  Future<Map<String, dynamic>> call(String method, [Map<String, Object?>? params]) {
    if (isClosed) return Future.error(RpcError('DISCONNECTED'));
    final id = '${++_next}';
    final c = Completer<Map<String, dynamic>>();
    _pending[id] = c;
    try {
      link.send(jsonEncode({'v': 1, 'id': id, 'method': method, 'params': params ?? const {}}));
    } on Object {
      _pending.remove(id);
      return Future.error(RpcError('DISCONNECTED'));
    }
    return c.future.timeout(timeout, onTimeout: () {
      _pending.remove(id);
      throw RpcError('TIMEOUT', method);
    });
  }

  void _onText(String text) {
    Object? f;
    try {
      f = jsonDecode(text);
    } on FormatException {
      return;
    }
    if (f is! Map) return;
    final ev = f['event'];
    if (ev is String) {
      final d = f['data'];
      _events.add(RpcEvent(ev, d is Map<String, dynamic> ? d : <String, dynamic>{}));
      return;
    }
    final c = _pending.remove('${f['id']}');
    if (c == null) return;
    final err = f['error'];
    if (err is Map) {
      c.completeError(RpcError('${err['code'] ?? 'ERROR'}', '${err['message'] ?? ''}'));
    } else {
      final r = f['result'];
      c.complete(r is Map<String, dynamic> ? r : <String, dynamic>{});
    }
  }

  void _onDone() {
    for (final c in _pending.values) {
      c.completeError(RpcError('DISCONNECTED'));
    }
    _pending.clear();
    if (!_closed.isCompleted) _closed.complete();
    _events.close();
  }

  Future<void> close() async {
    await link.close();
    _onDone();
    // The subscription stops at once; its future only reports cleanup. Not awaiting it also keeps
    // Flutter's fake-clock widget tests from waiting on a root-zone future that never runs there.
    unawaited(_sub.cancel());
  }
}
