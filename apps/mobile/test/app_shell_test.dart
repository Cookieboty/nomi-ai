import 'package:flutter_test/flutter_test.dart';
import 'package:nomi_mobile/main.dart';

void main() {
  testWidgets('launch shell renders', (t) async {
    await t.pumpWidget(const NomiApp());
    expect(find.text('Nomi'), findsOneWidget);
  });
}
