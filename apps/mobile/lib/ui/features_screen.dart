import 'dart:async';
import 'dart:io';
import 'dart:typed_data';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'format.dart';
import '../core/sync_store.dart';
import '../core/sync.dart';
import '../core/store.dart';
import '../core/errors.dart';
import '../core/files.dart';
import '../core/transfer_log.dart';
import '../platform/transfer_picker.dart';
import 'chrome.dart';
import 'icons.dart';
import 'pair_screen.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'transfer_scope.dart';
import 'widgets.dart';

Future<void> _writeFileAtomic(File dest, Uint8List bytes) async {
  await dest.parent.create(recursive: true);
  final tmp = File('${dest.path}.tmp');
  try {
    await tmp.writeAsBytes(bytes, flush: true);
    await tmp.rename(dest.path);
  } catch (_) {
    try {
      if (await tmp.exists()) await tmp.delete();
    } catch (_) {}
    rethrow;
  }
}

/// File transfer over the already-authenticated mobilecp link. Progress is the
/// bytes the computer (or this phone) has actually accepted; "delivered" only
/// appears after a successful finish, never after a partial write.
class FileTransferScreen extends StatefulWidget {
  const FileTransferScreen({super.key});
  @override
  State<FileTransferScreen> createState() => _FileTransferScreenState();
}

