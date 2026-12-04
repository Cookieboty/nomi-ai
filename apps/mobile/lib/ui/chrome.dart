import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import '../core/models.dart';
import 'icons.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// Hostname of the computer this phone is paired with, or a generic fallback.
String hostLabel(NomiClient client, S s, [ConnInfo? host]) {
  final h = (host ?? client.conn)?.hostname ?? '';
  return h.isNotEmpty ? h : s.computer;
}

/// Press feedback from the v2 artboard: scale to 0.965 on a press-curve, spring back.
/// Disabled or [MediaQuery.disableAnimationsOf] skips the motion.
class Pressable extends StatefulWidget {
  const Pressable({super.key, required this.child, this.onTap, this.enabled = true, this.borderRadius});
  final Widget child;
  final VoidCallback? onTap;
  final bool enabled;
  final BorderRadius? borderRadius;
  @override
  State<Pressable> createState() => _PressableState();
}

class _PressableState extends State<Pressable> {
  bool _down = false;

  void _set(bool v) {
    if (_down == v) return;
    setState(() => _down = v);
  }

  @override
  Widget build(BuildContext context) {
    final reduce = MediaQuery.disableAnimationsOf(context) || !widget.enabled || widget.onTap == null;
    final child = AnimatedScale(
      scale: !reduce && _down ? Motion.pressScale : 1,
      duration: Motion.of(context, _down ? Motion.press : Motion.fast),
      curve: _down ? Motion.pressCurve : Motion.spring,
      child: widget.child,
    );
    return GestureDetector(
      behavior: HitTestBehavior.opaque,
      onTapDown: widget.onTap == null || !widget.enabled ? null : (_) => _set(true),
      onTapUp: (_) => _set(false),
      onTapCancel: () => _set(false),
      onTap: widget.enabled ? widget.onTap : null,
      child: widget.borderRadius == null
          ? child
          : ClipRRect(borderRadius: widget.borderRadius!, child: child),
    );
  }
}

/// A sliding pill indicator under a row of labels (2- or 4-wide, spring thumb).
class SlidingSegmented extends StatelessWidget {
  const SlidingSegmented({
    super.key,
    required this.labels,
    required this.index,
    required this.onChanged,
    this.keys = const [],
  });
  final List<String> labels;
  final int index;
  final ValueChanged<int> onChanged;
  final List<Key> keys;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final n = labels.length;
    return Container(
      padding: const EdgeInsets.all(3),
      decoration: BoxDecoration(
        color: c.surfaceMuted,
        borderRadius: BorderRadius.circular(Radii.sm),
        border: Border.all(color: c.cardBorder, width: 0.75),
      ),
      child: LayoutBuilder(
        builder: (context, box) {
          final thumbW = box.maxWidth / n;
          return Stack(
            alignment: Alignment.centerLeft,
            children: [
              AnimatedPositioned(
                duration: Motion.of(context, Motion.normal),
                curve: Motion.spring,
                left: thumbW * index,
                top: 0,
                bottom: 0,
                width: thumbW,
                child: DecoratedBox(
                  decoration: BoxDecoration(
                    color: c.surface,
                    borderRadius: BorderRadius.circular(7),
                    border: Border.all(color: c.cardBorder, width: 0.5),
                    boxShadow: c.subtleShadow,
                  ),
                ),
              ),
              Row(
                children: [
                  for (var i = 0; i < n; i++)
                    Expanded(
                      child: Pressable(
                        onTap: () => onChanged(i),
                        child: Container(
                          key: i < keys.length ? keys[i] : Key('segment-$i'),
                          alignment: Alignment.center,
                          padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 6.5),
                          child: Text(
                            labels[i],
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: t.caption.copyWith(
                              color: i == index ? c.accentText : c.textSecondary,
                              fontWeight: i == index ? FontWeight.w600 : FontWeight.w500,
                            ),
                          ),
                        ),
                      ),
                    ),
                ],
              ),
            ],
          );
        },
      ),
    );
  }
}

/// Compact two-tier top chrome: device capsule + trailing action (or subtle Nomi mark), then
/// title & subtitle below.
class ShellHeader extends StatelessWidget {
  const ShellHeader({
    super.key,
    required this.title,
    this.subtitle,
    this.action,
    this.onDeviceTap,
  });
  final String title;
  final Widget? subtitle;
  final Widget? action;
  final VoidCallback? onDeviceTap;

