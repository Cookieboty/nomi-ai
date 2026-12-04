// Plain data models for mobilecp.v1 (mirrors sessions.go / protocol.go on the desktop).

import 'dart:io';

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

/// A host that can be dialed directly: host[:port] plus the control port.
class Endpoint {
  const Endpoint(this.host, this.port);
  final String host;
  final int port;

  String get key => '${host.toLowerCase()}:$port';

  static Endpoint? parse(Object? host, Object? port) {
    if (host is! String || port is! int) return null;
    return normalize(host, port);
  }

  /// Same rule as the desktop's CleanAdvertisedHost: an IP literal (IPv6 without brackets), or a
  /// hostname of 1-63 character labels of ASCII letters / digits / hyphens joined by dots (no
  /// leading / trailing hyphen, no trailing dot, total <= 253, not an all-numeric dotted string).
  /// Anything else (scheme, port, path, user info, wildcard, spaces, ...) is refused.
  static Endpoint? normalize(String raw, int port) {
    var h = raw.trim();
    if (h.isEmpty || h.length > 260 || port < 1 || port > 65535) return null;
    if (h.startsWith('[') && h.endsWith(']')) h = h.substring(1, h.length - 1);
    final ip = InternetAddress.tryParse(h);
    if (ip != null) {
      // Only 127.0.0.1 / ::1 are refused (the computer itself, not reachable from a phone); unlike
      // InternetAddress.isLoopback, other 127.0.0.0/8 addresses are accepted (a test computer may
      // advertise 127.0.0.2). A wildcard is not an address to dial, either.
      if (ip.isLoopback && RegExp(r'^(127\.0\.0\.1|::1)$').hasMatch(ip.address)) return null;
      if (ip.address == '0.0.0.0' || ip.address == '::') return null;
      // IPv6 is kept as the parsed, canonical form (dialed with brackets, see transport)
      return Endpoint(ip.address.toLowerCase(), port);
    }
    if (h.contains(':') || h.contains('[') || h.contains(']')) return null;
    if (_validHostname(h)) return Endpoint(h.toLowerCase(), port);
    return null;
  }

  @override
  String toString() => '$host:$port';
}

final _labelRe = RegExp(r'^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$');

