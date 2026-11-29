import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';

// Shared building blocks. Everything reads tokens from theme.dart.

/// The app mark: a rounded tile in the accent with a link glyph (phone ↔ computer).
class BrandMark extends StatelessWidget {
  const BrandMark({super.key, this.size = Space.x16});
  final double size;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return Container(
      width: size,
      height: size,
      decoration: BoxDecoration(
        borderRadius: BorderRadius.circular(size * 0.28),
        gradient: LinearGradient(
          begin: Alignment.topLeft,
          end: Alignment.bottomRight,
          colors: [Color.lerp(c.accent, Colors.white, 0.18)!, c.accent],
        ),
        boxShadow: [
          BoxShadow(
            color: c.accent.withValues(alpha: 0.25),
            blurRadius: size * 0.4,
            spreadRadius: -size * 0.12,
            offset: Offset(0, size * 0.14),
          ),
        ],
      ),
      child: CustomPaint(painter: _MarkPainter(c.onAccent)),
    );
  }
}

class _MarkPainter extends CustomPainter {
  _MarkPainter(this.color);
  final Color color;
  @override
  void paint(Canvas canvas, Size s) {
    final p = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = s.width * 0.085
      ..strokeCap = StrokeCap.round;
    // A lowercase "n" whose arch reads as a bridge between two points.
    final w = s.width, h = s.height;
    final left = w * 0.32, right = w * 0.68, base = h * 0.70, top = h * 0.40;
    final path = Path()
      ..moveTo(left, base)
      ..lineTo(left, top + w * 0.02)
      ..moveTo(left, top + w * 0.12)
      ..arcToPoint(Offset(right, top + w * 0.12), radius: Radius.circular((right - left) / 2))
      ..lineTo(right, base);
    canvas.drawPath(path, p);
    canvas.drawCircle(
      Offset(right + w * 0.0, h * 0.27),
      s.width * 0.055,
      Paint()..color = color.withValues(alpha: 0.9),
    );
  }

  @override
  bool shouldRepaint(_MarkPainter old) => old.color != color;
}

/// "Direct · local network" / "Via relay · end-to-end encrypted" / "Offline · retry in 4s".
String statusText(S s, NomiClient c, {DateTime? now}) {
  switch (c.phase) {
    case Phase.loading:
    case Phase.connecting:
    case Phase.unpaired:
      return s.connecting;
    case Phase.online:
      if (c.route == 'relay') return s.viaRelay;
      return switch (c.reachability) {
        'tunnel' => s.directTunnel,
        'loopback' => s.directLoopback,
        _ => s.directLan,
      };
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
                  statusText(s, client),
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
  late final _a = AnimationController(vsync: this, duration: const Duration(milliseconds: 1100))
    ..repeat(reverse: true);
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

/// Centered empty / error state: a soft icon tile, a title, one line of help, optional action.
class EmptyState extends StatelessWidget {
  const EmptyState({super.key, required this.icon, required this.title, this.body, this.action, this.tone});
  final IconData icon;
  final String title;
  final String? body;
  final Widget? action;
  final Color? tone;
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
            Container(
              width: Space.x16,
              height: Space.x16,
              decoration: BoxDecoration(color: c.surfaceMuted, borderRadius: BorderRadius.circular(Radii.lg)),
              child: Icon(icon, size: 28, color: tone ?? c.textSecondary),
            ),
            const SizedBox(height: Space.x5),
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
  final IconData? icon;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final fg = danger ? c.danger : c.accentText;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x3),
      decoration: BoxDecoration(
        color: danger ? c.dangerSoft : c.accentSoft,
        borderRadius: BorderRadius.circular(Radii.md),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.only(top: 2),
            child: Icon(
              icon ?? (danger ? Icons.error_outline_rounded : Icons.info_outline_rounded),
              size: IconSizes.md,
              color: fg,
            ),
          ),
          const SizedBox(width: Space.x3),
          Expanded(
            child: Text(text, style: context.type.callout.copyWith(color: fg)),
          ),
        ],
      ),
    );
  }
}

/// iOS-style grouped section: small header, rounded card of rows with inset hairlines, footer.
class GroupedSection extends StatelessWidget {
  const GroupedSection({super.key, this.header, this.footer, this.inset = Space.x4, required this.children});

