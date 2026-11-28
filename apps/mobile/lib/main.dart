import 'package:material_ui/material_ui.dart';

// Launch-only shell: proves the toolchain, plugins and platform config build. The real screens
// (list, session, approvals, settings, pairing) wait for the UI principles to be confirmed.
void main() => runApp(const NomiApp());

class NomiApp extends StatelessWidget {
  const NomiApp({super.key});

  @override
  Widget build(BuildContext context) => MaterialApp(
    title: 'Nomi',
    debugShowCheckedModeBanner: false,
    theme: ThemeData(colorScheme: ColorScheme.fromSeed(seedColor: const Color(0xFF111111)), useMaterial3: true),
    home: const Scaffold(body: Center(child: Text('Nomi', style: TextStyle(fontSize: 28, letterSpacing: 1)))),
  );
}
