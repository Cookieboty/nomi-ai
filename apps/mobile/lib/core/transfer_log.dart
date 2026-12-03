import 'dart:convert';
import 'dart:io';

class TransferRecord {
  TransferRecord({
    required this.id,
    required this.name,
    required this.size,
    required this.direction,
    required this.status,
    required this.at,
    this.host = '',
    this.error = '',
    this.received = 0,
    this.savedPath = '',
  });

  final String id;
  final String name;
  final int size;
  /// 'send' | 'receive'
  final String direction;
  /// 'running' | 'delivered' | 'failed'
  final String status;
  final int at;
  final String host;
  final String error;
  final int received;
  final String savedPath;

  TransferRecord copyWith({
    String? name,
    int? size,
    String? status,
    String? error,
    int? received,
    int? at,
    String? savedPath,
  }) =>
      TransferRecord(
        id: id,
        name: name ?? this.name,
        size: size ?? this.size,
        direction: direction,
        status: status ?? this.status,
        at: at ?? this.at,
        host: host,
        error: error ?? this.error,
        received: received ?? this.received,
        savedPath: savedPath ?? this.savedPath,
      );

  Map<String, Object?> toJson() => {
        'id': id,
        'name': name,
        'size': size,
        'direction': direction,
        'status': status,
        'at': at,
        'host': host,
        'error': error,
        'received': received,
        'savedPath': savedPath,
      };

  static TransferRecord? fromJson(Object? raw) {
    if (raw is! Map) return null;
    final id = '${raw['id'] ?? ''}';
    final name = '${raw['name'] ?? ''}';
    if (id.isEmpty || name.isEmpty) return null;
    return TransferRecord(
      id: id,
      name: name,
      size: (raw['size'] is num) ? (raw['size'] as num).toInt() : 0,
      direction: '${raw['direction'] ?? 'send'}',
      status: '${raw['status'] ?? 'failed'}',
      at: (raw['at'] is num) ? (raw['at'] as num).toInt() : 0,
      host: '${raw['host'] ?? ''}',
      error: '${raw['error'] ?? ''}',
      received: (raw['received'] is num) ? (raw['received'] as num).toInt() : 0,
      savedPath: '${raw['savedPath'] ?? ''}',
    );
  }
}

/// Recent transfers, kept separately from the session cache. [path] null = memory only (tests).
class TransferLog {
  TransferLog({this.path, List<TransferRecord>? seed}) : items = List.of(seed ?? const []);

  final String? path;
  List<TransferRecord> items;
  static const _keep = 50;
  int _tmpSeq = 0;
  Future<void> _writeChain = Future<void>.value();

  Future<void> load() async {
    final p = path;
    if (p == null) return;
    try {
      final raw = jsonDecode(await File(p).readAsString());
      if (raw is! List) return;
      items = [
        for (final item in raw)
          if (TransferRecord.fromJson(item) case final r?)
            r.status == 'running' ? r.copyWith(status: 'failed') : r,
      ];
    } on Object {
      items = [];
    }
  }

  Future<void> upsert(TransferRecord rec) async {
    final i = items.indexWhere((x) => x.id == rec.id);
    if (i >= 0) {
      items[i] = rec;
    } else {
      items.insert(0, rec);
    }
    if (items.length > _keep) items = items.sublist(0, _keep);
    await _flush();
  }

  Future<void> _flush() {
    final p = path;
    if (p == null) return Future<void>.value();
    final body = jsonEncode(items.map((e) => e.toJson()).toList());
    final next = _writeChain.then((_) async {
      final f = File(p);
      await f.parent.create(recursive: true);
      final tmp = File('$p.tmp.${_tmpSeq++}');
      try {
        await tmp.writeAsString(body, flush: true);
        await tmp.rename(p);
      } on Object {
        try {
          if (await tmp.exists()) await tmp.delete();
        } on Object {
          // ignore cleanup error
        }
        rethrow;
      }
    });
    _writeChain = next.then((_) {}, onError: (Object _) {});
    return next;
  }
}
