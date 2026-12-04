import 'dart:async';
import 'dart:math' as math;

import 'package:flutter_svg/flutter_svg.dart';
import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'brand_svgs.dart';
import 'icons.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';

// Shared building blocks. Everything reads tokens from theme.dart.

/// Placeholder illustrations cut from the design draft (peach backgrounds, not transparent).
/// They must be replaced with final artwork before release; see apps/mobile/README.md.
abstract final class Art {
  static const hero = 'assets/placeholder/hero.png';
  static const homeMascot = 'assets/placeholder/home_mascot.png';
  static const agentsMascot = 'assets/placeholder/agents_mascot.png';
  static const devicesMascot = 'assets/placeholder/devices_mascot.png';
  static const avatar = 'assets/placeholder/settings_avatar.png';
  static const all = [hero, homeMascot, agentsMascot, devicesMascot, avatar];
}

/// An illustration on its own (baked-in) backdrop, clipped (circle / rounded) and optionally
/// feathered at the edges so it melts into the page instead of showing a box.
class ArtImage extends StatelessWidget {
  const ArtImage(
    this.asset, {
    super.key,
    this.width,
    this.height,
    this.circle = false,
    this.radius,
    this.feather = 0,
    this.fit = BoxFit.cover,
    this.alignment = Alignment.center,
  });
  final String asset;
  final double? width;
  final double? height;
  final bool circle;
  final double? radius;

  /// Fraction of each side that fades to transparent (0 = hard edge).
  final double feather;
  final BoxFit fit;
  final Alignment alignment;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final dark = Theme.of(context).brightness == Brightness.dark;
    final isAvatar = circle || asset == Art.avatar;
    final effectiveFit = isAvatar ? BoxFit.cover : BoxFit.contain;
    final effectiveAlign = isAvatar ? const Alignment(0, -0.58) : Alignment.center;

    Widget img = Container(
      width: width,
      height: height,
      decoration: BoxDecoration(
        shape: circle ? BoxShape.circle : BoxShape.rectangle,
        gradient: RadialGradient(
          center: const Alignment(0, -0.15),
          radius: 0.85,
          colors: dark
              ? [c.accent.withValues(alpha: 0.22), c.surfaceMuted.withValues(alpha: 0.45), Colors.transparent]
              : [BrandColors.cream, c.accentSoft.withValues(alpha: 0.85), Colors.transparent],
          stops: const [0.0, 0.58, 1.0],
        ),
      ),
      child: Image.asset(
        'assets/brand/nomi-halfbody.webp',
        width: width,
        height: height,
        fit: effectiveFit,
        alignment: effectiveAlign,
        filterQuality: FilterQuality.high,
        excludeFromSemantics: true,
      ),
    );
    if (feather > 0) {
      Shader edge(Rect r, Alignment a, Alignment b) => LinearGradient(
        begin: a,
        end: b,
        colors: const [Color(0x00000000), Color(0xFF000000), Color(0xFF000000), Color(0x00000000)],
        stops: [0, feather, 1 - feather, 1],
      ).createShader(r);
      img = ShaderMask(
        blendMode: BlendMode.dstIn,
        shaderCallback: (r) => edge(r, Alignment.topCenter, Alignment.bottomCenter),
        child: ShaderMask(
          blendMode: BlendMode.dstIn,
          shaderCallback: (r) => edge(r, Alignment.centerLeft, Alignment.centerRight),
          child: img,
        ),
      );
    }
    if (circle) return ClipOval(child: img);
    if (radius != null) return ClipRRect(borderRadius: BorderRadius.circular(radius!), child: img);
    return img;
  }
}

/// The official Nomi mark + "Nomi" wordmark (docs/brand), ink on light, cream on dark.
class NomiLogo extends StatelessWidget {
  const NomiLogo({super.key, this.height = 40});
  final double height;
  @override
  Widget build(BuildContext context) {
    final dark = Theme.of(context).brightness == Brightness.dark;
    return SvgPicture.string(
      dark ? nomiWordmarkLightSvg : nomiWordmarkSvg,
      key: const Key('nomi-logo'),
      height: height,
      width: height * 634 / 256,
      excludeFromSemantics: true,
    );
  }
}

/// The official Nomi mark alone (N + sparkle). [onDark] switches to the cream N.
class NomiMark extends StatelessWidget {
  const NomiMark({super.key, this.size = 24, this.onDark = false});
  final double size;
  final bool onDark;
  @override
  Widget build(BuildContext context) =>
      SvgPicture.string(onDark ? nomiMarkLightSvg : nomiMarkSvg, width: size, height: size, excludeFromSemantics: true);
}

/// Round avatar: the character art when "Show Nomi" is on; otherwise the official mark on cream, or
/// [initial] (the phone's first letter) on dark brown when given.
class MeAvatar extends StatelessWidget {
  const MeAvatar({super.key, this.size = Sizes.avatar, this.initial});
  final double size;
  final String? initial;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return Container(
      width: size,
      height: size,
      padding: const EdgeInsets.all(2),
      decoration: BoxDecoration(color: c.surface, shape: BoxShape.circle, boxShadow: c.cardShadow),
      child: mascotOn(context)
          ? ArtImage(Art.avatar, circle: true, width: size, height: size)
          : initial == null
          ? Container(
              key: const Key('avatar-mark'),
              alignment: Alignment.center,
              decoration: const BoxDecoration(color: BrandColors.cream, shape: BoxShape.circle),
              child: NomiMark(size: size * 0.62),
            )
          : Container(
              key: const Key('avatar-initial'),
              alignment: Alignment.center,
              decoration: BoxDecoration(color: c.brand, shape: BoxShape.circle),
              child: Text(
                initial!,
                style: TextStyle(color: c.onBrand, fontSize: size * 0.4, fontWeight: FontWeight.w600, height: 1),
              ),
            ),
    );
  }
}

