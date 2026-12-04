import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../core/signal.dart';

/// Non-secret UI preferences (language, whether to show the Nomi character). Lives in the app-support directory,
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
  int _tmpSeq = 0;
  Future<void> _writeChain = Future<void>.value();

  @override
  Future<String?> read() async => await file.exists() ? file.readAsString() : null;

  @override
  Future<void> write(String json) {
    final next = _writeChain.then((_) async {
      await file.parent.create(recursive: true);
      final tmp = File('${file.path}.tmp.${_tmpSeq++}');
      try {
        await tmp.writeAsString(json, flush: true);
        await tmp.rename(file.path);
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

class Prefs {
  Prefs(this.store);
  final PrefsStore store;
  final changed = Signal();

  /// '' follows the system; otherwise 'zh' or 'en'.
  String language = '';

  /// The Nomi character art outside the first-run welcome page. Off by default (user, 11/29).
  bool showMascot = false;

  /// Appearance: '' follows the system; otherwise 'light' or 'dark'.
  String themeMode = '';

  /// Optional task reminders (approval + run finished, via the user's ntfy if they opt in). Off by default.
  bool taskReminders = false;

  /// Dynamic Island / live capsule status tracker while tasks run or wait on approval. On by default.
  bool liveIsland = true;

  Locale? get locale => language.isEmpty ? null : Locale(language);

  ThemeMode get materialThemeMode => switch (themeMode) {
    'light' => ThemeMode.light,
    'dark' => ThemeMode.dark,
    _ => ThemeMode.system,
  };

  Future<void> load() async {
    try {
      final raw = await store.read();
      if (raw == null) return;
      final j = jsonDecode(raw);
      if (j is! Map) return;
      final l = j['language'];
      if (l == 'zh' || l == 'en') language = l as String;
      if (j['mascot'] == true) showMascot = true;
      final th = j['theme'];
      if (th == 'light' || th == 'dark') themeMode = th as String;
      if (j['reminders'] == true) taskReminders = true;
      if (j['liveIsland'] is bool) liveIsland = j['liveIsland'] as bool;
    } on Object {
      // A broken prefs file only resets to the defaults.
    }
  }

  Future<void> setLanguage(String l) async {
    language = (l == 'zh' || l == 'en') ? l : '';
    changed.notify();
    await _save();
  }

  Future<void> setShowMascot(bool on) async {
    showMascot = on;
    changed.notify();
    await _save();
  }

  Future<void> setThemeMode(String mode) async {
    themeMode = (mode == 'light' || mode == 'dark') ? mode : '';
    changed.notify();
    await _save();
  }

  Future<void> setTaskReminders(bool on) async {
    taskReminders = on;
    changed.notify();
    await _save();
  }

  Future<void> setLiveIsland(bool on) async {
    liveIsland = on;
    changed.notify();
    await _save();
  }

  Future<void> _save() => store.write(
    jsonEncode({
      'language': language,
      'mascot': showMascot,
      'theme': themeMode,
      'reminders': taskReminders,
      'liveIsland': liveIsland,
    }),
  );
}