/// The desktop's validHostname: 1-63 character labels of ASCII letters / digits / hyphens joined by
/// dots, no leading / trailing hyphen in a label, no trailing dot, total <= 253; a single label is
/// fine, an all-numeric dotted string (a broken IP) is not a hostname.
bool _validHostname(String s) {
  if (s.isEmpty || s.length > 253 || s.endsWith('.')) return false;
  var allDigitsAndDots = true;
  for (final label in s.split('.')) {
    if (label.length > 63 || !_labelRe.hasMatch(label)) return false;
    if (label.codeUnits.any((u) => !(u == 0x2d || (u >= 0x30 && u <= 0x39)))) allDigitsAndDots = false;
  }
  return !allDigitsAndDots;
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
    this.tunnel,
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

  /// The computer's advertised address (a tunnel of the user's own) and its control port, learned from
  /// an authenticated hello or a later hello.advertised push. Kept apart from [host] / [port] (the
  /// LAN address used for pairing and mDNS): the phone tries it after the saved address and mDNS,
  /// before the relay.
  final Endpoint? tunnel;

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
      tunnel: Endpoint.parse(j['tunnelHost'], j['tunnelPort']),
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
        if (tunnel != null) 'tunnelHost': tunnel!.host,
        if (tunnel != null) 'tunnelPort': tunnel!.port,
      };

  ConnInfo copyWith({
    String? host,
    int? port,
    RelayCreds? relay,
    bool clearRelay = false,
    Endpoint? tunnel,
    bool clearTunnel = false,
  }) =>
      ConnInfo(
        host: host ?? this.host,
        port: port ?? this.port,
        token: token,
        tlsPin: tlsPin,
        deviceId: deviceId,
        deviceName: deviceName,
        hostname: hostname,
        pairedAt: pairedAt,
        relay: clearRelay ? null : (relay ?? this.relay),
        tunnel: clearTunnel ? null : (tunnel ?? this.tunnel),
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
    this.model = '',
    this.modelLabel = '',
    this.effort = '',
    this.projectId = '',
    this.projectName = '',
    this.updatedAt = 0,
    this.pendingApprovals = 0,
  });
  final String id;
  final String kind;
  final String title;
  final String status;
  final String backend;
  final String model;
  final String modelLabel;
  final String effort;
  final String projectId;
  final String projectName;
  final int updatedAt;
  final int pendingApprovals;

  bool get needsYou => status == SessionStatus.waitingApproval || pendingApprovals > 0;

  SessionSummary copyWith({
    String? id,
    String? kind,
    String? title,
    String? status,
    String? backend,
    String? model,
    String? modelLabel,
    String? effort,
    String? projectId,
    String? projectName,
    int? updatedAt,
    int? pendingApprovals,
  }) =>
      SessionSummary(
        id: id ?? this.id,
        kind: kind ?? this.kind,
        title: title ?? this.title,
        status: status ?? this.status,
        backend: backend ?? this.backend,
        model: model ?? this.model,
        modelLabel: modelLabel ?? this.modelLabel,
        effort: effort ?? this.effort,
        projectId: projectId ?? this.projectId,
        projectName: projectName ?? this.projectName,
        updatedAt: updatedAt ?? this.updatedAt,
        pendingApprovals: pendingApprovals ?? this.pendingApprovals,
      );

  static SessionSummary? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    return SessionSummary(
      id: j['id'] as String,
      kind: '${j['kind'] ?? ''}',
      title: '${j['title'] ?? ''}',
      status: '${j['status'] ?? SessionStatus.idle}',
      backend: '${j['backend'] ?? ''}',
      model: '${j['model'] ?? ''}',
      modelLabel: '${j['modelLabel'] ?? ''}',
      effort: '${j['effort'] ?? ''}',
      projectId: '${j['projectId'] ?? ''}',
      projectName: '${j['projectName'] ?? ''}',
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
        if (model.isNotEmpty) 'model': model,
        if (modelLabel.isNotEmpty) 'modelLabel': modelLabel,
        if (effort.isNotEmpty) 'effort': effort,
        if (projectId.isNotEmpty) 'projectId': projectId,
        if (projectName.isNotEmpty) 'projectName': projectName,
        'updatedAt': updatedAt,
        'pendingApprovals': pendingApprovals,
      };
}

class TraceItem {
  const TraceItem({
    this.id = '',
    required this.kind,
    this.name = '',
    this.title = '',
    this.detail = '',
    this.input = '',
    this.output = '',
    this.status = 'done',
    this.at = 0,
    this.endedAt = 0,
    this.durationMs = 0,
  });
  final String id;
  final String kind; // thinking | tool | agent | plan
  final String name;
  final String title;
  final String detail;
  final String input;
  final String output;
  final String status; // running | done | error
  final int at;
  final int endedAt;
  final int durationMs;

  static TraceItem? fromJson(Object? j) {
    if (j is! Map) return null;
    final k = '${j['kind'] ?? ''}'.trim();
    if (k.isEmpty) return null;
    return TraceItem(
      id: '${j['id'] ?? ''}',
      kind: k,
      name: '${j['name'] ?? ''}',
      title: '${j['title'] ?? ''}',
      detail: '${j['detail'] ?? ''}',
      input: '${j['input'] ?? ''}',
      output: '${j['output'] ?? ''}',
      status: '${j['status'] ?? 'done'}',
      at: _int(j['at']),
      endedAt: _int(j['endedAt']),
      durationMs: _int(j['durationMs']),
    );
  }

  Map<String, Object?> toJson() => {
        if (id.isNotEmpty) 'id': id,
        'kind': kind,
        if (name.isNotEmpty) 'name': name,
        if (title.isNotEmpty) 'title': title,
        if (detail.isNotEmpty) 'detail': detail,
        if (input.isNotEmpty) 'input': input,
        if (output.isNotEmpty) 'output': output,
        if (status.isNotEmpty) 'status': status,
        if (at != 0) 'at': at,
        if (endedAt != 0) 'endedAt': endedAt,
        if (durationMs != 0) 'durationMs': durationMs,
      };
}

