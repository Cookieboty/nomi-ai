import 'dart:async';
import 'dart:io';

import 'package:app_links/app_links.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';
import 'package:path_provider/path_provider.dart';

import 'core/discovery.dart';
import 'core/sync_store.dart';
import 'core/transfer_log.dart';
import 'platform/bootstrap.dart';
import 'platform/transfer_picker.dart';
import 'ui/app.dart';
import 'ui/prefs.dart';
import 'ui/transfer_scope.dart';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  if (Platform.isAndroid) {
    const ch = MethodChannel('nomi/multicast');
    multicastLockAcquire = () async => (await ch.invokeMethod<bool>('acquire')) ?? false;
    multicastLockRelease = () async => ch.invokeMethod<void>('release');
  }
  final client = await createClient();
  final support = await getApplicationSupportDirectory();
  final prefs = Prefs(
    FilePrefsStore(File('${support.path}${Platform.pathSeparator}prefs.json')),
  );
  await prefs.load();
  final transferLog = TransferLog(
    path: '${support.path}${Platform.pathSeparator}transfers.json',
  );
  await transferLog.load();
  final syncStore = SyncStore(
    path: '${support.path}${Platform.pathSeparator}sync.json',
  );
  await syncStore.load();
  Directory? receiveDir;
  try {
    receiveDir = await defaultReceiveDir();
  } catch (_) {
    receiveDir = null;
  }
  final links = AppLinks();
  Uri? initial;
  try {
    initial = await links.getInitialLink();
  } catch (_) {
    initial = null;
  }
  runApp(
    TransferScope(
      picker: FilePickerTransferPicker(),
      log: transferLog,
      syncStore: syncStore,
      receiveDir: receiveDir,
      child: NomiApp(
        client: client,
        prefs: prefs,
        links: links.uriLinkStream,
        initialLink: initial,
      ),
    ),
  );
  unawaited(client.start());
}
