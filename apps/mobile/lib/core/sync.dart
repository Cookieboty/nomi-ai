// Task / workspace sync over an already-authenticated mobilecp.v1 link.
//
// This is a snapshot the phone keeps as a second screen, not a cloud session client and not a
// new control channel. It reuses sessions.list / sessions.history for task state and recent
// transcripts, and files.list / files.get.chunk for files the user has explicitly checked.
// The computer stays the source of truth; an offline phone cannot keep running agents.

import 'files.dart';
import 'models.dart';

import 'client.dart';
import 'errors.dart';

/// Keep in lockstep with [FileCache.maxTranscripts]: only this many histories stay on the phone.
const syncMaxTranscripts = 30;

class SyncFilePick {
  const SyncFilePick({required this.id, required this.name, required this.size});
  final String id;
  final String name;
  final int size;
}

class TaskSnapshot {
  const TaskSnapshot({
    required this.summary,
    this.result = '',
    this.moreHistory = false,
    this.historyCount = 0,
  });
  final SessionSummary summary;
  final String result;
  final bool moreHistory;
  final int historyCount;

  Map<String, Object?> toJson() => {
        'summary': summary.toJson(),
        'result': result,
        'moreHistory': moreHistory,
        'historyCount': historyCount,
      };

  static TaskSnapshot? fromJson(Object? raw) {
    if (raw is! Map) return null;
    final summary = SessionSummary.fromJson(raw['summary'] ?? raw);
    if (summary == null) return null;
    return TaskSnapshot(
      summary: summary,
      result: '${raw['result'] ?? ''}',
      moreHistory: raw['moreHistory'] == true,
      historyCount: raw['historyCount'] is num ? (raw['historyCount'] as num).toInt() : 0,
    );
  }
}

class SyncReport {
  const SyncReport({
    required this.at,
    this.tasks = 0,
    this.histories = 0,
    this.files = 0,
    this.failed = 0,
    this.historyMore = false,
    this.historyCapped = false,
    this.error = '',
    this.snapshots = const [],
  });

  final int at;
  final int tasks;
  final int histories;
  final int files;
  final int failed;
  final bool historyMore;
  final bool historyCapped;
  final String error;
  final List<TaskSnapshot> snapshots;

  bool get ok => error.isEmpty && failed == 0;

  Map<String, Object?> toJson() => {
        'at': at,
        'tasks': tasks,
        'histories': histories,
        'files': files,
        'failed': failed,
        'historyMore': historyMore,
        'historyCapped': historyCapped,
        'error': error,
        'snapshots': snapshots.map((s) => s.toJson()).toList(),
      };

  static SyncReport? fromJson(Object? raw) {
    if (raw is! Map) return null;
    final at = raw['at'] is num ? (raw['at'] as num).toInt() : 0;
    if (at <= 0) return null;
    return SyncReport(
      at: at,
      tasks: raw['tasks'] is num ? (raw['tasks'] as num).toInt() : 0,
      histories: raw['histories'] is num ? (raw['histories'] as num).toInt() : 0,
      files: raw['files'] is num ? (raw['files'] as num).toInt() : 0,
      failed: raw['failed'] is num ? (raw['failed'] as num).toInt() : 0,
      historyMore: raw['historyMore'] == true,
      historyCapped: raw['historyCapped'] == true,
      error: '${raw['error'] ?? ''}',
      snapshots: [
        for (final item in raw['snapshots'] as List? ?? const []) ?TaskSnapshot.fromJson(item),
      ],
    );
  }
}

/// Pulls a snapshot of the checked scopes over the live link and stores it in the existing cache.
class WorkspaceSync {
  WorkspaceSync(
    this.client, {
    this.pullFile,
    this.now,
    this.maxTranscripts = syncMaxTranscripts,
  });

  final NomiClient client;
  final Future<void> Function(SyncFilePick file, void Function(int got, int total) onProgress)? pullFile;
  final DateTime Function()? now;
  final int maxTranscripts;

  Future<SyncReport> run({
    required bool tasks,
    required bool history,
    List<SyncFilePick> files = const [],
    void Function(String phase)? onPhase,
  }) async {
    if (client.phase != Phase.online) {
      throw RpcError('DISCONNECTED', 'connect to the computer to sync');
    }
    if (!tasks && !history && files.isEmpty) {
      throw RpcError('BAD_INPUT', 'select at least one item');
    }

    var taskCount = 0;
    var historyCount = 0;
    var fileCount = 0;
    var failed = 0;
    var historyMore = false;
    var historyCapped = false;
    final snapshots = <TaskSnapshot>[];
    var error = '';

    if (tasks || history) {
      onPhase?.call('tasks');
      await client.refreshSessions();
      final list = List<SessionSummary>.of(client.sessions);
      if (tasks) taskCount = list.length;
      final needHistory = tasks || history;
      if (needHistory) {
        onPhase?.call('history');
        final take = list.length > maxTranscripts ? list.sublist(0, maxTranscripts) : list;
        historyCapped = history && list.length > maxTranscripts;
        for (final s in take) {
          try {
            final fetched = await client.fetchHistory(s.id, persist: history);
            if (history) historyCount++;
            if (history && fetched.more) historyMore = true;
            snapshots.add(TaskSnapshot(
              summary: fetched.summary ?? s,
              result: resultPreview(fetched.messages),
              moreHistory: fetched.more,
              historyCount: fetched.messages.length,
            ));
          } on Object {
            failed++;
            if (tasks) snapshots.add(TaskSnapshot(summary: s));
          }
        }
        if (historyCapped) {
          for (final s in list.skip(maxTranscripts)) {
            if (tasks) snapshots.add(TaskSnapshot(summary: s));
          }
        }
      } else if (tasks) {
        snapshots.addAll(list.map((s) => TaskSnapshot(summary: s)));
      }
    }

    if (files.isNotEmpty) {
      onPhase?.call('files');
      final pull = pullFile;
      if (pull == null) {
        failed += files.length;
        error = 'file transfer is not available';
      } else {
        for (final f in files) {
          try {
            if (f.size > fileMaxBytes) {
              failed++;
              continue;
            }
            await pull(f, (int _, int _) {});
            fileCount++;
          } on Object {
            failed++;
          }
        }
      }
    }

    if (failed > 0 && taskCount == 0 && historyCount == 0 && fileCount == 0 && error.isEmpty) {
      error = 'sync failed';
    }

    return SyncReport(
      at: (now ?? DateTime.now).call().millisecondsSinceEpoch,
      tasks: taskCount,
      histories: historyCount,
      files: fileCount,
      failed: failed,
      historyMore: historyMore,
      historyCapped: historyCapped,
      error: error,
      snapshots: snapshots,
    );
  }
}

String resultPreview(List<HistoryMessage> messages, {int maxChars = 160}) {
  HistoryMessage? last;
  for (final m in messages.reversed) {
    if (m.pending || m.partial || m.text.trim().isEmpty) continue;
    if (m.role == 'assistant' || m.role == 'system' || m.role == 'tool' || m.role == 'error') {
      last = m;
      break;
    }
  }
  if (last == null) {
    for (final m in messages.reversed) {
      if (!m.pending && m.text.trim().isNotEmpty) {
        last = m;
        break;
      }
    }
  }
  final text = last?.text.trim() ?? '';
  final runes = text.runes;
  if (runes.length <= maxChars) return text;
  return '${String.fromCharCodes(runes.take(maxChars)).trim()}…';
}