class MessageImage {
  const MessageImage({
    this.url = '',
    this.mime = '',
    this.width = 0,
    this.height = 0,
    this.thumb = '',
    this.localBytes,
  });
  final String url;
  final String mime;
  final int width;
  final int height;
  final String thumb;
  final List<int>? localBytes;

  static MessageImage? fromJson(Object? j) {
    if (j is! Map) return null;
    final u = '${j['url'] ?? ''}';
    final th = '${j['thumb'] ?? ''}';
    if (u.isEmpty && th.isEmpty) return null;
    return MessageImage(
      url: u,
      mime: '${j['mime'] ?? ''}',
      width: _int(j['width']),
      height: _int(j['height']),
      thumb: th,
    );
  }

  Map<String, Object?> toJson() => {
        if (url.isNotEmpty) 'url': url,
        if (mime.isNotEmpty) 'mime': mime,
        if (width > 0) 'width': width,
        if (height > 0) 'height': height,
        if (thumb.isNotEmpty) 'thumb': thumb,
      };
}

class HistoryMessage {
  const HistoryMessage({
    this.id = '',
    this.seq = 0,
    this.role = '',
    this.text = '',
    this.timestamp = 0,
    this.images = 0,
    this.imageItems = const [],
    this.trace = const [],
    this.durationMs = 0,
    this.stopped = false,
    this.partial = false,
    this.pending = false,
  });
  final String id;
  final int seq;
  final String role;
  final String text;
  final int timestamp;
  final int images;
  final List<MessageImage> imageItems;
  final List<TraceItem> trace;
  final int durationMs;
  final bool stopped;
  final bool partial;

  /// Local echo of a message this phone sent, until the desktop's copy arrives.
  final bool pending;

  static HistoryMessage? fromJson(Object? j) {
    if (j is! Map) return null;
    final imgs = (j['imageItems'] as List? ?? const []).map(MessageImage.fromJson).whereType<MessageImage>().toList();
    final tr = (j['trace'] as List? ?? const []).map(TraceItem.fromJson).whereType<TraceItem>().toList();
    return HistoryMessage(
      id: '${j['id'] ?? ''}',
      seq: _int(j['seq']),
      role: '${j['role'] ?? ''}',
      text: '${j['text'] ?? ''}',
      timestamp: _int(j['timestamp']),
      images: _int(j['images']),
      imageItems: imgs,
      trace: tr,
      durationMs: _int(j['durationMs']),
      stopped: j['stopped'] == true,
      partial: j['partial'] == true,
    );
  }

  Map<String, Object?> toJson() => {
        'id': id,
        if (seq > 0) 'seq': seq,
        'role': role,
        'text': text,
        'timestamp': timestamp,
        'images': images,
        if (imageItems.isNotEmpty) 'imageItems': imageItems.map((e) => e.toJson()).toList(),
        if (trace.isNotEmpty) 'trace': trace.map((e) => e.toJson()).toList(),
        if (durationMs > 0) 'durationMs': durationMs,
        if (stopped) 'stopped': stopped,
        'partial': partial,
      };
}

class ApprovalOption {
  const ApprovalOption({required this.id, this.kind = '', this.name = ''});
  final String id;
  final String kind;
  final String name;

  static ApprovalOption? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    final id = (j['id'] as String).trim();
    if (id.isEmpty) return null;
    return ApprovalOption(id: id, kind: '${j['kind'] ?? ''}', name: '${j['name'] ?? ''}');
  }
}

class PendingApproval {
  const PendingApproval({
    required this.id,
    this.kind = 'tool',
    this.summary = '',
    this.toolName = '',
    this.canApprovePlan = false,
    this.canAllowSession = false,
    this.options = const [],
  });
  final String id;

  /// tool (approve / reject) | plan (plan approval on phone when [canApprovePlan] is true)
  final String kind;
  final String summary;
  final String toolName;
  final bool canApprovePlan;
  final bool canAllowSession;
  final List<ApprovalOption> options;
  bool get isPlan => kind == 'plan';