/// First letter of a name, upper-cased, for [MeAvatar].
String initialOf(String name) {
  final n = name.trim();
  return n.isEmpty ? 'N' : String.fromCharCode(n.runes.first).toUpperCase();
}

/// Long form: "Direct · local network" / "Via relay · end-to-end encrypted".
String routeText(S s, NomiClient c, {bool short = false}) {
  if (c.route == 'relay') return short ? s.routeRelay : s.viaRelay;
  return switch (c.reachability) {
    'tunnel' => short ? s.routeTunnel : s.directTunnel,
    'loopback' => short ? s.routeLoopback : s.directLoopback,
    _ => short ? s.routeLan : s.directLan,
  };
}

/// "Direct · local network" / "Via relay · end-to-end encrypted" / "Offline · retry in 4s".
String statusText(S s, NomiClient c, {DateTime? now}) {
  switch (c.phase) {
    case Phase.loading:
    case Phase.connecting:
    case Phase.unpaired:
      return s.connecting;
    case Phase.online:
      return routeText(s, c);
    case Phase.offline:
      final next = c.nextRetry;
      final left = next == null ? 0 : next.difference(now ?? DateTime.now()).inSeconds + 1;
      return left > 0 ? '${s.offline} · ${s.retryIn(left)}' : s.offline;
  }
}

/// The thin connection line under a title (principle 2): a 6pt dot and one line of footnote
/// text; offline adds an inline "Retry" link. Never a banner, never a modal.
class StatusLine extends StatefulWidget {
  const StatusLine({super.key, this.compact = false});
  final bool compact;
  @override
  State<StatusLine> createState() => _StatusLineState();
}

class _StatusLineState extends State<StatusLine> {
  String _countdown(S s, NomiClient c) {
    final next = c.nextRetry;
    final left = next == null ? 0 : next.difference(DateTime.now()).inSeconds + 1;
    return left > 0 ? s.retryIn(left) : s.offlineShort;
  }

  Timer? _tick;

  @override
  void dispose() {
    _tick?.cancel();
    super.dispose();
  }

  void _sync(NomiClient c) {
    final ticking = c.phase == Phase.offline && c.nextRetry != null;
    if (ticking && _tick == null) {
      _tick = Timer.periodic(const Duration(seconds: 1), (_) {
        if (mounted) setState(() {});
      });
    } else if (!ticking) {
      _tick?.cancel();
      _tick = null;
    }
  }

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return SignalBuilder(
      signal: client.changed,
      builder: (context) {
        _sync(client);
        final phase = client.phase;
        final dot = switch (phase) {
          Phase.online => c.success,
          Phase.offline => c.danger,
          _ => c.textTertiary,
        };
        return Semantics(
          liveRegion: true,
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              if (phase == Phase.connecting || phase == Phase.loading)
                SizedBox(
                  width: 10,
                  height: 10,
                  child: CircularProgressIndicator(strokeWidth: 1.6, color: c.textSecondary),
                )
              else
                Container(
                  width: 6,
                  height: 6,
                  decoration: BoxDecoration(shape: BoxShape.circle, color: dot),
                ),
              const SizedBox(width: 6),
              Flexible(
                child: Text(
                  widget.compact && phase == Phase.offline ? _countdown(s, client) : statusText(s, client),
                  key: const Key('status-line'),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: t.footnote,
                ),
              ),
              if (phase == Phase.offline) ...[
                const SizedBox(width: Space.x2),
                GestureDetector(
                  behavior: HitTestBehavior.opaque,
                  onTap: client.resume,
                  child: Text(
                    s.retryNow,
                    style: t.footnote.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
                  ),
                ),
              ],
            ],
          ),
        );
      },
    );
  }
}

/// A gently pulsing placeholder block.
class Skeleton extends StatefulWidget {
  const Skeleton({super.key, required this.child});
  final Widget child;
  @override
  State<Skeleton> createState() => _SkeletonState();
}

class _SkeletonState extends State<Skeleton> with SingleTickerProviderStateMixin {
  late final _a = AnimationController(vsync: this, duration: const Duration(milliseconds: 1100));

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (MediaQuery.disableAnimationsOf(context)) {
      _a.stop();
      _a.value = 1.0;
    } else if (!_a.isAnimating) {
      _a.repeat(reverse: true);
    }
  }

  @override
  void dispose() {
    _a.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => FadeTransition(
    opacity: Tween(begin: 0.55, end: 1.0).animate(CurvedAnimation(parent: _a, curve: Curves.easeInOut)),
    child: widget.child,
  );
}

class Bone extends StatelessWidget {
  const Bone({super.key, this.width, this.height = 12, this.radius = Radii.xs});
  final double? width;
  final double height;
  final double radius;
  @override
  Widget build(BuildContext context) => Container(
    width: width,
    height: height,
    decoration: BoxDecoration(color: context.colors.skeleton, borderRadius: BorderRadius.circular(radius)),
  );
}

