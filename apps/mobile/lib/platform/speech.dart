import 'package:flutter/services.dart';

import '../core/signal.dart';

typedef SpeechResultCallback = void Function(String text, bool isFinal);

/// Bridge to native on-device speech recognition (`nomi/speech` on iOS SFSpeechRecognizer & Android SpeechRecognizer).
class SpeechInputController {
  SpeechInputController({MethodChannel? channel}) : _channel = channel ?? const MethodChannel('nomi/speech') {
    _channel.setMethodCallHandler(_handleCall);
  }

  final MethodChannel _channel;
  final Signal changed = Signal();

  bool listening = false;
  String partialText = '';
  String? lastError;
  SpeechResultCallback? _onResult;
  bool _disposed = false;

  Future<bool> isAvailable({String? locale}) async {
    if (_disposed) return false;
    try {
      final res = await _channel.invokeMethod<Object?>(
        'isAvailable',
        locale == null || locale.isEmpty ? null : <String, Object?>{'locale': locale},
      );
      return res == true;
    } on Object {
      return false;
    }
  }

  Future<bool> start({
    String? locale,
    required SpeechResultCallback onResult,
  }) async {
    if (_disposed) return false;
    _onResult = onResult;
    lastError = null;
    partialText = '';
    try {
      final ok = await _channel.invokeMethod<Object?>(
        'start',
        locale == null || locale.isEmpty ? null : <String, Object?>{'locale': locale},
      );
      final started = ok == true;
      listening = started;
      if (!started && lastError == null) {
        lastError = 'UNAVAILABLE';
      }
      changed.notify();
      return started;
    } on MissingPluginException {
      listening = false;
      lastError = 'UNAVAILABLE';
      changed.notify();
      return false;
    } on PlatformException catch (e) {
      listening = false;
      lastError = e.code.isNotEmpty ? e.code : (e.message ?? 'ERROR');
      changed.notify();
      return false;
    } on Object {
      listening = false;
      lastError = 'ERROR';
      changed.notify();
      return false;
    }
  }

  Future<void> stop() async {
    if (_disposed) return;
    try {
      await _channel.invokeMethod<void>('stop');
    } on Object {
      // Best-effort native stop.
    }
    if (listening) {
      listening = false;
      changed.notify();
    }
  }

  Future<void> cancel() async {
    if (_disposed) return;
    _onResult = null;
    try {
      await _channel.invokeMethod<void>('cancel');
    } on Object {
      // Best-effort native cancel.
    }
    listening = false;
    partialText = '';
    changed.notify();
  }

  Future<Object?> _handleCall(MethodCall call) async {
    if (_disposed) return null;
    switch (call.method) {
      case 'onSpeechResult':
        final args = call.arguments;
        if (args is Map) {
          final text = '${args['text'] ?? ''}';
          final isFinal = args['isFinal'] == true;
          partialText = text;
          _onResult?.call(text, isFinal);
          if (isFinal) {
            listening = false;
          }
          changed.notify();
        }
      case 'onSpeechState':
        final state = '${call.arguments ?? ''}';
        listening = state == 'listening';
        changed.notify();
      case 'onSpeechError':
        lastError = '${call.arguments ?? 'ERROR'}';
        listening = false;
        changed.notify();
    }
    return null;
  }

  void dispose() {
    if (_disposed) return;
    _disposed = true;
    _onResult = null;
    try {
      _channel.setMethodCallHandler(null);
    } on Object {
      // Ignore handler cleanup failure.
    }
  }
}
