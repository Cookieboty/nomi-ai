// Wraps an mDNS lookup with Android's multicast lock (see MainActivity.kt). On iOS the system
// handles it (the Info.plist declares the Bonjour service and the local-network reason).
import 'dart:io';

import 'package:flutter/services.dart';

import '../core/discovery.dart';

const _channel = MethodChannel('nomi/multicast');

Future<List<DiscoveryCandidate>> withMulticastLock(Future<List<DiscoveryCandidate>> Function() lookup) async {
  if (!Platform.isAndroid) return lookup();
  try {
    await _channel.invokeMethod<bool>('acquire');
  } on PlatformException {
    // no lock: the lookup may still work on devices that do not filter multicast
  } on MissingPluginException {
    // not running inside the app (tests)
  }
  try {
    return await lookup();
  } finally {
    try {
      await _channel.invokeMethod<bool>('release');
    } on PlatformException {
      // ignore
    } on MissingPluginException {
      // ignore
    }
  }
}