  @override
  Widget build(BuildContext context) {
    final t = context.type;
    return Padding(
      padding: const EdgeInsets.fromLTRB(Space.page, Space.x2, Space.page, Space.x2_5),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Flexible(child: DeviceCapsule(onTap: onDeviceTap)),
              const SizedBox(width: Space.x2),
              if (action != null)
                action!
              else
                Opacity(
                  opacity: 0.85,
                  child: NomiMark(size: 22, onDark: Theme.of(context).brightness == Brightness.dark),
                ),
            ],
          ),
          const SizedBox(height: Space.x2_5),
          Row(
            crossAxisAlignment: CrossAxisAlignment.baseline,
            textBaseline: TextBaseline.alphabetic,
            children: [
              Text(title, style: t.title),
              if (subtitle != null) ...[
                const SizedBox(width: Space.x2_5),
                Expanded(child: subtitle!),
              ],
            ],
          ),
        ],
      ),
    );
  }
}

/// Online-dot + computer name + chevron. Opens the device sheet by default.
class DeviceCapsule extends StatelessWidget {
  const DeviceCapsule({super.key, this.onTap, this.open = false});
  final VoidCallback? onTap;
  final bool open;

  @override
  Widget build(BuildContext context) {
    final client = AppScope.of(context).client;
    final s = S.of(context);
    final c = context.colors;
    final t = context.type;
    return SignalBuilder(
      signal: client.changed,
      builder: (context) {
        final online = client.phase == Phase.online;
        final offline = client.phase == Phase.offline;
        final dotColor = online ? c.success : (offline ? c.danger : c.textTertiary);
        return Pressable(
          onTap: onTap,
          borderRadius: BorderRadius.circular(Radii.pill),
          child: Container(
            key: const Key('device-capsule'),
            height: 32,
            padding: const EdgeInsets.fromLTRB(Space.x2_5, 0, Space.x2, 0),
            decoration: BoxDecoration(
              color: c.surface,
              borderRadius: BorderRadius.circular(Radii.pill),
              border: Border.all(color: c.cardBorder, width: 0.75),
              boxShadow: c.subtleShadow,
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Dot(color: dotColor, size: 7),
                const SizedBox(width: Space.x1_5),
                NomiIcon(NomiIconData.deviceLaptop, size: IconSizes.xs, color: c.accentText),
                const SizedBox(width: Space.x1_5),
                Flexible(
                  child: ConstrainedBox(
                    constraints: const BoxConstraints(maxWidth: 190),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Flexible(
                          flex: 2,
                          child: Text(
                            hostLabel(client, s),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: t.caption.copyWith(color: c.text, fontWeight: FontWeight.w600),
                          ),
                        ),
                        if (online) ...[
                          Text(' · ', style: t.caption.copyWith(color: c.textTertiary)),
                          Flexible(
                            child: Text(
                              routeText(s, client, short: true),
                              key: const Key('device-capsule-route'),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: t.caption.copyWith(color: c.textSecondary, fontWeight: FontWeight.w500),
                            ),
                          ),
                        ] else if (offline) ...[
                          Text(' · ', style: t.caption.copyWith(color: c.textTertiary)),
                          Flexible(
                            child: Text(
                              s.offlineShort,
                              key: const Key('device-capsule-offline'),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: t.caption.copyWith(color: c.danger, fontWeight: FontWeight.w500),
                            ),
                          ),
                        ],
                      ],
                    ),
                  ),
                ),
                const SizedBox(width: Space.x0_5),
                NomiIcon(
                  open ? NomiIconData.chevronUp : NomiIconData.chevronDown,
                  size: IconSizes.xs,
                  color: c.textTertiary,
                ),
              ],
            ),
          ),
        );
      },
    );
  }
}

/// Three-dot breathing indicator shown before the first streamed token.
class TypingDots extends StatefulWidget {
  const TypingDots({super.key});
  @override
  State<TypingDots> createState() => _TypingDotsState();
}

class _TypingDotsState extends State<TypingDots> with SingleTickerProviderStateMixin {
  late final AnimationController _c;