class _FileTransferScreenState extends State<FileTransferScreen> {
  int _dir = 0;
  TransferRecord? _active;
  List<TransferRecord> _recent = [];
  List<RemoteFile> _remote = [];
  bool _listing = false;
  String _listError = '';
  TransferPicker? _picker;
  TransferLog? _log;
  Directory? _receiveDir;
  Future<String> Function(String name, Uint8List bytes)? _writer;
  var _ready = false;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (_ready) return;
    _ready = true;
    final scope = TransferScope.maybeOf(context);
    _picker = scope?.picker;
    _log = scope?.log ?? TransferLog();
    _receiveDir = scope?.receiveDir;
    _writer = scope?.receiveWriter;
    unawaited(_boot());
  }

  Future<void> _boot() async {
    await _log?.load();
    _picker ??= FilePickerTransferPicker();
    if (_receiveDir == null && _writer == null) {
      try {
        _receiveDir = await defaultReceiveDir();
      } on Object {
        // Tests or hosts without path_provider stay memory-only for the receive path.
      }
    }
    if (!mounted) return;
    setState(() => _recent = List.of(_log?.items ?? const []));
    if (_dir == 1) await _refreshRemote();
  }

  Future<void> _refreshRemote() async {
    final client = AppScope.of(context).client;
    if (client.phase != Phase.online) {
      setState(() {
        _remote = [];
        _listError = S.of(context).transferNeedLink;
        _listing = false;
      });
      return;
    }
    setState(() {
      _listing = true;
      _listError = '';
    });
    try {
      final list = await client.files.list();
      if (!mounted) return;
      setState(() {
        _remote = list;
        _listing = false;
      });
    } on Object catch (e) {
      if (!mounted) return;
      setState(() {
        _listing = false;
        _listError = _errText(e, S.of(context));
      });
    }
  }

  String _errText(Object e, S s) {
    if (e is RpcError) {
      if (e.message.contains('25 MiB') || e.message.contains('25 MB')) return s.transferTooLarge;
      if (e.code == 'DISCONNECTED' || e.code == 'UNAUTHORIZED') return s.transferNeedLink;
      if (e.message.isNotEmpty) return e.message;
    }
    return s.transferFailed;
  }

  Future<void> _pick({required bool photos}) async {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    if (client.phase != Phase.online) {
      setState(() => _listError = s.transferNeedLink);
      return;
    }
    if (_active?.status == 'running') return;
    final picker = _picker;
    if (picker == null) return;
    final files = await picker.pick(photos: photos);
    if (!mounted || files.isEmpty) return;
    for (final f in files) {
      await _send(f);
      if (!mounted) return;
    }
  }

  Future<void> _send(PickedLocalFile f) async {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final host = hostLabel(client, s);
    final clean = cleanFileName(f.name) ?? f.name;
    if (f.size > fileMaxBytes) {
      final rec = TransferRecord(
        id: 'local-${DateTime.now().millisecondsSinceEpoch}',
        name: clean,
        size: f.size,
        direction: 'send',
        status: 'failed',
        at: DateTime.now().millisecondsSinceEpoch,
        host: host,
        error: s.transferTooLarge,
      );
      await _commit(rec);
      return;
    }
    late TransferRecord rec;
    rec = TransferRecord(
      id: 'up-${DateTime.now().millisecondsSinceEpoch}',
      name: clean,
      size: f.size,
      direction: 'send',
      status: 'running',
      at: DateTime.now().millisecondsSinceEpoch,
      host: host,
    );
    await _commit(rec);
    try {
      final bytes = await f.read();
      if (bytes.length > fileMaxBytes) {
        throw RpcError('BAD_INPUT', 'file is larger than 25 MiB');
      }
      final done = await client.files.put(
        name: clean,
        bytes: bytes,
        onProgress: (got, total) {
          if (!mounted) return;
          setState(() => _active = rec = rec.copyWith(received: got, size: total));
        },
      );
      rec = rec.copyWith(status: 'delivered', received: done.size == 0 ? bytes.length : done.size, at: DateTime.now().millisecondsSinceEpoch);
      await _commit(rec);
    } on Object catch (e) {
      rec = rec.copyWith(status: 'failed', error: _errText(e, s), at: DateTime.now().millisecondsSinceEpoch);
      await _commit(rec);
    }
  }

  Future<void> _download(RemoteFile f) async {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    if (client.phase != Phase.online || _active?.status == 'running') return;
    if (f.size > fileMaxBytes) {
      final rec = TransferRecord(
        id: 'over-${f.id}',
        name: f.name,
        size: f.size,
        direction: 'receive',
        status: 'failed',
        at: DateTime.now().millisecondsSinceEpoch,
        host: hostLabel(client, s),
        error: s.transferTooLarge,
      );
      await _commit(rec);
      return;
    }
    late TransferRecord rec;
    rec = TransferRecord(
      id: 'down-${f.id}-${DateTime.now().millisecondsSinceEpoch}',
      name: f.name,
      size: f.size,
      direction: 'receive',
      status: 'running',
      at: DateTime.now().millisecondsSinceEpoch,
      host: hostLabel(client, s),
    );
    await _commit(rec);
    try {
      final bytes = await client.files.get(
        id: f.id,
        size: f.size,
        onProgress: (got, total) {
          if (!mounted) return;
          setState(() => _active = rec = rec.copyWith(received: got, size: total));
        },
      );
      final saved = await _storeReceived(f.name, bytes);
      rec = rec.copyWith(
        status: 'delivered',
        received: bytes.length,
        savedPath: saved,
        at: DateTime.now().millisecondsSinceEpoch,
      );
      await _commit(rec);
    } on Object catch (e) {
      rec = rec.copyWith(status: 'failed', error: _errText(e, s), at: DateTime.now().millisecondsSinceEpoch);
      await _commit(rec);
    }
  }

  Future<String> _storeReceived(String name, Uint8List bytes) async {
    if (_writer != null) return _writer!(name, bytes);
    final dir = _receiveDir;
    if (dir == null) return '';
    final file = await uniqueReceivedFile(dir, name);
    await _writeFileAtomic(file, bytes);
    return file.path;
  }

  Future<void> _commit(TransferRecord rec) async {
    await _log?.upsert(rec);
    if (!mounted) return;
    setState(() {
      _active = rec;
      _recent = List.of(_log?.items ?? [rec]);
    });
  }

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final host = hostLabel(client, s);
    final online = client.phase == Phase.online;
    final reduce = MediaQuery.disableAnimationsOf(context);
    return WarmScaffold(
      body: SafeArea(
        child: SignalBuilder(
          signal: client.changed,
          builder: (context) => Column(
            children: [
              PageHeader(
                title: s.fileTransfer,
                back: true,
                subtitle: Text('${s.transferTarget} · $host', style: t.footnote),
              ),
              Expanded(
                child: ListView(
                  padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x8),
                  children: [
                    SlidingSegmented(
                      labels: [s.sendToComputer, s.receiveFromComputer],
                      index: _dir,
                      onChanged: (v) => setState(() {
                        _dir = v;
                        if (v == 1) unawaited(_refreshRemote());
                      }),
                    ),
                    const SizedBox(height: Space.x5),
                    if (_dir == 0) _sendCard(context, online: online, reduce: reduce) else _receiveCard(context, online: online),
                    const SizedBox(height: Space.x6),
                    SectionHeader(title: s.recentTransfers),
                    if (_recent.isEmpty)
                      AppCard(
                        child: Row(
                          children: [
                            Container(
                              width: 38,
                              height: 38,
                              decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.sm)),
                              alignment: Alignment.center,
                              child: NomiIcon(NomiIconData.history, size: IconSizes.md, color: c.textTertiary),
                            ),
                            const SizedBox(width: Space.x3),
                            Expanded(child: Text(s.transferNone, style: t.footnote.copyWith(color: c.text))),
                          ],
                        ),
                      )
                    else
                      AppCard(
                        key: const Key('transfer-recent'),
                        padding: EdgeInsets.zero,
                        child: Column(
                          children: [
                            for (var i = 0; i < _recent.length; i++) ...[
                              if (i > 0) Divider(height: 1, color: c.border),
                              _RecentTile(record: _recent[i], host: host),
                            ],
                          ],
                        ),
                      ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _sendCard(BuildContext context, {required bool online, required bool reduce}) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final active = _active;
    return AppCard(
      key: const Key('transfer-drop'),
      padding: const EdgeInsets.all(Space.x5),
      onTap: online && active?.status != 'running' ? () => unawaited(_pick(photos: false)) : null,
      child: CustomPaint(
        painter: _DashedBorder(color: c.border, radius: Radii.md),
        child: Padding(
          padding: const EdgeInsets.symmetric(vertical: Space.x6, horizontal: Space.x3),
          child: Column(
            children: [
              Container(
                width: 52,
                height: 52,
                decoration: BoxDecoration(color: c.accentSoft, shape: BoxShape.circle),
                alignment: Alignment.center,
                child: NomiIcon(NomiIconData.fileUpload, size: IconSizes.xl, color: c.accent),
              ),
              const SizedBox(height: Space.x3),
              Text(s.pickFile, style: t.headline),
              const SizedBox(height: Space.x1),
              Text(online ? s.orDrop : s.transferNeedLink, textAlign: TextAlign.center, style: t.footnote),
              const SizedBox(height: Space.x2),
              GestureDetector(
                key: const Key('transfer-pick-photo'),
                onTap: online && active?.status != 'running' ? () => unawaited(_pick(photos: true)) : null,
                child: Text(s.pickPhoto, style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600)),
              ),
              if (active != null && active.direction == 'send') _progressBlock(context, active, reduce: reduce),
            ],
          ),
        ),
      ),
    );
  }

  Widget _receiveCard(BuildContext context, {required bool online}) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final active = _active;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        AppCard(
          key: const Key('transfer-drop'),
          padding: const EdgeInsets.all(Space.x5),
          onTap: online ? () => unawaited(_refreshRemote()) : null,
          child: CustomPaint(
            painter: _DashedBorder(color: c.border, radius: Radii.md),
            child: Padding(
              padding: const EdgeInsets.symmetric(vertical: Space.x5, horizontal: Space.x3),
              child: Column(
                children: [
                  Container(
                    width: 52,
                    height: 52,
                    decoration: BoxDecoration(color: c.accentSoft, shape: BoxShape.circle),
                    alignment: Alignment.center,
                    child: NomiIcon(NomiIconData.download, size: IconSizes.xl, color: c.accent),
                  ),
                  const SizedBox(height: Space.x3),
                  Text(s.receiveFromComputer, style: t.headline),
                  const SizedBox(height: Space.x1),
                  Text(online ? s.receiveHint : s.transferNeedLink, textAlign: TextAlign.center, style: t.footnote),
                  const SizedBox(height: Space.x2),
                  Text(s.refreshList, style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600)),
                  if (active != null && active.direction == 'receive') _progressBlock(context, active, reduce: MediaQuery.disableAnimationsOf(context)),
                ],
              ),
            ),
          ),
        ),
        const SizedBox(height: Space.x4),
        if (_listing)
          Padding(padding: const EdgeInsets.symmetric(vertical: Space.x3), child: Text(s.transferReceiving, textAlign: TextAlign.center, style: t.caption))
        else if (_listError.isNotEmpty)
          Text(_listError, textAlign: TextAlign.center, style: t.caption.copyWith(color: c.danger))
        else if (_remote.isEmpty)
          Text(s.transferEmptyList, textAlign: TextAlign.center, style: t.caption)
        else
          AppCard(
            key: const Key('transfer-remote'),
            padding: EdgeInsets.zero,
            child: Column(
              children: [
                for (var i = 0; i < _remote.length; i++) ...[
                  if (i > 0) Divider(height: 1, color: c.border),
                  _RemoteTile(file: _remote[i], onTap: online ? () => unawaited(_download(_remote[i])) : null),
                ],
              ],
            ),
          ),
      ],
    );
  }

  Widget _progressBlock(BuildContext context, TransferRecord rec, {required bool reduce}) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final total = rec.size <= 0 ? 1 : rec.size;
    final value = rec.status == 'delivered' ? 1.0 : (rec.received / total).clamp(0.0, 1.0);
    final label = switch (rec.status) {
      'delivered' => rec.direction == 'receive'
          ? s.transferSavedOnPhone(formatFileSize(rec.size))
          : s.transferDelivered(rec.host.isEmpty ? hostLabel(AppScope.of(context).client, s) : rec.host, formatFileSize(rec.size)),
      'failed' => rec.error.isEmpty ? s.transferFailed : rec.error,
      _ => rec.direction == 'receive' ? s.transferReceiving : s.transferSending,
    };
    final curve = reduce ? const Threshold(0) : Motion.fluid;
    return Padding(
      padding: const EdgeInsets.only(top: Space.x4),
      child: Column(
        children: [
          TweenAnimationBuilder<double>(
            key: ValueKey('bar-${rec.id}-${rec.status}'),
            tween: Tween(begin: reduce ? value : 0, end: value),
            duration: reduce ? Duration.zero : const Duration(milliseconds: 420),
            curve: curve,
            builder: (context, v, _) => ClipRRect(
              borderRadius: BorderRadius.circular(Radii.pill),
              child: LinearProgressIndicator(
                key: const Key('transfer-progress'),
                value: v,
                minHeight: 8,
                color: rec.status == 'failed' ? c.danger : c.accent,
                backgroundColor: c.surfaceMuted,
              ),
            ),
          ),
          const SizedBox(height: Space.x2),
          AnimatedSwitcher(
            duration: reduce ? Duration.zero : const Duration(milliseconds: 380),
            switchInCurve: reduce ? Curves.linear : Motion.spring,
            child: Text(
              rec.status == 'running' ? '${s.transferProgress(formatFileSize(rec.received), formatFileSize(rec.size))} · $label' : label,
              key: Key('transfer-status-${rec.status}'),
              textAlign: TextAlign.center,
              style: t.caption.copyWith(color: rec.status == 'failed' ? c.danger : c.text, fontWeight: rec.status == 'delivered' ? FontWeight.w600 : FontWeight.w500),
            ),
          ),
        ],
      ),
    );
  }
}

