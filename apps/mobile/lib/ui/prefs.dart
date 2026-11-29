import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../core/signal.dart';

/// Non-secret UI preferences (only the language today). Lives in the app-support directory,
/// never in the keychain and never in the transcript cache.
abstract class PrefsStore {
  Future<String?> read();
  Future<void> write(String json);
}

class MemoryPrefsStore implements PrefsStore {
  String? value;
  @override
  Future<String?> read() async => value;
  @override
  Future<void> write(String json) async => value = json;
}

class FilePrefsStore implements PrefsStore {
  FilePrefsStore(this.file);
  final File file;
  @override
  Future<String?> read() async => await file.exists() ? file.readAsString() : null;
  @override
  Future<void> write(String json) async {
    final tmp = File('${file.path}.tmp');
    await tmp.writeAsString(json, flush: true);
    await tmp.rename(file.path);
  }
}

class Prefs {
  Prefs(this.store);
  final PrefsStore store;
  final changed = Signal();

  /// '' follows the system; otherwise 'zh' or 'en'.
  String language = '';

  Locale? get locale => language.isEmpty ? null : Locale(language);

  Future<void> load() async {
    try {
      final raw = await store.read();
      if (raw == null) return;
      final j = jsonDecode(raw);
      final l = j is Map ? j['language'] : null;
      if (l == 'zh' || l == 'en') language = l as String;
    } on Object {
      // A broken prefs file only resets the language.
    }
  }

  Future<void> setLanguage(String l) async {
    language = (l == 'zh' || l == 'en') ? l : '';
    changed.notify();
    await store.write(jsonEncode({'language': language}));
  }
}
