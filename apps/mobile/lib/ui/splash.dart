import 'dart:async';
import 'dart:math' as math;

import 'package:flutter_svg/flutter_svg.dart';
import 'package:material_ui/material_ui.dart';

import 'strings.dart';
import 'theme.dart';

/// Official cream / ink plate from docs/BRAND.md.
abstract final class BrandPlate {
  static const cream = Color(0xFFFCEFE1);
  static const ink = Color(0xFF33291F);
  static const sparkle = Color(0xFFFB9466);
}

/// Timing for the cold-start pure-vector brand splash (~860ms total).
abstract final class LaunchTiming {
  static const reveal = Duration(milliseconds: 480);
  static const hold = Duration(milliseconds: 160);
  static const fadeOut = Duration(milliseconds: 220);
  static const reduceHold = Duration(milliseconds: 320);
  static const total = Duration(milliseconds: 860);
}

/// One frame of the pure-vector launch lockup.
///
/// [reveal] 0 matches the native first frame (brand plate + centered 88pt mark).
/// [reveal] 1 settles the mark at 72pt slightly above center with a soft radial aura,
/// a crisp sparkle bloom, and the official "Nomi" letters locked below it.
/// [fade] transitions both the plate toward the app canvas and the lockup out cleanly.
class LaunchSplashView extends StatelessWidget {
  const LaunchSplashView({
    super.key,
    this.reveal = 1,
    this.fade = 1,
    this.brightness,
    this.onSkip,
    this.skipLabel,
  });

  final double reveal;
  final double fade;
  final Brightness? brightness;
  final VoidCallback? onSkip;
  final String? skipLabel;

