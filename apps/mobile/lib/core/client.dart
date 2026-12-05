// NomiClient: the phone side of mobilecp.v1 (pure Dart; the UI only reads state and calls methods).
//
// One link at a time (one computer at a time). Direct and relay look the same above the transport:
// the desktop keeps one subscription per connection, so the open session is subscribed on the same
// link that serves the list (over the relay there is only one connection per mailbox anyway).
//
// connect(): saved address (TLS-pinned) → mDNS candidates with the same pin → the computer's advertised
// tunnel address (learned from an authenticated hello or a hello.advertised push, kept in the keychain)
// → the user's own relay.
// Every direct attempt checks the pin; a wrong pin is refused and never overwrites what is saved.
// After a drop it retries with backoff (1 s doubling to 30 s, with jitter); resume() retries now.
// pause() drops the link and stops retries (app went to the background); resume() reconnects,
// still preferring direct over relay. Mid-session upgrade from an already-open relay back to LAN
// is not done automatically — a new connect (foreground resume or a drop) tries direct first.
// UNAUTHORIZED on connect means this phone was revoked on that computer: only that computer's
// credential is wiped; other pairings stay.

import 'dart:async';
import 'dart:convert';
import 'dart:math';
import 'dart:typed_data';

import 'discovery.dart';
import 'short_code.dart';
import 'errors.dart';
import 'files.dart';
import 'models.dart';
import 'rpc.dart';
import 'session_stream.dart';
import 'signal.dart';
import 'store.dart';
import 'transport.dart';

enum Phase { loading, unpaired, connecting, online, offline }

class NomiClient {
  static const int maxAutoRetries = 3;

  NomiClient({
    required this.secrets,
    required this.cache,
    Dialer? dialer,
    DiscoverFn? discover,
    this.deviceName = 'Phone',
    Random? random,
    this.timeout = const Duration(seconds: 12),
  })  : dialer = dialer ?? const IoDialer(),
        discover = discover ?? mdnsDiscover,
        _random = random ?? Random();

  final SecretStore secrets;
  final Cache cache;
  final Dialer dialer;
  final DiscoverFn discover;
  final String deviceName;
  final Duration timeout;
  final Random _random;

  final changed = Signal();

  Phase phase = Phase.loading;
  ConnInfo? conn;

  /// 'direct' | 'relay' while online.
  String route = '';

  /// hello.reachability: lan | tunnel | loopback | relay.
  String reachability = '';
  String lastError = '';

  /// Why we are unpaired: '' | 'revoked' | 'forgotten'.
  String unpairedReason = '';
  DateTime? nextRetry;
  List<SessionSummary> sessions = [];
  List<DeviceInfo> devices = [];
  bool sessionsFromCache = false;
  SessionStream? open;

  /// Real-time reminder notices pushed by the computer by default (approval / turnDone).
  final reminders = StreamController<ReminderNotice>.broadcast();

  /// Saved computers (current one is [conn]).
  List<ConnInfo> get pairedHosts => List.unmodifiable(_book.hosts);

  /// Direct-probe result for a [hostId]: 'online' | 'relay' | 'offline' | ''.
  /// The current computer uses [phase] / [route] instead when connected.
  final Map<String, String> hostReach = {};

  Rpc? _rpc;
  Rpc? _pairingRpc;
  bool _pairingCancelled = false;
  StreamSubscription<RpcEvent>? _events;
  Timer? _retry;
  int _attempt = 0;
  int _gen = 0;
  int _connectGen = 0;
  Future<void>? _connecting;
  bool _disposed = false;
  bool _suspended = false;
  bool _revoking = false;
  bool _pendingCacheClear = false;
  bool _loadingMore = false;
  final Map<String, Future<Uint8List?>> _imageInflight = {};
  final Map<String, Uint8List> _imageCache = {};
  HostBook _book = HostBook();

  Duration backoff(int attempt) {
    final base = min(30, 1 << min(attempt, 5));
    final jitter = _random.nextDouble() * 0.3 * base;
    return Duration(milliseconds: ((base + jitter) * 1000).round());
  }

  // ---- lifecycle ----

  Future<void> start() async {
    _book = HostBook.decode(await secrets.read(storageKey));
    conn = _book.current;
    sessions = await cache.loadSessions();
    sessionsFromCache = sessions.isNotEmpty;
    _suspended = false;
    _attempt = 0;
    lastError = '';
    phase = conn == null ? Phase.unpaired : Phase.connecting;
    changed.notify();
    if (conn != null) await connect();
  }

  /// App went to the background: drop the link and do not keep retrying.
  Future<void> pause() async {
    if (conn == null || _disposed || _suspended) return;
    _gen++;
    _suspended = true;
    _retry?.cancel();
    nextRetry = null;
    await _drop();
    if (_disposed) return;
    if (!_suspended) {
      await connect();
      return;
    }
    route = '';
    reachability = '';
    phase = Phase.offline;
    lastError = '';
    changed.notify();
  }

  /// App came back to the foreground / network changed: try again right away.
  /// A new connect still prefers direct (LAN / tunnel) over the user's own relay.
  void resume() {
    if (conn == null || _disposed) return;
    final wasSuspended = _suspended;
    _suspended = false;
    if (wasSuspended) _gen++;
    if (phase == Phase.online || (_connecting != null && _connectGen == _gen)) return;
    _retry?.cancel();
    _retry = null;
    nextRetry = null;
    _attempt = 0;
    connect();
  }

