import 'dart:convert';
import 'dart:typed_data';

import 'package:nomi_mobile/core/b64.dart';
import 'package:nomi_mobile/core/discovery.dart';
import 'package:nomi_mobile/core/models.dart';
import 'package:nomi_mobile/core/spki.dart';
import 'package:test/test.dart';

// openssl-generated P-256 certificate; pin = sha256(openssl x509 -pubkey | openssl pkey -pubin -outform DER)
const _certB64 =
    'MIIBjjCCATSgAwIBAgIUQ1cReXe0kDg4oYVwtUKMP3cMNsQwCgYIKoZIzj0EAwIwFDESMBAGA1UEAwwJbm9taS10ZXN0MB4XDTI2MTEyODIzMjAyOFoXDTM2MTEyNTIzMjAyOFowFDESMBAGA1UEAwwJbm9taS10ZXN0MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAES3l//AnmeahG6pn4wooa2bnzKbsjBytstBFIGSSQOHFHEivIui2ILWDEw9dOXNNSf0C7oqUNq8yu+jE7dOCHA6NkMGIwHQYDVR0OBBYEFEzFcVKJtYSBdRsYzgM3Be7k+6G6MB8GA1UdIwQYMBaAFEzFcVKJtYSBdRsYzgM3Be7k+6G6MA8GA1UdEwEB/wQFMAMBAf8wDwYDVR0RBAgwBocEfwAAATAKBggqhkjOPQQDAgNIADBFAiEA7uLLlsEJz+WJq5KBlpG3D5AvhC1sP+arG238kktMJGYCIDSmhRIIItrB0o4x0YK8YuexXjd3+XP+0/iioCZF5p02';
const _certPin = 'f02a739433d9c881a2c0a56d3e606afb30a11a092bd877e6286ac51b7ee6753d';
final _pin = 'ab' * 32;

String _link(Map<String, Object?> payload) => 'nomi-phone://pair#${b64urlEncode(utf8.encode(jsonEncode(payload)))}';

void main() {
  group('pair link', () {
    test('parses host, port, secret and normalises the pin', () {
      final l = PairLink.parse(_link({
        'v': 1,
        'host': '192.168.1.20',
        'port': 47800,
        'secret': 's3cret',
        'hostname': 'Mac',
        'tls': {'spkiSha256': _pin.toUpperCase()},
      }))!;
      expect(l.host, '192.168.1.20');
      expect(l.port, 47800);
      expect(l.secret, 's3cret');
      expect(l.hostname, 'Mac');
      expect(l.tlsPin, _pin);
    });
    test('not a link → null; broken link → FormatException that does not echo the secret', () {
      expect(PairLink.parse('https://example.com/'), isNull);
      // the old browser-page forms are not pairing links any more
      final payload = _link({'host': 'h', 'port': 1, 'secret': 'x'}).split('#').last;
      expect(PairLink.parse('https://192.168.1.20:47800/#pair=$payload'), isNull);
      expect(PairLink.parse('https://192.168.1.20:47800/?pair=$payload'), isNull);
      expect(() => PairLink.parse('nomi-phone://pair#!!!'), throwsFormatException);
      expect(() => PairLink.parse(_link({'host': 'h', 'port': 0, 'secret': 'x'})), throwsFormatException);
      expect(() => PairLink.parse(_link({'host': 'h', 'port': 1, 'secret': ''})), throwsFormatException);
      expect(() => PairLink.parse(_link({'v': 2, 'host': 'h', 'port': 1, 'secret': 'x'})), throwsFormatException);
      try {
        PairLink.parse(_link({'host': 'h', 'port': 0, 'secret': 'topsecret'}));
      } on FormatException catch (e) {
        expect(e.toString(), isNot(contains('topsecret')));
      }
    });
    test('an invalid pin is treated as no pin', () {
      final l = PairLink.parse(_link({'host': 'h', 'port': 1, 'secret': 'x', 'tls': {'spkiSha256': 'zz'}}))!;
      expect(l.tlsPin, '');
    });
  });

  group('conn info', () {
    test('round-trips and keeps only well-formed relay credentials', () {
      final c = ConnInfo.fromJson({
        'host': 'h',
        'port': 1,
        'token': 't',
        'tlsPin': _pin,
        'relay': {'key': 'A' * 43, 'mailbox': 'B' * 22, 'url': 'http://evil', 'access': 'ok-1'},
      })!;
      expect(c.relay!.url, '', reason: 'http:// is not a relay url');
      expect(c.relay!.access, 'ok-1');
      final back = ConnInfo.fromJson(jsonDecode(jsonEncode(c.toJson())))!;
      expect(back.toJson(), c.toJson());
      expect(ConnInfo.fromJson({'host': 'h', 'port': 1, 'token': 't', 'relay': {'key': 'short', 'mailbox': 'x'}})!.relay,
          isNull);
      expect(ConnInfo.fromJson({'host': 'h', 'port': 1}), isNull);
    });
    test('relay url rule matches the desktop', () {
      expect(isRelayUrl('wss://relay.example'), isTrue);
      expect(isRelayUrl('ws://127.0.0.1:8080'), isTrue);
      expect(isRelayUrl('ws://relay.example'), isFalse);
      expect(isRelayUrl('wss://u:p@relay.example'), isFalse);
      expect(isRelayUrl('wss://relay.example/?x=1'), isFalse);
    });
  });

  group('spki pin', () {
    test('matches openssl for a real certificate', () {
      expect(spkiSha256Hex(base64.decode(_certB64)), _certPin);
    });
    test('garbage does not parse', () {
      expect(spkiSha256Hex(Uint8List.fromList([0x30, 0x82, 0xff, 0xff])), '');
      expect(spkiSha256Hex(Uint8List(0)), '');
      expect(pinEquals(_pin, _pin), isTrue);
      expect(pinEquals(_pin, 'cd' * 32), isFalse);
    });
  });

  test('discovery keeps only this computer (same pin), dedups, skips the saved address', () {
    final conn = ConnInfo(host: '10.0.0.2', port: 47800, token: 't', tlsPin: _pin);
    final got = matchCandidates([
      DiscoveryCandidate(host: '10.0.0.9', port: 47800, pin: _pin),
      DiscoveryCandidate(host: '10.0.0.9', port: 47800, pin: _pin.toUpperCase()),
      DiscoveryCandidate(host: '10.0.0.2', port: 47800, pin: _pin),
      DiscoveryCandidate(host: '10.0.0.7', port: 47800, pin: 'cd' * 32),
      DiscoveryCandidate(host: '10.0.0.8', port: 0, pin: _pin),
    ], conn);
    expect(got.map((c) => c.host), ['10.0.0.9']);
    expect(matchCandidates([DiscoveryCandidate(host: 'x', port: 1, pin: '')],
        ConnInfo(host: 'h', port: 1, token: 't', tlsPin: '')), isEmpty);
  });
}