class _RecentTile extends StatelessWidget {
  const _RecentTile({required this.record, required this.host});
  final TransferRecord record;
  final String host;
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final rec = record;
    final sub = switch (rec.status) {
      'delivered' => rec.direction == 'receive'
          ? s.transferSavedOnPhone(formatFileSize(rec.size))
          : s.transferDelivered(rec.host.isEmpty ? host : rec.host, formatFileSize(rec.size)),
      'failed' => rec.error.isEmpty ? s.transferFailed : rec.error,
      _ => rec.direction == 'receive' ? s.transferReceiving : s.transferSending,
    };
    final icon = rec.direction == 'receive' ? NomiIconData.download : NomiIconData.upload;
    final color = rec.status == 'failed' ? c.danger : rec.status == 'delivered' ? c.accent : c.textSecondary;
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x3),
      child: Row(
        children: [
          Container(
            width: 38,
            height: 38,
            decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.sm)),
            alignment: Alignment.center,
            child: NomiIcon(icon, size: IconSizes.md, color: color),
          ),
          const SizedBox(width: Space.x3),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(rec.name, style: t.bodyStrong, maxLines: 1, overflow: TextOverflow.ellipsis),
                const SizedBox(height: 2),
                Text(sub, style: t.caption.copyWith(color: rec.status == 'failed' ? c.danger : c.textSecondary), maxLines: 2, overflow: TextOverflow.ellipsis),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _RemoteTile extends StatelessWidget {
  const _RemoteTile({required this.file, this.onTap});
  final RemoteFile file;
  final VoidCallback? onTap;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return InkWell(
      key: Key('transfer-remote-${file.id}'),
      onTap: onTap,
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x3),
        child: Row(
          children: [
            Container(
              width: 38,
              height: 38,
              decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.sm)),
              alignment: Alignment.center,
              child: NomiIcon(NomiIconData.file, size: IconSizes.md, color: c.accent),
            ),
            const SizedBox(width: Space.x3),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(file.name, style: t.bodyStrong, maxLines: 1, overflow: TextOverflow.ellipsis),
                  const SizedBox(height: 2),
                  Text(formatFileSize(file.size), style: t.caption),
                ],
              ),
            ),
            NomiIcon(NomiIconData.download, size: IconSizes.md, color: c.textSecondary),
          ],
        ),
      ),
    );
  }
}