  Future<void> dispose() async {
    _disposed = true;
    _gen++;
    _suspended = false;
    _retry?.cancel();
    await _drop();
    if (!reminders.isClosed) await reminders.close();
  }

  Future<void> _save() async {
    if (_book.hosts.isEmpty) {
      conn = null;
      await secrets.delete(storageKey);
      return;
    }
    if (conn != null) _book.upsert(conn!);
    await secrets.write(storageKey, _book.encode());
  }

  // ---- pairing ----

  /// Completes pairing with a nomi-phone://pair link, then connects.
  Future<void> pair(PairLink link) async {
    if (link.tlsPin.isEmpty) {
      throw RpcError('BAD_PAIR_LINK', 'this link has no certificate fingerprint; update Nomi on the computer');
    }
    final l = await dialer.direct(host: link.host, port: link.port, pin: link.tlsPin);
    final rpc = Rpc(l, timeout: timeout);
    try {
      final res = await rpc.call('pair.complete', {'secret': link.secret, 'name': deviceName});
      await _acceptPair(res, host: link.host, port: link.port, pin: link.tlsPin, hostname: link.hostname);
    } finally {
      await rpc.close();
    }
    phase = Phase.connecting;
    changed.notify();
    await connect();
  }

  /// Short-code pairing: find the computer on the LAN (or use [host]), send `pair.offer`,
  /// and wait until the computer confirms this phone. The short code itself does not
  /// authorize a token. Discovery uses the public TLS pin advertised over mDNS.
  Future<void> cancelShortCodePairing() async {
    _pairingCancelled = true;
    final r = _pairingRpc;
    _pairingRpc = null;
    if (r != null) await r.close();
  }

  Future<void> pairWithShortCode(String raw, {DiscoveryCandidate? host}) async {
    final code = normalizeShortCode(raw);
    if (code == null) throw RpcError('BAD_INPUT', 'pairing code is required');
    _pairingCancelled = false;
    final candidates = host != null ? [host] : _dedupeCandidates(await discover());
    if (_pairingCancelled) throw RpcError('CANCELLED', 'cancelled');
    if (candidates.isEmpty) {
      throw RpcError('NOT_FOUND', 'no computer found on the local network');
    }
    RpcError? last;
    for (final cand in candidates) {
      if (_pairingCancelled) throw RpcError('CANCELLED', 'cancelled');
      if (cand.pin.isEmpty || cand.port < 1) continue;
      try {
        await _offerOn(cand, code);
        return;
      } on RpcError catch (e) {
        if (_pairingCancelled || e.code == 'CANCELLED') throw RpcError('CANCELLED', 'cancelled');
        last = e;
        if (e.code == 'FORBIDDEN' || e.code == 'BAD_INPUT' || e.code == 'UNAVAILABLE') rethrow;
      } on Object {
        if (_pairingCancelled) throw RpcError('CANCELLED', 'cancelled');
        last = RpcError('UNREACHABLE', 'could not reach the computer');
      }
    }
    throw last ?? RpcError('NOT_FOUND', 'no computer found on the local network');
  }

  List<DiscoveryCandidate> _dedupeCandidates(List<DiscoveryCandidate> all) {
    final seen = <String>{};
    final out = <DiscoveryCandidate>[];
    for (final c in all) {
      if (c.pin.isEmpty || c.host.isEmpty || c.port < 1 || c.port > 65535) continue;
      if (!seen.add('${c.pin}:${c.host}:${c.port}')) continue;
      out.add(c);
    }
    return out;
  }

  Future<void> _offerOn(DiscoveryCandidate cand, String code) async {
    final l = await dialer.direct(host: cand.host, port: cand.port, pin: cand.pin);
    // The computer user has to confirm; wait a little longer than the 5-minute code TTL.
    final rpc = Rpc(l, timeout: const Duration(minutes: 6));
    _pairingRpc = rpc;
    if (_pairingCancelled) {
      _pairingRpc = null;
      await rpc.close();
      throw RpcError('CANCELLED', 'cancelled');
    }
    try {
      final res = await rpc.call('pair.offer', {'code': code, 'name': deviceName});
      await _acceptPair(res, host: cand.host, port: cand.port, pin: cand.pin, hostname: cand.label);
    } finally {
      if (identical(_pairingRpc, rpc)) _pairingRpc = null;
      await rpc.close();
    }
    phase = Phase.connecting;
    changed.notify();
    await connect();
  }

  Future<void> _acceptPair(Map<String, dynamic> res,
      {required String host, required int port, required String pin, required String hostname}) async {
    final dev = res['device'];
    final c = ConnInfo.fromJson({
      'host': host,
      'port': port,
      'token': res['token'],
      'tlsPin': pin,
      'deviceId': dev is Map ? dev['id'] : '',
      'deviceName': dev is Map ? dev['name'] : '',
      'hostname': hostname,
      'pairedAt': DateTime.now().millisecondsSinceEpoch,
      'relay': res['relay'],
    });
    if (c == null) throw RpcError('INTERNAL', 'the computer did not return a device credential');
    _gen++;
    _retry?.cancel();
    nextRetry = null;
    _attempt = 0;
    lastError = '';
    await _drop();
    final switching = conn != null && hostId(conn!) != hostId(c);
    conn = c;
    _book.upsert(c);
    unpairedReason = '';
    if (switching || sessions.isNotEmpty) {
      await cache.clear();
      _pendingCacheClear = false;
      sessions = [];
      devices = [];
      open = null;
    }
    await _save();
  }

