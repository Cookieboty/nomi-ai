import 'dart:async';

import 'package:material_ui/material_ui.dart';

import 'theme.dart';
import 'widgets.dart';

/// Official cream / ink plate from docs/BRAND.md. Not the in-app theme background.
abstract final class BrandPlate {
  static const cream = Color(0xFFFCEFE1);
  static const ink = Color(0xFF33291F);
}

/// Official still used on the launch splash. Transparent cutout of
/// `docs/brand/reference/nomi-clean-halfbody.jpg` (see scripts/brand/build-mobile-splash.py).
abstract final class BrandArt {
  static const halfbody = 'assets/brand/nomi-halfbody.webp';
}

/// Timing for the cold-start splash. Brief on purpose; not an intro film.
abstract final class LaunchTiming {
  /// Character and wordmark reveal; matches [Motion.slow].
  static const reveal = Duration(milliseconds: 520);
  static const hold = Duration(milliseconds: 720);
  static const fadeOut = Duration(milliseconds: 280);
  static const reduceHold = Duration(milliseconds: 400);
  static const total = Duration(milliseconds: 1520);
}

/// One frame of the official launch lockup.
///
/// [reveal] 0 is the native first frame (brand plate + centered mark).
/// 1 is the settled character + official English wordmark.
class LaunchSplashView extends StatelessWidget {
  const LaunchSplashView({
    super.key,
    this.reveal = 1,
    this.fade = 1,
    this.brightness,
  });

  final double reveal;
  final double fade;

  /// When set, pins the official cream or ink plate; otherwise follows the theme.
  final Brightness? brightness;

  @override
  Widget build(BuildContext context) {
    final dark =
        (brightness ?? Theme.of(context).brightness) == Brightness.dark;
    final plate = dark ? BrandPlate.ink : BrandPlate.cream;
    final t = reveal.clamp(0.0, 1.0);
    final charT = Motion.fluid.transform(
      const Interval(0.0, 0.72).transform(t),
    );
    final wordT = Motion.fluid.transform(
      const Interval(0.28, 1.0).transform(t),
    );
    final markT =
        1.0 - Motion.fluid.transform(const Interval(0.16, 0.55).transform(t));
    final slide = 28.0 * (1.0 - charT);

    return IgnorePointer(
      child: Opacity(
        opacity: fade.clamp(0.0, 1.0),
        child: ColoredBox(
          key: const Key('launch-plate'),
          color: plate,
          child: Stack(
            fit: StackFit.expand,
            children: [
              Align(
                alignment: const Alignment(0, -0.12),
                child: Opacity(
                  opacity: charT,
                  child: Transform.translate(
                    offset: Offset(0, slide),
                    child: FractionallySizedBox(
                      heightFactor: 0.58,
                      child: Image.asset(
                        BrandArt.halfbody,
                        key: const Key('launch-character'),
                        fit: BoxFit.contain,
                        alignment: Alignment.bottomCenter,
                        excludeFromSemantics: true,
                        filterQuality: FilterQuality.medium,
                      ),
                    ),
                  ),
                ),
              ),
              // Centered mark matches the native Android / iOS launch screen.
              Align(
                child: Opacity(
                  opacity: markT,
                  child: NomiMark(
                    key: const Key('launch-mark'),
                    size: 96,
                    onDark: dark,
                  ),
                ),
              ),
              Align(
                alignment: Alignment.bottomCenter,
                child: SafeArea(
                  child: Padding(
                    padding: const EdgeInsets.only(bottom: 36),
                    child: Opacity(
                      opacity: wordT,
                      child: const NomiLogo(
                        key: Key('launch-wordmark'),
                        height: 32,
                      ),
                    ),
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// Plays the cold-start splash, then calls [onFinished]. Reduce motion shows
/// the settled lockup with no motion, then cuts away after a short hold.
class LaunchSplash extends StatefulWidget {
  const LaunchSplash({super.key, required this.onFinished});
  final VoidCallback onFinished;

  @override
  State<LaunchSplash> createState() => LaunchSplashState();
}

class LaunchSplashState extends State<LaunchSplash>
    with SingleTickerProviderStateMixin {
  late final AnimationController _anim;
  Timer? _hold;
  bool _done = false;

  static final double _revealEnd =
      LaunchTiming.reveal.inMilliseconds / LaunchTiming.total.inMilliseconds;
  static final double _fadeStart =
      (LaunchTiming.reveal.inMilliseconds + LaunchTiming.hold.inMilliseconds) /
      LaunchTiming.total.inMilliseconds;

  /// Drop the splash immediately (deep link, dispose). No exit motion.
  void finishNow() {
    if (_done) return;
    _done = true;
    _hold?.cancel();
    _anim.stop();
    widget.onFinished();
  }

  @override
  void initState() {
    super.initState();
    _anim = AnimationController(vsync: this, duration: LaunchTiming.total);
    _anim.addStatusListener((status) {
      if (status == AnimationStatus.completed) finishNow();
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted || _done) return;
      if (MediaQuery.disableAnimationsOf(context)) {
        _hold = Timer(LaunchTiming.reduceHold, finishNow);
        return;
      }
      _anim.forward();
    });
  }

  @override
  void dispose() {
    _hold?.cancel();
    _anim.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final reduce = MediaQuery.disableAnimationsOf(context);
    return AnimatedBuilder(
      animation: _anim,
      builder: (context, _) {
        final v = _anim.value;
        final reveal = reduce ? 1.0 : (v / _revealEnd).clamp(0.0, 1.0);
        final fade = reduce
            ? 1.0
            : (v <= _fadeStart
                  ? 1.0
                  : 1.0 - (v - _fadeStart) / (1.0 - _fadeStart));
        return LaunchSplashView(
          key: const Key('launch-splash'),
          reveal: reveal,
          fade: fade,
        );
      },
    );
  }
}
