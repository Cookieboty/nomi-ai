// Plain data models for mobilecp.v1 (mirrors sessions.go / protocol.go on the desktop).

import 'b64.dart';

final _pinRe = RegExp(r'^[0-9a-f]{64}$');
final _relayKeyRe = RegExp(r'^[A-Za-z0-9_-]{43}$');
final _mailboxRe = RegExp(r'^[A-Za-z0-9_-]{22}$');
final _accessRe = RegExp(r'^[A-Za-z0-9._~-]{1,256}$');

/// Normalises an SPKI SHA-256 pin to lowercase hex, or '' when it is not one.
String cleanPin(Object? v) {
  if (v is! String) return '';
  final s = v.trim().toLowerCase();
  return _pinRe.hasMatch(s) ? s : '';
}

/// Same rule as the desktop's CleanRelayURL: wss://, or ws:// on loopback only.
bool isRelayUrl(Object? raw) {
  if (raw is! String || raw.isEmpty) return false;
  final u = Uri.tryParse(raw);
  if (u == null || u.host.isEmpty || u.userInfo.isNotEmpty || u.hasQuery || u.hasFragment) {
    return false;
  }
  if (u.scheme == 'wss') return true;
  if (u.scheme != 'ws') return false;
  final h = u.host.toLowerCase();
  return h == 'localhost' || h == '::1' || RegExp(r'^127\.\d+\.\d+\.\d+$').hasMatch(h);
}

/// Optional relay credentials: key + mailbox from pairing, url + access secret from relay.info.
class RelayCreds {
  const RelayCreds({required this.key, required this.mailbox, this.url = '', this.access = ''});
  final String key;
  final String mailbox;
  final String url;
  final String access;

  static RelayCreds? fromJson(Object? j) {
    if (j is! Map) return null;
    final key = '${j['key'] ?? ''}';
    final mailbox = '${j['mailbox'] ?? ''}';
    if (!_relayKeyRe.hasMatch(key) || !_mailboxRe.hasMatch(mailbox)) return null;
    final url = isRelayUrl(j['url']) ? j['url'] as String : '';
    final access = _accessRe.hasMatch('${j['access'] ?? ''}') ? '${j['access']}' : '';
    return RelayCreds(key: key, mailbox: mailbox, url: url, access: access);
  }

  Map<String, Object?> toJson() => {'key': key, 'mailbox': mailbox, 'url': url, 'access': access};

  RelayCreds withEndpoint(String url, String access) => RelayCreds(
      key: key,
      mailbox: mailbox,
      url: isRelayUrl(url) ? url : '',
      access: _accessRe.hasMatch(access) ? access : '');
}

/// Saved connection: everything the phone keeps, stored only in the OS keychain.
/// No provider API keys or CLI tokens exist on this protocol, so there is no field for them.
class ConnInfo {
  const ConnInfo({
    required this.host,
    required this.port,
    required this.token,
    required this.tlsPin,
    this.deviceId = '',
    this.deviceName = '',
    this.hostname = '',
    this.pairedAt = 0,
    this.relay,
  });
  final String host;
  final int port;
  final String token;
  final String tlsPin;
  final String deviceId;
  final String deviceName;
  final String hostname;
  final int pairedAt;
  final RelayCreds? relay;

  static ConnInfo? fromJson(Object? j) {
    if (j is! Map) return null;
    final host = j['host'];
    final port = j['port'];
    final token = j['token'];
    if (host is! String || host.isEmpty || port is! int || port < 1 || port > 65535 || token is! String || token.isEmpty) {
      return null;
    }
    return ConnInfo(
      host: host,
      port: port,
      token: token,
      tlsPin: cleanPin(j['tlsPin']),
      deviceId: '${j['deviceId'] ?? ''}',
      deviceName: '${j['deviceName'] ?? ''}',
      hostname: '${j['hostname'] ?? ''}',
      pairedAt: j['pairedAt'] is int ? j['pairedAt'] as int : 0,
      relay: RelayCreds.fromJson(j['relay']),
    );
  }

  Map<String, Object?> toJson() => {
        'host': host,
        'port': port,
        'token': token,
        'tlsPin': tlsPin,
        'deviceId': deviceId,
        'deviceName': deviceName,
        'hostname': hostname,
        'pairedAt': pairedAt,
        'relay': relay?.toJson(),
      };

