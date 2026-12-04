// Links to the computer. Both kinds look the same to the RPC layer: text frames in, text frames out.
//   - DirectLink: wss://host:port/ with the device token in the subprotocol, the certificate checked
//     ONLY against the saved SPKI pin (the desktop's certificate is self-signed; no system trust, and
//     no connection without a pin).
//   - RelayLink: the user's own relay (system trust for its TLS), end-to-end encrypted with the relay
//     key; the first sealed message is relay.auth {token}; sends are strictly ordered.

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'b64.dart';
import 'errors.dart';
import 'models.dart';
import 'relay_crypto.dart';
import 'spki.dart';

const protocolName = 'mobilecp.v1';
const tokenPrefix = 'mobilecp-token.';
const relayProtocol = 'nomi-relay.v1';
const relayPath = '/v1/mailbox/';

/// A connected, authenticated (or, for pairing, TLS-pinned) message pipe.
abstract class Link {
  /// 'direct' or 'relay'.
  String get route;

  /// Incoming text frames; the stream closes when the link goes away.
  Stream<String> get messages;
  void send(String text);
  Future<void> close();
  bool get isClosed;
}

/// Opens a link. Injected so tests and the integration harness can swap the network.
abstract class Dialer {
  Future<Link> direct({required String host, required int port, required String pin, String? token});
  Future<Link> relay({required RelayCreds relay, required String token});
}

class IoDialer implements Dialer {
  const IoDialer({this.timeout = const Duration(seconds: 8)});
  final Duration timeout;

  @override
  Future<Link> direct({required String host, required int port, required String pin, String? token}) async {
    if (cleanPin(pin).isEmpty) {
      throw RpcError('PIN_MISMATCH', 'no certificate pin for this computer; pair again');
    }
    final client = HttpClient(context: SecurityContext(withTrustedRoots: false))
      ..connectionTimeout = timeout
      ..badCertificateCallback = (X509Certificate cert, String h, int p) =>
          pinEquals(spkiSha256Hex(Uint8List.fromList(cert.der)), pin);
    final protos = [protocolName, if (token != null && token.isNotEmpty) '$tokenPrefix$token'];
    final hostPart = host.contains(':') ? '[$host]' : host;
    WebSocket ws;
    try {
      ws = await WebSocket.connect('wss://$hostPart:$port/', protocols: protos, customClient: client)
          .timeout(timeout);
    } on HandshakeException {
      client.close(force: true);
      throw RpcError('PIN_MISMATCH', 'the certificate does not match the paired computer');
    } on TimeoutException {
      client.close(force: true);
      throw RpcError('UNREACHABLE', 'timed out');
    } on SocketException {
      client.close(force: true);
      throw RpcError('UNREACHABLE', 'cannot reach the computer');
    } on WebSocketException catch (e) {
      client.close(force: true);
      // 只有明确的 401 才判定为设备被撤销，避免把换 IP 后的 404/403 或隧道 502/503 当成 UNAUTHORIZED 误删钥匙串
      if (RegExp(r'\b401\b').hasMatch(e.message)) {
        throw RpcError('UNAUTHORIZED', 'the computer refused the connection');
      }
      throw RpcError('UNREACHABLE', 'the computer did not accept the connection');
    } on HttpException {
      client.close(force: true);
      throw RpcError('UNREACHABLE', 'the computer did not accept a WebSocket');
    } on Object {
      client.close(force: true);
      rethrow;
    }
    if (ws.protocol != protocolName) {
      await ws.close();
      client.close(force: true);
      throw RpcError('UNAUTHORIZED', 'the computer refused the connection');
    }
    ws.pingInterval = const Duration(seconds: 25);
    return _SocketLink('direct', ws, client);
  }

  @override
  Future<Link> relay({required RelayCreds relay, required String token}) =>
      RelayLink.open(relay: relay, token: token, timeout: timeout);
}

class _SocketLink implements Link {
  _SocketLink(this.route, this._ws, [this._client]) {
    _sub = _ws.listen((d) {
      if (d is String) _out.add(d);
    }, onDone: _finish, onError: (_) => _finish(), cancelOnError: true);
  }
  @override
  final String route;
  final WebSocket _ws;
  final HttpClient? _client;
  late final StreamSubscription<dynamic> _sub;
  final _out = StreamController<String>.broadcast();
  bool _closed = false;

  void _finish() {
    if (_closed) return;
    _closed = true;
    _out.close();
    _client?.close(force: true);
  }

  @override
  Stream<String> get messages => _out.stream;
  @override
  bool get isClosed => _closed;
  @override
  void send(String text) {
    if (_closed) throw RpcError('DISCONNECTED');
    _ws.add(text);
  }

  @override
  Future<void> close() async {
    _finish();
    await _sub.cancel();
    await _ws.close();
  }
}

/// Phone side of the relay protocol (see relaylink.js; same steps).
class RelayLink implements Link {
  RelayLink._(this._ws, this._session, this._ownClient);

