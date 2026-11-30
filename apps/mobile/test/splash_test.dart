import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:nomi_mobile/core/client.dart';
import 'package:nomi_mobile/ui/splash.dart';
import 'package:nomi_mobile/ui/theme.dart';

import 'ui_harness.dart';

void main() {
  testWidgets('first frame is the official plate and centered mark', (t) async {
    await t.pumpWidget(_wrap(const LaunchSplashView(reveal: 0)));
    expect(find.byKey(const Key('launch-mark')), findsOneWidget);
    expect(
      t
          .widget<Opacity>(
            find
                .ancestor(
                  of: find.byKey(const Key('launch-mark')),
                  matching: find.byType(Opacity),
                )
                .first,
          )
          .opacity,
      1,
    );
    expect(
      t
          .widget<Opacity>(
            find
                .ancestor(
                  of: find.byKey(const Key('launch-character')),
                  matching: find.byType(Opacity),
                )
                .first,
          )
          .opacity,
      0,
    );
    expect(
      t
          .widget<Opacity>(
            find
                .ancestor(
                  of: find.byKey(const Key('launch-wordmark')),
                  matching: find.byType(Opacity),
                )
                .first,
          )
          .opacity,
      0,
    );
    expect(
      t.widget<ColoredBox>(find.byKey(const Key('launch-plate'))).color,
      BrandPlate.cream,
    );
  });

  testWidgets('settled lockup shows the character and official wordmark', (
    t,
  ) async {
    await t.pumpWidget(_wrap(const LaunchSplashView(reveal: 1), dark: true));
    expect(
      t.widget<ColoredBox>(find.byKey(const Key('launch-plate'))).color,
      BrandPlate.ink,
    );
    expect(
      t
          .widget<Opacity>(
            find
                .ancestor(
                  of: find.byKey(const Key('launch-character')),
                  matching: find.byType(Opacity),
                )
                .first,
          )
          .opacity,
      1,
    );
    expect(
      t
          .widget<Opacity>(
            find
                .ancestor(
                  of: find.byKey(const Key('launch-wordmark')),
                  matching: find.byType(Opacity),
                )
                .first,
          )
          .opacity,
      1,
    );
    expect(
      t
          .widget<Opacity>(
            find
                .ancestor(
                  of: find.byKey(const Key('launch-mark')),
                  matching: find.byType(Opacity),
                )
                .first,
          )
          .opacity,
      0,
    );
  });

  testWidgets('reduce motion shows the settled lockup then cuts away', (
    t,
  ) async {
    final h = await boot(t, paired: false, splash: true, reduceMotion: true);
    await t.pump();
    expect(find.byKey(const Key('launch-splash')), findsOneWidget);
    expect(
      t
          .widget<Opacity>(
            find
                .ancestor(
                  of: find.byKey(const Key('launch-character')),
                  matching: find.byType(Opacity),
                )
                .first,
          )
          .opacity,
      1,
    );
    expect(find.byKey(const Key('welcome-title')), findsOneWidget);
    await t.pump(LaunchTiming.reduceHold);
    await t.pump(); // timer callback
    expect(find.byKey(const Key('launch-splash')), findsNothing);
    expect(find.byKey(const Key('welcome-title')), findsOneWidget);
    await h.close(t);
  });

  testWidgets('splash finishes and leaves the welcome page', (t) async {
    final h = await boot(t, paired: false, splash: true);
    await t.pump();
    expect(find.byKey(const Key('launch-splash')), findsOneWidget);
    expect(find.byKey(const Key('launch-mark')), findsOneWidget);
    // Mid-reveal: character is coming in, mark has not fully left.
    await t.pump(const Duration(milliseconds: 160));
    final char = t
        .widget<Opacity>(
          find
              .ancestor(
                of: find.byKey(const Key('launch-character')),
                matching: find.byType(Opacity),
              )
              .first,
        )
        .opacity;
    final mark = t
        .widget<Opacity>(
          find
              .ancestor(
                of: find.byKey(const Key('launch-mark')),
                matching: find.byType(Opacity),
              )
              .first,
        )
        .opacity;
    expect(char, greaterThan(0));
    expect(char, lessThan(1));
    expect(mark, greaterThan(0));
    await t.pump(LaunchTiming.total);
    await t.pump(); // status listener / setState
    expect(find.byKey(const Key('launch-splash')), findsNothing);
    expect(find.byKey(const Key('welcome-title')), findsOneWidget);
    await h.close(t);
  });

  testWidgets('pair deep link dismisses the splash and pairs', (t) async {
    final h = await boot(t, paired: false, splash: true);
    await t.pump();
    expect(find.byKey(const Key('launch-splash')), findsOneWidget);
    h.links.add(Uri.parse(pairLink()));
    await settle(t, 16);
    expect(find.byKey(const Key('launch-splash')), findsNothing);
    expect(h.client.phase, Phase.online);
    expect(find.byKey(const Key('home')), findsOneWidget);
    await h.close(t);
  });

  testWidgets('initial pair link skips the splash', (t) async {
    final h = await boot(
      t,
      paired: false,
      splash: true,
      initialLink: Uri.parse(pairLink()),
    );
    await settle(t, 16);
    expect(find.byKey(const Key('launch-splash')), findsNothing);
    expect(h.client.phase, Phase.online);
    expect(find.byKey(const Key('home')), findsOneWidget);
    await h.close(t);
  });

  testWidgets('needs-you link is not trapped on the splash', (t) async {
    final h = await boot(t, splash: true);
    await t.pump();
    expect(find.byKey(const Key('launch-splash')), findsOneWidget);
    h.prefs.setTaskReminders(true);
    h.links.add(Uri.parse('nomi-phone://needs-you'));
    await settle(t, 20);
    expect(find.byKey(const Key('launch-splash')), findsNothing);
    expect(find.text('继续这段会话···'), findsOneWidget);
    await h.close(t);
  });

  testWidgets('skip button is visible and dismisses the splash immediately', (
    t,
  ) async {
    final h = await boot(t, paired: false, splash: true);
    await t.pump();
    expect(find.byKey(const Key('launch-splash')), findsOneWidget);
    expect(find.byKey(const Key('launch-skip')), findsOneWidget);
    expect(find.text('跳过'), findsOneWidget);
    await t.tap(find.byKey(const Key('launch-skip')));
    await t.pump();
    expect(find.byKey(const Key('launch-splash')), findsNothing);
    expect(find.byKey(const Key('welcome-title')), findsOneWidget);
    await h.close(t);
  });

  testWidgets('skip button uses English copy and works during reduce motion', (
    t,
  ) async {
    final h = await boot(
      t,
      paired: false,
      splash: true,
      language: 'en',
      reduceMotion: true,
    );
    await t.pump();
    expect(find.byKey(const Key('launch-splash')), findsOneWidget);
    expect(find.text('Skip'), findsOneWidget);
    await t.tap(find.byKey(const Key('launch-skip')));
    await t.pump();
    expect(find.byKey(const Key('launch-splash')), findsNothing);
    expect(find.byKey(const Key('welcome-title')), findsOneWidget);
    await h.close(t);
  });

  testWidgets('skip is absent when LaunchSplashView has no onSkip', (t) async {
    await t.pumpWidget(_wrap(const LaunchSplashView(reveal: 1)));
    expect(find.byKey(const Key('launch-skip')), findsNothing);
  });
}

Widget _wrap(Widget child, {bool dark = false}) {
  return MaterialApp(
    theme: buildTheme(Brightness.light),
    darkTheme: buildTheme(Brightness.dark),
    themeMode: dark ? ThemeMode.dark : ThemeMode.light,
    home: child,
  );
}