/// Centered empty / error state: a soft icon tile (or a mascot), a title, one line of help,
/// optional action.
class EmptyState extends StatelessWidget {
  const EmptyState({super.key, required this.icon, required this.title, this.body, this.action, this.tone, this.art});
  final NomiIconData icon;
  final String title;
  final String? body;
  final Widget? action;
  final Color? tone;
  final String? art;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Center(
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: Space.x10),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            if (art != null && mascotOn(context))
              Container(
                padding: const EdgeInsets.all(3),
                decoration: BoxDecoration(
                  color: c.surface,
                  shape: BoxShape.circle,
                  border: Border.all(color: c.cardBorder, width: 0.75),
                  boxShadow: c.subtleShadow,
                ),
                child: ArtImage(art!, width: 108, height: 108, circle: true, alignment: const Alignment(0.3, 0)),
              )
            else
              Container(
                width: 56,
                height: 56,
                decoration: BoxDecoration(
                  color: c.surface,
                  borderRadius: BorderRadius.circular(Radii.md),
                  border: Border.all(color: c.cardBorder, width: 0.75),
                  boxShadow: c.subtleShadow,
                ),
                alignment: Alignment.center,
                child: NomiIcon(icon, size: IconSizes.xl, color: tone ?? c.accent),
              ),
            const SizedBox(height: Space.x4),
            Text(title, textAlign: TextAlign.center, style: t.headline),
            if (body != null) ...[
              const SizedBox(height: Space.x2),
              Text(body!, textAlign: TextAlign.center, style: t.subhead),
            ],
            if (action != null) ...[const SizedBox(height: Space.x6), action!],
          ],
        ),
      ),
    );
  }
}

/// Inline notice: soft tinted background, icon, text. Used for errors and the revoked notice.
class Notice extends StatelessWidget {
  const Notice({super.key, required this.text, this.danger = false, this.icon});
  final String text;
  final bool danger;
  final NomiIconData? icon;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final fg = danger ? c.danger : c.accentText;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: Space.x3_5, vertical: Space.x3),
      decoration: BoxDecoration(
        color: danger ? c.dangerSoft : c.accentSoft,
        borderRadius: BorderRadius.circular(Radii.md),
        border: Border.all(
          color: (danger ? c.danger : c.accent).withValues(alpha: 0.16),
          width: 0.75,
        ),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.only(top: 1),
            child: NomiIcon(
              icon ?? (danger ? NomiIconData.alertCircle : NomiIconData.infoCircle),
              size: IconSizes.md,
              color: fg,
            ),
          ),
          const SizedBox(width: Space.x2_5),
          Expanded(
            child: Text(text, style: context.type.callout.copyWith(color: fg)),
          ),
        ],
      ),
    );
  }
}

/// The page background: the desktop's flat bg (#faf9f6 light / #141414 dark). The glow arcs are
/// transparent in both themes and are not painted. The status bar stays transparent over it.
class WarmBackground extends StatelessWidget {
  const WarmBackground({super.key, required this.child});
  final Widget child;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return DecoratedBox(
      decoration: BoxDecoration(gradient: c.page),
      child: c.glow.a == 0 ? child : CustomPaint(painter: _GlowPainter(c.glow), child: child),
    );
  }
}

class _GlowPainter extends CustomPainter {
  _GlowPainter(this.color);
  final Color color;
  @override
  void paint(Canvas canvas, Size s) {
    final p = Paint()
      ..style = PaintingStyle.stroke
      ..strokeCap = StrokeCap.round
      ..color = color
      ..maskFilter = const MaskFilter.blur(BlurStyle.normal, 18);
    // A curved band hugging the top-right corner and a fainter one rising from the left edge.
    p.strokeWidth = s.width * 0.09;
    canvas.drawArc(
      Rect.fromCircle(center: Offset(s.width * 0.98, s.height * 0.02), radius: s.width * 0.6),
      1.62,
      1.45,
      false,
      p,
    );
    p.strokeWidth = s.width * 0.06;
    canvas.drawArc(
      Rect.fromCircle(center: Offset(s.width * 0.02, s.height * 0.8), radius: s.width * 0.55),
      -1.5,
      1.35,
      false,
      p,
    );
  }

  @override
  bool shouldRepaint(_GlowPainter old) => old.color != color;
}

/// A transparent scaffold over [WarmBackground].
class WarmScaffold extends StatelessWidget {
  const WarmScaffold({super.key, required this.body, this.bottom, this.appBar});
  final Widget body;
  final Widget? bottom;
  final PreferredSizeWidget? appBar;
  @override
  Widget build(BuildContext context) => WarmBackground(
    child: Scaffold(backgroundColor: Colors.transparent, appBar: appBar, body: body, bottomNavigationBar: bottom),
  );
}

/// White card: crisp facet hairline border, subtle shadow (or elevated shadow when floating).
class AppCard extends StatelessWidget {
  const AppCard({
    super.key,
    required this.child,
    this.padding = const EdgeInsets.all(Space.x4),
    this.onTap,
    this.radius = Radii.lg,
    this.color,
    this.borderColor,
    this.elevated = false,
  });
  final Widget child;
  final EdgeInsets padding;
  final VoidCallback? onTap;
  final double radius;
  final Color? color;
  final Color? borderColor;
  final bool elevated;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final r = BorderRadius.circular(radius);
    return _PressScale(
      enabled: onTap != null,
      onTap: onTap,
      child: DecoratedBox(
        decoration: BoxDecoration(
          color: color ?? c.surface,
          borderRadius: r,
          border: Border.all(color: borderColor ?? c.cardBorder, width: 0.75),
          boxShadow: elevated ? c.cardShadow : c.subtleShadow,
        ),
        child: Material(
          type: MaterialType.transparency,
          borderRadius: r,
          clipBehavior: Clip.antiAlias,
          child: InkWell(
            onTap: onTap,
            child: Padding(padding: padding, child: child),
          ),
        ),
      ),
    );
  }
}

/// Shared press scale (0.965, design tokens). Kept here so [AppCard] does not import chrome.dart.
class _PressScale extends StatefulWidget {
  const _PressScale({required this.child, this.onTap, this.enabled = true});
  final Widget child;
  final VoidCallback? onTap;
  final bool enabled;
  @override
  State<_PressScale> createState() => _PressScaleState();
}

