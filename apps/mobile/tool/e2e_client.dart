// Integration harness for the Dart client (run by the desktop's Go test TestDartClientEndToEnd):
// the real NomiClient + IoDialer against the real control service (self-signed TLS, pinned by SPKI)
// and the real relay (end-to-end encrypted). Steps:
//   1. pair with the one-time secret (certificate pinned from the link);
//   2. print "paired" and stay on that authenticated link: the computer then fills in its advertised
//      tunnel address, the live connection records it (hello.advertised), then do the direct session;
//   3. "leave the LAN" + restart: the saved port is dead and the recorded tunnel address still answers;
//      print "tunnel" while still online so the computer can clear the advertised address; the live
//      link forgets the stored tunnel;
//   4. restart again: only the relay can reach the computer now. Relay: open t:tab1, print "watching",
//      wait for a live message from the desktop, reject ap-b, send a message.
// Prints "paired" / "tunnel" / "watching" as progress lines (the Go test changes the
// computer's settings at those points) and one JSON line at the end. Never prints the token, relay key
// or pairing secret.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:nomi_mobile/core/client.dart';
import 'package:nomi_mobile/core/errors.dart';
import 'package:nomi_mobile/core/models.dart';
import 'package:nomi_mobile/core/store.dart';
import 'package:nomi_mobile/core/transport.dart';

Future<void> waitFor(bool Function() ok, String what, {Duration timeout = const Duration(seconds: 15)}) async {
  final end = DateTime.now().add(timeout);
  while (!ok()) {
    if (DateTime.now().isAfter(end)) throw StateError('timed out waiting for $what');
    await Future<void>.delayed(const Duration(milliseconds: 20));
  }
}

Future<void> main() async {
  final env = Platform.environment;
  final port = int.parse(env['E2E_PORT']!);
  final dead = int.parse(env['E2E_DEAD_PORT']!);
  int? tunnelPort() => int.tryParse(env['E2E_TUNNEL_PORT'] ?? '');
  final out = <String, Object?>{'steps': <String>[]};
  final steps = out['steps'] as List<String>;
  final secrets = MemorySecretStore();
  try {
    // a wrong pin is refused by the TLS layer before any WebSocket opens
    try {
      await const IoDialer().direct(host: '127.0.0.1', port: port, pin: 'ab' * 32);
      out['wrongPin'] = 'connected';
    } on RpcError catch (e) {
      out['wrongPin'] = e.code;
    }
    var c = NomiClient(secrets: secrets, cache: MemoryCache(), discover: () async => [], deviceName: 'Dart e2e');
    await c.start();
    out['initialPhase'] = c.phase.name;
    // the exact link the desktop puts in its QR code (nomi-phone://pair#...)
    final link = PairLink.parse(env['E2E_LINK']!)!;
    out['linkHost'] = link.host;
    out['linkPinMatches'] = link.tlsPin == env['E2E_PIN'];
    await c.pair(link);
    steps.add('paired');
    stdout.writeln('paired');
    await stdout.flush();
    await waitFor(() => c.phase == Phase.online, 'direct online');
    await waitFor(() => (c.conn?.relay?.url ?? '').isNotEmpty, 'relay.info');
    // Stay on this authenticated link. The computer fills in the advertised address after "paired";
    // the live connection must record it (do not reconnect just to hide a missing push).
    await waitFor(() => c.conn?.tunnel != null, 'the advertised tunnel address on the live link');
    out['recordedHost'] = c.conn?.host;
    out['recordedTunnel'] = c.conn?.tunnel?.toString();
    out['directRoute'] = c.route;
    out['directReachability'] = c.reachability;
    out['sessions'] = c.sessions.map((s) => s.id).toList();
    var s = await c.openSession('t:tab1');
    await waitFor(() => s.live, 'subscribed (direct)');
    out['historyDirect'] = s.messages.map((m) => m.text).toList();
    out['approvalsDirect'] = s.approvals.map((a) => a.id).toList();
    await c.answer(s, s.approvals.firstWhere((a) => a.id == 'ap-a'), approve: true);
    await c.send(s, 'from-dart-direct');
    steps.add('direct');
    await c.dispose();

    // leave the LAN and restart the app: the saved port is dead, the recorded tunnel address answers
    final book = HostBook.decode(await secrets.read(storageKey) ?? '');
    final cur = book.current;
    if (cur == null) throw StateError('missing saved computer after pairing');
    out['tunnelRecorded'] = cur.tunnel != null && cur.tunnel!.port == tunnelPort();
    book.upsert(cur.copyWith(port: dead));
    await secrets.write(storageKey, book.encode());
    c = NomiClient(secrets: secrets, cache: MemoryCache(), discover: () async => [], deviceName: 'Dart e2e');
    await c.start();
    await waitFor(() => c.phase == Phase.online, 'tunnel online');
    await waitFor(() => c.conn?.tunnel != null, 'the tunnel address to remain recorded');
    out['tunnelRoute'] = c.route;
    out['tunnelReachability'] = c.reachability;
    // Tell the desktop to clear the advertised address while this link is still up.
    stdout.writeln('tunnel');
    await stdout.flush();
    await waitFor(() => c.conn?.tunnel == null, 'the tunnel address to be forgotten');
    out['tunnelForgotten'] = true;
    steps.add('tunnel');
    await c.dispose();

    // restart again: only the relay can reach the computer now
    c = NomiClient(secrets: secrets, cache: MemoryCache(), discover: () async => [], deviceName: 'Dart e2e');
    await c.start();
    await waitFor(() => c.phase == Phase.online, 'relay online');
    out['relayRoute'] = c.route;
    out['relayReachability'] = c.reachability;
    s = await c.openSession('t:tab1');
    await waitFor(() => s.live, 'subscribed (relay)');
    stdout.writeln('watching');
    await stdout.flush();
    await waitFor(() => s.messages.any((m) => m.text == 'live-from-desktop'), 'live event over the relay');
    out['liveOverRelay'] = true;
    await c.answer(s, s.approvals.firstWhere((a) => a.id == 'ap-b'), approve: false);
    await c.send(s, 'from-dart-relay');
    steps.add('relay');
    final conn = c.conn!;
    out['hasToken'] = conn.token.isNotEmpty;
    out['hasRelayKey'] = (conn.relay?.key ?? '').isNotEmpty;
    out['pinSaved'] = conn.tlsPin == env['E2E_PIN'];
    await c.dispose();
  } on Object catch (e) {
    out['error'] = e.toString();
  }
  stdout.writeln(jsonEncode(out));
  await stdout.flush();
  exit(0);
}
