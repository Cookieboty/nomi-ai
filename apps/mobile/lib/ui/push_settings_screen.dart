import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/errors.dart';
import '../core/models.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// Desktop background push (ntfy) settings configured directly from the mobile app.
class PushSettingsScreen extends StatefulWidget {
  const PushSettingsScreen({super.key});
  @override
  State<PushSettingsScreen> createState() => _PushSettingsScreenState();
}

class _PushSettingsScreenState extends State<PushSettingsScreen> {
  final _urlCtrl = TextEditingController();
  final _tokenCtrl = TextEditingController();
  NomiClient? _client;
  PushConfig _cfg = const PushConfig();
  bool _enabled = false;
  bool _loading = true;
  bool _busy = false;
  String? _statusMsg;
  bool _statusError = false;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    final c = AppScope.of(context).client;
    if (!identical(_client, c)) {
      _client?.changed.unlisten(_onClientChanged);
      _client = c;
      c.changed.listen(_onClientChanged);
      unawaited(_load());
    }
  }

  @override
  void dispose() {
    _client?.changed.unlisten(_onClientChanged);
    _urlCtrl.dispose();
    _tokenCtrl.dispose();
    super.dispose();
  }

  void _onClientChanged() {
    if (mounted) setState(() {});
  }

  void _adopt(PushConfig next, {String? notice, bool isError = false}) {
    _cfg = next;
    _enabled = next.enabled;
    _urlCtrl.text = next.url;
    _statusMsg = notice;
    _statusError = isError;
  }

  Future<void> _load() async {
    final c = _client;
    if (c == null || c.phase != Phase.online) {
      if (mounted) setState(() => _loading = false);
      return;
    }
    setState(() => _loading = true);
    try {
      final cfg = await c.getPushConfig();
      if (!mounted) return;
      setState(() {
        _adopt(cfg);
        _loading = false;
      });
    } on Object {
      if (mounted) setState(() => _loading = false);
    }
  }

  bool _isValidPushUrl(String raw) {
    final u = Uri.tryParse(raw.trim());
    if (u == null || u.host.isEmpty || u.userInfo.isNotEmpty || u.hasQuery || u.hasFragment) return false;
    final scheme = u.scheme.toLowerCase();
    final host = u.host.toLowerCase();
    if (scheme == 'http') {
      if (host != 'localhost' && host != '::1' && !RegExp(r'^127\.\d+\.\d+\.\d+$').hasMatch(host)) {
        return false;
      }
    } else if (scheme != 'https') {
      return false;
    }
    final segs = u.pathSegments.where((x) => x.isNotEmpty).toList();
    return segs.length == 1 && RegExp(r'^[A-Za-z0-9_-]{1,64}$').hasMatch(segs.first);
  }

  Future<void> _save({String? tokenOverride}) async {
    final c = _client;
    final s = S.of(context);
    if (c == null || c.phase != Phase.online || _busy) return;
    final rawUrl = _urlCtrl.text.trim();
    if (_enabled && !_isValidPushUrl(rawUrl)) {
      setState(() {
        _statusMsg = s.pushUrlInvalid;
        _statusError = true;
      });
      return;
    }
    final typedToken = _tokenCtrl.text.trim();
    final tokenToSend = tokenOverride ?? (typedToken.isNotEmpty ? typedToken : null);
    setState(() {
      _busy = true;
      _statusMsg = null;
      _statusError = false;
    });
    try {
      final next = await c.setPushConfig(enabled: _enabled, url: rawUrl, token: tokenToSend);
      if (!mounted) return;
      setState(() {
        _adopt(next, notice: s.pushSavedNotice);
        if (tokenToSend != null) _tokenCtrl.clear();
      });
    } on RpcError catch (e) {
      if (!mounted) return;
      setState(() {
        _statusMsg = e.message.isNotEmpty ? e.message : s.error(e.code);
        _statusError = true;
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _statusMsg = s.answerFailed;
        _statusError = true;
      });
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _test() async {
    final c = _client;
    final s = S.of(context);
    if (c == null || c.phase != Phase.online || _busy) return;
    setState(() {
      _busy = true;
      _statusMsg = null;
      _statusError = false;
    });
    try {
      final next = await c.testPush();
      if (!mounted) return;
      setState(() {
        _adopt(next, notice: next.lastError.isEmpty ? s.pushTestSuccess : s.pushStatusError(next.lastError), isError: next.lastError.isNotEmpty);
      });
    } on RpcError catch (e) {
      if (!mounted) return;
      setState(() {
        _statusMsg = e.message.isNotEmpty ? e.message : s.error(e.code);
        _statusError = true;
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _statusMsg = s.answerFailed;
        _statusError = true;
      });
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final online = (_client?.phase ?? Phase.offline) == Phase.online;
    final editable = online && !_loading && !_busy;

    final statusBanner = _statusMsg ??
        (_cfg.lastError.isNotEmpty
            ? s.pushStatusError(_cfg.lastError)
            : (_cfg.enabled ? s.pushStatusOn : s.pushStatusOff));
    final statusDanger = _statusError || (_statusMsg == null && _cfg.lastError.isNotEmpty);

    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(title: s.pushSettingsTitle, back: true),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.only(top: Space.x2, bottom: Space.x8),
                children: [
                  if (!online)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x4),
                      child: Notice(key: const Key('push-offline'), text: s.pushNeedsOnline),
                    ),
                  GroupedSection(
                    children: [
                      GroupedRow(
                        key: const Key('push-enable-row'),
                        title: s.pushEnableTitle,
                        subtitle: s.pushEnableSub,
                        onTap: editable ? () => setState(() => _enabled = !_enabled) : null,
                        trailing: Switch.adaptive(
                          key: const Key('push-enable-switch'),
                          value: _enabled,
                          activeTrackColor: c.accent,
                          onChanged: editable ? (v) => setState(() => _enabled = v) : null,
                        ),
                      ),
                    ],
                  ),
                  GroupedSection(
                    footer: s.pushFooter,
                    children: [
                      Padding(
                        padding: const EdgeInsets.fromLTRB(Space.x4, Space.x3, Space.x4, Space.x3),
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.stretch,
                          children: [
                            Text(s.pushUrlLabel, style: context.type.footnote),
                            const SizedBox(height: Space.x1),
                            TextField(
                              key: const Key('push-url-field'),
                              controller: _urlCtrl,
                              enabled: editable,
                              keyboardType: TextInputType.url,
                              autocorrect: false,
                              enableSuggestions: false,
                              decoration: InputDecoration(
                                hintText: s.pushUrlHint,
                                isDense: true,
                              ),
                            ),
                            const SizedBox(height: Space.x4),
                            Text(s.pushTokenLabel, style: context.type.footnote),
                            const SizedBox(height: Space.x1),
                            TextField(
                              key: const Key('push-token-field'),
                              controller: _tokenCtrl,
                              enabled: editable,
                              obscureText: true,
                              autocorrect: false,
                              enableSuggestions: false,
                              decoration: InputDecoration(
                                hintText: _cfg.hasToken ? s.pushTokenSaved : s.pushTokenHint,
                                isDense: true,
                              ),
                            ),
                            if (_cfg.hasToken) ...[
                              const SizedBox(height: Space.x2),
                              Align(
                                alignment: Alignment.centerRight,
                                child: TextButton(
                                  key: const Key('push-token-clear'),
                                  onPressed: editable ? () => unawaited(_save(tokenOverride: '')) : null,
                                  child: Text(s.pushClearToken),
                                ),
                              ),
                            ],
                          ],
                        ),
                      ),
                    ],
                  ),
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: Space.page),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: [
                        Notice(
                          key: const Key('push-status'),
                          text: statusBanner,
                          danger: statusDanger,
                        ),
                        const SizedBox(height: Space.x4),
                        PrimaryButton(
                          key: const Key('push-save'),
                          label: s.pushSave,
                          busy: _busy,
                          onPressed: editable ? () => unawaited(_save()) : null,
                        ),
                        const SizedBox(height: Space.x2),
                        OutlinedButton(
                          key: const Key('push-test'),
                          onPressed: editable && _cfg.enabled ? () => unawaited(_test()) : null,
                          style: OutlinedButton.styleFrom(
                            minimumSize: const Size(double.infinity, Sizes.button),
                          ),
                          child: Text(s.pushTest),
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
