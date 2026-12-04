// File transfer over an already-authenticated mobilecp.v1 link.
//
// Chunked put/get because a frame is capped at 256 KiB. The single-file cap is 25 MiB, the same
// limit the desktop uses for image and voice attachments. Oversize is a hard error: nothing is
// truncated, and the computer never marks the file delivered. Names are cleaned with the same
// rules as the Go side (see CleanFileName / cleanFileName test vectors).

import 'dart:convert';
import 'dart:typed_data';

import 'package:crypto/crypto.dart';

import 'errors.dart';

/// 25 MiB = 26,214,400 bytes. Keep in lockstep with `mobilecp.FileMaxBytes`.
const fileMaxBytes = 25 * 1024 * 1024;

/// Raw chunk size; base64 stays well under the 256 KiB frame cap.
const fileMaxChunk = 64 * 1024;

const fileMaxName = 180;

List<int> _trimUtf8Prefix(List<int> bytes, int maxBytes) {
  if (maxBytes <= 0) return const [];
  if (bytes.length <= maxBytes) return bytes;
  var end = maxBytes;
  // Only back off when the cut lands in the middle of a multi-byte UTF-8 sequence.
  if ((bytes[end] & 0xc0) == 0x80) {
    while (end > 0 && (bytes[end - 1] & 0xc0) == 0x80) {
      end--;
    }
    if (end > 0 && bytes[end - 1] >= 0x80) {
      end--;
    }
  }
  return bytes.sublist(0, end);
}

/// Same rules as Go `CleanFileName`. Returns null when the name is rejected.
String? cleanFileName(String raw) {
  var s = raw.trim().replaceAll('\\', '/');
  if (s.isEmpty || s.contains('/') || s.contains('\x00')) return null;
  try {
    final again = utf8.decode(utf8.encode(s));
    if (again != s) return null;
  } on FormatException {
    return null;
  }
  if (s == '.' || s == '..' || (s.startsWith('.') && s.replaceAll('.', '').isEmpty)) {
    return null;
  }
  final buf = StringBuffer();
  for (final r in s.runes) {
    if (r < 0x20 || r == 0x7f) continue;
    buf.writeCharCode(r);
  }
  s = buf.toString().trim();
  if (s.isEmpty || s == '.' || s == '..') return null;
  final bytes = utf8.encode(s);
  if (bytes.length > fileMaxName) {
    final dot = s.lastIndexOf('.');
    final ext = dot > 0 ? s.substring(dot) : '';
    final extBytes = utf8.encode(ext);
    if (extBytes.length >= fileMaxName) {
      s = utf8.decode(_trimUtf8Prefix(bytes, fileMaxName)).trim();
    } else {
      final head = _trimUtf8Prefix(bytes, fileMaxName - extBytes.length);
      s = utf8.decode(head).trim() + ext;
    }
    if (s.isEmpty || s == '.' || s == '..') return null;
  }
  return s;
}

String formatFileSize(int n) {
  if (n < 1024) return '$n B';
  if (n < 1024 * 1024) {
    final kb = n / 1024;
    final text = kb >= 10 ? kb.toStringAsFixed(0) : kb.toStringAsFixed(1);
    return '$text KB';
  }
  return '${(n / (1024 * 1024)).toStringAsFixed(1)} MB';
}

class RemoteFile {
  RemoteFile({required this.id, required this.name, required this.size, this.mtime = 0});
  final String id;
  final String name;
  final int size;
  final int mtime;

  static RemoteFile? fromJson(Object? raw) {
    if (raw is! Map) return null;
    final name = '${raw['name'] ?? raw['id'] ?? ''}';
    final id = '${raw['id'] ?? name}';
    if (id.isEmpty || name.isEmpty) return null;
    final size = (raw['size'] is num) ? (raw['size'] as num).toInt() : 0;
    final mtime = (raw['mtime'] is num) ? (raw['mtime'] as num).toInt() : 0;
    return RemoteFile(id: id, name: name, size: size, mtime: mtime);
  }
}

class FileFolders {
  FileFolders({required this.fromPhone, required this.toPhone, required this.maxBytes, this.maxChunk = fileMaxChunk});
  final String fromPhone;
  final String toPhone;
  final int maxBytes;
  final int maxChunk;
}

typedef RpcCall = Future<Map<String, dynamic>> Function(String method, [Map<String, Object?>? params]);