  /// Forget one computer on this phone (the pairing record on that computer stays).
  /// Defaults to the current computer. Other saved computers are kept.
  Future<void> forget([String reason = 'forgotten', String? id]) async {
    final target = id ?? (conn != null ? hostId(conn!) : '');
    if (target.isEmpty) return;
    final droppingCurrent = conn != null && hostId(conn!) == target;
    if (droppingCurrent) {
      _gen++;
      _retry?.cancel();
      nextRetry = null;
      _attempt = 0;
      lastError = '';
      await _drop();
      await cache.clear();
      _pendingCacheClear = false;
      sessions = [];
      devices = [];
      open = null;
      route = '';
      reachability = '';
    }
    _book.remove(target);
    hostReach.remove(target);
    conn = _book.current;
    await _save();
    if (conn == null) {
      phase = Phase.unpaired;
      unpairedReason = reason;
      changed.notify();
      return;
    }
    unpairedReason = '';
    if (droppingCurrent) {
      phase = Phase.connecting;
      changed.notify();
      await connect();
    } else {
      changed.notify();
    }
  }

  /// Switch the workspace to another already-paired computer. One link at a time:
  /// the current link is dropped first. If the new computer cannot be reached, this
  /// reconnects to the previous one when possible.
  Future<void> switchTo(String id) async {
    if (conn != null && hostId(conn!) == id) return;
    ConnInfo? next;
    for (final h in _book.hosts) {
      if (hostId(h) == id) next = h;
    }
    if (next == null) return;
    final prevId = conn != null ? hostId(conn!) : '';
    final prevSessions = List<SessionSummary>.of(sessions);
    final prevFromCache = sessionsFromCache;
    _gen++;
    _retry?.cancel();
    nextRetry = null;
    _attempt = 0;
    lastError = '';
    await _drop();
    _pendingCacheClear = true;
    sessions = [];
    sessionsFromCache = false;
    devices = [];
    open = null;
    route = '';
    reachability = '';
    _book.select(id);
    conn = next;
    await _save();
    phase = Phase.connecting;
    changed.notify();
    await connect();
    if (phase == Phase.online || prevId.isEmpty || prevId == id) return;
    ConnInfo? prev;
    for (final h in _book.hosts) {
      if (hostId(h) == prevId) prev = h;
    }
    if (prev == null) return;
    _gen++;
    _retry?.cancel();
    nextRetry = null;
    _attempt = 0;
    lastError = '';
    await _drop();
    _pendingCacheClear = false;
    sessions = prevSessions;
    sessionsFromCache = prevFromCache;
    _book.select(prevId);
    conn = prev;
    await _save();
    phase = Phase.connecting;
    changed.notify();
    await connect();
  }

  /// Probe non-current computers (direct only; never over the relay, so a mailbox is not stolen).
  /// Reachability of the current computer follows [phase] / [route].
  Future<void> refreshHostReach() async {
    Future<List<DiscoveryCandidate>>? discovered;
    Future<List<DiscoveryCandidate>> getDiscovered() => discovered ??= discover();
    var mutated = false;

    await Future.wait(
      List<ConnInfo>.from(_book.hosts).map((h) async {
        final id = hostId(h);
        if (conn != null && hostId(conn!) == id) {
          hostReach[id] = phase == Phase.online ? (route == 'relay' ? 'relay' : 'online') : (phase == Phase.connecting ? '' : 'offline');
          return;
        }
        var reached = false;
        Object? err;
        try {
          final link = await dialer.direct(host: h.host, port: h.port, pin: h.tlsPin, token: h.token);
          await link.close();
          reached = true;
        } on Object catch (e) {
          err = e;
        }
        if (!reached && !_isAuth(err)) {
          for (final cand in matchCandidates(await getDiscovered(), h)) {
            try {
              final link = await dialer.direct(host: cand.host, port: cand.port, pin: h.tlsPin, token: h.token);
              await link.close();
              if (_book.hosts.any((x) => hostId(x) == id)) {
                _book.put(h.copyWith(host: cand.host, port: cand.port));
                mutated = true;
              }
              reached = true;
              break;
            } on Object {
              // try the next candidate
            }
          }
        }
        if (!_book.hosts.any((x) => hostId(x) == id)) return;
        if (reached) {
          hostReach[id] = 'online';
        } else {
          final r = h.relay;
          hostReach[id] = (r != null && r.url.isNotEmpty) ? 'relay' : 'offline';
        }
      }),
    );

    if (mutated && _book.hosts.isNotEmpty) {
      await _save();
    }
    changed.notify();
  }

