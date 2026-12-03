import 'dart:io';
import 'dart:typed_data';

import 'package:file_picker/file_picker.dart';
import 'package:path_provider/path_provider.dart';

import '../core/errors.dart';
import '../core/files.dart';

class PickedLocalFile {
  PickedLocalFile({required this.name, required this.size, required this.read, this.mime, this.path});
  final String name;
  final int size;
  final String? mime;
  final String? path;
  final Future<Uint8List> Function() read;
}

abstract class TransferPicker {
  Future<List<PickedLocalFile>> pick({required bool photos});
}

/// System document / photo picker. Tests inject a fake instead of this class.
class FilePickerTransferPicker implements TransferPicker {
  @override
  Future<List<PickedLocalFile>> pick({required bool photos}) async {
    final r = await FilePicker.pickFiles(
      type: photos ? FileType.image : FileType.any,
    );
    if (r.isEmpty) return const [];
    final out = <PickedLocalFile>[];
    for (final f in r) {
      final name = f.name.trim();
      if (name.isEmpty) continue;
      final size = f.lengthSync() ?? await f.length() ?? 0;
      out.add(PickedLocalFile(
        name: name,
        size: size,
        path: f.path,
        read: () => _readBounded(f),
      ));
    }
    return out;
  }
}

Future<Uint8List> _readBounded(PlatformFile f) async {
  final knownLen = f.lengthSync() ?? await f.length();
  if (knownLen != null && knownLen > fileMaxBytes) {
    throw RpcError('BAD_INPUT', 'file is larger than 25 MiB');
  }
  final out = BytesBuilder(copy: false);
  await for (final chunk in f.readAsByteStream()) {
    if (out.length + chunk.length > fileMaxBytes) {
      throw RpcError('BAD_INPUT', 'file is larger than 25 MiB');
    }
    out.add(chunk);
  }
  return out.toBytes();
}

Future<Directory> defaultReceiveDir() async {
  final docs = await getApplicationDocumentsDirectory();
  final dir = Directory('${docs.path}/Nomi/From Computer');
  await dir.create(recursive: true);
  return dir;
}

Future<File> uniqueReceivedFile(Directory dir, String name) async {
  final clean = cleanFileName(name);
  if (clean == null) {
    throw const FileSystemException('file name is invalid');
  }
  final root = dir.absolute.path;
  var dest = File('$root/$clean');
  if (!_under(dir, dest)) {
    throw const FileSystemException('file path is not allowed');
  }
  if (!dest.existsSync()) return dest;
  final dot = clean.lastIndexOf('.');
  final stem = dot > 0 ? clean.substring(0, dot) : clean;
  final ext = dot > 0 ? clean.substring(dot) : '';
  for (var i = 1; i < 1000; i++) {
    dest = File('$root/$stem ($i)$ext');
    if (!_under(dir, dest)) continue;
    if (!dest.existsSync()) return dest;
  }
  dest = File('$root/$stem-${DateTime.now().millisecondsSinceEpoch}$ext');
  if (!_under(dir, dest)) {
    throw const FileSystemException('file path is not allowed');
  }
  return dest;
}

bool _under(Directory dir, File dest) {
  final root = dir.absolute.path;
  final path = dest.absolute.path;
  final prefix = root.endsWith('/') ? root : '$root/';
  return path == root || path.startsWith(prefix);
}

