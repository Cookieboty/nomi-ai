// SecretStore backed by the OS keychain. It holds exactly one blob: the paired computer's
// ConnInfo (device token + relay key + certificate pin). Never provider or CLI keys.
//
// iOS: Keychain, accessible after first unlock, *this device only* (never in iCloud Keychain,
//      never restored onto another phone from a backup), not synchronizable.
// Android: Keystore-wrapped AES-GCM. Backup is switched off app-wide in the manifest
//      (allowBackup=false + data extraction rules), and migrateWithBackup stays false, so the
//      token never leaves the phone through Google backup or device-to-device transfer.
//      resetOnError: if the Keystore key is gone (e.g. restored data), the blob is wiped and
//      the phone simply asks to pair again.
import 'dart:io';

import 'package:flutter_secure_storage/flutter_secure_storage.dart';

import '../core/store.dart';

/// Keychain service (iOS kSecAttrService) / Android storage namespace: the app's package name, so
/// the items are grouped under this app and never collide with another app's defaults.
const secretService = 'agents.nomi.nomi_mobile';

const iosSecretOptions = IOSOptions(
  accountName: secretService,
  accessibility: KeychainAccessibility.first_unlock_this_device,
  synchronizable: false,
);

const androidSecretOptions = AndroidOptions(
  resetOnError: true,
  migrateWithBackup: false,
  storageNamespace: secretService,
);

class KeychainSecretStore implements SecretStore {
  KeychainSecretStore([FlutterSecureStorage? storage])
    : _s = storage ?? const FlutterSecureStorage(iOptions: iosSecretOptions, aOptions: androidSecretOptions);

  final FlutterSecureStorage _s;

  @override
  Future<String?> read(String key) => _s.read(key: key);

  @override
  Future<void> write(String key, String value) => _s.write(key: key, value: value);

  @override
  Future<void> delete(String key) => _s.delete(key: key);
}

/// iOS keeps Keychain items after the app is deleted, so a reinstall would silently inherit the
/// old device token. App data does not survive a delete: if our marker file is missing this is a
/// fresh install, so drop any leftover credential (the phone pairs again) and write the marker.
/// Returns true when it wiped something.
Future<bool> wipeIfFreshInstall(SecretStore secrets, Directory appData) async {
  final marker = File('${appData.path}${Platform.pathSeparator}.nomi-installed');
  if (await marker.exists()) return false;
  var had = false;
  try {
    had = await secrets.read(storageKey) != null;
    if (had) await secrets.delete(storageKey);
  } on Object {
    return false;
  }
  await appData.create(recursive: true);
  await marker.writeAsString('1', flush: true);
  return had;
}
