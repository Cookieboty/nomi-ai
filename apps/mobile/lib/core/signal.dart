/// A tiny listener list so the core stays pure Dart (no dart:ui). The UI adapts it with
/// ListenableBuilder via SignalListenable.
class Signal {
  final _listeners = <void Function()>[];
  void listen(void Function() f) => _listeners.add(f);
  void unlisten(void Function() f) => _listeners.remove(f);
  void notify() {
    for (final f in List.of(_listeners)) {
      f();
    }
  }
}
