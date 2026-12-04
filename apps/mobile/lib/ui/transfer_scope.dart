import 'dart:io';
import 'dart:typed_data';

import 'package:material_ui/material_ui.dart';

import '../core/sync_store.dart';
import '../core/transfer_log.dart';
import '../platform/transfer_picker.dart';

/// Test-injectable picker, recent-transfer log, and receive directory.
class TransferScope extends InheritedWidget {
  const TransferScope({
    super.key,
    required this.picker,
    required this.log,
    this.syncStore,
    this.receiveDir,
    this.receiveWriter,
    required super.child,
  });

  final TransferPicker picker;
  final TransferLog log;
  final SyncStore? syncStore;
  final Directory? receiveDir;
  /// Tests can capture received bytes without touching the disk.
  final Future<String> Function(String name, Uint8List bytes)? receiveWriter;

  static TransferScope? maybeOf(BuildContext context) =>
      context.dependOnInheritedWidgetOfExactType<TransferScope>();

  @override
  bool updateShouldNotify(TransferScope old) =>
      picker != old.picker || log != old.log || syncStore != old.syncStore || receiveDir != old.receiveDir;
}
