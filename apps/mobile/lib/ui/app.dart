import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'format.dart';
import 'pair_screen.dart';
import 'prefs.dart';
import 'scan_screen.dart';
import 'scope.dart';
import 'home_screen.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// The whole app: welcome + pairing when there is no credential, the four-tab home otherwise. Deep links arrive on [links].
class NomiApp extends StatefulWidget {
  const NomiApp({super.key, required this.client, required this.prefs, this.links, this.scanner});
  final NomiClient client;
  final Prefs prefs;
  final Stream<Uri>? links;
  final WidgetBuilder? scanner;
  @override
  State<NomiApp> createState() => _NomiAppState();
}

class _NomiAppState extends State<NomiApp> {
  final _nav = GlobalKey<NavigatorState>();
  final _pair = GlobalKey<PairScreenState>();
  StreamSubscription<Uri>? _links;
  AppLifecycleListener? _life;
  String? _pendingLink;

  @override
  void initState() {
    super.initState();
    widget.prefs.changed.listen(_rebuild);
    widget.client.changed.listen(_onClient);
    _links = widget.links?.listen((u) => _onLink(u.toString()));
    // Coming back to the foreground reconnects right away instead of waiting out the backoff.
    _life = AppLifecycleListener(onResume: widget.client.resume);
  }

  @override
  void dispose() {
    widget.prefs.changed.unlisten(_rebuild);
    widget.client.changed.unlisten(_onClient);
    _links?.cancel();
    _life?.dispose();
    super.dispose();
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
    if (k == 1 && _pendingLink != null) {
      final l = _pendingLink!;
      _pendingLink = null;
      WidgetsBinding.instance.addPostFrameCallback((_) => _pair.currentState?.pairWith(l));
    }
  }

  Future<void> _onLink(String raw) async {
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
          TextButton(onPressed: () => Navigator.pop(context, false), child: Text(s.cancel)),
          TextButton(
            key: const Key('confirm-replace'),
            onPressed: () => Navigator.pop(context, true),
            child: Text(s.confirm),
          ),
        ],
      ),
    );
    if (ok != true) return;
    _pendingLink = raw;
    _nav.currentState?.popUntil((r) => r.isFirst);
    await c.forget();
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
        title: 'Nomi',
        debugShowCheckedModeBanner: false,
        theme: buildTheme(Brightness.light),
        darkTheme: buildTheme(Brightness.dark),
        themeMode: widget.prefs.materialThemeMode,
        locale: widget.prefs.locale,
        supportedLocales: S.supported,
        localizationsDelegates: GlobalMaterialLocalizations.delegates,
        localeResolutionCallback: (l, supported) =>
            l != null && l.languageCode == 'zh' ? const Locale('zh') : const Locale('en'),
        home: home,
      ),
    );
  }
}