  ConnInfo copyWith({String? host, int? port, RelayCreds? relay, bool clearRelay = false}) => ConnInfo(
        host: host ?? this.host,
        port: port ?? this.port,
        token: token,
        tlsPin: tlsPin,
        deviceId: deviceId,
        deviceName: deviceName,
        hostname: hostname,
        pairedAt: pairedAt,
        relay: clearRelay ? null : (relay ?? this.relay),
      );
}

/// `nomi-phone://pair#<base64url(JSON {v,host,port,secret,hostname,tls:{spkiSha256}})>`.
class PairLink {
  const PairLink(
      {required this.host,
      required this.port,
      required this.secret,
      this.hostname = '',
      this.tlsPin = ''});
  final String host;
  final int port;
  final String secret;
  final String hostname;
  final String tlsPin;

  /// null = not a pairing link; throws FormatException when it is one but is broken.
  /// Never echoes the link (it is a one-time password).
  static PairLink? parse(String href) {
    final text = href.trim();
    final u = Uri.tryParse(text);
    if (u == null) return null;
    // the desktop only ever shows nomi-phone://pair#<base64url payload> (link and QR code)
    if (u.scheme != 'nomi-phone' || u.host != 'pair') return null;
    final bytes = b64urlDecode(u.fragment);
    Object? p;
    try {
      p = bytes == null ? null : _json(bytes);
    } on FormatException {
      p = null;
    }
    if (p is! Map) throw const FormatException('pairing link is not readable');
    final host = p['host'];
    final port = p['port'];
    final secret = p['secret'];
    if (host is! String ||
        host.isEmpty ||
        RegExp(r'[\s/@?#]').hasMatch(host) ||
        port is! int ||
        port < 1 ||
        port > 65535) {
      throw const FormatException('pairing link is incomplete');
    }
    if (secret is! String || secret.isEmpty) throw const FormatException('pairing link is incomplete');
    if (p['v'] != null && p['v'] != 1) throw const FormatException('pairing link is from another version');
    final tls = p['tls'];
    return PairLink(
      host: host,
      port: port,
      secret: secret,
      hostname: p['hostname'] is String ? p['hostname'] as String : '',
      tlsPin: cleanPin(tls is Map ? tls['spkiSha256'] : null),
    );
  }
}

Object? _json(List<int> bytes) => jsonDecodeUtf8(bytes);

/// Session status values from sessions.go.
class SessionStatus {
  static const idle = 'idle';
  static const running = 'running';
  static const waitingApproval = 'waitingApproval';
  static const error = 'error';
}

class SessionSummary {
  const SessionSummary({
    required this.id,
    this.kind = '',
    this.title = '',
    this.status = SessionStatus.idle,
    this.backend = '',
    this.updatedAt = 0,
    this.pendingApprovals = 0,
  });
  final String id;
  final String kind;
  final String title;
  final String status;
  final String backend;
  final int updatedAt;
  final int pendingApprovals;

  bool get needsYou => status == SessionStatus.waitingApproval || pendingApprovals > 0;

  static SessionSummary? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    return SessionSummary(
      id: j['id'] as String,
      kind: '${j['kind'] ?? ''}',
      title: '${j['title'] ?? ''}',
      status: '${j['status'] ?? SessionStatus.idle}',
      backend: '${j['backend'] ?? ''}',
      updatedAt: _int(j['updatedAt']),
      pendingApprovals: _int(j['pendingApprovals']),
    );
  }

  Map<String, Object?> toJson() => {
        'id': id,
        'kind': kind,
        'title': title,
        'status': status,
        'backend': backend,
        'updatedAt': updatedAt,
        'pendingApprovals': pendingApprovals,
      };
}

class HistoryMessage {
  const HistoryMessage(
      {this.id = '',
      this.role = '',
      this.text = '',
      this.timestamp = 0,
      this.images = 0,
      this.partial = false,
      this.pending = false});
  final String id;
  final String role;
  final String text;
  final int timestamp;
  final int images;
  final bool partial;

  /// Local echo of a message this phone sent, until the desktop's copy arrives.
  final bool pending;

  static HistoryMessage? fromJson(Object? j) {
    if (j is! Map) return null;
    return HistoryMessage(
      id: '${j['id'] ?? ''}',
      role: '${j['role'] ?? ''}',
      text: '${j['text'] ?? ''}',
      timestamp: _int(j['timestamp']),
      images: _int(j['images']),
      partial: j['partial'] == true,
    );
  }

  Map<String, Object?> toJson() => {
        'id': id,
        'role': role,
        'text': text,
        'timestamp': timestamp,
        'images': images,
        'partial': partial,
      };
}

class PendingApproval {
  const PendingApproval({required this.id, this.kind = 'tool', this.summary = '', this.toolName = ''});
  final String id;