  static PendingApproval? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    return PendingApproval(
      id: j['id'] as String,
      kind: '${j['kind'] ?? 'tool'}',
      summary: '${j['summary'] ?? ''}',
      toolName: '${j['toolName'] ?? ''}',
      canApprovePlan: j['canApprovePlan'] == true,
      canAllowSession: j['canAllowSession'] == true,
      options: (j['options'] as List? ?? const []).map(ApprovalOption.fromJson).whereType<ApprovalOption>().toList(),
    );
  }
}

class QuestionOption {
  const QuestionOption({required this.id, required this.label, this.description = ''});
  final String id;
  final String label;
  final String description;

  static QuestionOption? fromJson(Object? j) {
    if (j is! Map) return null;
    final id = '${j['id'] ?? ''}'.trim();
    final label = '${j['label'] ?? ''}'.trim();
    if (id.isEmpty && label.isEmpty) return null;
    return QuestionOption(
      id: id.isNotEmpty ? id : label,
      label: label.isNotEmpty ? label : id,
      description: '${j['description'] ?? ''}',
    );
  }
}

class QuestionItem {
  const QuestionItem({
    required this.id,
    required this.prompt,
    this.header = '',
    this.multi = false,
    this.options = const [],
  });
  final String id;
  final String prompt;
  final String header;
  final bool multi;
  final List<QuestionOption> options;

  static QuestionItem? fromJson(Object? j) {
    if (j is! Map) return null;
    final id = '${j['id'] ?? ''}'.trim();
    final prompt = '${j['prompt'] ?? ''}'.trim();
    if (id.isEmpty && prompt.isEmpty) return null;
    return QuestionItem(
      id: id.isNotEmpty ? id : prompt,
      prompt: prompt,
      header: '${j['header'] ?? ''}',
      multi: j['multi'] == true,
      options: (j['options'] as List? ?? const []).map(QuestionOption.fromJson).whereType<QuestionOption>().toList(),
    );
  }
}

class PendingQuestion {
  const PendingQuestion({
    required this.id,
    this.source = '',
    this.questions = const [],
    this.expiresAt = 0,
  });
  final String id;
  final String source;
  final List<QuestionItem> questions;
  final int expiresAt;

  static PendingQuestion? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    final id = (j['id'] as String).trim();
    if (id.isEmpty) return null;
    final qs = (j['questions'] as List? ?? const []).map(QuestionItem.fromJson).whereType<QuestionItem>().toList();
    if (qs.isEmpty) return null;
    return PendingQuestion(
      id: id,
      source: '${j['source'] ?? ''}',
      questions: qs,
      expiresAt: _int(j['expiresAt']),
    );
  }
}

class QuestionAnswerPick {
  const QuestionAnswerPick({
    required this.questionId,
    this.selected = const [],
    this.custom = '',
  });
  final String questionId;
  final List<String> selected;
  final String custom;

  Map<String, Object?> toJson() => {
        'questionId': questionId,
        'selected': selected,
        if (custom.trim().isNotEmpty) 'custom': custom.trim(),
      };
}

class WorkspaceShortcut {
  const WorkspaceShortcut({required this.name, required this.path, this.kind = ''});
  final String name;
  final String path;
  final String kind;

  static WorkspaceShortcut? fromJson(Object? j) {
    if (j is! Map) return null;
    final path = '${j['path'] ?? ''}'.trim();
    final name = '${j['name'] ?? ''}'.trim();
    if (path.isEmpty || name.isEmpty) return null;
    return WorkspaceShortcut(name: name, path: path, kind: '${j['kind'] ?? ''}');
  }
}

class WorkspaceDirEntry {
  const WorkspaceDirEntry({
    required this.name,
    required this.path,
    this.isGit = false,
    this.projectId = '',
  });
  final String name;
  final String path;
  final bool isGit;
  final String projectId;

  bool get isSavedProject => projectId.isNotEmpty;

  static WorkspaceDirEntry? fromJson(Object? j) {
    if (j is! Map) return null;
    final path = '${j['path'] ?? ''}'.trim();
    final name = '${j['name'] ?? ''}'.trim();
    if (path.isEmpty || name.isEmpty) return null;
    return WorkspaceDirEntry(
      name: name,
      path: path,
      isGit: j['isGit'] == true,
      projectId: '${j['projectId'] ?? ''}',
    );
  }
}

