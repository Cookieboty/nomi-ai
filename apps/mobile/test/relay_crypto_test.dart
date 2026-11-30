// The Dart relay crypto must match Go (relaycrypto.go) byte for byte: it reads the shared vectors
// file the Go tests generate (also run from Go as TestVectorsInteropDart).
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:nomi_mobile/core/b64.dart';
import 'package:nomi_mobile/core/relay_crypto.dart';
import 'package:test/test.dart';

final _vectorsPath =
    '${Directory.current.path}/../desktop-go/internal/core/app/mobilecp/relaycrypto/testdata/vectors.json';

void main() {
  final v = jsonDecode(File(_vectorsPath).readAsStringSync()) as Map<String, dynamic>;
  final key = hexDecode(v['relayKeyHex'] as String);
  final dSalt = hexDecode(v['desktopSaltHex'] as String);
  final pSalt = hexDecode(v['phoneSaltHex'] as String);
  final mailbox = v['mailboxId'] as String;

  Future<RelaySession> session(int role) => RelaySession.create(
      relayKey: key, role: role, desktopSalt: dSalt, phoneSalt: pSalt, mailboxId: mailbox);

  test('derive matches the shared vectors', () async {
    final ids = await deriveRelayIds(key);
    expect(ids.mailboxId, mailbox);
    expect(ids.relayAuth, v['relayAuth']);
  });

  test('phone seals p2d frames byte for byte', () async {
    final phone = await session(rolePhone);
    for (final f in (v['p2dFrames'] as List).cast<Map<String, dynamic>>()) {
      final frame = await phone.seal(utf8.encode(f['plaintextUtf8'] as String));
      expect(b64urlEncode(frame!), f['frame'], reason: 'counter ${f['counter']}');
    }
  });

  test('phone opens d2p frames from the desktop, in order, and rejects replays', () async {
    final phone = await session(rolePhone);
    final frames = (v['d2pFrames'] as List).cast<Map<String, dynamic>>();
    for (final f in frames) {
      final plain = await phone.open(b64urlDecode(f['frame'] as String)!);
      expect(utf8.decode(plain), f['plaintextUtf8']);
    }
    final first = b64urlDecode(frames.first['frame'] as String)!;
    await expectLater(phone.open(first), throwsA(isA<RelayCryptoError>().having((e) => e.code, 'code', 'REPLAY')));
  });

  test('tampering, wrong direction and wrong mailbox fail authentication', () async {
    final phone = await session(rolePhone);
    final frame = b64urlDecode((v['d2pFrames'] as List).first['frame'] as String)!;
    final bad = Uint8List.fromList(frame)..[frame.length - 1] ^= 1;
    await expectLater(phone.open(bad), throwsA(isA<RelayCryptoError>().having((e) => e.code, 'code', 'AUTH')));
    // the phone's own p2d frame is not a valid d2p frame
    final own = await (await session(rolePhone)).seal(utf8.encode('x'));
    await expectLater(phone.open(own!), throwsA(isA<RelayCryptoError>()));
    final other = await RelaySession.create(
        relayKey: key, role: rolePhone, desktopSalt: dSalt, phoneSalt: pSalt, mailboxId: 'x$mailbox');
    await expectLater(other.open(frame), throwsA(isA<RelayCryptoError>().having((e) => e.code, 'code', 'AUTH')));
  });

  test('desktop and phone sessions round-trip; data frames never look like a handshake', () async {
    final desk = await session(roleDesktop);
    final phone = await session(rolePhone);
    final f = await phone.seal(utf8.encode('{"hello":"你好"}'));
    expect(isHandshake(f!), isFalse);
    expect(utf8.decode(await desk.open(f)), '{"hello":"你好"}');
    final hs = newHandshake(rolePhone);
    expect(isHandshake(hs.frame), isTrue);
    final parsed = parseHandshake(hs.frame);
    expect(parsed.role, rolePhone);
    expect(parsed.salt, hs.salt);
    expect(() => parseHandshake(Uint8List(5)), throwsA(isA<RelayCryptoError>()));
  });
}