  /// Where hairlines start: the text column (past a leading icon), like iOS.
  final double inset;
  final String? header;
  final String? footer;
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
      padding: const EdgeInsets.fromLTRB(Space.page, 0, Space.page, Space.x6),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (header != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(Space.x4, 0, Space.x4, Space.x2),
              child: Text(header!, style: t.footnote),
            ),
          ClipRRect(
            borderRadius: BorderRadius.circular(Radii.md),
            child: ColoredBox(
              color: c.surface,
              child: Column(children: rows),
            ),
          ),
          if (footer != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(Space.x4, Space.x2, Space.x4, 0),
              child: Text(footer!, style: t.footnote),
            ),
        ],
      ),
    );
  }
}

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
  final IconData? icon;
  final String? value;
  final Widget? valueWidget;
  final Widget? trailing;
  final VoidCallback? onTap;
  final bool destructive;
  final bool enabled;
  final String? subtitle;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final fg = !enabled ? c.textTertiary : (destructive ? c.danger : c.text);
    return InkWell(
      onTap: enabled ? onTap : null,
      child: ConstrainedBox(
        constraints: const BoxConstraints(minHeight: Sizes.groupedRow),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: Space.x4, vertical: Space.x3),
          child: Row(
            children: [
              if (icon != null) ...[
                Icon(icon, size: IconSizes.md, color: destructive && enabled ? c.danger : c.textSecondary),
                const SizedBox(width: Space.x3),
              ],
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(title, style: t.body.copyWith(color: fg, height: 1.3)),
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
                          style: t.body.copyWith(color: c.textSecondary, height: 1.3),
                        ),
                  ),
                ),
              ],
              if (trailing != null) ...[const SizedBox(width: Space.x2), trailing!],
              if (onTap != null && trailing == null && !destructive && enabled) ...[
                const SizedBox(width: Space.x1),
                Icon(Icons.chevron_right_rounded, size: IconSizes.md, color: c.textTertiary),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// Primary pill button that shows a small spinner while [busy].
class PrimaryButton extends StatelessWidget {
  const PrimaryButton({super.key, required this.label, this.icon, this.onPressed, this.busy = false});
  final String label;
  final IconData? icon;
  final VoidCallback? onPressed;
  final bool busy;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return FilledButton(
      onPressed: busy ? null : onPressed,
      style: busy
          ? FilledButton.styleFrom(disabledBackgroundColor: c.accent, disabledForegroundColor: c.onAccent)
          : null,
      child: AnimatedSwitcher(
        duration: Motion.fast,
        child: busy
            ? SizedBox(
                key: const ValueKey('busy'),
                width: IconSizes.md,
                height: IconSizes.md,
                child: CircularProgressIndicator(strokeWidth: 2, color: c.onAccent),
              )
            : Row(
                key: const ValueKey('label'),
                mainAxisSize: MainAxisSize.min,
                children: [
                  if (icon != null) ...[Icon(icon, size: IconSizes.md), const SizedBox(width: Space.x2)],
                  Text(label),
                ],
              ),
      ),
    );
  }
}

/// A small circular avatar for a session: kind glyph on a muted disc, plus a status dot.
class SessionAvatar extends StatelessWidget {
  const SessionAvatar({super.key, required this.icon, this.dot, this.dotKey, this.pulse = false});
  final IconData icon;
  final Color? dot;
  final Key? dotKey;
  final bool pulse;
  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return SizedBox(
      width: Sizes.avatar,
      height: Sizes.avatar,
      child: Stack(
        clipBehavior: Clip.none,
        children: [
          Container(
            decoration: BoxDecoration(color: c.surfaceMuted, shape: BoxShape.circle),
            alignment: Alignment.center,
            child: Icon(icon, size: IconSizes.md, color: c.textSecondary),
          ),
          if (dot != null)
            Positioned(
              right: -1,
              bottom: -1,
              child: Container(
                key: dotKey,
                width: 14,
                height: 14,
                decoration: BoxDecoration(color: c.bg, shape: BoxShape.circle),
                alignment: Alignment.center,
                child: Container(
                  width: 9,
                  height: 9,
                  decoration: BoxDecoration(color: dot, shape: BoxShape.circle),
                ),
              ),
            ),
        ],
      ),
    );
  }
}
