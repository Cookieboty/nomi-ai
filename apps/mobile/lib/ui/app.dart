import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/models.dart';
import 'format.dart';
import 'pair_screen.dart';
import 'prefs.dart';
import 'scan_screen.dart';
import 'scope.dart';
import 'home_screen.dart';
import 'session_screen.dart';
import 'splash.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// The whole app: welcome + pairing when there is no credential, the four-tab home otherwise. Deep links arrive on [links].
class NomiApp extends StatefulWidget {
  const NomiApp({
    super.key,
    required this.client,
    required this.prefs,
    this.links,
    this.scanner,
    this.splash = true,
    this.initialLink,
  });
  final NomiClient client;
  final Prefs prefs;
  final Stream<Uri>? links;
  final WidgetBuilder? scanner;

  /// Cold-start official splash. Tests pass false so existing flows stay instant.
  final bool splash;

  /// Link that opened the app. A pairing or reminder link skips the splash.
  final Uri? initialLink;
  @override
  State<NomiApp> createState() => _NomiAppState();
}

class _NomiAppState extends State<NomiApp> {
  final _nav = GlobalKey<NavigatorState>();
  final _messenger = GlobalKey<ScaffoldMessengerState>();
  final _pair = GlobalKey<PairScreenState>();
  StreamSubscription<Uri>? _links;
  StreamSubscription<ReminderNotice>? _reminders;
  AppLifecycleListener? _life;
  String? _pendingLink;
  String? _pendingAction;
  late bool _showSplash;
  String? _handledInitial;

  @override
  void initState() {
    super.initState();
    widget.prefs.changed.listen(_rebuild);
    widget.client.changed.listen(_onClient);
    _reminders = widget.client.reminders.stream.listen(_onLiveReminder);
    final initial = widget.initialLink;
    _showSplash = widget.splash && !_isLaunchLink(initial);
    _links = widget.links?.listen((u) {
      final raw = u.toString();
      if (raw == _handledInitial) return;
      _onLink(raw);
    });
    if (initial != null) {
      _handledInitial = initial.toString();
      WidgetsBinding.instance.addPostFrameCallback(
        (_) => _onLink(_handledInitial!),
      );
    }
    // Background drops the link; coming back reconnects right away (direct first, then relay).
    _life = AppLifecycleListener(
      onPause: () {
        widget.client.pause();
      },
      onResume: widget.client.resume,
    );
  }

  @override
  void dispose() {
    widget.prefs.changed.unlisten(_rebuild);
    widget.client.changed.unlisten(_onClient);
    _reminders?.cancel();
    _links?.cancel();
    _life?.dispose();
    super.dispose();
  }

  static bool _isLaunchLink(Uri? u) {
    if (u == null || u.scheme != 'nomi-phone') return false;
    if (u.host == 'needs-you' || u.host == 'open' || u.host == 'pair') return true;
    return tryPairLink(u.toString()) != null;
  }

  void _dismissSplash() {
    if (!_showSplash) return;
    setState(() => _showSplash = false);
  }

  void _rebuild() {
    if (mounted) setState(() {});
  }

  int _kind = -1;
  static int _kindOf(Phase p) => switch (p) {
    Phase.loading => 0,
    Phase.unpaired => 1,
    _ => 2,
  };