class _PressScaleState extends State<_PressScale> {
  bool _down = false;
  @override
  Widget build(BuildContext context) {
    final reduce = MediaQuery.disableAnimationsOf(context) || !widget.enabled || widget.onTap == null;
    return Listener(
      onPointerDown: widget.onTap == null || !widget.enabled ? null : (_) => setState(() => _down = true),
      onPointerUp: (_) => setState(() => _down = false),
      onPointerCancel: (_) => setState(() => _down = false),
      child: AnimatedScale(
        scale: !reduce && _down ? Motion.pressScale : 1,
        duration: Motion.of(context, _down ? Motion.press : Motion.fast),
        curve: _down ? Motion.pressCurve : Motion.spring,
        child: widget.child,
      ),
    );
  }
}

/// Page header: optional back button or leading widget, title (+ subtitle), trailing actions.
class PageHeader extends StatelessWidget {
  const PageHeader({
    super.key,
    required this.title,
    this.subtitle,
    this.leading,
    this.actions = const [],
    this.back = false,
    this.large = false,
    this.padded = true,
  });
  final bool padded;
  final String title;
  final Widget? subtitle;
  final Widget? leading;
  final List<Widget> actions;
  final bool back;
  final bool large;
  @override
  Widget build(BuildContext context) {
    final t = context.type;
    return Padding(
      padding: EdgeInsets.fromLTRB(
        back ? Space.x2 : (padded ? Space.page : 0),
        Space.x2,
        padded ? Space.page : 0,
        Space.x2,
      ),
      child: ConstrainedBox(
        constraints: const BoxConstraints(minHeight: 48),
        child: Row(
          children: [
            if (back) ...[
              IconButton(
                key: const Key('page-back'),
                tooltip: S.of(context).back,
                icon: NomiIcon(NomiIconData.arrowLeft, size: IconSizes.lg, color: context.colors.text),
                onPressed: () => Navigator.of(context).maybePop(),
              ),
              const SizedBox(width: Space.x1),
            ],
            if (leading != null) ...[leading!, const SizedBox(width: Space.x3)],
            Expanded(
              child: Column(
                mainAxisAlignment: MainAxisAlignment.center,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(title, maxLines: 1, overflow: TextOverflow.ellipsis, style: large ? t.title : t.headline),
                  if (subtitle != null) ...[const SizedBox(height: 2), subtitle!],
                ],
              ),
            ),
            ...actions,
          ],
        ),
      ),
    );
  }
}

/// A round white icon button with a soft shadow (scan, more, close).
class RoundIconButton extends StatelessWidget {
  const RoundIconButton({super.key, required this.icon, required this.onPressed, this.tooltip, this.size = 38});
  final NomiIconData icon;
  final VoidCallback? onPressed;
  final String? tooltip;
  final double size;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return Tooltip(
      message: tooltip ?? '',
      child: Container(
        width: size,
        height: size,
        decoration: BoxDecoration(
          color: c.surface,
          shape: BoxShape.circle,
          border: Border.all(color: c.cardBorder, width: 0.75),
          boxShadow: c.subtleShadow,
        ),
        child: Material(
          type: MaterialType.transparency,
          shape: const CircleBorder(),
          clipBehavior: Clip.antiAlias,
          child: InkWell(
            onTap: onPressed,
            child: Center(child: NomiIcon(icon, size: IconSizes.md, color: c.text)),
          ),
        ),
      ),
    );
  }
}

/// Scan-to-pair from anywhere: the result goes through the app's link handler, which asks
/// before replacing the current computer.
class ScanButton extends StatelessWidget {
  const ScanButton({super.key, this.size = 36});
  final double size;
  @override
  Widget build(BuildContext context) {
    final scope = AppScope.of(context);
    return RoundIconButton(
      key: const Key('scan-button'),
      icon: NomiIconData.qrcode,
      size: size,
      tooltip: S.of(context).scanCode,
      onPressed: () async {
        final raw = await Navigator.of(context)
            .push<String>(MaterialPageRoute(fullscreenDialog: true, builder: scope.scanner));
        if (raw != null) await scope.onLink?.call(raw);
      },
    );
  }
}

/// Section title with an optional trailing widget ("View all >", "● 1 online").
class SectionHeader extends StatelessWidget {
  const SectionHeader({super.key, required this.title, this.trailing});
  final String title;
  final Widget? trailing;
  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.fromLTRB(Space.x1, 0, Space.x1, Space.x2_5),
    child: Row(
      children: [
        Expanded(child: Text(title, style: context.type.headline)),
        ?trailing,
      ],
    ),
  );
}

/// "View all >" style link.
class LinkText extends StatelessWidget {
  const LinkText({super.key, required this.label, required this.onTap});
  final String label;
  final VoidCallback onTap;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return InkWell(
      onTap: onTap,
      borderRadius: BorderRadius.circular(Radii.pill),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: Space.x1, vertical: Space.x1),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(label, style: context.type.footnote),
            NomiIcon(NomiIconData.chevronRight, size: IconSizes.xs, color: c.textSecondary),
          ],
        ),
      ),
    );
  }
}

/// Small "Coming soon" pill.
class SoonBadge extends StatelessWidget {
  const SoonBadge({super.key});
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: Space.x2, vertical: 2),
      decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.pill)),
      child: Text(S.of(context).comingSoon, style: context.type.caption.copyWith(color: c.textSecondary)),
    );
  }
}

/// A coloured dot (online / error) with optional label.
class Dot extends StatelessWidget {
  const Dot({super.key, required this.color, this.size = 8});
  final Color color;
  final double size;
  @override
  Widget build(BuildContext context) => Container(
    width: size,
    height: size,
    decoration: BoxDecoration(color: color, shape: BoxShape.circle),
  );
}

