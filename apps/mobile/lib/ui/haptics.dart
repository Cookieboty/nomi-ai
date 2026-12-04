import 'package:flutter/services.dart';

/// Restrained haptic feedback wrapper; silently ignored when unsupported or in headless tests.
abstract final class NomiHaptics {
  static Future<void> light() async {
    try {
      await HapticFeedback.lightImpact();
    } on Object {
      // Ignore on unsupported platforms/tests.
    }
  }

  static Future<void> selection() async {
    try {
      await HapticFeedback.selectionClick();
    } on Object {
      // Ignore on unsupported platforms/tests.
    }
  }

  static Future<void> medium() async {
    try {
      await HapticFeedback.mediumImpact();
    } on Object {
      // Ignore on unsupported platforms/tests.
    }
  }

  static Future<void> heavy() async {
    try {
      await HapticFeedback.heavyImpact();
    } on Object {
      // Ignore on unsupported platforms/tests.
    }
  }
}