class WorkspaceDirsResult {
  const WorkspaceDirsResult({
    this.currentPath = '',
    this.displayPath = '',
    this.parentPath = '',
    this.canSelect = false,
    this.selectReason = '',
    this.shortcuts = const [],
    this.entries = const [],
    this.projects = const [],
  });
  final String currentPath;
  final String displayPath;
  final String parentPath;
  final bool canSelect;
  final String selectReason;
  final List<WorkspaceShortcut> shortcuts;
  final List<WorkspaceDirEntry> entries;
  final List<ProjectOption> projects;

  String get currentFolderName {
    if (currentPath.isEmpty) return '';
    final normalized = currentPath.replaceAll('\\', '/');
    final parts = normalized.split('/').where((e) => e.isNotEmpty).toList();
    return parts.isEmpty ? currentPath : parts.last;
  }

  factory WorkspaceDirsResult.fromJson(Object? j) {
    if (j is! Map) return const WorkspaceDirsResult();
    return WorkspaceDirsResult(
      currentPath: '${j['currentPath'] ?? ''}',
      displayPath: '${j['displayPath'] ?? ''}',
      parentPath: '${j['parentPath'] ?? ''}',
      canSelect: j['canSelect'] == true,
      selectReason: '${j['selectReason'] ?? ''}',
      shortcuts: (j['shortcuts'] as List? ?? const []).map(WorkspaceShortcut.fromJson).whereType<WorkspaceShortcut>().toList(),
      entries: (j['entries'] as List? ?? const []).map(WorkspaceDirEntry.fromJson).whereType<WorkspaceDirEntry>().toList(),
      projects: (j['projects'] as List? ?? const []).map(ProjectOption.fromJson).whereType<ProjectOption>().toList(),
    );
  }
}

class PendingImageAttachment {
  const PendingImageAttachment({
    required this.name,
    required this.mime,
    required this.bytes,
  });
  final String name;
  final String mime;
  final List<int> bytes;
}

class ChangedFile {
  const ChangedFile({
    required this.path,
    this.status = 'M',
    this.additions = 0,
    this.deletions = 0,
    this.patch = '',
    this.truncated = false,
  });
  final String path;
  final String status;
  final int additions;
  final int deletions;
  final String patch;
  final bool truncated;

  static ChangedFile? fromJson(Object? j) {
    if (j is! Map || j['path'] is! String) return null;
    return ChangedFile(
      path: j['path'] as String,
      status: '${j['status'] ?? 'M'}',
      additions: _int(j['additions']),
      deletions: _int(j['deletions']),
      patch: '${j['patch'] ?? ''}',
      truncated: j['truncated'] == true,
    );
  }
}

class SessionChanges {
  const SessionChanges({
    this.available = false,
    this.branch = '',
    this.project = '',
    this.additions = 0,
    this.deletions = 0,
    this.files = const [],
    this.truncated = false,
    this.reason = '',
  });
  final bool available;
  final String branch;
  final String project;
  final int additions;
  final int deletions;
  final List<ChangedFile> files;
  final bool truncated;
  final String reason;