/// Phone-side client for `files.*`. The computer is the source of truth for the delivered file.
class FileTransferClient {
  FileTransferClient(this._call, {this.maxBytes = fileMaxBytes, this.maxChunk = fileMaxChunk});

  final RpcCall _call;
  final int maxBytes;
  final int maxChunk;

  Future<FileFolders> info() async {
    final r = await _call('files.info');
    return FileFolders(
      fromPhone: '${r['fromPhone'] ?? ''}',
      toPhone: '${r['toPhone'] ?? ''}',
      maxBytes: (r['maxBytes'] is num) ? (r['maxBytes'] as num).toInt() : maxBytes,
      maxChunk: (r['maxChunk'] is num) ? (r['maxChunk'] as num).toInt() : maxChunk,
    );
  }

  Future<List<RemoteFile>> list() async {
    final r = await _call('files.list');
    final raw = r['files'];
    if (raw is! List) return const [];
    return [for (final item in raw) ?RemoteFile.fromJson(item)];
  }

  /// Uploads [bytes] as [name]. [onProgress] gets (received, total).
  Future<RemoteFile> put({
    required String name,
    required Uint8List bytes,
    String? mime,
    void Function(int received, int total)? onProgress,
  }) async {
    final clean = cleanFileName(name);
    if (clean == null) {
      throw RpcError('BAD_INPUT', 'file name is invalid');
    }
    if (bytes.length > maxBytes) {
      throw RpcError('BAD_INPUT', 'file is larger than 25 MiB');
    }
    final params = <String, Object?>{'name': clean, 'size': bytes.length};
    if (mime != null) params['mime'] = mime;
    final started = await _call('files.put.start', params);
    final id = '${started['id'] ?? ''}';
    if (id.isEmpty) throw RpcError('INTERNAL', 'transfer id is missing');
    final chunk = (started['maxChunk'] is num) ? (started['maxChunk'] as num).toInt() : maxChunk;
    if (chunk <= 0) throw RpcError('INTERNAL', 'invalid chunk size');
    final size = bytes.length;
    var offset = 0;
    try {
      while (offset < size) {
        final end = offset + chunk > size ? size : offset + chunk;
        final res = await _call('files.put.chunk', {
          'id': id,
          'offset': offset,
          'data': base64Encode(bytes.sublist(offset, end)),
        });
        final next = (res['received'] is num) ? (res['received'] as num).toInt() : end;
        if (next <= offset) {
          throw RpcError('INTERNAL', 'upload did not advance');
        }
        offset = next;
        onProgress?.call(offset, size);
      }
      final digest = sha256.convert(bytes).toString();
      final done = await _call('files.put.finish', {'id': id, 'sha256': digest});
      onProgress?.call(size, size);
      return RemoteFile.fromJson(done) ?? RemoteFile(id: id, name: clean, size: size);
    } on Object {
      try {
        await _call('files.put.cancel', {'id': id});
      } on Object {
        // Best-effort: the computer also drops in-flight temps when the link closes.
      }
      rethrow;
    }
  }

  /// Downloads [id] from the computer's To Phone folder. [onProgress] gets (received, total).
  Future<Uint8List> get({
    required String id,
    required int size,
    void Function(int received, int total)? onProgress,
  }) async {
    if (size > maxBytes) {
      throw RpcError('BAD_INPUT', 'file is larger than 25 MiB');
    }
    final out = BytesBuilder(copy: false);
    var offset = 0;
    final total = size < 0 ? 0 : size;
    var reported = total;
    while (true) {
      final res = await _call('files.get.chunk', {'id': id, 'offset': offset, 'length': maxChunk});
      final Uint8List data;
      try {
        data = base64Decode('${res['data'] ?? ''}');
      } on FormatException {
        throw RpcError('INTERNAL', 'invalid file chunk data');
      }
      if (offset + data.length > maxBytes) {
        throw RpcError('BAD_INPUT', 'file is larger than 25 MiB');
      }
      out.add(data);
      offset += data.length;
      reported = (res['size'] is num) ? (res['size'] as num).toInt() : total;
      if (reported > maxBytes) {
        throw RpcError('BAD_INPUT', 'file is larger than 25 MiB');
      }
      onProgress?.call(offset, reported == 0 ? offset : reported);
      if (res['done'] == true || data.isEmpty) break;
    }
    if (reported > 0 && offset != reported) {
      throw RpcError('INTERNAL', 'downloaded file is incomplete');
    }
    return out.toBytes();
  }
}
