// End-to-end crypto for the optional relay (v1). Same spec as the desktop's relaycrypto.go and the
// PWA's relaycrypto.js, checked against the shared vectors (relaycrypto/testdata/vectors.json):
//   - derive(): HKDF-SHA256 (empty salt, ikm = relayKey) → mailboxId (16 B, info .../mailbox) and
//     relayAuth (32 B, info .../auth), both base64url without padding;
//   - handshake frame: 0x01 || role ('D' / 'P') || 32-byte random salt;
//   - session keys: HKDF(relayKey, salt = desktopSalt || phoneSalt, info .../d2p | .../p2d), AES-256-GCM;
//   - data frame: 0x01 || 8-byte big-endian counter || ciphertext || tag; nonce = 4 zero bytes || counter;
//     AAD = version || sender role || mailboxId (ASCII). Counters stay below 2^56 so byte 1 of a data
//     frame is always 0 and cannot look like a handshake.

import 'dart:convert';
import 'dart:math';
import 'dart:typed_data';

import 'package:cryptography/dart.dart';
import 'package:cryptography/cryptography.dart';

import 'b64.dart';

const relayVersion = 0x01;
const roleDesktop = 0x44; // 'D'
const rolePhone = 0x50; // 'P'
const keySize = 32;
const saltSize = 32;
const infoMailbox = 'nomi-mobilecp-relay/v1/mailbox';
const infoAuth = 'nomi-mobilecp-relay/v1/auth';
const infoD2p = 'nomi-mobilecp-relay/v1/d2p';
const infoP2d = 'nomi-mobilecp-relay/v1/p2d';
const _handshakeSize = 2 + saltSize;
const _header = 9;
const _tag = 16;

/// Largest counter a data frame may carry (2^56 - 1).
final BigInt maxCounter = (BigInt.one << 56) - BigInt.one;

/// Error codes match the Go sentinels: BAD_FRAME, AUTH, REPLAY, KEY.
class RelayCryptoError implements Exception {
  RelayCryptoError(this.code);
  final String code;
  @override
  String toString() => 'RelayCryptoError($code)';
}

final _hmac = DartHmac.sha256();
final _gcm = DartAesGcm.with256bits();

Future<Uint8List> _hkdf(List<int> key, List<int> salt, String info, int length) async {
  if (key.length != keySize) throw RelayCryptoError('KEY');
  final k = await DartHkdf(hmac: _hmac, outputLength: length)
      .deriveKey(secretKey: SecretKey(key), nonce: salt, info: utf8.encode(info));
  return Uint8List.fromList(await k.extractBytes());
}

class RelayIds {
  const RelayIds(this.mailboxId, this.relayAuth);
  final String mailboxId;
  final String relayAuth;
}

Future<RelayIds> deriveRelayIds(List<int> relayKey) async {
  final mb = await _hkdf(relayKey, const [], infoMailbox, 16);
  final auth = await _hkdf(relayKey, const [], infoAuth, 32);
  return RelayIds(b64urlEncode(mb), b64urlEncode(auth));
}

class Handshake {
  const Handshake(this.frame, this.salt);
  final Uint8List frame;
  final Uint8List salt;
}

Handshake newHandshake(int role, {Random? random}) {
  if (role != roleDesktop && role != rolePhone) throw RelayCryptoError('BAD_FRAME');
  final r = random ?? Random.secure();
  final salt = Uint8List.fromList(List.generate(saltSize, (_) => r.nextInt(256)));
  final frame = Uint8List(_handshakeSize)
    ..[0] = relayVersion
    ..[1] = role
    ..setRange(2, _handshakeSize, salt);
  return Handshake(frame, salt);
}

bool isHandshake(Uint8List f) =>
    f.length == _handshakeSize && f[0] == relayVersion && (f[1] == roleDesktop || f[1] == rolePhone);

({int role, Uint8List salt}) parseHandshake(Uint8List f) {
  if (f.length != _handshakeSize || f[0] != relayVersion) throw RelayCryptoError('BAD_FRAME');
  final role = f[1];
  if (role != roleDesktop && role != rolePhone) throw RelayCryptoError('BAD_FRAME');
  return (role: role, salt: Uint8List.fromList(f.sublist(2)));
}

