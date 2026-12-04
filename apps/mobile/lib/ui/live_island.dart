import 'package:material_ui/material_ui.dart';

import '../platform/live_activity.dart';
import 'icons.dart';
import 'scope.dart';
import 'strings.dart';
import 'theme.dart';
import 'widgets.dart';

/// In-app Dynamic Island capsule overlaid at the top when any session is running or waiting on you,
/// hidden while viewing that same active session.
class LiveIslandBar extends StatelessWidget {
  const LiveIslandBar({
    super.key,
    required this.controller,
    required this.onOpenSession,
    required this.onQuickApprove,
  });

  final LiveActivityController controller;
  final ValueChanged<String> onOpenSession;
  final ValueChanged<String> onQuickApprove;

  @override
  Widget build(BuildContext context) {
    return SignalBuilder(
      signal: controller.changed,
      builder: (context) {
        final st = controller.state;
        if (!st.active || st.sessionId.isEmpty || controller.activeSessionId == st.sessionId) {
          return const SizedBox.shrink();
        }
        final s = S.of(context);
        final c = context.colors;
        final t = context.type;
        final isApproval = st.status == 'waitingApproval' || st.status == 'approval';
        final totalActive = st.approvalCount + st.runningCount;
        final countBadge = totalActive > 1 ? '$totalActive' : '';
        final dotColor = isApproval ? c.accent : c.success;
        final label = isApproval ? s.islandApprovalPending : s.islandRunning;
        final runtime = backendName(st.backend).isNotEmpty ? backendName(st.backend) : 'Nomi';
        final rawTitle = st.sessionTitle.trim().isEmpty ? s.untitled : st.sessionTitle.trim();
        final subtitle = st.stepSummary.isNotEmpty ? '$runtime · $rawTitle · ${st.stepSummary}' : '$runtime · $rawTitle';

        final dark = Theme.of(context).brightness == Brightness.dark;
        final pillBg = dark ? const Color(0xFF1D1A18) : const Color(0xFF1A1715);
        final pillBorder = isApproval
            ? c.accent.withValues(alpha: 0.55)
            : Colors.white.withValues(alpha: 0.14);

        return DecoratedBox(
          decoration: BoxDecoration(color: c.bgTop),
          child: SafeArea(
            bottom: false,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(Space.x4, Space.x1_5, Space.x4, Space.x1_5),
              child: Align(
                alignment: Alignment.topCenter,
                child: ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 420),
                  child: Material(
                    key: const Key('live-island-bar'),
                    color: pillBg,
                    elevation: 0,
                    shape: StadiumBorder(side: BorderSide(color: pillBorder, width: 0.9)),
                    child: Container(
                      decoration: BoxDecoration(
                        borderRadius: BorderRadius.circular(Radii.pill),
                        boxShadow: [
                          BoxShadow(
                            color: Colors.black.withValues(alpha: dark ? 0.45 : 0.22),
                            blurRadius: 18,
                            spreadRadius: -4,
                            offset: const Offset(0, 6),
                          ),
                        ],
                      ),
                      child: InkWell(
                        key: const Key('live-island-open'),
                        customBorder: const StadiumBorder(),
                        onTap: () => onOpenSession(st.sessionId),
                        child: Padding(
                          padding: EdgeInsets.fromLTRB(
                            Space.x3,
                            Space.x1_5,
                            st.canQuickApprove ? Space.x1_5 : Space.x3,
                            Space.x1_5,
                          ),
                          child: Row(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              // Two-ring static status dot (no infinite animation so widget tests settle cleanly).
                              Container(
                                width: 14,
                                height: 14,
                                decoration: BoxDecoration(
                                  color: dotColor.withValues(alpha: 0.24),
                                  shape: BoxShape.circle,
                                ),
                                alignment: Alignment.center,
                                child: Container(
                                  width: 7,
                                  height: 7,
                                  decoration: BoxDecoration(color: dotColor, shape: BoxShape.circle),
                                ),
                              ),
                              const SizedBox(width: Space.x2_5),
                              Flexible(
                                child: Column(
                                  mainAxisSize: MainAxisSize.min,
                                  crossAxisAlignment: CrossAxisAlignment.start,
                                  children: [
                                    Row(
                                      mainAxisSize: MainAxisSize.min,
                                      children: [
                                        Text(
                                          label,
                                          style: t.caption.copyWith(
                                            color: Colors.white,
                                            fontWeight: FontWeight.w700,
                                          ),
                                        ),
                                        if (countBadge.isNotEmpty) ...[
                                          const SizedBox(width: Space.x1_5),
                                          Container(
                                            padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
                                            decoration: BoxDecoration(
                                              color: dotColor.withValues(alpha: 0.24),
                                              borderRadius: BorderRadius.circular(Radii.pill),
                                            ),
                                            child: Text(
                                              countBadge,
                                              style: t.caption.copyWith(
                                                color: dotColor,
                                                fontSize: 10,
                                                fontWeight: FontWeight.w700,
                                              ),
                                            ),
                                          ),
                                        ],
                                      ],
                                    ),
                                    Text(
                                      subtitle,
                                      maxLines: 1,
                                      overflow: TextOverflow.ellipsis,
                                      style: t.caption.copyWith(
                                        color: Colors.white.withValues(alpha: 0.72),
                                        fontSize: 11,
                                      ),
                                    ),
                                  ],
                                ),
                              ),
                              if (st.canQuickApprove) ...[
                                const SizedBox(width: Space.x2),
                                FilledButton(
                                  key: const Key('live-island-approve'),
                                  style: FilledButton.styleFrom(
                                    backgroundColor: c.accent,
                                    foregroundColor: c.onAccent,
                                    minimumSize: const Size(0, 28),
                                    padding: const EdgeInsets.symmetric(horizontal: Space.x2_5),
                                    tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                                    shape: const StadiumBorder(),
                                    textStyle: t.caption.copyWith(fontWeight: FontWeight.w700),
                                  ),
                                  onPressed: () => onQuickApprove(st.sessionId),
                                  child: Text(s.islandQuickApprove),
                                ),
                              ] else ...[
                                const SizedBox(width: Space.x1_5),
                                NomiIcon(
                                  NomiIconData.chevronRight,
                                  size: IconSizes.xs,
                                  color: Colors.white.withValues(alpha: 0.65),
                                ),
                              ],
                            ],
                          ),
                        ),
                      ),
                    ),
                  ),
                ),
              ),
            ),
          ),
        );
      },
    );
  }
}