class _DashedBorder extends CustomPainter {
  _DashedBorder({required this.color, required this.radius});
  final Color color;
  final double radius;
  @override
  void paint(Canvas canvas, Size size) {
    final p = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.5;
    final path = Path()..addRRect(RRect.fromRectAndRadius(Offset.zero & size, Radius.circular(radius)));
    for (final m in path.computeMetrics()) {
      for (double d = 0; d < m.length; d += 10) {
        canvas.drawPath(m.extractPath(d, d + 5), p);
      }
    }
  }

  @override
  bool shouldRepaint(_DashedBorder old) => old.color != color;
}

/// Task sync: a computer-to-phone snapshot over the authenticated mobilecp link.
/// Current tasks and recent chats use sessions.list / sessions.history; files the user
/// checks use the existing files.* channel. This is not a cloud session client.
class TaskSyncScreen extends StatefulWidget {
  const TaskSyncScreen({super.key});
  @override
  State<TaskSyncScreen> createState() => _TaskSyncScreenState();
}

enum _SyncPhase { idle, running, done, failed }

class _TaskSyncScreenState extends State<TaskSyncScreen> {
  final _on = [true, true, true];
  final _fileOn = <String, bool>{};
  List<RemoteFile> _remote = [];
  bool _listing = false;
  String _listError = '';
  _SyncPhase _phase = _SyncPhase.idle;
  String _label = '';
  String _note = '';
  SyncReport? _last;
  SyncStore? _store;
  Timer? _reset;
  var _ready = false;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (_ready) return;
    _ready = true;
    final scope = TransferScope.maybeOf(context);
    _store = scope?.syncStore ?? SyncStore();
    unawaited(_boot());
  }

  Future<void> _boot() async {
    await _store?.load();
    if (!mounted) return;
    final client = AppScope.of(context).client;
    final id = client.conn == null ? '' : hostId(client.conn!);
    setState(() {
      _last = id.isEmpty ? null : _store?.of(id);
      _note = '';
    });
    if (_on[2] && client.phase == Phase.online) await _refreshFiles();
  }

  @override
  void dispose() {
    _reset?.cancel();
    super.dispose();
  }

  int get _selected => _on.where((v) => v).length;
  List<SyncFilePick> get _pickedFiles => [
        for (final f in _remote)
          if (_fileOn[f.id] == true) SyncFilePick(id: f.id, name: f.name, size: f.size),
      ];

  Future<void> _refreshFiles() async {
    final client = AppScope.of(context).client;
    if (client.phase != Phase.online) {
      setState(() {
        _remote = [];
        _listing = false;
        _listError = '';
      });
      return;
    }
    setState(() {
      _listing = true;
      _listError = '';
    });
    try {
      final list = await client.files.list();
      if (!mounted) return;
      setState(() {
        _remote = list;
        _listing = false;
        _listError = '';
        for (final f in list) {
          _fileOn.putIfAbsent(f.id, () => false);
        }
      });
    } on Object catch (e) {
      if (!mounted) return;
      final s = S.of(context);
      setState(() {
        _listing = false;
        _listError = e is RpcError ? s.error(e.code) : s.transferFailed;
      });
    }
  }

  Future<void> _start() async {
    final s = S.of(context);
    final client = AppScope.of(context).client;
    final reduce = MediaQuery.disableAnimationsOf(context);
    _reset?.cancel();
    if (_selected == 0) {
      setState(() {
        _phase = _SyncPhase.idle;
        _label = s.syncPickOne;
        _note = '';
      });
      return;
    }
    if (client.phase != Phase.online) {
      setState(() {
        _phase = _SyncPhase.failed;
        _label = s.syncNeedsOnline;
        _note = '';
      });
      return;
    }
    if (_on[2] && !_on[0] && !_on[1] && _pickedFiles.isEmpty) {
      setState(() {
        _phase = _SyncPhase.idle;
        _label = s.syncPickFiles;
        _note = '';
      });
      if (_remote.isEmpty && !_listing) unawaited(_refreshFiles());
      return;
    }
    setState(() {
      _phase = _SyncPhase.running;
      _label = s.syncing;
      _note = '';
    });
    final started = DateTime.now();
    try {
      final scope = TransferScope.maybeOf(context);
      final report = await WorkspaceSync(
        client,
        pullFile: (file, onProgress) async {
          final bytes = await client.files.get(id: file.id, size: file.size, onProgress: onProgress);
          final writer = scope?.receiveWriter;
          String saved = '';
          if (writer != null) {
            saved = await writer(file.name, bytes);
          } else if (scope?.receiveDir != null) {
            final dest = await uniqueReceivedFile(scope!.receiveDir!, file.name);
            await _writeFileAtomic(dest, bytes);
            saved = dest.path;
          } else {
            final dir = await defaultReceiveDir();
            final dest = await uniqueReceivedFile(dir, file.name);
            await _writeFileAtomic(dest, bytes);
            saved = dest.path;
          }
          await scope?.log.upsert(TransferRecord(
            id: 'sync-${file.id}-${DateTime.now().millisecondsSinceEpoch}',
            name: file.name,
            size: bytes.length,
            direction: 'receive',
            status: 'delivered',
            at: DateTime.now().millisecondsSinceEpoch,
            host: hostLabel(client, s),
            received: bytes.length,
            savedPath: saved,
          ));
        },
      ).run(tasks: _on[0], history: _on[1], files: _on[2] ? _pickedFiles : const []);
      final id = client.conn == null ? '' : hostId(client.conn!);
      if (id.isNotEmpty) await _store?.save(id, report);
      if (!reduce) {
        final elapsed = DateTime.now().difference(started);
        if (elapsed < const Duration(milliseconds: 650)) {
          await Future<void>.delayed(const Duration(milliseconds: 650) - elapsed);
        }
      }
      if (!mounted) return;
      setState(() {
        _last = report;
        if (report.ok) {
          _phase = _SyncPhase.done;
          _label = s.syncCompleted;
          _note = s.syncSummary(tasks: report.tasks, histories: report.histories, files: report.files, failed: report.failed);
        } else {
          _phase = _SyncPhase.failed;
          _label = s.syncFailed;
          _note = s.syncSummary(tasks: report.tasks, histories: report.histories, files: report.files, failed: report.failed);
        }
      });
    } on Object catch (e) {
      if (!mounted) return;
      setState(() {
        _phase = _SyncPhase.failed;
        _label = e is RpcError && (e.code == 'DISCONNECTED' || e.code == 'UNAUTHORIZED') ? s.syncNeedsOnline : s.syncFailed;
        _note = '';
      });
    }
    _reset = Timer(const Duration(milliseconds: 1600), () {
      if (!mounted) return;
      setState(() {
        if (_phase == _SyncPhase.done) {
          _phase = _SyncPhase.idle;
          _label = '';
        }
      });
    });
  }

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    final host = hostLabel(client, s);
    final online = client.phase == Phase.online;
    final items = [
      (s.syncTasks, s.syncTasksNote, NomiIconData.refresh, const Key('sync-tasks')),
      (s.syncHistory, s.syncHistoryNote, NomiIconData.messageCircle, const Key('sync-history')),
      (s.syncFiles, s.syncFilesNote, NomiIconData.folderOpen, const Key('sync-files')),
    ];
    final btnLabel = _label.isEmpty ? s.startSync : _label;
    final lastLine = lastSyncStamp(s, _last?.at ?? 0);
    return WarmScaffold(
      body: SafeArea(
        child: SignalBuilder(
          signal: client.changed,
          builder: (context) => Column(
            children: [
              PageHeader(
                title: s.quickSync,
                back: true,
                subtitle: Text('$host  →  ${s.thisPhone}', style: t.footnote),
              ),
              Expanded(
                child: ListView(
                  padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x6),
                  children: [
                    Row(
                      children: [
                        Text(s.syncScope, style: t.caption.copyWith(fontWeight: FontWeight.w600)),
                        const Spacer(),
                        Text(s.syncSelected(_selected, 3), style: t.caption),
                      ],
                    ),
                    const SizedBox(height: Space.x3),
                    for (var i = 0; i < items.length; i++) ...[
                      _SyncCard(
                        itemKey: items[i].$4,
                        title: items[i].$1,
                        note: items[i].$2,
                        icon: items[i].$3,
                        checked: _on[i],
                        onTap: () {
                          setState(() => _on[i] = !_on[i]);
                          if (i == 2 && _on[2] && online) unawaited(_refreshFiles());
                        },
                      ),
                      if (i == 2 && _on[2]) _fileList(context),
                      const SizedBox(height: Space.x2),
                    ],
                    const SizedBox(height: Space.x2),
                    Row(
                      children: [
                        Expanded(child: Text(lastLine, key: const Key('last-sync'), style: t.footnote)),
                        Dot(color: online ? c.success : c.textTertiary, size: 7),
                        const SizedBox(width: 6),
                        Text(online ? s.channelOk : s.channelOff, style: t.caption.copyWith(color: online ? c.success : c.textSecondary)),
                      ],
                    ),
                    if (_note.isNotEmpty) ...[
                      const SizedBox(height: Space.x2),
                      Text(_note, key: const Key('sync-summary'), style: t.caption.copyWith(color: _phase == _SyncPhase.failed ? c.danger : c.textSecondary)),
                    ],
                    const SizedBox(height: Space.x2),
                    Text(s.syncHint, style: t.caption),
                    const SizedBox(height: Space.x4),
                    Pressable(
                      onTap: _phase == _SyncPhase.running ? null : () => unawaited(_start()),
                      borderRadius: BorderRadius.circular(Radii.sm),
                      child: Container(
                        key: const Key('start-sync'),
                        width: double.infinity,
                        padding: const EdgeInsets.symmetric(vertical: 14),
                        decoration: BoxDecoration(color: c.accent, borderRadius: BorderRadius.circular(Radii.sm)),
                        child: Row(
                          mainAxisAlignment: MainAxisAlignment.center,
                          children: [
                            _SyncIcon(phase: _phase, color: c.onAccent),
                            const SizedBox(width: Space.x2),
                            Text(btnLabel, style: t.label.copyWith(color: c.onAccent)),
                          ],
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _fileList(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    if (_listing) {
      return Padding(
        padding: const EdgeInsets.fromLTRB(Space.x2, Space.x2, Space.x2, 0),
        child: Text(s.transferReceiving, style: t.caption),
      );
    }
    if (_listError.isNotEmpty) {
      return Padding(
        padding: const EdgeInsets.fromLTRB(Space.x2, Space.x2, Space.x2, 0),
        child: Text(_listError, style: t.caption.copyWith(color: c.danger)),
      );
    }
    if (_remote.isEmpty) {
      return Padding(
        padding: const EdgeInsets.fromLTRB(Space.x2, Space.x2, Space.x2, 0),
        child: Text(s.transferEmptyList, style: t.caption),
      );
    }
    return Padding(
      padding: const EdgeInsets.only(top: Space.x2),
      child: AppCard(
        key: const Key('sync-file-list'),
        padding: EdgeInsets.zero,
        child: Column(
          children: [
            for (var i = 0; i < _remote.length; i++) ...[
              if (i > 0) Divider(height: 1, color: c.border),
              Builder(builder: (context) {
                final f = _remote[i];
                final checked = _fileOn[f.id] == true;
                return InkWell(
                  key: Key('sync-file-${f.id}'),
                  onTap: () => setState(() => _fileOn[f.id] = !checked),
                  child: Padding(
                    padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x3),
                    child: Row(
                      children: [
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(f.name, style: t.bodyStrong, maxLines: 1, overflow: TextOverflow.ellipsis),
                              const SizedBox(height: 2),
                              Text(formatFileSize(f.size), style: t.caption),
                            ],
                          ),
                        ),
                        Container(
                          width: 22,
                          height: 22,
                          decoration: BoxDecoration(
                            color: checked ? c.accent : Colors.transparent,
                            borderRadius: BorderRadius.circular(6),
                            border: checked ? null : Border.all(color: c.border, width: 1.4),
                          ),
                          alignment: Alignment.center,
                          child: checked ? NomiIcon(NomiIconData.check, size: IconSizes.xs, color: c.onAccent, strokeWidth: 2.2) : null,
                        ),
                      ],
                    ),
                  ),
                );
              }),
            ],
          ],
        ),
      ),
    );
  }
}

class _SyncCard extends StatelessWidget {
  const _SyncCard({
    required this.itemKey,
    required this.title,
    required this.note,
    required this.icon,
    required this.checked,
    required this.onTap,
  });
  final Key itemKey;
  final String title;
  final String note;
  final NomiIconData icon;
  final bool checked;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return AppCard(
      key: itemKey,
      onTap: onTap,
      padding: const EdgeInsets.all(Space.x3_5),
      child: Row(
        children: [
          Container(
            width: 36,
            height: 36,
            decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.sm)),
            alignment: Alignment.center,
            child: NomiIcon(icon, size: IconSizes.md, color: c.text),
          ),
          const SizedBox(width: Space.x3),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(title, style: t.rowTitle.copyWith(fontWeight: FontWeight.w600)),
                const SizedBox(height: 2),
                Text(note, style: t.footnote),
              ],
            ),
          ),
          const SizedBox(width: Space.x2),
          Container(
            width: 22,
            height: 22,
            decoration: BoxDecoration(
              color: checked ? c.accent : Colors.transparent,
              borderRadius: BorderRadius.circular(6),
              border: checked ? null : Border.all(color: c.border, width: 1.4),
            ),
            alignment: Alignment.center,
            child: checked ? NomiIcon(NomiIconData.check, size: IconSizes.xs, color: c.onAccent, strokeWidth: 2.2) : null,
          ),
        ],
      ),
    );
  }
}