/// iOS-style grouped section in a white card: small header, rows with inset hairlines, footer.
class GroupedSection extends StatelessWidget {
  const GroupedSection({
    super.key,
    this.header,
    this.footer,
    this.inset = Space.x4,
    this.padded = true,
    required this.children,
  });

  /// Where hairlines start: the text column (past a leading icon), like iOS.
  final double inset;
  final String? header;
  final String? footer;
  final bool padded;
  final List<Widget> children;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final rows = <Widget>[];
    for (var i = 0; i < children.length; i++) {
      if (i > 0) {
        rows.add(
          Padding(
            padding: EdgeInsets.only(left: inset),
            child: Container(height: Sizes.hairline, color: c.separator),
          ),
        );
      }
      rows.add(children[i]);
    }
    return Padding(
      padding: EdgeInsets.fromLTRB(padded ? Space.page : 0, 0, padded ? Space.page : 0, Space.x5),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (header != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(Space.x1, 0, Space.x1, Space.x2),
              child: Text(header!, style: t.footnote.copyWith(fontWeight: FontWeight.w600)),
            ),
          AppCard(
            padding: EdgeInsets.zero,
            child: Column(children: rows),
          ),
          if (footer != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(Space.x1, Space.x2, Space.x1, 0),
              child: Text(footer!, style: t.footnote),
            ),
        ],
      ),
    );
  }
}

/// A row in a [GroupedSection]: an orange line icon in a soft tile, title, value, chevron.
class GroupedRow extends StatelessWidget {
  const GroupedRow({
    super.key,
    required this.title,
    this.icon,
    this.value,
    this.valueWidget,
    this.trailing,
    this.onTap,
    this.destructive = false,
    this.enabled = true,
    this.subtitle,
  });
  final String title;
  final NomiIconData? icon;
  final String? value;
  final Widget? valueWidget;
  final Widget? trailing;
  final VoidCallback? onTap;
  final bool destructive;
  final bool enabled;
  final String? subtitle;

  /// Hairline inset for rows that carry an icon tile.
  static const iconInset = Space.x4 + 32 + Space.x3;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final fg = !enabled ? c.textTertiary : (destructive ? c.danger : c.text);
    return InkWell(
      onTap: enabled ? onTap : null,
      child: ConstrainedBox(
        constraints: const BoxConstraints(minHeight: Sizes.groupedRow + 4),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x3),
          child: Row(
            children: [
              if (icon != null) ...[
                Container(
                  width: 32,
                  height: 32,
                  decoration: BoxDecoration(
                    color: destructive ? c.dangerSoft : c.accentSoft,
                    borderRadius: BorderRadius.circular(Radii.sm),
                  ),
                  alignment: Alignment.center,
                  child: NomiIcon(icon!, size: IconSizes.md, color: !enabled ? c.textTertiary : (destructive ? c.danger : c.accent)),
                ),
                const SizedBox(width: Space.x3),
              ],
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(title, style: t.rowTitle.copyWith(color: fg, height: 1.32)),
                    if (subtitle != null) ...[const SizedBox(height: 2), Text(subtitle!, style: t.footnote)],
                  ],
                ),
              ),
              if (value != null || valueWidget != null) ...[
                const SizedBox(width: Space.x3),
                Flexible(
                  child: Align(
                    alignment: Alignment.centerRight,
                    child:
                        valueWidget ??
                        Text(
                          value!,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: t.callout.copyWith(color: c.textSecondary, height: 1.3),
                        ),
                  ),
                ),
              ],
              if (trailing != null) ...[const SizedBox(width: Space.x2), trailing!],
              if (onTap != null && trailing == null && !destructive && enabled) ...[
                const SizedBox(width: Space.x1),
                NomiIcon(NomiIconData.chevronRight, size: IconSizes.sm, color: c.textTertiary),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// Deep-brown pill (the main action: "Get started →", "Scan to pair"). Shows a spinner while
/// [busy]; [arrow] adds the trailing →.
class PrimaryButton extends StatelessWidget {
  const PrimaryButton({
    super.key,
    required this.label,
    this.icon,
    this.onPressed,
    this.busy = false,
    this.arrow = false,
  });
  final String label;
  final NomiIconData? icon;
  final VoidCallback? onPressed;
  final bool busy;
  final bool arrow;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return SizedBox(
      width: double.infinity,
      child: FilledButton(
        onPressed: busy ? null : onPressed,
        style: busy
            ? FilledButton.styleFrom(disabledBackgroundColor: c.brand, disabledForegroundColor: c.onBrand)
            : null,
        child: AnimatedSwitcher(
          duration: Motion.fast,
          child: busy
              ? SizedBox(
                  key: const ValueKey('busy'),
                  width: IconSizes.md,
                  height: IconSizes.md,
                  child: CircularProgressIndicator(strokeWidth: 2, color: c.onBrand),
                )
              : Row(
                  key: const ValueKey('label'),
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    if (icon != null) ...[NomiIcon(icon!, size: IconSizes.md, color: c.onBrand), const SizedBox(width: Space.x2)],
                    Text(label),
                    if (arrow) ...[
                      const SizedBox(width: Space.x2),
                      NomiIcon(NomiIconData.arrowRight, size: IconSizes.md, color: c.onBrand),
                    ],
                  ],
                ),
        ),
      ),
    );
  }
}

