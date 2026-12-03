import 'package:material_ui/material_ui.dart';
import 'package:mobile_scanner/mobile_scanner.dart';

import 'format.dart';
import 'icons.dart';
import 'strings.dart';
import 'theme.dart';

/// Full-screen QR scanner with a rounded viewfinder; pops with the first nomi-phone://pair value.
class ScanScreen extends StatefulWidget {
  const ScanScreen({super.key});
  @override
  State<ScanScreen> createState() => _ScanScreenState();
}

class _ScanScreenState extends State<ScanScreen> {
  final _controller = MobileScannerController(formats: const [BarcodeFormat.qrCode]);
  bool _done = false;

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  void _onDetect(BarcodeCapture capture) {
    if (_done) return;
    for (final b in capture.barcodes) {
      final v = b.rawValue;
      if (v != null && tryPairLink(v) != null) {
        _done = true;
        Navigator.of(context).pop(v.trim());
        return;
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = S.of(context);
    final t = context.type;
    const fg = Colors.white;
    return Scaffold(
      backgroundColor: Colors.black,
      body: Stack(fit: StackFit.expand, children: [
        MobileScanner(
          controller: _controller,
          onDetect: _onDetect,
          errorBuilder: (context, error) => Center(
            child: Padding(
              padding: const EdgeInsets.all(Space.x6),
              child: Text(s.cameraUnavailable, textAlign: TextAlign.center, style: t.callout.copyWith(color: fg)),
            ),
          ),
        ),
        const CustomPaint(painter: _Viewfinder()),
        SafeArea(
          child: Column(children: [
            Align(
              alignment: Alignment.centerLeft,
              child: IconButton(
                tooltip: s.cancel,
                onPressed: () => Navigator.of(context).pop(),
                icon: const NomiIcon(NomiIconData.x, size: IconSizes.lg, color: fg),
              ),
            ),
            const Spacer(),
            Padding(
              padding: const EdgeInsets.only(bottom: Space.x12),
              child: Text(s.scanHint, style: t.callout.copyWith(color: fg)),
            ),
          ]),
        ),
      ]),
    );
  }
}

class _Viewfinder extends CustomPainter {
  const _Viewfinder();
  @override
  void paint(Canvas canvas, Size size) {
    final side = size.shortestSide * 0.68;
    final rect = Rect.fromCenter(center: size.center(Offset.zero), width: side, height: side);
    final hole = RRect.fromRectAndRadius(rect, const Radius.circular(Radii.xl));
    canvas.drawPath(
      Path.combine(PathOperation.difference, Path()..addRect(Offset.zero & size), Path()..addRRect(hole)),
      Paint()..color = const Color(0x99000000),
    );
    canvas.drawRRect(
      hole,
      Paint()
        ..color = const Color(0xE6FFFFFF)
        ..style = PaintingStyle.stroke
        ..strokeWidth = 2,
    );
  }

  @override
  bool shouldRepaint(_Viewfinder old) => false;
}