class _SyncIcon extends StatelessWidget {
  const _SyncIcon({required this.phase, required this.color});
  final _SyncPhase phase;
  final Color color;
  @override
  Widget build(BuildContext context) {
    final reduce = MediaQuery.disableAnimationsOf(context);
    return SizedBox(
      width: 18,
      height: 18,
      child: switch (phase) {
        _SyncPhase.running => reduce
            ? NomiIcon(NomiIconData.refresh, size: IconSizes.sm, color: color)
            : SizedBox(
                width: 16,
                height: 16,
                child: CircularProgressIndicator(strokeWidth: 2.2, color: color),
              ),
        _SyncPhase.done => NomiIcon(NomiIconData.check, size: IconSizes.md, color: color, key: const Key('sync-check')),
        _SyncPhase.failed => NomiIcon(NomiIconData.alertCircle, size: IconSizes.md, color: color, key: const Key('sync-error')),
        _SyncPhase.idle => NomiIcon(NomiIconData.refresh, size: IconSizes.sm, color: color),
      },
    );
  }
}

/// How to connect a computer: the same three steps as the pairing page.
class GuideScreen extends StatelessWidget {
  const GuideScreen({super.key});
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = context.type;
    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(title: s.guideTitle, back: true),
            Expanded(
              child: ListView(
                key: const Key('guide'),
                padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x8),
                children: [
                  if (mascotOn(context)) ...[
                    const Center(
                      child: ArtImage(Art.devicesMascot, width: 120, height: 136, radius: Radii.xl, feather: 0.1),
                    ),
                    const SizedBox(height: Space.x5),
                  ],
                  Text(s.pairTitle, style: t.title),
                  const SizedBox(height: Space.x2),
                  Text(s.pairTagline, style: t.subhead),
                  const SizedBox(height: Space.x5),
                  PairSteps(steps: [s.pairStep1, s.pairStep2, s.pairStep3]),
                  const SizedBox(height: Space.x4),
                  Text(s.pairFootnote, style: t.caption),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// General settings: language and whether to show the Nomi character.
class GeneralScreen extends StatelessWidget {
  const GeneralScreen({super.key});
  @override
  Widget build(BuildContext context) {
    final scope = AppScope.of(context);
    final s = S.of(context);
    final c = context.colors;
    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(title: s.general, back: true),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.only(top: Space.x2),
                children: [
                  SignalBuilder(
                    signal: scope.prefs.changed,
                    builder: (context) => GroupedSection(
                      header: s.language,
                      children: [
                        for (final (value, label) in [('', s.followSystem), ('zh', '中文'), ('en', 'English')])
                          GroupedRow(
                            key: Key('language-${value.isEmpty ? 'system' : value}'),
                            title: label,
                            onTap: () => scope.prefs.setLanguage(value),
                            trailing: scope.prefs.language == value
                                ? NomiIcon(NomiIconData.check, size: IconSizes.md, color: c.accent, strokeWidth: 2.0)
                                : const SizedBox(width: IconSizes.md),
                          ),
                      ],
                    ),
                  ),
                  SignalBuilder(
                    signal: scope.prefs.changed,
                    builder: (context) => GroupedSection(
                      header: s.appearance,
                      footer: s.showMascotFooter,
                      children: [
                        GroupedRow(
                          key: const Key('general-mascot-row'),
                          title: s.showMascot,
                          onTap: () => scope.prefs.setShowMascot(!scope.prefs.showMascot),
                          trailing: Switch.adaptive(
                            key: const Key('general-mascot-switch'),
                            value: scope.prefs.showMascot,
                            activeTrackColor: c.accent,
                            onChanged: scope.prefs.setShowMascot,
                          ),
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class AboutScreen extends StatelessWidget {
  const AboutScreen({super.key});
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = context.type;
    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(title: s.aboutNomi, back: true),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.only(top: Space.x6),
                children: [
                  const Center(child: NomiLogo(height: 60)),
                  const SizedBox(height: Space.x5),
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: Space.x8),
                    child: Text(s.aboutBody, textAlign: TextAlign.center, style: t.subhead),
                  ),
                  const SizedBox(height: Space.x6),
                  GroupedSection(
                    footer: s.placeholderArt,
                    children: [GroupedRow(title: s.version, value: '1.0.0')],
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}