/// Accent pill ("Start syncing", "Approve"), flat like the desktop's primary button.
class GradientButton extends StatelessWidget {
  const GradientButton({
    super.key,
    required this.label,
    this.onPressed,
    this.busy = false,
    this.height = Sizes.button,
    this.icon,
  });
  final String label;
  final VoidCallback? onPressed;
  final bool busy;
  final double height;
  final NomiIconData? icon;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final on = onPressed != null && !busy;
    final r = BorderRadius.circular(Radii.pill);
    return AnimatedOpacity(
      duration: Motion.fast,
      opacity: on || busy ? 1 : 0.45,
      child: Container(
        height: height,
        decoration: BoxDecoration(gradient: c.accentGradient, borderRadius: r, boxShadow: null),
        child: Material(
          type: MaterialType.transparency,
          borderRadius: r,
          clipBehavior: Clip.antiAlias,
          child: InkWell(
            onTap: on ? onPressed : null,
            child: Center(
              child: busy
                  ? SizedBox(
                      width: IconSizes.md,
                      height: IconSizes.md,
                      child: CircularProgressIndicator(strokeWidth: 2, color: c.onAccent),
                    )
                  : Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        if (icon != null) ...[
                          NomiIcon(icon!, size: IconSizes.md, color: c.onAccent),
                          const SizedBox(width: Space.x2),
                        ],
                        Text(label, style: t.label.copyWith(color: c.onAccent)),
                      ],
                    ),
            ),
          ),
        ),
      ),
    );
  }
}

/// Product name for a backend id, plain text.
String backendName(String backend) => switch (backend.toLowerCase()) {
  'claude' => 'Claude Code',
  'codex' => 'Codex',
  'gemini' => 'Gemini',
  'grok' => 'Grok',
  'antigravity' || 'agy' => 'Antigravity',
  'deepseek' || 'dsh' => 'DeepSeek',
  'kimi' => 'Kimi',
  'minimax' => 'MiniMax',
  'opencode' => 'OpenCode',
  'nomi' || 'api' => 'Nomi',
  '' => '',
  _ => backend,
};

/// The same backend → icon mapping as the desktop (packages/ui/src/brand/endpointGlyphs.ts), colour
/// variants where the desktop sidebar uses them. Null for "nomi" / empty (the Nomi mark) and for
/// anything unknown (a generic glyph: no made-up third-party marks).
String? agentBrand(String backend) => switch (backend.toLowerCase()) {
  'claude' => 'claudecode',
  'codex' => 'codex-color',
  'gemini' => 'gemini',
  'grok' => 'grok',
  'antigravity' || 'agy' => 'antigravity',
  'deepseek' || 'dsh' => 'deepseek',
  'kimi' => 'kimi',
  'minimax' => 'minimax',
  _ => null,
};

bool isNomiBackend(String backend) {
  final b = backend.toLowerCase();
  return b.isEmpty || b == 'nomi' || b == 'api';
}

/// 44pt rounded-square agent tile: the agent's product icon (LobeHub, as on the desktop), the Nomi
/// mark for Nomi itself, or a generic glyph; plus an optional status dot.
class AgentIcon extends StatelessWidget {
  const AgentIcon({
    super.key,
    required this.backend,
    required this.fallback,
    this.dot,
    this.dotKey,
    this.size = Sizes.avatar,
  });
  final String backend;
  final NomiIconData fallback;
  final Color? dot;
  final Key? dotKey;
  final double size;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final brand = agentBrand(backend);
    final icon = brand == null ? null : brandIcons[brand];
    final nomi = isNomiBackend(backend);
    final Widget glyph;
    if (icon != null) {
      glyph = SvgPicture.string(
        icon.svg,
        key: Key('agent-brand-$brand'),
        width: size * 0.56,
        height: size * 0.56,
        colorFilter: icon.mono ? ColorFilter.mode(c.text, BlendMode.srcIn) : null,
        excludeFromSemantics: true,
      );
    } else if (nomi) {
      glyph = NomiMark(key: const Key('agent-brand-nomi'), size: size * 0.66);
    } else {
      glyph = NomiIcon(fallback, key: const Key('agent-brand-generic'), size: IconSizes.md, color: c.textSecondary);
    }
    return SizedBox(
      width: size,
      height: size,
      child: Stack(
        clipBehavior: Clip.none,
        children: [
          Container(
            decoration: BoxDecoration(
              color: nomi ? BrandColors.cream : c.surfaceMuted,
              borderRadius: BorderRadius.circular(Radii.sm + 2),
              border: nomi ? null : Border.all(color: c.cardBorder, width: 0.6),
            ),
            alignment: Alignment.center,
            child: glyph,
          ),
          if (dot != null)
            Positioned(
              right: -2,
              bottom: -2,
              child: Container(
                key: dotKey,
                width: 13,
                height: 13,
                decoration: BoxDecoration(color: c.surface, shape: BoxShape.circle),
                alignment: Alignment.center,
                child: Dot(color: dot!, size: 8),
              ),
            ),
        ],
      ),
    );
  }
}

/// The Nomi tile: the official mark on the brand cream square (same as the desktop's Nomi glyph).
class NomiTile extends StatelessWidget {
  const NomiTile({super.key, this.size = Sizes.avatar});
  final double size;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return Container(
      key: const Key('nomi-tile'),
      width: size,
      height: size,
      alignment: Alignment.center,
      decoration: BoxDecoration(
        color: BrandColors.cream,
        borderRadius: BorderRadius.circular(Radii.md),
        boxShadow: [
          BoxShadow(
            color: c.accent.withValues(alpha: 0.22),
            blurRadius: 12,
            spreadRadius: -3,
            offset: const Offset(0, 4),
          ),
        ],
      ),
      child: NomiMark(size: size * 0.66),
    );
  }
}

/// Decorative waveform bars (the "agents at work" card).
class Waveform extends StatelessWidget {
  const Waveform({super.key, this.width = 72, this.height = 28, this.active = true});
  final double width;
  final double height;
  final bool active;
  @override
  Widget build(BuildContext context) => CustomPaint(
    size: Size(width, height),
    painter: _WavePainter(active ? context.colors.accent : context.colors.textTertiary),
  );
}