  /// Revoke this phone on the computer (devices.revoke on itself), then forget locally.
  Future<void> revokeSelf() async {
    final id = conn?.deviceId ?? '';
    _revoking = true;
    try {
      if (id.isNotEmpty && _rpc != null) {
        await _call('devices.revoke', {'id': id});
      }
    } finally {
      _revoking = false;
      await forget('revoked');
    }
  }

  // ---- connecting ----

  Future<void> connect() {
    if (_connecting != null && _connectGen == _gen) {
      return _connecting!;
    }
    final gen = _gen;
    late final Future<void> fut;
    fut = _connect(gen).whenComplete(() {
      if (identical(_connecting, fut)) _connecting = null;
    });
    _connectGen = gen;
    _connecting = fut;
    return fut;
  }

  bool _stale(int gen) => _disposed || _suspended || gen != _gen || conn == null;

  Future<void> _connect(int gen) async {
    final c = conn;
    if (_stale(gen) || c == null) return;
    _retry?.cancel();
    nextRetry = null;
    phase = Phase.connecting;
    changed.notify();
    Object? err;
    Link? link;
    // 1) saved address
    try {
      link = await dialer.direct(host: c.host, port: c.port, pin: c.tlsPin, token: c.token);
    } on Object catch (e) {
      err = e;
    }
    if (_stale(gen)) {
      if (link != null) unawaited(link.close());
      return;
    }
    // 2) same computer under a new LAN address (pin must match)
    if (link == null && !_isAuth(err)) {
      final found = await discover();
      if (_stale(gen)) return;
      for (final cand in matchCandidates(found, c)) {
        try {
          link = await dialer.direct(host: cand.host, port: cand.port, pin: c.tlsPin, token: c.token);
          if (_stale(gen)) {
            unawaited(link.close());
            return;
          }
          conn = c.copyWith(host: cand.host, port: cand.port);
          await _save();
          break;
        } on Object catch (e) {
          err = e;
        }
        if (_stale(gen)) return;
      }
    }
    // 3) the advertised tunnel address the computer reported on an authenticated link. mDNS may have
    //    just re-pointed the saved address (same computer, new LAN address): the tunnel is skipped when
    //    it is that address. Same pin, same token; a wrong pin is refused (the address stays saved).
    final tunnel = conn?.tunnel;
    if (link == null && !_isAuth(err) && tunnel != null) {
      final rePointed = conn!.host != c.host || conn!.port != c.port;
      if (!rePointed || tunnel.key != Endpoint(conn!.host, conn!.port).key) {
        try {
          link = await dialer.direct(host: tunnel.host, port: tunnel.port, pin: conn!.tlsPin, token: conn!.token);
        } on Object catch (e) {
          err = e;
        }
        if (_stale(gen)) {
          if (link != null) unawaited(link.close());
          return;
        }
      }
    }
    // 4) the user's own relay
    final relay = conn?.relay;
    if (link == null && !_isAuth(err) && relay != null && relay.url.isNotEmpty) {
      try {
        link = await dialer.relay(relay: relay, token: c.token);
      } on Object catch (e) {
        err = e;
      }
    }
    if (_stale(gen)) {
      if (link != null) unawaited(link.close());
      return;
    }
    if (link == null) {
      if (_isAuth(err)) {
        await forget('revoked');
        return;
      }
      _offline(err);
      return;
    }
    await _adopt(link, gen);
  }

  bool _isAuth(Object? e) => e is RpcError && e.code == 'UNAUTHORIZED';

  /// hello.advertisedHost / hello.port from an authenticated link (hello itself, or a later
  /// hello.advertised push): remember the computer's tunnel address (next to the LAN address, never
  /// in place of it), or drop it when the computer cleared it. Values that are not an obvious
  /// hostname / IP or port are ignored; older computers send neither.
  Future<void> _syncTunnel(Map<String, dynamic> hello) async {
    if (_disposed) return;
    final c = conn;
    if (c == null) return;
    var next = c;
    final port = hello['port'];
    final host = hello['advertisedHost'];
    if (host is String && host.trim().isNotEmpty && port is int) {
      final ep = Endpoint.normalize(host, port);
      if (ep != null && ep.key != c.tunnel?.key) next = next.copyWith(tunnel: ep);
    } else if (c.tunnel != null) {
      next = next.copyWith(clearTunnel: true);
    }
    if (identical(next, c)) return;
    conn = next;
    if (_book.hosts.any((h) => hostId(h) == hostId(next))) _book.put(next);
    // Not routed through _save(): that re-upserts `conn`, which may already be another computer.
    await secrets.write(storageKey, _book.encode());
    if (!_disposed) changed.notify();
  }