  void _onClient() {
    final k = _kindOf(widget.client.phase);
    if (k != _kind) {
      _kind = k;
      _rebuild();
    }
    if (k != 0 && _pendingLink != null) {
      final l = _pendingLink!;
      _pendingLink = null;
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (k == 1) {
          _pair.currentState?.pairWith(l);
        } else {
          unawaited(_onLink(l));
        }
      });
    }
    if (widget.client.phase == Phase.online && _pendingAction != null) {
      final a = _pendingAction!;
      _pendingAction = null;
      WidgetsBinding.instance.addPostFrameCallback((_) => _runAction(a));
    }
  }

  Future<void> _runAction(String action) async {
    final nav = _nav.currentState;
    if (nav == null) return;
    nav.popUntil((r) => r.isFirst);
    if (action != 'needs-you' || !widget.prefs.taskReminders) return;
    var needs = widget.client.sessions.where((s) => s.needsYou).toList();
    if (needs.isEmpty) {
      await widget.client.refreshSessions();
      if (!mounted) return;
      needs = widget.client.sessions.where((s) => s.needsYou).toList();
    }
    if (needs.isEmpty) return;
    final ctx = _nav.currentContext;
    if (ctx == null) return;
    await nav.push(
      MaterialPageRoute<void>(
        builder: (_) => SessionScreen(summary: needs.first),
      ),
    );
  }

  void _onLiveReminder(ReminderNotice notice) {
    if (!widget.prefs.taskReminders) return;
    final messenger = _messenger.currentState;
    final ctx = _nav.currentContext;
    if (messenger == null || ctx == null) return;
    final s = S.of(ctx);
    final label = notice.kind == 'approval' ? s.liveApprovalAlert : s.liveTurnDoneAlert;
    messenger.hideCurrentSnackBar();
    messenger.showSnackBar(
      SnackBar(
        key: const Key('live-reminder-bar'),
        content: Text(label),
        action: SnackBarAction(
          key: const Key('live-reminder-view'),
          label: s.viewAction,
          onPressed: () => unawaited(_openSessionById(notice.sessionId)),
        ),
      ),
    );
  }

  Future<void> _openSessionById(String sessionId) async {
    final nav = _nav.currentState;
    if (nav == null) return;
    var match = widget.client.sessions.where((s) => s.id == sessionId).firstOrNull;
    if (match == null && widget.client.phase == Phase.online) {
      await widget.client.refreshSessions();
      if (!mounted) return;
      match = widget.client.sessions.where((s) => s.id == sessionId).firstOrNull;
    }
    if (match == null) return;
    nav.popUntil((r) => r.isFirst);
    await nav.push(
      MaterialPageRoute<void>(
        builder: (_) => SessionScreen(summary: match!),
      ),
    );
  }

  Future<void> _onReminder(String action) async {
    widget.client.resume();
    if (widget.client.phase == Phase.online) {
      await _runAction(action);
    } else {
      _pendingAction = action;
    }
  }

  Future<void> _onLink(String raw) async {
    _dismissSplash();
    final uri = Uri.tryParse(raw);
    if (uri != null &&
        uri.scheme == 'nomi-phone' &&
        (uri.host == 'needs-you' || uri.host == 'open')) {
      await _onReminder(uri.host);
      return;
    }
    if (tryPairLink(raw) == null) return;
    final c = widget.client;
    if (c.phase == Phase.loading) {
      _pendingLink = raw;
      return;
    }
    if (c.phase == Phase.unpaired) {
      _nav.currentState?.popUntil((r) => r.isFirst);
      final st = _pair.currentState;
      if (st != null) {
        await st.pairWith(raw);
      } else {
        _pendingLink = raw;
      }
      return;
    }
    final ctx = _nav.currentContext;
    if (ctx == null) return;
    final s = S.of(ctx);
    final ok = await showDialog<bool>(
      context: ctx,
      builder: (context) => AlertDialog(
        title: Text(s.replaceTitle),
        content: Text(s.replaceBody),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(s.cancel),
          ),
          TextButton(
            key: const Key('confirm-replace'),
            onPressed: () => Navigator.pop(context, true),
            child: Text(s.confirm),
          ),
        ],
      ),
    );
    if (ok != true) return;
    _nav.currentState?.popUntil((r) => r.isFirst);
    final link = tryPairLink(raw);
    if (link != null) await c.pair(link);
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.client;
    final Widget home = switch (c.phase) {
      Phase.loading => const WarmBackground(child: SizedBox.expand()),
      Phase.unpaired => PairScreen(key: _pair),
      _ => const HomeShell(key: Key('sessions-home')),
    };
    return AppScope(
      client: c,
      prefs: widget.prefs,
      scanner: widget.scanner ?? (_) => const ScanScreen(),
      onLink: _onLink,
      showMascot: widget.prefs.showMascot,
      child: MaterialApp(
        navigatorKey: _nav,
        scaffoldMessengerKey: _messenger,
        title: 'Nomi',
        debugShowCheckedModeBanner: false,
        theme: buildTheme(Brightness.light),
        darkTheme: buildTheme(Brightness.dark),
        themeMode: widget.prefs.materialThemeMode,
        locale: widget.prefs.locale,
        supportedLocales: S.supported,
        localizationsDelegates: GlobalMaterialLocalizations.delegates,
        localeResolutionCallback: (l, supported) =>
            l != null && l.languageCode == 'zh'
            ? const Locale('zh')
            : const Locale('en'),
        home: _showSplash
            ? Stack(
                fit: StackFit.expand,
                children: [
                  home,
                  LaunchSplash(onFinished: _dismissSplash),
                ],
              )
            : home,
      ),
    );
  }
}