class _WavePainter extends CustomPainter {
  _WavePainter(this.color);
  final Color color;
  @override
  void paint(Canvas canvas, Size s) {
    const n = 12;
    final gap = s.width / n;
    final p = Paint()
      ..strokeCap = StrokeCap.round
      ..strokeWidth = gap * 0.42;
    for (var i = 0; i < n; i++) {
      final h =
          s.height * (0.25 + 0.75 * (0.5 + 0.5 * math.sin(i * 1.1)).abs() * (0.55 + 0.45 * math.cos(i * 0.47)).abs());
      p.color = color.withValues(alpha: 0.25 + 0.6 * i / n);
      final x = gap * (i + 0.5);
      canvas.drawLine(Offset(x, (s.height - h) / 2), Offset(x, (s.height + h) / 2), p);
    }
  }

  @override
  bool shouldRepaint(_WavePainter old) => old.color != color;
}

/// A drawn laptop (no photo, no brand): ink bezel, accent screen, light base.
class LaptopArt extends StatelessWidget {
  const LaptopArt({super.key, this.width = 64, this.lit = true});
  final double width;
  final bool lit;
  @override
  Widget build(BuildContext context) =>
      CustomPaint(size: Size(width, width * 0.68), painter: _LaptopPainter(context.colors, lit));
}

class _LaptopPainter extends CustomPainter {
  _LaptopPainter(this.c, this.lit);
  final NomiColors c;
  final bool lit;
  @override
  void paint(Canvas canvas, Size s) {
    final w = s.width, h = s.height;
    final bezel = RRect.fromRectAndRadius(Rect.fromLTWH(w * 0.12, 0, w * 0.76, h * 0.74), Radius.circular(w * 0.07));
    canvas.drawRRect(bezel, Paint()..color = Color.lerp(c.text, c.textSecondary, 0.2)!);
    final screen = Rect.fromLTWH(w * 0.165, h * 0.06, w * 0.67, h * 0.6);
    canvas.drawRRect(
      RRect.fromRectAndRadius(screen, Radius.circular(w * 0.03)),
      Paint()
        ..shader = LinearGradient(
          begin: Alignment.topLeft,
          end: Alignment.bottomRight,
          colors: lit ? [Color.lerp(c.accent, c.surface, 0.22)!, c.accent] : [c.surfaceMuted, c.skeleton],
        ).createShader(screen),
    );
    final ui = Paint()
      ..color = const Color(0xCCFFFFFF)
      ..strokeCap = StrokeCap.round
      ..strokeWidth = h * 0.05;
    canvas.drawLine(
      Offset(screen.left + screen.width * 0.18, screen.top + screen.height * 0.36),
      Offset(screen.left + screen.width * 0.62, screen.top + screen.height * 0.36),
      ui,
    );
    ui.color = const Color(0x80FFFFFF);
    canvas.drawLine(
      Offset(screen.left + screen.width * 0.18, screen.top + screen.height * 0.62),
      Offset(screen.left + screen.width * 0.46, screen.top + screen.height * 0.62),
      ui,
    );
    final base = Path()
      ..moveTo(w * 0.04, h * 0.8)
      ..lineTo(w * 0.96, h * 0.8)
      ..quadraticBezierTo(w * 0.98, h * 0.94, w * 0.88, h * 0.96)
      ..lineTo(w * 0.12, h * 0.96)
      ..quadraticBezierTo(w * 0.02, h * 0.94, w * 0.04, h * 0.8)
      ..close();
    canvas.drawPath(base, Paint()..color = Color.lerp(c.border, c.text, 0.18)!);
    canvas.drawRRect(
      RRect.fromRectAndRadius(Rect.fromLTWH(w * 0.42, h * 0.8, w * 0.16, h * 0.04), Radius.circular(h * 0.02)),
      Paint()..color = Color.lerp(c.border, c.text, 0.35)!,
    );
  }

  @override
  bool shouldRepaint(_LaptopPainter old) => old.c != c || old.lit != lit;
}

