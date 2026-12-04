import AVFoundation
import Flutter
import Speech
import UIKit
#if canImport(ActivityKit)
import ActivityKit
#endif

@main
@objc class AppDelegate: FlutterAppDelegate, FlutterImplicitEngineDelegate {
  private var liveChannel: FlutterMethodChannel?
  private var speechChannel: FlutterMethodChannel?

  private var audioEngine: AVAudioEngine?
  private var recognitionRequest: SFSpeechAudioBufferRecognitionRequest?
  private var recognitionTask: SFSpeechRecognitionTask?
  private var recognizer: SFSpeechRecognizer?

  override func application(
    _ application: UIApplication,
    didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]?
  ) -> Bool {
    return super.application(application, didFinishLaunchingWithOptions: launchOptions)
  }

  func didInitializeImplicitFlutterEngine(_ engineBridge: FlutterImplicitEngineBridge) {
    GeneratedPluginRegistrant.register(with: engineBridge.pluginRegistry)
    let messenger = engineBridge.applicationRegistrar.messenger()

    let live = FlutterMethodChannel(name: "nomi/live_activity", binaryMessenger: messenger)
    self.liveChannel = live
    live.setMethodCallHandler { [weak self] call, result in
      self?.handleLiveActivity(call: call, result: result)
    }

    let speech = FlutterMethodChannel(name: "nomi/speech", binaryMessenger: messenger)
    self.speechChannel = speech
    speech.setMethodCallHandler { [weak self] call, result in
      self?.handleSpeech(call: call, result: result)
    }
  }

  // MARK: - Live Activity & Dynamic Island

  private func handleLiveActivity(call: FlutterMethodCall, result: @escaping FlutterResult) {
    switch call.method {
    case "isSupported":
      #if canImport(ActivityKit)
      if #available(iOS 16.2, *) {
        result(ActivityAuthorizationInfo().areActivitiesEnabled)
        return
      }
      #endif
      result(false)
    case "requestPermission":
      #if canImport(ActivityKit)
      if #available(iOS 16.2, *) {
        result(ActivityAuthorizationInfo().areActivitiesEnabled)
        return
      }
      #endif
      result(false)
    case "sync":
      guard let args = call.arguments as? [String: Any] else {
        result(false)
        return
      }
      syncLiveActivity(args: args, result: result)
    case "end":
      endLiveActivities(result: result)
    default:
      result(FlutterMethodNotImplemented)
    }
  }

  private func syncLiveActivity(args: [String: Any], result: @escaping FlutterResult) {
    #if canImport(ActivityKit)
    if #available(iOS 16.2, *) {
      guard ActivityAuthorizationInfo().areActivitiesEnabled else {
        result(false)
        return
      }
      let state = NomiActivityAttributes.ContentState(
        status: args["status"] as? String ?? "idle",
        sessionId: args["sessionId"] as? String ?? "",
        sessionTitle: args["sessionTitle"] as? String ?? "",
        backend: args["backend"] as? String ?? "",
        hostName: args["hostName"] as? String ?? "",
        stepSummary: args["stepSummary"] as? String ?? "",
        runningCount: args["runningCount"] as? Int ?? 0,
        approvalCount: args["approvalCount"] as? Int ?? 0,
        canQuickApprove: args["canQuickApprove"] as? Bool ?? false,
        badgeText: args["badgeText"] as? String ?? "",
        updatedAtMs: (args["updatedAtMs"] as? NSNumber)?.int64Value
          ?? Int64(Date().timeIntervalSince1970 * 1000)
      )
      Task {
        let existing = Activity<NomiActivityAttributes>.activities
        if let first = existing.first {
          await first.update(ActivityContent(state: state, staleDate: Date().addingTimeInterval(300)))
          result(true)
          return
        }
        do {
          _ = try Activity.request(
            attributes: NomiActivityAttributes(appName: "Nomi"),
            content: ActivityContent(state: state, staleDate: Date().addingTimeInterval(300)),
            pushType: nil
          )
          result(true)
        } catch {
          result(false)
        }
      }
      return
    }
    #endif
    result(false)
  }

  private func endLiveActivities(result: @escaping FlutterResult) {
    #if canImport(ActivityKit)
    if #available(iOS 16.2, *) {
      let activities = Activity<NomiActivityAttributes>.activities
      if activities.isEmpty {
        result(true)
        return
      }
      Task {
        for activity in activities {
          await activity.end(nil, dismissalPolicy: .immediate)
        }
        result(true)
      }
      return
    }
    #endif
    result(true)
  }

  // MARK: - Native Speech Recognition

  private func handleSpeech(call: FlutterMethodCall, result: @escaping FlutterResult) {
    switch call.method {
    case "isAvailable":
      let loc = (call.arguments as? [String: Any])?["locale"] as? String
      let r = SFSpeechRecognizer(locale: Locale(identifier: loc ?? Locale.current.identifier))
      result(r?.isAvailable ?? false)
    case "start":
      let loc = (call.arguments as? [String: Any])?["locale"] as? String
      startSpeech(localeId: loc, result: result)
    case "stop":
      stopSpeechEngine(cancel: false)
      result(true)
    case "cancel":
      stopSpeechEngine(cancel: true)
      result(true)
    default:
      result(FlutterMethodNotImplemented)
    }
  }

  private func startSpeech(localeId: String?, result: @escaping FlutterResult) {
    requestSpeechPermissions { [weak self] granted in
      guard let self = self else { return }
      guard granted else {
        result(FlutterError(code: "PERMISSION_DENIED", message: "Speech or microphone permission denied", details: nil))
        return
      }
      DispatchQueue.main.async {
        self.beginSpeechSession(localeId: localeId, result: result)
      }
    }
  }

  private func requestSpeechPermissions(completion: @escaping (Bool) -> Void) {
    SFSpeechRecognizer.requestAuthorization { authStatus in
      guard authStatus == .authorized else {
        completion(false)
        return
      }
      #if compiler(>=5.9)
      if #available(iOS 17.0, *) {
        AVAudioApplication.requestRecordPermission { micGranted in
          completion(micGranted)
        }
        return
      }
      #endif
      AVAudioSession.sharedInstance().requestRecordPermission { micGranted in
        completion(micGranted)
      }
    }
  }

  private func beginSpeechSession(localeId: String?, result: @escaping FlutterResult) {
    stopSpeechEngine(cancel: true)
    let locale = Locale(identifier: (localeId?.isEmpty == false) ? localeId! : Locale.current.identifier)
    guard let speechRec = SFSpeechRecognizer(locale: locale), speechRec.isAvailable else {
      result(FlutterError(code: "UNAVAILABLE", message: "Speech recognizer unavailable", details: nil))
      return
    }
    self.recognizer = speechRec

    do {
      let session = AVAudioSession.sharedInstance()
      try session.setCategory(.record, mode: .measurement, options: .duckOthers)
      try session.setActive(true, options: .notifyOthersOnDeactivation)

      let engine = AVAudioEngine()
      let request = SFSpeechAudioBufferRecognitionRequest()
      request.shouldReportPartialResults = true
      if #available(iOS 16.0, *) {
        request.addsPunctuation = true
      }

      self.audioEngine = engine
      self.recognitionRequest = request

      let inputNode = engine.inputNode
      let format = inputNode.outputFormat(forBus: 0)
      inputNode.removeTap(onBus: 0)
      inputNode.installTap(onBus: 0, bufferSize: 1024, format: format) { buffer, _ in
        request.append(buffer)
      }

      engine.prepare()
      try engine.start()

      self.recognitionTask = speechRec.recognitionTask(with: request) { [weak self] recResult, error in
        guard let self = self else { return }
        if let recResult = recResult {
          DispatchQueue.main.async {
            self.speechChannel?.invokeMethod("onSpeechResult", arguments: [
              "text": recResult.bestTranscription.formattedString,
              "isFinal": recResult.isFinal,
            ])
          }
          if recResult.isFinal {
            self.stopSpeechEngine(cancel: false)
          }
        } else if let error = error {
          DispatchQueue.main.async {
            self.speechChannel?.invokeMethod("onSpeechError", arguments: error.localizedDescription)
          }
          self.stopSpeechEngine(cancel: true)
        }
      }
      result(true)
    } catch {
      stopSpeechEngine(cancel: true)
      result(FlutterError(code: "START_FAILED", message: error.localizedDescription, details: nil))
    }
  }

  private func stopSpeechEngine(cancel: Bool) {
    if let engine = audioEngine {
      if engine.isRunning {
        engine.stop()
      }
      engine.inputNode.removeTap(onBus: 0)
      audioEngine = nil
    }
    recognitionRequest?.endAudio()
    recognitionRequest = nil
    if cancel {
      recognitionTask?.cancel()
    } else {
      recognitionTask?.finish()
    }
    recognitionTask = nil
    try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
  }
}