  Future<void> _adopt(Link link, int gen) async {
    if (_stale(gen)) {
      unawaited(link.close());
      return;
    }
    await _drop();
    if (_stale(gen)) {
      unawaited(link.close());
      return;
    }
    final rpc = Rpc(link, timeout: timeout);
    _rpc = rpc;
    _events = rpc.events.listen(_onEvent);
    rpc.done.then((_) {
      if (identical(_rpc, rpc)) _onLinkLost();
    });
    try {
      final hello = await rpc.call('hello');
      if (_stale(gen) || !identical(_rpc, rpc) || conn == null) {
        await _drop();
        return;
      }
      final tls = hello['tls'];
      final pin = cleanPin(tls is Map ? tls['spkiSha256'] : null);
      if (link.route == 'direct' && pin.isNotEmpty && pin != conn!.tlsPin) {
        throw RpcError('PIN_MISMATCH');
      }
      if (_pendingCacheClear) {
        _pendingCacheClear = false;
        await cache.clear();
        if (_stale(gen) || !identical(_rpc, rpc)) {
          await _drop();
          return;
        }
      }
      reachability = '${hello['reachability'] ?? ''}';
      route = link.route;
      _attempt = 0;
      lastError = '';
      phase = Phase.online;
      changed.notify();
      // Both links are authenticated here (hello is only served to a device with its token): record the
      // computer's advertised tunnel address, and on direct links the relay endpoint. Both run in the
      // background so that UI-observer rebuilds during the keychain write cannot start a second connect.
      unawaited(_syncTunnel(hello));
      if (link.route == 'direct') unawaited(_refreshRelayInfo());
      await Future.wait([refreshSessions(), refreshDevices()]);
      if (_stale(gen) || !identical(_rpc, rpc)) return;
      final s = open;
      if (s != null) await _resubscribe(s);
    } on Object catch (e) {
      if (identical(_rpc, rpc)) {
        await _drop();
        if (_stale(gen)) return;
        if (_isAuth(e)) {
          await forget('revoked');
        } else {
          _offline(e);
        }
      }
    }
  }

  void _onLinkLost() {
    _rpc = null;
    _events?.cancel();
    _events = null;
    open?.endLive();
    if (conn == null || _disposed || _revoking) return;
    if (_suspended) {
      route = '';
      reachability = '';
      phase = Phase.offline;
      lastError = '';
      nextRetry = null;
      changed.notify();
      return;
    }
    _offline(RpcError('DISCONNECTED'));
  }

  void _offline(Object? err) {
    route = '';
    reachability = '';
    phase = Phase.offline;
    lastError = err is RpcError ? err.code : 'UNREACHABLE';
    _retry?.cancel();
    _retry = null;
    if (_disposed || _suspended || _attempt >= maxAutoRetries) {
      nextRetry = null;
      changed.notify();
      return;
    }
    final wait = backoff(_attempt++);
    nextRetry = DateTime.now().add(wait);
    _retry = Timer(wait, connect);
    changed.notify();
  }

  Future<void> _drop() async {
    final rpc = _rpc;
    _rpc = null;
    unawaited(_events?.cancel()); // stops at once; see Rpc.close
    _events = null;
    open?.endLive();
    if (rpc != null) await rpc.close();
  }

  Future<Map<String, dynamic>> _call(String method, [Map<String, Object?>? params]) {
    final rpc = _rpc;
    if (rpc == null) return Future.error(RpcError('DISCONNECTED'));
    return rpc.call(method, params);
  }

  Future<void> _refreshRelayInfo() async {
    try {
      final r = await _call('relay.info');
      final c = conn;
      if (c == null || c.relay == null) return;
      if (r['enabled'] == true && r['mailbox'] == c.relay!.mailbox) {
        conn = c.copyWith(relay: c.relay!.withEndpoint('${r['url'] ?? ''}', '${r['accessSecret'] ?? ''}'));
      } else {
        conn = c.copyWith(relay: c.relay!.withEndpoint('', ''));
      }
      await _save();
    } on Object {
      // older computer / relay off: keep what we had
    }
  }

  // ---- lists ----

  Future<void> refreshSessions() async {
    final gen = _gen;
    try {
      final r = await _call('sessions.list');
      if (gen != _gen) return;
      sessions = sortSessions((r['sessions'] as List? ?? const [])
          .map(SessionSummary.fromJson)
          .whereType<SessionSummary>()
          .toList());
      sessionsFromCache = false;
      unawaited(cache.saveSessions(sessions));
      changed.notify();
    } on RpcError catch (e) {
      if (e.code == 'UNAVAILABLE') {
        if (gen != _gen) return;
        sessions = [];
        sessionsFromCache = false;
        changed.notify();
        return;
      }
      rethrow;
    }
  }

  Future<void> refreshDevices() async {
    try {
      final r = await _call('devices.list');
      devices = (r['devices'] as List? ?? const []).map(DeviceInfo.fromJson).whereType<DeviceInfo>().toList();
      changed.notify();
    } on RpcError {
      // not essential
    }
  }

  static List<SessionSummary> sortSessions(List<SessionSummary> list) {
    int rank(SessionSummary s) => s.needsYou ? 0 : (s.status == SessionStatus.running ? 1 : 2);
    return list
      ..sort((a, b) {
        final r = rank(a).compareTo(rank(b));
        return r != 0 ? r : b.updatedAt.compareTo(a.updatedAt);
      });
  }

  // ---- one session ----

  /// Open a session: cached transcript first, then history + live subscription when online.
  Future<SessionStream> openSession(String id) async {
    final gen = _gen;
    final s = SessionStream(id);
    s.summary = sessions.where((x) => x.id == id).firstOrNull;
    final cached = await cache.loadTranscript(id);
    if (gen != _gen) return s;
    if (cached.isNotEmpty) {
      s.applyHistory({
        'events': cached.map((m) => m.toJson()).toList(),
        'session': s.summary?.toJson(),
        'approvals': const [],
        'watermark': 0,
      });
    }
    open = s;
    if (_rpc != null) await _resubscribe(s);
    return s;
  }

