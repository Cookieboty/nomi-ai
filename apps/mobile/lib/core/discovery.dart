// Finding an already-paired computer again on the LAN via mDNS (_nomimobilecp._tcp, see the
// desktop's discovery.go). Only candidates whose advertised pin equals the saved pin are used, and
// the connection is still TLS-pinned and token-authenticated: discovery can never replace pairing.

import 'dart:async';
import 'dart:io';

import 'package:multicast_dns/multicast_dns.dart';

import 'models.dart';

/// Optional platform hooks set by the Flutter app layer (e.g. Android WifiManager.MulticastLock)
/// so that this package stays pure Dart for standalone VM tests.
Future<bool> Function()? multicastLockAcquire;
Future<void> Function()? multicastLockRelease;

class DiscoveryCandidate {
  const DiscoveryCandidate({required this.host, required this.port, required this.pin, this.instance = '', this.hostname = ''});
  final String host;
  final int port;
  final String pin;
  final String instance;
  final String hostname;
  String get label => hostname.isNotEmpty ? hostname : (instance.isNotEmpty ? instance : host);
}

typedef DiscoverFn = Future<List<DiscoveryCandidate>> Function();

/// Keeps only candidates for this computer (same pin), deduplicated, saved address last.
List<DiscoveryCandidate> matchCandidates(List<DiscoveryCandidate> all, ConnInfo conn) {
  final seen = <String>{};
  final out = <DiscoveryCandidate>[];
  for (final c in all) {
    if (conn.tlsPin.isEmpty || cleanPin(c.pin) != conn.tlsPin) continue;
    if (c.port < 1 || c.port > 65535 || c.host.isEmpty) continue;
    final key = '${c.host}:${c.port}';
    if (key == '${conn.host}:${conn.port}' || !seen.add(key)) continue;
    out.add(c);
  }
  return out;
}

const serviceName = '_nomimobilecp._tcp.local';

/// Real mDNS browse (a couple of seconds). Returns [] on any error (e.g. multicast blocked).
Future<List<DiscoveryCandidate>> mdnsDiscover({Duration window = const Duration(seconds: 3)}) async {
  final client = MDnsClient(rawDatagramSocketFactory: (dynamic host, int port,
          {bool reuseAddress = true, bool reusePort = false, int ttl = 255}) =>
      RawDatagramSocket.bind(host, port, reuseAddress: true, reusePort: false, ttl: ttl));
  final out = <DiscoveryCandidate>[];
  var lockAcquired = false;
  if (multicastLockAcquire != null) {
    try {
      lockAcquired = await multicastLockAcquire!();
    } on Object {
      // Widget / headless unit tests do not register platform channels.
    }
  }
  try {
    await client.start();
    final ptrs = <PtrResourceRecord>[];
    await for (final ptr in client
        .lookup<PtrResourceRecord>(ResourceRecordQuery.serverPointer(serviceName), timeout: window)) {
      ptrs.add(ptr);
    }
    final subWindow = Duration(milliseconds: (window.inMilliseconds * 2) ~/ 3 > 800 ? (window.inMilliseconds * 2) ~/ 3 : 800);
    Future<List<DiscoveryCandidate>> resolvePtr(PtrResourceRecord ptr) async {
      final found = <DiscoveryCandidate>[];
      final txt = <String, String>{};
      final srvs = <SrvResourceRecord>[];
      await Future.wait([
        () async {
          await for (final t in client
              .lookup<TxtResourceRecord>(ResourceRecordQuery.text(ptr.domainName), timeout: subWindow)) {
            for (final line in t.text.split('\n')) {
              final i = line.indexOf('=');
              if (i > 0) txt[line.substring(0, i)] = line.substring(i + 1);
            }
          }
        }(),
        () async {
          await for (final s in client
              .lookup<SrvResourceRecord>(ResourceRecordQuery.service(ptr.domainName), timeout: subWindow)) {
            srvs.add(s);
          }
        }(),
      ]);
      if (txt['role'] != 'nomi-phone-control' || txt['proto'] != '1') return found;
      await Future.wait([
        for (final srv in srvs)
          () async {
            final hosts = <String>[];
            await for (final a in client
                .lookup<IPAddressResourceRecord>(ResourceRecordQuery.addressIPv4(srv.target), timeout: subWindow)) {
              hosts.add(a.address.address);
            }
            if (txt['host'] != null && txt['host']!.isNotEmpty) hosts.add(txt['host']!);
            for (final h in hosts) {
              found.add(DiscoveryCandidate(
                host: h,
                port: srv.port,
                pin: txt['pin'] ?? '',
                instance: txt['instance'] ?? '',
                hostname: txt['hostname'] ?? '',
              ));
            }
          }(),
      ]);
      return found;
    }

    final resolved = await Future.wait([for (final ptr in ptrs) resolvePtr(ptr)]);
    for (final batch in resolved) {
      out.addAll(batch);
    }
  } on Object {
    // multicast blocked / no network: nothing found
  } finally {
    client.stop();
    if (lockAcquired && multicastLockRelease != null) {
      try {
        await multicastLockRelease!();
      } on Object {
        // Ignore platform channel teardown errors.
      }
    }
  }
  return out;
}