  @override
  Widget build(BuildContext context) {
    final dark = (brightness ?? Theme.of(context).brightness) == Brightness.dark;
    final basePlate = dark ? BrandPlate.ink : BrandPlate.cream;
    final appBg = context.colors.bg;
    final f = Curves.easeOutCubic.transform(fade.clamp(0.0, 1.0));
    final plate = Color.lerp(appBg, basePlate, f)!;

    final t = reveal.clamp(0.0, 1.0);
    final lockT = Motion.fluid.transform(const Interval(0.0, 0.78).transform(t));
    final wordT = Motion.fluid.transform(const Interval(0.28, 0.92).transform(t));
    final skip = onSkip != null && (skipLabel ?? '').isNotEmpty;

    // Sparkle gently dips then blooms into its settled position at reveal == 1.
    final double sparkleScale;
    final double sparkleAngle;
    if (t <= 0 || t >= 1) {
      sparkleScale = 1.0;
      sparkleAngle = 0.0;
    } else if (t < 0.28) {
      final p = t / 0.28;
      sparkleScale = 1.0 - 0.14 * math.sin(p * math.pi / 2);
      sparkleAngle = -0.18 * p;
    } else {
      final p = ((t - 0.28) / 0.56).clamp(0.0, 1.0);
      final s = Motion.spring.transform(p);
      sparkleScale = 0.86 + 0.14 * s;
      sparkleAngle = -0.18 * (1.0 - s);
    }

    final markSize = 88.0 - 16.0 * lockT;
    final markLift = -18.0 * lockT;
    final exitScale = 1.0 + 0.03 * (1.0 - f);

    return Opacity(
      opacity: f,
      child: ColoredBox(
        key: const Key('launch-plate'),
        color: plate,
        child: Stack(
          fit: StackFit.expand,
          children: [
            IgnorePointer(
              child: Center(
                child: Transform.scale(
                  scale: exitScale,
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Transform.translate(
                        offset: Offset(0, markLift),
                        child: Stack(
                          alignment: Alignment.center,
                          clipBehavior: Clip.none,
                          children: [
                            Opacity(
                              opacity: (lockT * 0.85).clamp(0.0, 1.0),
                              child: Container(
                                width: markSize * 2.2,
                                height: markSize * 2.2,
                                decoration: BoxDecoration(
                                  shape: BoxShape.circle,
                                  gradient: RadialGradient(
                                    colors: [
                                      BrandPlate.sparkle.withValues(alpha: dark ? 0.18 : 0.24),
                                      BrandPlate.sparkle.withValues(alpha: 0),
                                    ],
                                  ),
                                ),
                              ),
                            ),
                            _AnimatedNomiMark(
                              key: const Key('launch-mark'),
                              size: markSize,
                              onDark: dark,
                              sparkleScale: sparkleScale,
                              sparkleAngle: sparkleAngle,
                            ),
                          ],
                        ),
                      ),
                      const SizedBox(height: Space.x3),
                      Opacity(
                        opacity: wordT,
                        child: Transform.translate(
                          offset: Offset(0, 10.0 * (1.0 - wordT)),
                          child: SvgPicture.string(
                            dark ? _nomiLettersLightSvg : _nomiLettersSvg,
                            key: const Key('launch-wordmark'),
                            height: 26,
                            width: 26 * 326 / 116,
                            excludeFromSemantics: true,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
            if (skip)
              Positioned.fill(
                child: SafeArea(
                  child: Align(
                    alignment: Alignment.topRight,
                    child: Padding(
                      padding: const EdgeInsets.fromLTRB(0, Space.x2, Space.page, 0),
                      child: _LaunchSkipButton(
                        label: skipLabel!,
                        dark: dark,
                        onTap: onSkip!,
                      ),
                    ),
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

/// Official Nomi mark assembled from the base flowing N + independently animated sparkle
/// positioned at its exact canonical coordinates (center (200, 60) in a 256x256 box).
class _AnimatedNomiMark extends StatelessWidget {
  const _AnimatedNomiMark({
    super.key,
    required this.size,
    required this.onDark,
    required this.sparkleScale,
    required this.sparkleAngle,
  });

  final double size;
  final bool onDark;
  final double sparkleScale;
  final double sparkleAngle;

  @override
  Widget build(BuildContext context) {
    final sparkleBox = size * 64 / 256;
    final left = size * (200 - 32) / 256;
    final top = size * (60 - 32) / 256;
    return SizedBox(
      width: size,
      height: size,
      child: Stack(
        clipBehavior: Clip.none,
        children: [
          SvgPicture.string(
            onDark ? _nomiMarkBaseLightSvg : _nomiMarkBaseSvg,
            width: size,
            height: size,
            excludeFromSemantics: true,
          ),
          Positioned(
            left: left,
            top: top,
            width: sparkleBox,
            height: sparkleBox,
            child: Transform.rotate(
              angle: sparkleAngle,
              child: Transform.scale(
                scale: sparkleScale,
                child: SvgPicture.string(
                  _nomiSparkleSvg,
                  width: sparkleBox,
                  height: sparkleBox,
                  excludeFromSemantics: true,
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// Restrained translucent pill control on the brand plate.
class _LaunchSkipButton extends StatefulWidget {
  const _LaunchSkipButton({
    required this.label,
    required this.dark,
    required this.onTap,
  });
  final String label;
  final bool dark;
  final VoidCallback onTap;

  @override
  State<_LaunchSkipButton> createState() => _LaunchSkipButtonState();
}

class _LaunchSkipButtonState extends State<_LaunchSkipButton> {
  bool _down = false;

  @override
  Widget build(BuildContext context) {
    final reduce = MediaQuery.disableAnimationsOf(context);
    final fg = widget.dark ? BrandPlate.cream : BrandPlate.ink;
    return Semantics(
      button: true,
      label: widget.label,
      child: Listener(
        onPointerDown: (_) => setState(() => _down = true),
        onPointerUp: (_) => setState(() => _down = false),
        onPointerCancel: (_) => setState(() => _down = false),
        child: GestureDetector(
          behavior: HitTestBehavior.opaque,
          onTap: widget.onTap,
          child: AnimatedScale(
            scale: !reduce && _down ? Motion.pressScale : 1,
            duration: Motion.of(context, _down ? Motion.press : Motion.fast),
            curve: _down ? Motion.pressCurve : Motion.spring,
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: Space.x3, vertical: Space.x1_5),
              decoration: BoxDecoration(
                color: fg.withValues(alpha: 0.06),
                borderRadius: BorderRadius.circular(Radii.pill),
                border: Border.all(color: fg.withValues(alpha: 0.16), width: 0.75),
              ),
              child: Text(
                widget.label,
                key: const Key('launch-skip'),
                style: context.type.footnote.copyWith(
                  color: fg,
                  fontWeight: FontWeight.w600,
                  height: 1.25,
                  leadingDistribution: TextLeadingDistribution.proportional,
                  decoration: TextDecoration.none,
                ),
              ),
            ),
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

class LaunchSplashState extends State<LaunchSplash> with SingleTickerProviderStateMixin {
  late final AnimationController _anim;
  Timer? _hold;
  bool _done = false;

  static final double _revealEnd =
      LaunchTiming.reveal.inMilliseconds / LaunchTiming.total.inMilliseconds;
  static final double _fadeStart =
      (LaunchTiming.reveal.inMilliseconds + LaunchTiming.hold.inMilliseconds) /
      LaunchTiming.total.inMilliseconds;

  /// Drop the splash immediately (skip, deep link, dispose). No exit motion.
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
            : (v <= _fadeStart ? 1.0 : 1.0 - (v - _fadeStart) / (1.0 - _fadeStart));
        return LaunchSplashView(
          key: const Key('launch-splash'),
          reveal: reveal,
          fade: fade,
          onSkip: finishNow,
          skipLabel: S.of(context).skip,
        );
      },
    );
  }
}

// Derived from brand_svgs.dart (kept private here so the generated brand_svgs.dart stays untouched).
const _nomiMarkBaseSvg =
    r'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 256 256" role="img" aria-label="Nomi"><path d="M84 104 C96 96 112 104 120 128 C128 154 138 188 156 196" fill="none" stroke="#F7A67C" stroke-width="30" stroke-linecap="round"/><path d="M48 200 C48 120 64 70 100 70 C140 70 142 196 180 196 C204 196 214 176 214 150" fill="none" stroke="#33291F" stroke-width="40" stroke-linecap="round" stroke-linejoin="round"/></svg>''';

const _nomiMarkBaseLightSvg =
    r'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 256 256" role="img" aria-label="Nomi"><path d="M84 104 C96 96 112 104 120 128 C128 154 138 188 156 196" fill="none" stroke="#F7A67C" stroke-width="30" stroke-linecap="round"/><path d="M48 200 C48 120 64 70 100 70 C140 70 142 196 180 196 C204 196 214 176 214 150" fill="none" stroke="#FFF6EC" stroke-width="40" stroke-linecap="round" stroke-linejoin="round"/></svg>''';

const _nomiSparkleSvg =
    r'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="168 28 64 64" role="img" aria-label="Nomi sparkle"><path d="M200 30 C203 50 210 57 230 60 C210 63 203 70 200 90 C197 70 190 63 170 60 C190 57 197 50 200 30 Z" fill="#FB9466"/></svg>''';

const _nomiLettersSvg =
    r'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="268 72 326 116" role="img" aria-label="Nomi"><path d="M288.084 177.056Q284.256 177.056 282.21 174.94400000000002Q280.164 172.832 280.164 168.872V90.332Q280.164 86.24 282.21 84.062Q284.256 81.884 287.556 81.884Q290.592 81.884 292.11 83.006Q293.628 84.128 295.74 86.768L346.296 152.372H342.86400000000003V89.93599999999999Q342.86400000000003 86.10799999999999 344.91 83.996Q346.956 81.884 350.784 81.884Q354.612 81.884 356.592 83.996Q358.572 86.10799999999999 358.572 89.93599999999999V169.136Q358.572 172.832 356.724 174.94400000000002Q354.876 177.056 351.70799999999997 177.056Q348.672 177.056 346.89 175.868Q345.108 174.68 342.996 172.04L292.572 106.43599999999999H295.872V168.872Q295.872 172.832 293.892 174.94400000000002Q291.912 177.056 288.084 177.056Z" fill="#33291F"/><path d="M404.752 177.32Q394.71999999999997 177.32 387.328 173.228Q379.936 169.136 375.844 161.546Q371.752 153.956 371.752 143.66Q371.752 135.872 374.062 129.734Q376.372 123.596 380.728 119.174Q385.084 114.752 391.156 112.442Q397.228 110.13199999999999 404.752 110.13199999999999Q414.784 110.13199999999999 422.176 114.22399999999999Q429.568 118.316 433.65999999999997 125.84Q437.752 133.364 437.752 143.66Q437.752 151.448 435.442 157.652Q433.132 163.856 428.776 168.278Q424.42 172.7 418.348 175.01Q412.276 177.32 404.752 177.32ZM404.752 164.78Q409.63599999999997 164.78 413.332 162.404Q417.028 160.028 419.074 155.34199999999998Q421.12 150.656 421.12 143.66Q421.12 133.1 416.632 127.886Q412.144 122.672 404.752 122.672Q399.868 122.672 396.172 124.982Q392.476 127.292 390.43 131.978Q388.384 136.664 388.384 143.66Q388.384 154.088 392.872 159.434Q397.36 164.78 404.752 164.78Z" fill="#33291F"/><path d="M457.79600000000005 177.056Q453.836 177.056 451.72400000000005 174.878Q449.612 172.7 449.612 168.608V118.71199999999999Q449.612 114.62 451.72400000000005 112.50800000000001Q453.836 110.396 457.66400000000004 110.396Q461.492 110.396 463.60400000000004 112.50800000000001Q465.716 114.62 465.716 118.71199999999999V128.348L464.264 124.388Q466.90400000000005 117.788 472.44800000000004 113.96Q477.992 110.13199999999999 485.648 110.13199999999999Q493.43600000000004 110.13199999999999 498.452 113.828Q503.468 117.524 505.44800000000004 125.18H503.6Q506.24 118.184 512.312 114.15799999999999Q518.384 110.13199999999999 526.3040000000001 110.13199999999999Q533.696 110.13199999999999 538.514 113.036Q543.332 115.94 545.7080000000001 121.814Q548.0840000000001 127.68799999999999 548.0840000000001 136.664V168.608Q548.0840000000001 172.7 545.9060000000001 174.878Q543.7280000000001 177.056 539.768 177.056Q535.808 177.056 533.696 174.878Q531.5840000000001 172.7 531.5840000000001 168.608V137.324Q531.5840000000001 129.932 529.142 126.5Q526.7 123.068 520.892 123.068Q514.424 123.068 510.728 127.62199999999999Q507.03200000000004 132.176 507.03200000000004 140.228V168.608Q507.03200000000004 172.7 504.9200000000001 174.878Q502.80800000000005 177.056 498.848 177.056Q494.88800000000003 177.056 492.71000000000004 174.878Q490.53200000000004 172.7 490.53200000000004 168.608V137.324Q490.53200000000004 129.932 488.09000000000003 126.5Q485.648 123.068 479.97200000000004 123.068Q473.504 123.068 469.808 127.62199999999999Q466.112 132.176 466.112 140.228V168.608Q466.112 177.056 457.79600000000005 177.056Z" fill="#33291F"/><path d="M571.296 176.924Q567.336 176.924 565.224 174.548Q563.1120000000001 172.172 563.1120000000001 167.948V119.50399999999999Q563.1120000000001 115.148 565.224 112.838Q567.336 110.52799999999999 571.296 110.52799999999999Q575.2560000000001 110.52799999999999 577.4340000000001 112.838Q579.6120000000001 115.148 579.6120000000001 119.50399999999999V167.948Q579.6120000000001 172.172 577.5 174.548Q575.388 176.924 571.296 176.924ZM571.296 98.252Q566.676 98.252 564.1020000000001 95.942Q561.528 93.63199999999999 561.528 89.53999999999999Q561.528 85.316 564.1020000000001 83.072Q566.676 80.82799999999999 571.296 80.82799999999999Q576.048 80.82799999999999 578.556 83.072Q581.0640000000001 85.316 581.0640000000001 89.53999999999999Q581.0640000000001 93.63199999999999 578.556 95.942Q576.048 98.252 571.296 98.252Z" fill="#33291F"/></svg>''';

const _nomiLettersLightSvg =
    r'''<svg xmlns="http://www.w3.org/2000/svg" viewBox="268 72 326 116" role="img" aria-label="Nomi"><path d="M288.084 177.056Q284.256 177.056 282.21 174.94400000000002Q280.164 172.832 280.164 168.872V90.332Q280.164 86.24 282.21 84.062Q284.256 81.884 287.556 81.884Q290.592 81.884 292.11 83.006Q293.628 84.128 295.74 86.768L346.296 152.372H342.86400000000003V89.93599999999999Q342.86400000000003 86.10799999999999 344.91 83.996Q346.956 81.884 350.784 81.884Q354.612 81.884 356.592 83.996Q358.572 86.10799999999999 358.572 89.93599999999999V169.136Q358.572 172.832 356.724 174.94400000000002Q354.876 177.056 351.70799999999997 177.056Q348.672 177.056 346.89 175.868Q345.108 174.68 342.996 172.04L292.572 106.43599999999999H295.872V168.872Q295.872 172.832 293.892 174.94400000000002Q291.912 177.056 288.084 177.056Z" fill="#FFF6EC"/><path d="M404.752 177.32Q394.71999999999997 177.32 387.328 173.228Q379.936 169.136 375.844 161.546Q371.752 153.956 371.752 143.66Q371.752 135.872 374.062 129.734Q376.372 123.596 380.728 119.174Q385.084 114.752 391.156 112.442Q397.228 110.13199999999999 404.752 110.13199999999999Q414.784 110.13199999999999 422.176 114.22399999999999Q429.568 118.316 433.65999999999997 125.84Q437.752 133.364 437.752 143.66Q437.752 151.448 435.442 157.652Q433.132 163.856 428.776 168.278Q424.42 172.7 418.348 175.01Q412.276 177.32 404.752 177.32ZM404.752 164.78Q409.63599999999997 164.78 413.332 162.404Q417.028 160.028 419.074 155.34199999999998Q421.12 150.656 421.12 143.66Q421.12 133.1 416.632 127.886Q412.144 122.672 404.752 122.672Q399.868 122.672 396.172 124.982Q392.476 127.292 390.43 131.978Q388.384 136.664 388.384 143.66Q388.384 154.088 392.872 159.434Q397.36 164.78 404.752 164.78Z" fill="#FFF6EC"/><path d="M457.79600000000005 177.056Q453.836 177.056 451.72400000000005 174.878Q449.612 172.7 449.612 168.608V118.71199999999999Q449.612 114.62 451.72400000000005 112.50800000000001Q453.836 110.396 457.66400000000004 110.396Q461.492 110.396 463.60400000000004 112.50800000000001Q465.716 114.62 465.716 118.71199999999999V128.348L464.264 124.388Q466.90400000000005 117.788 472.44800000000004 113.96Q477.992 110.13199999999999 485.648 110.13199999999999Q493.43600000000004 110.13199999999999 498.452 113.828Q503.468 117.524 505.44800000000004 125.18H503.6Q506.24 118.184 512.312 114.15799999999999Q518.384 110.13199999999999 526.3040000000001 110.13199999999999Q533.696 110.13199999999999 538.514 113.036Q543.332 115.94 545.7080000000001 121.814Q548.0840000000001 127.68799999999999 548.0840000000001 136.664V168.608Q548.0840000000001 172.7 545.9060000000001 174.878Q543.7280000000001 177.056 539.768 177.056Q535.808 177.056 533.696 174.878Q531.5840000000001 172.7 531.5840000000001 168.608V137.324Q531.5840000000001 129.932 529.142 126.5Q526.7 123.068 520.892 123.068Q514.424 123.068 510.728 127.62199999999999Q507.03200000000004 132.176 507.03200000000004 140.228V168.608Q507.03200000000004 172.7 504.9200000000001 174.878Q502.80800000000005 177.056 498.848 177.056Q494.88800000000003 177.056 492.71000000000004 174.878Q490.53200000000004 172.7 490.53200000000004 168.608V137.324Q490.53200000000004 129.932 488.09000000000003 126.5Q485.648 123.068 479.97200000000004 123.068Q473.504 123.068 469.808 127.62199999999999Q466.112 132.176 466.112 140.228V168.608Q466.112 177.056 457.79600000000005 177.056Z" fill="#FFF6EC"/><path d="M571.296 176.924Q567.336 176.924 565.224 174.548Q563.1120000000001 172.172 563.1120000000001 167.948V119.50399999999999Q563.1120000000001 115.148 565.224 112.838Q567.336 110.52799999999999 571.296 110.52799999999999Q575.2560000000001 110.52799999999999 577.4340000000001 112.838Q579.6120000000001 115.148 579.6120000000001 119.50399999999999V167.948Q579.6120000000001 172.172 577.5 174.548Q575.388 176.924 571.296 176.924ZM571.296 98.252Q566.676 98.252 564.1020000000001 95.942Q561.528 93.63199999999999 561.528 89.53999999999999Q561.528 85.316 564.1020000000001 83.072Q566.676 80.82799999999999 571.296 80.82799999999999Q576.048 80.82799999999999 578.556 83.072Q581.0640000000001 85.316 581.0640000000001 89.53999999999999Q581.0640000000001 93.63199999999999 578.556 95.942Q576.048 98.252 571.296 98.252Z" fill="#FFF6EC"/></svg>''';