  @override
  void initState() {
    super.initState();
    _c = AnimationController(vsync: this, duration: const Duration(milliseconds: 1100));
    if (!(WidgetsBinding.instance.platformDispatcher.accessibilityFeatures.disableAnimations)) {
      _c.repeat();
    }
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    final reduce = MediaQuery.disableAnimationsOf(context);
    if (reduce) {
      _c.stop();
      _c.value = 0;
    } else if (!_c.isAnimating) {
      _c.repeat();
    }
  }

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    return Semantics(
      key: const Key('typing-dots'),
      liveRegion: true,
      label: S.of(context).connecting,
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
        decoration: BoxDecoration(
          color: c.surface,
          borderRadius: const BorderRadius.only(
            topLeft: Radius.circular(Radii.sm),
            topRight: Radius.circular(Radii.md),
            bottomLeft: Radius.circular(Radii.md),
            bottomRight: Radius.circular(Radii.md),
          ),
          boxShadow: c.cardShadow,
        ),
        child: AnimatedBuilder(
          animation: _c,
          builder: (context, _) => Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              for (var i = 0; i < 3; i++) ...[
                if (i > 0) const SizedBox(width: 6),
                _dot(c, i),
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget _dot(NomiColors c, int i) {
    // 0 / 0.16 / 0.32 of a 1.1s cycle; bounce up and fade in at 30%.
    final reduce = MediaQuery.disableAnimationsOf(context);
    final local = reduce ? 0.0 : ((_c.value - i * 0.16) % 1.0 + 1.0) % 1.0;
    double t;
    if (local < 0.30) {
      t = local / 0.30;
    } else if (local < 0.60) {
      t = 1 - (local - 0.30) / 0.30;
    } else {
      t = 0;
    }
    return Transform.translate(
      offset: Offset(0, -4 * t),
      child: Opacity(
        opacity: 0.45 + 0.55 * t,
        child: Container(
          width: 5,
          height: 5,
          decoration: BoxDecoration(color: c.accent, shape: BoxShape.circle),
        ),
      ),
    );
  }
}

/// Animated circular gauge used on the workbench Agents card.
class CountRing extends StatelessWidget {
  const CountRing({super.key, required this.progress, this.label});
  final double progress;
  final String? label;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    final p = progress.clamp(0.0, 1.0);
    final dur = Motion.of(context, Motion.slow);
    return SizedBox(
      width: 64,
      height: 64,
      child: Stack(
        alignment: Alignment.center,
        children: [
          TweenAnimationBuilder<double>(
            tween: Tween(begin: 0, end: p),
            duration: dur,
            curve: Curves.easeOutCubic,
            builder: (context, v, _) => CustomPaint(
              size: const Size(64, 64),
              painter: _RingPainter(track: c.surfaceMuted, value: c.accent, progress: v),
            ),
          ),
          Text(
            label ?? '${(p * 100).round()}%',
            key: const Key('workbench-ring'),
            style: t.caption.copyWith(color: c.accentText, fontWeight: FontWeight.w600),
          ),
        ],
      ),
    );
  }
}

class _RingPainter extends CustomPainter {
  _RingPainter({required this.track, required this.value, required this.progress});
  final Color track;
  final Color value;
  final double progress;
  @override
  void paint(Canvas canvas, Size size) {
    final r = Rect.fromCircle(center: size.center(Offset.zero), radius: size.width / 2 - 5);
    final base = Paint()
      ..color = track
      ..style = PaintingStyle.stroke
      ..strokeWidth = 6
      ..strokeCap = StrokeCap.round;
    final fill = Paint()
      ..color = value
      ..style = PaintingStyle.stroke
      ..strokeWidth = 6
      ..strokeCap = StrokeCap.round;
    canvas.drawArc(r, -1.5708, 6.2832, false, base);
    if (progress > 0) canvas.drawArc(r, -1.5708, 6.2832 * progress, false, fill);
  }

  @override
  bool shouldRepaint(_RingPainter old) => old.progress != progress || old.track != track || old.value != value;
}

/// Primary pill used for「新建会话」and similar.
class HeaderAction extends StatelessWidget {
  const HeaderAction({super.key, required this.icon, required this.label, required this.onTap});
  final NomiIconData icon;
  final String label;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = context.colors;
    final t = context.type;
    return Pressable(
      onTap: onTap,
      borderRadius: BorderRadius.circular(Radii.pill),
      child: Container(
        height: 32,
        padding: const EdgeInsets.symmetric(horizontal: Space.x3),
        decoration: BoxDecoration(color: c.accent, borderRadius: BorderRadius.circular(Radii.pill)),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            NomiIcon(icon, size: IconSizes.xs, color: c.onAccent, strokeWidth: 2.0),
            const SizedBox(width: Space.x1),
            Text(label, style: t.caption.copyWith(color: c.onAccent, fontWeight: FontWeight.w600)),
          ],
        ),
      ),
    );
  }
}
