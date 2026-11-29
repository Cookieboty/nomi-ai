import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/client.dart';
import 'scope.dart';
import 'strings.dart';

/// "Direct · local network" / "Via relay · end-to-end encrypted" / "Offline · retry in 4s"
/// (principle 2: the link state is always one line away, never a modal).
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

class StatusLine extends StatefulWidget {
  const StatusLine({super.key});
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
    final c = AppScope.of(context).client;
    final s = S.of(context);
    return SignalBuilder(
      signal: c.changed,
      builder: (context) {
        _sync(c);
        final online = c.phase == Phase.online;
        final muted = Theme.of(context).colorScheme.onSurfaceVariant;
        return Semantics(
          liveRegion: true,
          child: Row(mainAxisSize: MainAxisSize.min, children: [
            Container(
              width: 7,
              height: 7,
              decoration: BoxDecoration(
                shape: BoxShape.circle,
                color: online ? Theme.of(context).colorScheme.onSurface : Colors.transparent,
                border: Border.all(color: online ? Theme.of(context).colorScheme.onSurface : muted, width: 1.2),
              ),
            ),
            const SizedBox(width: 6),
            Flexible(
              child: Text(statusText(s, c),
                  key: const Key('status-line'),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: Theme.of(context).textTheme.bodySmall),
            ),
            if (c.phase == Phase.offline)
              TextButton(
                onPressed: c.resume,
                style: TextButton.styleFrom(
                    minimumSize: Size.zero,
                    tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                    visualDensity: VisualDensity.compact,
                    padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2)),
                child: Text(s.retryNow, style: const TextStyle(fontSize: 13)),
              ),
          ]),
        );
      },
    );
  }
}