  factory SessionChanges.fromJson(Object? j) {
    if (j is! Map) return const SessionChanges();
    return SessionChanges(
      available: j['available'] == true,
      branch: '${j['branch'] ?? ''}',
      project: '${j['project'] ?? ''}',
      additions: _int(j['additions']),
      deletions: _int(j['deletions']),
      files: (j['files'] as List? ?? const []).map(ChangedFile.fromJson).whereType<ChangedFile>().toList(),
      truncated: j['truncated'] == true,
      reason: '${j['reason'] ?? ''}',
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

class ModelOption {
  const ModelOption({
    required this.id,
    this.label = '',
    this.providerId = '',
    this.providerName = '',
    this.description = '',
    this.reasoning = false,
    this.efforts = const [],
    this.defaultEffort = '',
    this.vision = false,
    this.lockedAuto = false,
  });

  final String id;
  final String label;
  final String providerId;
  final String providerName;
  final String description;
  final bool reasoning;
  final List<String> efforts;
  final String defaultEffort;
  final bool vision;
  final bool lockedAuto;

  String get displayLabel => label.isNotEmpty ? label : id;

  String get effectiveProviderId {
    if (providerId.isNotEmpty) return providerId;
    final slash = id.indexOf('/');
    if (slash > 0) return id.substring(0, slash);
    return '_default';
  }

  String get effectiveProviderName {
    if (providerName.isNotEmpty) return providerName;
    final pid = effectiveProviderId;
    return pid == '_default' ? '' : pid;
  }

  static ModelOption? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    final id = (j['id'] as String).trim();
    if (id.isEmpty) return null;
    final efforts = (j['efforts'] as List? ?? const [])
        .map((e) => '$e'.trim())
        .where((e) => e.isNotEmpty && e.toLowerCase() != 'off' && e.toLowerCase() != 'none')
        .toList();
    return ModelOption(
      id: id,
      label: '${j['label'] ?? ''}',
      providerId: '${j['providerId'] ?? ''}',
      providerName: '${j['providerName'] ?? ''}',
      description: '${j['description'] ?? ''}',
      reasoning: j['reasoning'] == true || efforts.isNotEmpty,
      efforts: efforts,
      defaultEffort: '${j['defaultEffort'] ?? ''}',
      vision: j['vision'] == true,
      lockedAuto: j['lockedAuto'] == true,
    );
  }
}

class AccountOption {
  const AccountOption({
    required this.id,
    this.label = '',
    this.email = '',
    this.plan = '',
    this.active = false,
    this.loggedIn = false,
  });

  final String id;
  final String label;
  final String email;
  final String plan;
  final bool active;
  final bool loggedIn;

  String get displayLabel => label.isNotEmpty ? label : (email.isNotEmpty ? email : id);

  static AccountOption? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    final id = (j['id'] as String).trim();
    if (id.isEmpty) return null;
    return AccountOption(
      id: id,
      label: '${j['label'] ?? ''}',
      email: '${j['email'] ?? ''}',
      plan: '${j['plan'] ?? ''}',
      active: j['active'] == true,
      loggedIn: j['loggedIn'] == true,
    );
  }
}

class SessionModelState {
  const SessionModelState({
    this.sessionId = '',
    this.backend = '',
    this.source = '',
    this.availableSources = const [],
    this.model = '',
    this.modelLabel = '',
    this.effort = '',
    this.supportedEfforts = const [],
    this.accountId = '',
    this.canSwitchModel = false,
    this.lockReason = '',
  });

  final String sessionId;
  final String backend;
  final String source;
  final List<String> availableSources;
  final String model;
  final String modelLabel;
  final String effort;
  final List<String> supportedEfforts;
  final String accountId;
  final bool canSwitchModel;
  final String lockReason;

  bool get hasEfforts => supportedEfforts.length >= 2;

  String get displayModel {
    if (modelLabel.isNotEmpty) return modelLabel;
    if (model.isNotEmpty) {
      final slash = model.indexOf('/');
      return slash >= 0 && slash + 1 < model.length ? model.substring(slash + 1) : model;
    }
    return '';
  }

  factory SessionModelState.fromJson(Object? j) {
    if (j is! Map) return const SessionModelState();
    return SessionModelState(
      sessionId: '${j['sessionId'] ?? ''}',
      backend: '${j['backend'] ?? ''}',
      source: '${j['source'] ?? ''}',
      availableSources: (j['availableSources'] as List? ?? const []).map((e) => '$e').where((s) => s.isNotEmpty).toList(),
      model: '${j['model'] ?? ''}',
      modelLabel: '${j['modelLabel'] ?? ''}',
      effort: '${j['effort'] ?? ''}',
      supportedEfforts: (j['supportedEfforts'] as List? ?? const [])
          .map((e) => '$e'.trim())
          .where((e) => e.isNotEmpty && e.toLowerCase() != 'off' && e.toLowerCase() != 'none')
          .toList(),
      accountId: '${j['accountId'] ?? ''}',
      canSwitchModel: j['canSwitchModel'] == true,
      lockReason: '${j['lockReason'] ?? ''}',
    );
  }
}

class SessionModelCatalog {
  const SessionModelCatalog({
    this.state = const SessionModelState(),
    this.models = const [],
    this.defaultModelId = '',
    this.accounts = const [],
    this.localAuthLoggedIn,
    this.error = '',
  });