  void closeSession(SessionStream s) {
    if (!identical(open, s)) return;
    unawaited(cache.saveTranscript(s.id, s.messages.where((m) => !m.pending).toList()));
    open = null;
  }

  Future<void> _resubscribe(SessionStream s) async {
    final gen = _gen;
    try {
      final h = await _call('sessions.history', {'sessionId': s.id});
      if (!identical(open, s) || gen != _gen) return;
      s.applyHistory(h);
      s.beginSubscribe();
      final r = await _call('sessions.subscribe', {'sessionId': s.id, 'after': s.watermark});
      if (!identical(open, s) || gen != _gen) return;
      s.applySubscribe(r);
      unawaited(cache.saveTranscript(s.id, s.messages.where((m) => !m.pending).toList()));
    } on RpcError catch (e) {
      s.endLive();
      s.lastError = e.code;
      s.changed.notify();
    }
  }

  void _onEvent(RpcEvent e) {
    final sid = e.data['sessionId'];
    final s = open;
    if (s != null && sid == s.id) s.onEvent(e);
    if (e.name == 'session.update') {
      final sum = SessionSummary.fromJson({...e.data, 'id': sid});
      if (sum != null) {
        final i = sessions.indexWhere((x) => x.id == sum.id);
        if (i >= 0) {
          sessions[i] = sum;
        } else {
          sessions.add(sum);
        }
        sortSessions(sessions);
        unawaited(cache.saveSessions(sessions));
        changed.notify();
      }
    } else if (e.name == 'hello.advertised') {
      unawaited(_syncTunnel(e.data));
    } else if (e.name == 'session.reminder') {
      final noticeId = '${sid ?? ''}';
      final kind = '${e.data['kind'] ?? ''}';
      if (noticeId.isNotEmpty &&
          (kind == 'approval' || kind == 'turnDone') &&
          !_disposed &&
          !reminders.isClosed) {
        reminders.add(ReminderNotice(sessionId: noticeId, kind: kind));
      }
    }
  }

  // ---- background push config (hosted on computer, managed on phone) ----

  Future<PushConfig> getPushConfig() async => PushConfig.fromJson(await _call('push.get'));

  Future<PushConfig> setPushConfig({required bool enabled, required String url, String? token}) async {
    final params = <String, Object?>{'enabled': enabled, 'url': url};
    if (token != null) params['token'] = token;
    return PushConfig.fromJson(await _call('push.set', params));
  }

  Future<PushConfig> testPush() async => PushConfig.fromJson(await _call('push.test'));

  Future<void> send(SessionStream s, String text, {List<PendingImageAttachment> images = const []}) async {
    final t = text.trim();
    if (t.isEmpty && images.isEmpty) return;
    final previewItems = images
        .map((im) => MessageImage(mime: im.mime, localBytes: im.bytes))
        .toList();
    final echo = s.addPending(t, imageItems: previewItems);
    try {
      final payloads = <Map<String, Object?>>[];
      for (final img in images) {
        if (img.bytes.length > 72 * 1024) {
          final url = await _uploadChatImage(s.id, img);
          payloads.add({'url': url, 'mime': img.mime, 'name': img.name});
        } else {
          payloads.add({'mime': img.mime, 'data': base64Encode(img.bytes), 'name': img.name});
        }
      }
      await _call('sessions.send', {
        'sessionId': s.id,
        'text': t,
        if (payloads.isNotEmpty) 'images': payloads,
      });
    } on Object {
      s.dropPending(echo);
      rethrow;
    }
  }

  Future<String> _uploadChatImage(String sessionId, PendingImageAttachment img) async {
    final start = await _call('sessions.image.start', {
      'sessionId': sessionId,
      'mime': img.mime,
      'size': img.bytes.length,
    });
    final id = '${start['id'] ?? ''}';
    final maxChunk = (start['maxChunk'] as num?)?.toInt() ?? 48 * 1024;
    final chunkLen = maxChunk.clamp(4096, 48 * 1024);
    var offset = 0;
    while (offset < img.bytes.length) {
      final end = min(offset + chunkLen, img.bytes.length);
      final slice = img.bytes.sublist(offset, end);
      await _call('sessions.image.chunk', {
        'id': id,
        'offset': offset,
        'data': base64Encode(slice),
      });
      offset = end;
    }
    final fin = await _call('sessions.image.finish', {'id': id});
    final url = '${fin['url'] ?? ''}';
    if (url.isEmpty) throw RpcError('INTERNAL', 'missing uploaded image url');
    return url;
  }

