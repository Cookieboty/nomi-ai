import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/signal.dart';
import '../platform/live_activity.dart';
import '../platform/speech.dart';
import 'prefs.dart';

/// Hands the client and prefs down the tree.
class AppScope extends InheritedWidget {
  const AppScope({
    super.key,
    required this.client,
    required this.prefs,
    required this.scanner,
    this.onLink,
    this.liveActivity,
    this.speech,
    this.showMascot = false,
    required super.child,
  });
  final NomiClient client;
  final Prefs prefs;

  /// Builds the QR scanner page; tests swap in a fake because the camera plugin has no test host.
  final WidgetBuilder scanner;

  /// The app's pairing-link handler (asks before replacing a paired computer).
  final Future<void> Function(String raw)? onLink;

  final LiveActivityController? liveActivity;
  final SpeechInputController? speech;

  /// Mirrors [Prefs.showMascot] so pages that draw the character rebuild when it flips.
  final bool showMascot;

  static AppScope of(BuildContext context) => context.dependOnInheritedWidgetOfExactType<AppScope>()!;

  @override
  bool updateShouldNotify(AppScope old) =>
      client != old.client ||
      prefs != old.prefs ||
      showMascot != old.showMascot ||
      liveActivity != old.liveActivity ||
      speech != old.speech;
}

/// Whether to draw the Nomi character (the welcome page ignores this and always shows it).
bool mascotOn(BuildContext context) => context.dependOnInheritedWidgetOfExactType<AppScope>()?.showMascot ?? false;

/// Rebuilds when a core [Signal] fires.
class SignalBuilder extends StatefulWidget {
  const SignalBuilder({super.key, required this.signal, required this.builder});
  final Signal signal;
  final WidgetBuilder builder;
  @override
  State<SignalBuilder> createState() => _SignalBuilderState();
}

class _SignalBuilderState extends State<SignalBuilder> {
  @override
  void initState() {
    super.initState();
    widget.signal.listen(_on);
  }

  @override
  void didUpdateWidget(SignalBuilder old) {
    super.didUpdateWidget(old);
    if (old.signal != widget.signal) {
      old.signal.unlisten(_on);
      widget.signal.listen(_on);
    }
  }

  @override
  void dispose() {
    widget.signal.unlisten(_on);
    super.dispose();
  }

  void _on() {
    if (mounted) setState(() {});
  }

  @override
  Widget build(BuildContext context) => widget.builder(context);
}
