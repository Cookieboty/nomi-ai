import ActivityKit
import Foundation

public struct NomiActivityAttributes: ActivityAttributes {
  public struct ContentState: Codable, Hashable {
    public var status: String
    public var sessionId: String
    public var sessionTitle: String
    public var backend: String
    public var hostName: String
    public var stepSummary: String
    public var runningCount: Int
    public var approvalCount: Int
    public var canQuickApprove: Bool
    public var badgeText: String
    public var updatedAtMs: Int64

    public init(
      status: String,
      sessionId: String,
      sessionTitle: String,
      backend: String,
      hostName: String,
      stepSummary: String,
      runningCount: Int,
      approvalCount: Int,
      canQuickApprove: Bool,
      badgeText: String,
      updatedAtMs: Int64
    ) {
      self.status = status
      self.sessionId = sessionId
      self.sessionTitle = sessionTitle
      self.backend = backend
      self.hostName = hostName
      self.stepSummary = stepSummary
      self.runningCount = runningCount
      self.approvalCount = approvalCount
      self.canQuickApprove = canQuickApprove
      self.badgeText = badgeText
      self.updatedAtMs = updatedAtMs
    }
  }

  public var appName: String

  public init(appName: String = "Nomi") {
    self.appName = appName
  }
}