  Future<Uint8List?> fetchChatImage(String assetUrl) {
    final cached = _imageCache[assetUrl];
    if (cached != null) return Future.value(cached);
    return _imageInflight.putIfAbsent(assetUrl, () async {
      try {
        final out = BytesBuilder(copy: false);
        var offset = 0;
        while (true) {
          final r = await _call('sessions.image.get', {
            'url': assetUrl,
            'offset': offset,
            'length': 64 * 1024,
          });
          final b64 = '${r['data'] ?? ''}';
          if (b64.isNotEmpty) {
            final chunk = base64Decode(b64);
            out.add(chunk);
            offset += chunk.length;
          }
          if (r['done'] == true || b64.isEmpty) break;
        }
        final bytes = out.takeBytes();
        if (_imageCache.length >= 24) {
          _imageCache.remove(_imageCache.keys.first);
        }
        _imageCache[assetUrl] = bytes;
        return bytes;
      } on Object {
        return null;
      } finally {
        _imageInflight.remove(assetUrl);
      }
    });
  }

  Future<void> cancel(SessionStream s) => _call('sessions.cancel', {'sessionId': s.id});

  Future<void> answer(
    SessionStream s,
    PendingApproval a, {
    required bool approve,
    String? optionId,
    String? choice,
    String? feedback,
  }) async {
    final params = <String, Object?>{'sessionId': s.id, 'approvalId': a.id};
    if (optionId != null && optionId.isNotEmpty) params['optionId'] = optionId;
    if (choice != null && choice.isNotEmpty) params['choice'] = choice;
    if (feedback != null && feedback.trim().isNotEmpty) params['feedback'] = feedback.trim();
    await _call(approve ? 'sessions.approve' : 'sessions.reject', params);
    s.removeApproval(a.id);
  }

  Future<void> answerQuestion(
    SessionStream s,
    PendingQuestion q, {
    required String action,
    List<QuestionAnswerPick> answers = const [],
    String? details,
  }) async {
    final params = <String, Object?>{
      'sessionId': s.id,
      'questionId': q.id,
      'action': action,
      if (action == 'answer') 'answers': answers.map((a) => a.toJson()).toList(),
      if (details != null && details.trim().isNotEmpty) 'details': details.trim(),
    };
    await _call('sessions.answerQuestion', params);
    s.removeQuestion(q.id);
  }

  /// Approve or reject the first pending approval in [sessionId] even if no [SessionStream] is open.
  Future<bool> quickAnswerSession(String sessionId, {required bool approve, String? feedback}) async {
    PendingApproval? target;
    final opened = open;
    if (opened != null && opened.id == sessionId && opened.approvals.isNotEmpty) {
      target = opened.approvals.first;
    } else {
      final h = await _call('sessions.history', {'sessionId': sessionId, 'limit': 20});
      final list = (h['approvals'] as List? ?? const []).map(PendingApproval.fromJson).whereType<PendingApproval>().toList();
      if (list.isNotEmpty) target = list.first;
    }
    if (target == null) return false;
    if (target.id == 'pending-plan') return false;
    if (approve && target.isPlan && !target.canApprovePlan) return false;
    final params = <String, Object?>{'sessionId': sessionId, 'approvalId': target.id};
    if (approve && target.isPlan) params['choice'] = 'manual';
    if (!approve && feedback != null && feedback.trim().isNotEmpty) params['feedback'] = feedback.trim();
    await _call(approve ? 'sessions.approve' : 'sessions.reject', params);
    if (opened != null && opened.id == sessionId) {
      opened.removeApproval(target.id);
    }
    unawaited(refreshSessions());
    return true;
  }

  Future<bool> loadOlderHistory(SessionStream s, {int limit = 50}) async {
    if (!s.more || _loadingMore || _rpc == null) return false;
    _loadingMore = true;
    try {
      final params = <String, Object?>{'sessionId': s.id, 'limit': limit};
      if (s.oldestSeq != null) {
        params['beforeSeq'] = s.oldestSeq;
      }
      if (s.oldestId != null) {
        params['beforeId'] = s.oldestId;
      }
      final h = await _call('sessions.history', params);
      if (identical(open, s)) {
        s.prependOlderHistory(h);
      }
      return true;
    } finally {
      _loadingMore = false;
    }
  }

  Future<SessionChanges> getSessionChanges(String sessionId) async {
    final r = await _call('sessions.changes', {'sessionId': sessionId});
    return SessionChanges.fromJson(r);
  }

  Future<SessionRuntimes> getSessionRuntimes([String? sessionId]) async {
    final params = <String, Object?>{};
    if (sessionId != null && sessionId.isNotEmpty) {
      params['sessionId'] = sessionId;
    }
    return SessionRuntimes.fromJson(await _call('sessions.runtimes', params));
  }

  Future<SessionModelCatalog> getSessionModelCatalog({
    String? sessionId,
    String? backend,
    String? source,
    bool refresh = false,
  }) async {
    final params = <String, Object?>{};
    if (sessionId != null && sessionId.isNotEmpty) params['sessionId'] = sessionId;
    if (backend != null && backend.isNotEmpty) params['backend'] = backend;
    if (source != null && source.isNotEmpty) params['source'] = source;
    if (refresh) params['refresh'] = true;
    return SessionModelCatalog.fromJson(await _call('sessions.modelCatalog', params));
  }