  final SessionModelState state;
  final List<ModelOption> models;
  final String defaultModelId;
  final List<AccountOption> accounts;
  final bool? localAuthLoggedIn;
  final String error;

  factory SessionModelCatalog.fromJson(Object? j) {
    if (j is! Map) return const SessionModelCatalog();
    return SessionModelCatalog(
      state: SessionModelState.fromJson(j['state']),
      models: (j['models'] as List? ?? const []).map(ModelOption.fromJson).whereType<ModelOption>().toList(),
      defaultModelId: '${j['defaultModelId'] ?? ''}',
      accounts: (j['accounts'] as List? ?? const []).map(AccountOption.fromJson).whereType<AccountOption>().toList(),
      localAuthLoggedIn: j['localAuthLoggedIn'] is bool ? j['localAuthLoggedIn'] as bool : null,
      error: '${j['error'] ?? ''}',
    );
  }
}

class QuotaWindow {
  const QuotaWindow({
    required this.id,
    required this.usedPercent,
    this.windowMinutes,
    this.resetAtMs,
    this.expired = false,
  });

  final String id;
  final double usedPercent;
  final int? windowMinutes;
  final double? resetAtMs;
  final bool expired;

  int get remainingPercent => (100 - usedPercent.round()).clamp(0, 100);
  bool get isExhausted => !expired && usedPercent >= 100;
  bool get isDanger => !expired && usedPercent >= 90;
  bool get isWarning => !expired && usedPercent >= 70 && usedPercent < 90;

  String displayTitle({required bool zh}) {
    String period() {
      if (windowMinutes != null) {
        if (windowMinutes! <= 360) return zh ? '5小时' : '5h';
        if (windowMinutes! >= 7 * 24 * 60 - 120) return zh ? '每周' : 'Weekly';
      }
      if (id.endsWith('5h') || id == 'five_hour' || id.endsWith(':primary') || id == 'primary') {
        return zh ? '5小时' : '5h';
      }
      if (id.endsWith('weekly') || id == 'seven_day' || id.endsWith(':secondary') || id == 'secondary') {
        return zh ? '每周' : 'Weekly';
      }
      return id;
    }

    if (id.startsWith('gemini-')) return 'Gemini · ${period()}';
    if (id.startsWith('3p-')) return 'Claude / GPT · ${period()}';
    if (id == 'seven_day_sonnet') return zh ? 'Sonnet · 每周' : 'Sonnet · Weekly';
    if (id == 'seven_day_opus') return zh ? 'Opus · 每周' : 'Opus · Weekly';
    if (id.startsWith('seven_day_')) {
      final pool = id.substring('seven_day_'.length);
      final title = pool.isEmpty ? 'Claude' : '${pool[0].toUpperCase()}${pool.substring(1)}';
      return '$title · ${zh ? '每周' : 'Weekly'}';
    }
    final colon = id.indexOf(':');
    if (colon > 0) {
      final prefix = id.substring(0, colon);
      return '$prefix · ${period()}';
    }
    return period();
  }

  String formatReset({required bool zh, DateTime? now}) {
    if (expired) return zh ? '已重置' : 'Reset';
    if (resetAtMs == null || resetAtMs! <= 0) return '';
    final cur = now ?? DateTime.now();
    final diffMs = resetAtMs! - cur.millisecondsSinceEpoch;
    if (diffMs <= 0) return zh ? '即将重置' : 'Soon';
    final mins = (diffMs / 60000).ceil();
    if (mins < 60) return zh ? '${mins}m 后重置' : 'Resets in ${mins}m';
    final hours = mins ~/ 60;
    final remMins = mins % 60;
    if (hours < 24) {
      return remMins > 0
          ? (zh ? '${hours}h ${remMins}m 后重置' : 'Resets in ${hours}h ${remMins}m')
          : (zh ? '${hours}h 后重置' : 'Resets in ${hours}h');
    }
    final days = hours ~/ 24;
    final remHours = hours % 24;
    return remHours > 0
        ? (zh ? '${days}d ${remHours}h 后重置' : 'Resets in ${days}d ${remHours}h')
        : (zh ? '${days}d 后重置' : 'Resets in ${days}d');
  }