/// A drawn phone outline (sync illustration).
class PhoneArt extends StatelessWidget {
  const PhoneArt({super.key, this.height = 72});
  final double height;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return Container(
      width: height * 0.52,
      height: height,
      padding: EdgeInsets.all(height * 0.045),
      decoration: BoxDecoration(
        color: Color.lerp(c.text, c.textSecondary, 0.2),
        borderRadius: BorderRadius.circular(height * 0.12),
        boxShadow: c.cardShadow,
      ),
      child: Container(
        decoration: BoxDecoration(
          gradient: LinearGradient(
            begin: Alignment.topCenter,
            end: Alignment.bottomCenter,
            colors: [c.accentSoft, c.surface],
          ),
          borderRadius: BorderRadius.circular(height * 0.09),
        ),
        child: Column(
          mainAxisAlignment: MainAxisAlignment.center,
          children: [
            for (final f in [0.6, 0.42, 0.52])
              Container(
                width: height * 0.52 * f,
                height: height * 0.05,
                margin: EdgeInsets.symmetric(vertical: height * 0.025),
                decoration: BoxDecoration(
                  color: c.accent.withValues(alpha: 0.5),
                  borderRadius: BorderRadius.circular(Radii.pill),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

/// Bottom navigation bar: crisp top hairline, capsule highlight for active tab, optional dot badge.
class BottomTabs extends StatelessWidget {
  const BottomTabs({super.key, required this.index, required this.onTap, required this.items});
  final int index;
  final ValueChanged<int> onTap;
  final List<({String key, String label, NomiIconData icon, NomiIconData? selected, bool badge})> items;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final sel = c.brand;
    return DecoratedBox(
      decoration: BoxDecoration(
        color: c.surface,
        border: Border(top: BorderSide(color: c.separator, width: Sizes.hairline)),
        boxShadow: [BoxShadow(color: c.shadow.withValues(alpha: c.shadow.a * 0.35), blurRadius: 12, offset: const Offset(0, -2))],
      ),
      child: SafeArea(
        top: false,
        child: SizedBox(
          height: 58,
          child: Row(
            children: [
              for (var i = 0; i < items.length; i++)
                Expanded(
                  child: InkResponse(
                    key: Key(items[i].key),
                    onTap: () => onTap(i),
                    radius: 32,
                    child: Semantics(
                      selected: i == index,
                      button: true,
                      child: Column(
                        mainAxisAlignment: MainAxisAlignment.center,
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Stack(
                            clipBehavior: Clip.none,
                            children: [
                              AnimatedContainer(
                                duration: Motion.of(context, Motion.fast),
                                curve: Motion.spring,
                                width: 44,
                                height: 26,
                                decoration: BoxDecoration(
                                  color: i == index ? c.accentSoft : Colors.transparent,
                                  borderRadius: BorderRadius.circular(Radii.pill),
                                ),
                                alignment: Alignment.center,
                                child: NomiIcon(
                                  i == index ? (items[i].selected ?? items[i].icon) : items[i].icon,
                                  size: IconSizes.md,
                                  color: i == index ? sel : c.textTertiary,
                                  strokeWidth: i == index ? 2.0 : 1.75,
                                ),
                              ),
                              if (items[i].badge)
                                Positioned(
                                  right: 4,
                                  top: 1,
                                  child: Container(
                                    width: 7,
                                    height: 7,
                                    decoration: BoxDecoration(
                                      color: c.accent,
                                      shape: BoxShape.circle,
                                      border: Border.all(color: c.surface, width: 1.2),
                                    ),
                                  ),
                                ),
                            ],
                          ),
                          const SizedBox(height: 2),
                          Text(
                            items[i].label,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: t.caption.copyWith(
                              color: i == index ? sel : c.textTertiary,
                              fontWeight: i == index ? FontWeight.w600 : FontWeight.w500,
                              fontSize: 11,
                              height: 1.15,
                            ),
                          ),
                        ],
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

/// Full page for an entry the backend does not support yet: mascot, title, one line, back.
class ComingSoonScreen extends StatelessWidget {
  const ComingSoonScreen({super.key, required this.title, this.icon = NomiIconData.hourglass, this.body});
  final String title;
  final NomiIconData icon;
  final String? body;
  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return WarmScaffold(
      body: SafeArea(
        child: Column(
          children: [
            PageHeader(title: title, back: true),
            Expanded(
              child: Center(
                key: const Key('coming-soon'),
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: Space.x10),
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      if (!mascotOn(context))
                        Container(
                          width: 80,
                          height: 80,
                          decoration: BoxDecoration(
                            color: c.surface,
                            shape: BoxShape.circle,
                            border: Border.all(color: c.cardBorder, width: 0.75),
                            boxShadow: c.subtleShadow,
                          ),
                          alignment: Alignment.center,
                          child: NomiIcon(icon, size: 32, color: c.accent),
                        )
                      else
                        Stack(
                          clipBehavior: Clip.none,
                          children: [
                            Container(
                              padding: const EdgeInsets.all(4),
                              decoration: BoxDecoration(
                                color: c.surface,
                                shape: BoxShape.circle,
                                boxShadow: c.cardShadow,
                              ),
                              child: const ArtImage(
                                Art.homeMascot,
                                width: 120,
                                height: 120,
                                circle: true,
                                alignment: Alignment(0.3, 0),
                              ),
                            ),
                            Positioned(
                              right: -4,
                              bottom: 4,
                              child: Container(
                                width: 38,
                                height: 38,
                                decoration: BoxDecoration(
                                  color: c.surface,
                                  shape: BoxShape.circle,
                                  border: Border.all(color: c.cardBorder, width: 0.75),
                                  boxShadow: c.subtleShadow,
                                ),
                                alignment: Alignment.center,
                                child: NomiIcon(icon, size: IconSizes.md, color: c.accent),
                              ),
                            ),
                          ],
                        ),
                      const SizedBox(height: Space.x5),
                      Text(s.comingSoon, style: t.title),
                      const SizedBox(height: Space.x2),
                      Text(body ?? s.comingSoonBody, textAlign: TextAlign.center, style: t.subhead),
                      const SizedBox(height: Space.x8),
                      SizedBox(
                        width: 200,
                        child: PrimaryButton(label: s.gotIt, onPressed: () => Navigator.of(context).maybePop()),
                      ),
                    ],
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

/// Push a page with the platform's default transition.
Future<T?> push<T>(BuildContext context, Widget page) =>
    Navigator.of(context).push<T>(MaterialPageRoute(builder: (_) => page));

/// Confirm dialog shared by revoke / forget / switch-computer.
Future<bool> confirmAction(
  BuildContext context, {
  required String title,
  required String body,
  required String action,
  bool danger = true,
}) async {
  final s = S.of(context);
  final ok = await showDialog<bool>(
    context: context,
    builder: (context) {
      final c = context.colors;
      return AlertDialog(
        title: Text(title),
        content: Text(body),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            style: TextButton.styleFrom(foregroundColor: c.textSecondary),
            child: Text(s.cancel),
          ),
          TextButton(
            key: const Key('confirm-action'),
            onPressed: () => Navigator.pop(context, true),
            style: TextButton.styleFrom(foregroundColor: danger ? c.danger : c.accentText),
            child: Text(action),
          ),
        ],
      );
    },
  );
  return ok == true;
}