  Future<SessionModelState> setSessionModel({
    required String sessionId,
    String? backend,
    String? source,
    String? model,
    String? effort,
    String? accountId,
    String? projectId,
  }) async {
    final params = <String, Object?>{'sessionId': sessionId};
    if (backend != null && backend.isNotEmpty) params['backend'] = backend;
    if (source != null && source.isNotEmpty) params['source'] = source;
    if (model != null && model.isNotEmpty) params['model'] = model;
    if (effort != null && effort.isNotEmpty) params['effort'] = effort;
    if (accountId != null && accountId.isNotEmpty) params['accountId'] = accountId;
    if (projectId != null && projectId.isNotEmpty) params['projectId'] = projectId;
    final res = await _call('sessions.setModel', params);
    final st = SessionModelState.fromJson(res['state']);
    final idx = sessions.indexWhere((x) => x.id == sessionId);
    if (idx >= 0) {
      sessions[idx] = sessions[idx].copyWith(
        backend: st.backend.isNotEmpty ? st.backend : null,
        model: st.model,
        modelLabel: st.displayModel,
        effort: st.effort,
        projectId: projectId != null && projectId.isNotEmpty ? projectId : null,
      );
      if (open != null && open!.id == sessionId) {
        open!.summary = sessions[idx];
        open!.changed.notify();
      }
      changed.notify();
    }
    return st;
  }

  Future<WorkspaceDirsResult> listWorkspaceDirs({String path = ''}) async {
    final params = <String, Object?>{};
    if (path.isNotEmpty) params['path'] = path;
    return WorkspaceDirsResult.fromJson(await _call('workspace.dirs', params));
  }

  Future<ProjectOption> pickWorkspaceDir({required String path, String? name}) async {
    final params = <String, Object?>{'path': path};
    if (name != null && name.trim().isNotEmpty) params['name'] = name.trim();
    final res = await _call('workspace.pickDir', params);
    final proj = ProjectOption.fromJson(res['project']);
    if (proj == null) throw RpcError('INTERNAL', 'missing project in workspace.pickDir response');
    return proj;
  }

  Future<SessionSummary> setSessionProject({required String sessionId, required String projectId}) async {
    final res = await _call('sessions.setProject', {'sessionId': sessionId, 'projectId': projectId});
    final sum = SessionSummary.fromJson(res['session']);
    if (sum == null) throw RpcError('INTERNAL', 'missing session in sessions.setProject response');
    _upsertSessionSummary(sum);
    return sum;
  }

  Future<List<QuotaEntry>> listQuotas() async {
    final res = await _call('quota.list', const {});
    return parseQuotaEntries(res['entries']);
  }

  Future<QuotaRefreshResult> refreshQuota({String? tool}) async {
    final params = <String, Object?>{};
    if (tool != null && tool.isNotEmpty) params['tool'] = tool;
    return QuotaRefreshResult.fromJson(await _call('quota.refresh', params));
  }

  Future<SessionSummary> switchRuntime(String sessionId, {required String backend, String? projectId}) async {
    final params = <String, Object?>{'sessionId': sessionId, 'backend': backend};
    if (projectId != null && projectId.isNotEmpty) {
      params['projectId'] = projectId;
    }
    final res = await _call('sessions.switchRuntime', params);
    final sum = SessionSummary.fromJson(res['session']);
    if (sum == null) throw RpcError('INTERNAL', 'missing session in switchRuntime response');
    _upsertSessionSummary(sum);
    return sum;
  }

  Future<SessionSummary> createSession({required String backend, String? projectId, String? title}) async {
    final params = <String, Object?>{'backend': backend};
    if (projectId != null && projectId.isNotEmpty) {
      params['projectId'] = projectId;
    }
    if (title != null && title.trim().isNotEmpty) {
      params['title'] = title.trim();
    }
    final res = await _call('sessions.create', params);
    final sum = SessionSummary.fromJson(res['session']);
    if (sum == null) throw RpcError('INTERNAL', 'missing session in createSession response');
    _upsertSessionSummary(sum);
    return sum;
  }

  void _upsertSessionSummary(SessionSummary sum) {
    final i = sessions.indexWhere((x) => x.id == sum.id);
    if (i >= 0) {
      sessions[i] = sum;
    } else {
      sessions.add(sum);
    }
    sortSessions(sessions);
    unawaited(cache.saveSessions(sessions));
    final cur = open;
    if (cur != null && cur.id == sum.id) {
      cur.summary = sum;
      cur.changed.notify();
    }
    changed.notify();
  }

  /// File transfer over this authenticated link. Offline calls fail with DISCONNECTED.
  FileTransferClient get files => FileTransferClient(_call);

  /// Pull a session's recent history (up to 200 messages) and optionally store it in the local cache.
  /// Does not subscribe or replace the open live session.
  Future<FetchedHistory> fetchHistory(String id, {bool persist = true}) async {
    final gen = _gen;
    final h = await _call('sessions.history', {'sessionId': id});
    final messages = (h['events'] as List? ?? const []).map(HistoryMessage.fromJson).whereType<HistoryMessage>().toList();
    if (persist && gen == _gen) {
      unawaited(cache.saveTranscript(id, messages.where((m) => !m.pending).toList()));
    }
    return FetchedHistory(
      summary: SessionSummary.fromJson(h['session']),
      messages: messages,
      more: h['more'] == true,
    );
  }
}

class FetchedHistory {
  const FetchedHistory({this.summary, this.messages = const [], this.more = false});
  final SessionSummary? summary;
  final List<HistoryMessage> messages;
  final bool more;
}