  /// tool (approve / reject) | plan (only reject on the phone; approve on the computer)
  final String kind;
  final String summary;
  final String toolName;
  bool get isPlan => kind == 'plan';

  static PendingApproval? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    return PendingApproval(
      id: j['id'] as String,
      kind: '${j['kind'] ?? 'tool'}',
      summary: '${j['summary'] ?? ''}',
      toolName: '${j['toolName'] ?? ''}',
    );
  }
}

class DeviceInfo {
  const DeviceInfo({required this.id, this.name = '', this.createdAt = 0, this.lastSeenAt = 0});
  final String id;
  final String name;
  final int createdAt;
  final int lastSeenAt;

  static DeviceInfo? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    return DeviceInfo(
        id: j['id'] as String,
        name: '${j['name'] ?? ''}',
        createdAt: _int(j['createdAt']),
        lastSeenAt: _int(j['lastSeenAt']));
  }
}

/// Real-time alert emitted by the desktop by default when a connected phone is not watching that session.
class ReminderNotice {
  const ReminderNotice({required this.sessionId, required this.kind});
  final String sessionId;

  /// 'approval' | 'turnDone'
  final String kind;
}

/// Background ntfy push configuration stored on the desktop and configured from the phone app.
class PushConfig {
  const PushConfig({
    this.enabled = false,
    this.url = '',
    this.hasToken = false,
    this.lastSentAt = 0,
    this.lastError = '',
  });
  final bool enabled;
  final String url;
  final bool hasToken;
  final int lastSentAt;
  final String lastError;

  factory PushConfig.fromJson(Object? j) {
    if (j is! Map) return const PushConfig();
    return PushConfig(
      enabled: j['enabled'] == true,
      url: '${j['url'] ?? ''}',
      hasToken: j['hasToken'] == true,
      lastSentAt: _int(j['lastSentAt']),
      lastError: '${j['lastError'] ?? ''}',
    );
  }
}

class RuntimeOption {
  const RuntimeOption({
    required this.id,
    this.available = false,
    this.requiresProject = false,
    this.interactiveOnly = false,
    this.status = '',
    this.detail = '',
    this.lockedReason = '',
  });
  final String id;
  final bool available;
  final bool requiresProject;
  final bool interactiveOnly;
  final String status;
  final String detail;
  final String lockedReason;

  static RuntimeOption? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    final id = (j['id'] as String).trim();
    if (id.isEmpty) return null;
    return RuntimeOption(
      id: id,
      available: j['available'] == true,
      requiresProject: j['requiresProject'] == true,
      interactiveOnly: j['interactiveOnly'] == true,
      status: '${j['status'] ?? ''}',
      detail: '${j['detail'] ?? ''}',
      lockedReason: '${j['lockedReason'] ?? ''}',
    );
  }
}

class ProjectOption {
  const ProjectOption({required this.id, this.name = '', this.folder = ''});
  final String id;
  final String name;
  final String folder;

  String get displayName => name.isNotEmpty ? name : (folder.isNotEmpty ? folder : id);

  static ProjectOption? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    final id = (j['id'] as String).trim();
    if (id.isEmpty) return null;
    return ProjectOption(
      id: id,
      name: '${j['name'] ?? ''}',
      folder: '${j['folder'] ?? ''}',
    );
  }
}

class SessionRuntimes {
  const SessionRuntimes({
    this.sessionId = '',
    this.current = '',
    this.projectId = '',
    this.canSwitch = true,
    this.lockReason = '',
    this.runtimes = const [],
    this.projects = const [],
  });
  final String sessionId;
  final String current;
  final String projectId;
  final bool canSwitch;
  final String lockReason;
  final List<RuntimeOption> runtimes;
  final List<ProjectOption> projects;

  factory SessionRuntimes.fromJson(Object? j) {
    if (j is! Map) return const SessionRuntimes();
    return SessionRuntimes(
      sessionId: '${j['sessionId'] ?? ''}',
      current: '${j['current'] ?? ''}',
      projectId: '${j['projectId'] ?? ''}',
      canSwitch: j['canSwitch'] != false,
      lockReason: '${j['lockReason'] ?? ''}',
      runtimes: (j['runtimes'] as List? ?? const []).map(RuntimeOption.fromJson).whereType<RuntimeOption>().toList(),
      projects: (j['projects'] as List? ?? const []).map(ProjectOption.fromJson).whereType<ProjectOption>().toList(),
    );
  }
}

int _int(Object? v) => v is int ? v : (v is num ? v.toInt() : 0);
