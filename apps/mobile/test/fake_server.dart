import 'dart:async';
import 'dart:convert';

import 'package:nomi_mobile/core/errors.dart';
import 'package:nomi_mobile/core/models.dart';
import 'package:nomi_mobile/core/transport.dart';

typedef Handler = FutureOr<Object?> Function(Map<String, dynamic> params);

/// An in-memory mobilecp.v1 server: handlers per method, push() for events.
class FakeServer {
  final handlers = <String, Handler>{};
  final links = <FakeLink>[];
  final calls = <String>[];
  FakeLink? get current {
    for (final l in links.reversed) {
      if (!l.isClosed) return l;
    }
    return null;
  }

  FakeLink connect(String route) {
    final l = FakeLink(route, this);
    links.add(l);
    return l;
  }

  void push(String event, Map<String, Object?> data) {
    current?._deliver(jsonEncode({'v': 1, 'event': event, 'data': {...data, 'type': event}}));
  }

  void _handle(FakeLink l, String text) {
    final f = jsonDecode(text) as Map<String, dynamic>;
    final method = f['method'] as String;
    calls.add(method);
    final h = handlers[method];
    Future<void> reply() async {
      Object? out;
      try {
        if (h == null) throw RpcError('NOT_FOUND', method);
        final result = await h((f['params'] as Map?)?.cast<String, dynamic>() ?? {});
        out = {'v': 1, 'id': f['id'], 'result': result};
      } on RpcError catch (e) {
        out = {'v': 1, 'id': f['id'], 'error': {'code': e.code, 'message': e.message}};
      }
      l._deliver(jsonEncode(out));
    }
    scheduleMicrotask(reply);
  }
}

class FakeLink implements Link {
  FakeLink(this.route, this.server);
  @override
  final String route;
  final FakeServer server;
  final _out = StreamController<String>.broadcast();
  bool _closed = false;

  void _deliver(String text) {
    if (!_closed) _out.add(text);
  }

  @override
  Stream<String> get messages => _out.stream;
  @override
  bool get isClosed => _closed;
  @override
  void send(String text) {
    if (_closed) throw RpcError('DISCONNECTED');
    server._handle(this, text);
  }

  /// Simulates the network dropping.
  void drop() {
    if (_closed) return;
    _closed = true;
    _out.close();
  }

  @override
  Future<void> close() async => drop();
}

/// Dialer scripted per call: each entry is 'ok' or an error code.
class FakeDialer implements Dialer {
  FakeDialer(this.server);
  final FakeServer server;
  final dials = <String>[];
  final directResults = <String, String>{}; // "host:port" → 'ok' | code
  final servers = <String, FakeServer>{}; // optional per-host server
  String relayResult = 'ok';

  FakeServer _server(String host, int port) => servers['$host:$port'] ?? server;

  @override
  Future<Link> direct({required String host, required int port, required String pin, String? token}) async {
    dials.add('direct $host:$port${token == null ? ' pair' : ''}');
    final r = directResults['$host:$port'] ?? 'UNREACHABLE';
    if (r != 'ok') throw RpcError(r);
    return _server(host, port).connect('direct');
  }

  @override
  Future<Link> relay({required RelayCreds relay, required String token}) async {
    dials.add('relay');
    if (relayResult != 'ok') throw RpcError(relayResult);
    return server.connect('relay');
  }
}