  static Future<RelayLink> open(
      {required RelayCreds relay,
      required String token,
      Duration timeout = const Duration(seconds: 12),
      HttpClient? client}) async {
    final key = b64urlDecode(relay.key);
    if (key == null || key.length != keySize || token.isEmpty || !isRelayUrl(relay.url)) {
      throw RpcError('UNREACHABLE', 'relay credentials are incomplete');
    }
    final ids = await deriveRelayIds(key);
    if (ids.mailboxId != relay.mailbox) throw RpcError('UNREACHABLE', 'relay key does not match the mailbox');
    final protos = [relayProtocol, 'nomi-relay-role.phone', 'nomi-relay-auth.${ids.relayAuth}'];
    if (relay.access.isNotEmpty) protos.add('nomi-relay-access.${relay.access}');
    final url = '${relay.url.replaceAll(RegExp(r'/+$'), '')}$relayPath${ids.mailboxId}';
    final ownClient = client == null ? HttpClient() : null;
    WebSocket ws;
    var timedOut = false;
    final connectFuture = WebSocket.connect(url, protocols: protos, customClient: client ?? ownClient);
    try {
      ws = await connectFuture.timeout(timeout, onTimeout: () {
        timedOut = true;
        throw RpcError('UNREACHABLE', 'cannot reach the relay');
      });
    } on Object {
      ownClient?.close(force: true);
      if (timedOut) {
        unawaited(connectFuture.then((lateWs) => lateWs.close(), onError: (Object _) {}));
      }
      throw RpcError('UNREACHABLE', 'cannot reach the relay');
    }
    final hs = newHandshake(rolePhone);
    final ready = Completer<RelayLink>();
    RelayLink? link;
    RelaySession? session;
    var recv = Future<void>.value();
    late final StreamSubscription<dynamic> sub;
    final timer = Timer(timeout, () {
      if (!ready.isCompleted) ready.completeError(RpcError('UNREACHABLE', 'relay handshake timed out'));
      ws.close();
    });

    Future<void> onFrame(Uint8List bytes) async {
      if (isHandshake(bytes)) {
        if (session != null) {
          // the desktop never re-handshakes mid-session: treat it as broken and reconnect
          await (link?.close() ?? ws.close());
          return;
        }
        final peer = parseHandshake(bytes);
        if (peer.role != roleDesktop) return;
        session = await RelaySession.create(
            relayKey: key, role: rolePhone, desktopSalt: peer.salt, phoneSalt: hs.salt, mailboxId: relay.mailbox);
        link = RelayLink._(ws, session!, ownClient);
        link!._sendNow(jsonEncode({
          'v': 1,
          'id': 'relay-auth',
          'method': 'relay.auth',
          'params': {'token': token}
        }));
        return;
      }
      final s = session;
      final l = link;
      if (s == null || l == null) return;
      String text;
      try {
        text = utf8.decode(await s.open(bytes));
      } on Object {
        return; // undecryptable / replayed / tampered: drop it
      }
      if (!ready.isCompleted) {
        Object? f;
        try {
          f = jsonDecode(text);
        } on FormatException {
          return;
        }
        if (f is! Map || f['id'] != 'relay-auth') return;
        final res = f['result'];
        if (f['error'] != null || res is! Map || res['ok'] != true) {
          ready.completeError(RpcError('UNAUTHORIZED', 'the computer refused this device over the relay'));
          await ws.close();
          return;
        }
        timer.cancel();
        ready.complete(l);
        return;
      }
      l._out.add(text);
    }

    sub = ws.listen((d) {
      if (d is! List<int>) return; // the relay forwards binary frames only
      final bytes = d is Uint8List ? d : Uint8List.fromList(d);
      recv = recv.then((_) => onFrame(bytes)).catchError((Object _) {
        ws.close();
      });
    }, onError: (Object _) {
      timer.cancel();
      if (!ready.isCompleted) ready.completeError(RpcError('UNREACHABLE', 'the relay closed the connection'));
      link?._finish();
    }, onDone: () {
      timer.cancel();
      if (!ready.isCompleted) ready.completeError(RpcError('UNREACHABLE', 'the relay closed the connection'));
      link?._finish();
    }, cancelOnError: true);
    ws.add(hs.frame);
    try {
      final l = await ready.future;
      l._sub = sub;
      ws.pingInterval = const Duration(seconds: 25);
      return l;
    } on Object {
      await sub.cancel();
      ownClient?.close(force: true);
      rethrow;
    }
  }

  final WebSocket _ws;
  final RelaySession _session;
  final HttpClient? _ownClient;
  StreamSubscription<dynamic>? _sub;
  final _out = StreamController<String>.broadcast();
  var _sendChain = Future<void>.value();
  bool _closed = false;

  @override
  String get route => 'relay';
  @override
  Stream<String> get messages => _out.stream;
  @override
  bool get isClosed => _closed;

  void _finish() {
    if (_closed) return;
    _closed = true;
    _out.close();
  }

  /// Seal and send strictly in call order: counters are assigned at seal time, and the desktop drops
  /// a smaller counter that arrives late as a replay.
  void _sendNow(String text) {
    _sendChain = _sendChain.then((_) async {
      if (_closed) return;
      final frame = await _session.seal(utf8.encode(text));
      if (frame == null) {
        await close(); // counter exhausted: reconnect with a fresh handshake
        return;
      }
      if (!_closed) _ws.add(frame);
    }).catchError((Object _) {
      close();
    });
  }

  @override
  void send(String text) {
    if (_closed) throw RpcError('DISCONNECTED');
    _sendNow(text);
  }

  @override
  Future<void> close() async {
    _finish();
    await _sub?.cancel();
    await _ws.close();
    _ownClient?.close(force: false);
  }
}