  static QuotaWindow? fromJson(Object? j) {
    if (j is! Map || j['id'] is! String) return null;
    final id = (j['id'] as String).trim();
    if (id.isEmpty) return null;
    return QuotaWindow(
      id: id,
      usedPercent: (j['usedPercent'] as num?)?.toDouble() ?? 0,
      windowMinutes: (j['windowMinutes'] as num?)?.toInt(),
      resetAtMs: (j['resetAt'] as num?)?.toDouble(),
      expired: j['expired'] == true,
    );
  }
}

class QuotaEntry {
  const QuotaEntry({
    required this.id,
    this.label = '',
    this.status = '',
    this.plan = '',
    this.auth = '',
    this.updatedAtMs,
    this.stale = false,
    this.windows = const [],
  });

  final String id;
  final String label;
  final String status;
  final String plan;
  final String auth;
  final double? updatedAtMs;
  final bool stale;
  final List<QuotaEntryWindow> windows; // typed below? No: use QuotaWindow!
  static const empty = QuotaEntry(id: '');
}

typedef QuotaEntryWindow = QuotaWindow;

extension QuotaEntryX on QuotaEntry {
  bool get isSubscription => status != 'api' && auth != 'api';
  bool get anyExhausted => windows.any((w) => w.isExhausted);
  int? get minRemainingPercent {
    final active = windows.where((w) => !w.expired).toList();
    final list = active.isNotEmpty ? active : windows;
    if (list.isEmpty) return null;
    var best = 100;
    for (final w in list) {
      if (w.remainingPercent < best) best = w.remainingPercent;
    }
    return best;
  }

  QuotaWindow? get tightestWindow {
    final active = windows.where((w) => !w.expired).toList();
    final list = active.isNotEmpty ? active : windows;
    if (list.isEmpty) return null;
    list.sort((a, b) => b.usedPercent.compareTo(a.usedPercent));
    return list.first;
  }
}

QuotaEntry? _parseQuotaEntry(Object? j) {
  if (j is! Map || j['id'] is! String) return null;
  final id = (j['id'] as String).trim();
  if (id.isEmpty) return null;
  return QuotaEntry(
    id: id,
    label: '${j['label'] ?? ''}',
    status: '${j['status'] ?? ''}',
    plan: '${j['plan'] ?? ''}',
    auth: '${j['auth'] ?? ''}',
    updatedAtMs: (j['updatedAt'] as num?)?.toDouble(),
    stale: j['stale'] == true,
    windows: (j['windows'] as List? ?? const []).map(QuotaWindow.fromJson).whereType<QuotaWindow>().toList(),
  );
}

List<QuotaEntry> parseQuotaEntries(Object? raw) =>
    (raw is List ? raw : const []).map(_parseQuotaEntry).whereType<QuotaEntry>().toList();

class QuotaToolRefresh {
  const QuotaToolRefresh({this.state = '', this.reason = '', this.retryInSec = 0, this.stale = false});
  final String state;
  final String reason;
  final int retryInSec;
  final bool stale;

  static QuotaToolRefresh? fromJson(Object? j) {
    if (j is! Map) return null;
    return QuotaToolRefresh(
      state: '${j['state'] ?? ''}',
      reason: '${j['reason'] ?? ''}',
      retryInSec: (j['retryInSec'] as num?)?.round() ?? 0,
      stale: j['stale'] == true,
    );
  }
}

class QuotaRefreshResult {
  const QuotaRefreshResult({this.entries = const [], this.tools = const {}});
  final List<QuotaEntry> entries;
  final Map<String, QuotaToolRefresh> tools;

  factory QuotaRefreshResult.fromJson(Object? j) {
    if (j is! Map) return const QuotaRefreshResult();
    final rawTools = j['tools'];
    final tools = <String, QuotaToolRefresh>{};
    if (rawTools is Map) {
      for (final e in rawTools.entries) {
        final parsed = QuotaToolRefresh.fromJson(e.value);
        if (parsed != null) tools['${e.key}'] = parsed;
      }
    }
    return QuotaRefreshResult(
      entries: parseQuotaEntries(j['entries']),
      tools: tools,
    );
  }
}

int _int(Object? v) => v is int ? v : (v is num ? v.toInt() : 0);
