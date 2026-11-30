import 'dart:async';
import 'dart:io';

import 'package:app_links/app_links.dart';
import 'package:material_ui/material_ui.dart';
import 'package:path_provider/path_provider.dart';

import 'platform/bootstrap.dart';
import 'ui/app.dart';
import 'ui/prefs.dart';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  final client = await createClient();
  final support = await getApplicationSupportDirectory();
  final prefs = Prefs(
    FilePrefsStore(File('${support.path}${Platform.pathSeparator}prefs.json')),
  );
  await prefs.load();
  final links = AppLinks();
  Uri? initial;
  try {
    initial = await links.getInitialLink();
  } catch (_) {
    initial = null;
  }
  runApp(
    NomiApp(
      client: client,
      prefs: prefs,
      links: links.uriLinkStream,
      initialLink: initial,
    ),
  );
  unawaited(client.start());
}
