import 'dart:convert';
import 'dart:typed_data';

import 'package:crypto/crypto.dart';
import 'package:nomi_mobile/core/errors.dart';
import 'package:nomi_mobile/core/files.dart';
import 'package:nomi_mobile/platform/transfer_picker.dart';

import 'fake_server.dart';

class ScriptedPicker implements TransferPicker {
  final next = <PickedLocalFile>[];
  int calls = 0;
  bool? lastPhotos;

  @override
  Future<List<PickedLocalFile>> pick({required bool photos}) async {
    calls++;
    lastPhotos = photos;
    final out = List<PickedLocalFile>.of(next);
    next.clear();
    return out;
  }
}

PickedLocalFile memoryFile(String name, List<int> bytes, {int? size}) => PickedLocalFile(
      name: name,
      size: size ?? bytes.length,
      read: () async => Uint8List.fromList(bytes),
    );

/// In-memory files.* handlers that follow the same 25 MiB / sequential-chunk rules as the Go store.
void installFakeFiles(
  FakeServer s, {
  int maxBytes = fileMaxBytes,
  Map<String, List<int>>? toPhone,
  void Function(String id, int received, int total)? onPutProgress,
  Future<void> Function(String id, int received)? holdAfterChunk,
}) {
  final inbox = <String, List<int>>{};
  final puts = <String, _Put>{};
  var n = 0;
  final outgoing = Map<String, List<int>>.of(toPhone ?? const {});

  s.handlers['files.info'] = (_) => {
        'fromPhone': '/tmp/Nomi Mobile/From Phone',
        'toPhone': '/tmp/Nomi Mobile/To Phone',
        'maxBytes': maxBytes,
        'maxChunk': fileMaxChunk,
      };

  s.handlers['files.put.start'] = (p) {
    final name = cleanFileName('${p['name'] ?? ''}') ?? '';
    final size = (p['size'] is num) ? (p['size'] as num).toInt() : -1;
    if (name.isEmpty) throw RpcError('BAD_INPUT', 'file name is invalid');
    if (size < 0) throw RpcError('BAD_INPUT', 'file size is invalid');
    if (size > maxBytes) throw RpcError('BAD_INPUT', 'file is larger than 25 MiB');
    n++;
    final id = 't$n';
    puts[id] = _Put(id: id, name: name, size: size);
    return {'id': id, 'maxChunk': fileMaxChunk};
  };

  s.handlers['files.put.chunk'] = (p) async {
    final id = '${p['id'] ?? ''}';
    final put = puts[id];
    if (put == null) throw RpcError('NOT_FOUND', 'transfer is not in progress');
    final offset = (p['offset'] is num) ? (p['offset'] as num).toInt() : -1;
    if (offset != put.got) throw RpcError('BAD_INPUT', 'chunks must be sequential');
    final data = base64Decode('${p['data'] ?? ''}');
    if (data.length > fileMaxChunk) throw RpcError('BAD_INPUT', 'chunk is too large');
    if (put.got + data.length > put.size || put.got + data.length > maxBytes) {
      throw RpcError('BAD_INPUT', 'file is larger than 25 MiB');
    }
    put.buf.add(data);
    put.got += data.length;
    onPutProgress?.call(id, put.got, put.size);
    if (holdAfterChunk != null) await holdAfterChunk(id, put.got);
    return {'received': put.got};
  };

  s.handlers['files.put.finish'] = (p) {
    final id = '${p['id'] ?? ''}';
    final put = puts.remove(id);
    if (put == null) throw RpcError('NOT_FOUND', 'transfer is not in progress');
    if (put.got != put.size) throw RpcError('BAD_INPUT', 'file is incomplete');
    final want = '${p['sha256'] ?? ''}';
    if (want.isNotEmpty && want != sha256.convert(put.buf.toBytes()).toString()) {
      throw RpcError('BAD_INPUT', 'checksum does not match');
    }
    inbox[put.name] = put.buf.toBytes();
    return {'id': put.name, 'name': put.name, 'size': put.size, 'mtime': 1};
  };

  s.handlers['files.put.cancel'] = (p) {
    final id = '${p['id'] ?? ''}';
    puts.remove(id);
    return {'ok': true};
  };

  s.handlers['files.list'] = (_) => {
        'files': [
          for (final e in outgoing.entries) {'id': e.key, 'name': e.key, 'size': e.value.length, 'mtime': 1},
        ],
        'toPhone': '/tmp/Nomi Mobile/To Phone',
        'fromPhone': '/tmp/Nomi Mobile/From Phone',
        'maxBytes': maxBytes,
      };

  s.handlers['files.get.chunk'] = (p) {
    final id = '${p['id'] ?? ''}';
    final body = outgoing[id];
    if (body == null) throw RpcError('NOT_FOUND', 'file is not in To Phone');
    if (body.length > maxBytes) throw RpcError('BAD_INPUT', 'file is larger than 25 MiB');
    final offset = (p['offset'] is num) ? (p['offset'] as num).toInt() : 0;
    if (offset < 0 || offset > body.length) throw RpcError('BAD_INPUT', 'offset is out of range');
    var length = (p['length'] is num) ? (p['length'] as num).toInt() : fileMaxChunk;
    if (length <= 0 || length > fileMaxChunk) length = fileMaxChunk;
    final end = offset + length > body.length ? body.length : offset + length;
    final slice = body.sublist(offset, end);
    return {
      'id': id,
      'name': id,
      'size': body.length,
      'offset': offset,
      'data': base64Encode(slice),
      'done': end >= body.length,
    };
  };

  s.onInbox = inbox;
}

class _Put {
  _Put({required this.id, required this.name, required this.size});
  final String id;
  final String name;
  final int size;
  final buf = BytesBuilder(copy: false);
  int got = 0;
}

extension FakeServerFiles on FakeServer {
  static final _inbox = Expando<Map<String, List<int>>>();
  Map<String, List<int>> get inbox => _inbox[this] ?? const {};
  set onInbox(Map<String, List<int>> v) => _inbox[this] = v;
}