Uint8List _nonce(BigInt counter) {
  final n = Uint8List(12);
  var c = counter;
  for (var i = 11; i >= 4; i--) {
    n[i] = (c & BigInt.from(0xff)).toInt();
    c = c >> 8;
  }
  return n;
}

/// One direction pair of an established relay connection. [role] is this side's role.
/// open() runs strictly one at a time, so the replay check and the counter update cannot interleave.
class RelaySession {
  RelaySession._(this.mailboxId, this._send, this._recv, this._sendAad, this._recvAad);

  static Future<RelaySession> create({
    required List<int> relayKey,
    required int role,
    required List<int> desktopSalt,
    required List<int> phoneSalt,
    required String mailboxId,
  }) async {
    if (relayKey.length != keySize) throw RelayCryptoError('KEY');
    if (role != roleDesktop && role != rolePhone) throw RelayCryptoError('BAD_FRAME');
    if (desktopSalt.length != saltSize || phoneSalt.length != saltSize || mailboxId.isEmpty) {
      throw RelayCryptoError('BAD_FRAME');
    }
    final salt = [...desktopSalt, ...phoneSalt];
    final d2p = SecretKey(await _hkdf(relayKey, salt, infoD2p, keySize));
    final p2d = SecretKey(await _hkdf(relayKey, salt, infoP2d, keySize));
    Uint8List aad(int sender) =>
        Uint8List.fromList([relayVersion, sender, ...mailboxId.codeUnits.map((c) => c & 0xff)]);
    final peer = role == roleDesktop ? rolePhone : roleDesktop;
    return RelaySession._(mailboxId, role == roleDesktop ? d2p : p2d, role == roleDesktop ? p2d : d2p,
        aad(role), aad(peer));
  }

  final String mailboxId;
  final SecretKey _send;
  final SecretKey _recv;
  final Uint8List _sendAad;
  final Uint8List _recvAad;
  BigInt _nextSend = BigInt.zero;
  BigInt _lastRecv = BigInt.zero;
  bool _recvInit = false;
  Future<void> _openChain = Future.value();

  /// Seals one plaintext into a full frame. null when the counter is used up (reconnect).
  /// The counter is assigned synchronously, so callers must send frames in the order seal() was called.
  Future<Uint8List?> seal(List<int> plaintext) async {
    if (_nextSend > maxCounter) return null;
    final counter = _nextSend;
    _nextSend += BigInt.one;
    final box = await _gcm.encrypt(plaintext, secretKey: _send, nonce: _nonce(counter), aad: _sendAad);
    final frame = Uint8List(_header + box.cipherText.length + _tag);
    frame[0] = relayVersion;
    var c = counter;
    for (var i = 8; i >= 1; i--) {
      frame[i] = (c & BigInt.from(0xff)).toInt();
      c = c >> 8;
    }
    frame.setRange(_header, _header + box.cipherText.length, box.cipherText);
    frame.setRange(_header + box.cipherText.length, frame.length, box.mac.bytes);
    return frame;
  }

  /// Opens one frame. Throws RelayCryptoError on replay / bad version / tampering; a failure does not
  /// advance the counter.
  Future<Uint8List> open(Uint8List frame) {
    final run = _openChain.then((_) => _openOne(frame));
    _openChain = run.then((_) {}, onError: (_) {});
    return run;
  }

  Future<Uint8List> _openOne(Uint8List f) async {
    if (f.length < _header + _tag) throw RelayCryptoError('BAD_FRAME');
    if (f[0] != relayVersion) throw RelayCryptoError('BAD_FRAME');
    if (f[1] != 0) throw RelayCryptoError('BAD_FRAME');
    var counter = BigInt.zero;
    for (var i = 1; i <= 8; i++) {
      counter = (counter << 8) | BigInt.from(f[i]);
    }
    if (_recvInit && counter <= _lastRecv) throw RelayCryptoError('REPLAY');
    final ct = f.sublist(_header, f.length - _tag);
    final mac = Mac(f.sublist(f.length - _tag));
    List<int> plain;
    try {
      plain = await _gcm.decrypt(SecretBox(ct, nonce: _nonce(counter), mac: mac),
          secretKey: _recv, aad: _recvAad);
    } on SecretBoxAuthenticationError {
      throw RelayCryptoError('AUTH');
    }
    _lastRecv = counter;
    _recvInit = true;
    return Uint8List.fromList(plain);
  }
}
