import ActivityKit
import SwiftUI
import WidgetKit

private enum NomiIslandPalette {
  static let orange = Color(red: 0.984, green: 0.580, blue: 0.400)
  static let cream = Color(red: 0.988, green: 0.937, blue: 0.882)
  static let obsidian = Color(red: 0.086, green: 0.090, blue: 0.114)
  static let green = Color(red: 0.239, green: 0.835, blue: 0.596)
  static let red = Color(red: 0.961, green: 0.376, blue: 0.341)
  static let secondary = Color(white: 0.72)
}

/// Official 4-point Nomi sparkle drawn cleanly in SwiftUI vector geometry.
private struct NomiSparkleShape: Shape {
  func path(in rect: CGRect) -> Path {
    let w = rect.width
    let h = rect.height
    var p = Path()
    p.move(to: CGPoint(x: w * 0.5, y: 0))
    p.addCurve(
      to: CGPoint(x: w, y: h * 0.5),
      control1: CGPoint(x: w * 0.55, y: h * 0.33),
      control2: CGPoint(x: w * 0.67, y: h * 0.45)
    )
    p.addCurve(
      to: CGPoint(x: w * 0.5, y: h),
      control1: CGPoint(x: w * 0.67, y: h * 0.55),
      control2: CGPoint(x: w * 0.55, y: h * 0.67)
    )
    p.addCurve(
      to: CGPoint(x: 0, y: h * 0.5),
      control1: CGPoint(x: w * 0.45, y: h * 0.67),
      control2: CGPoint(x: w * 0.33, y: h * 0.55)
    )
    p.addCurve(
      to: CGPoint(x: w * 0.5, y: 0),
      control1: CGPoint(x: w * 0.33, y: h * 0.45),
      control2: CGPoint(x: w * 0.45, y: h * 0.33)
    )
    p.closeSubpath()
    return p
  }
}

private struct NomiIslandGlyph: View {
  let isApproval: Bool
  let size: CGFloat

  var body: some View {
    ZStack(alignment: .topTrailing) {
      NomiSparkleShape()
        .fill(NomiIslandPalette.orange)
        .frame(width: size, height: size)
      Circle()
        .fill(isApproval ? NomiIslandPalette.red : NomiIslandPalette.green)
        .frame(width: max(5, size * 0.32), height: max(5, size * 0.32))
        .offset(x: 1, y: -1)
    }
  }
}

struct NomiLiveActivityWidget: Widget {
  var body: some WidgetConfiguration {
    ActivityConfiguration(for: NomiActivityAttributes.self) { context in
      NomiLockScreenCard(state: context.state)
        .activityBackgroundTint(NomiIslandPalette.obsidian.opacity(0.92))
        .activitySystemActionForegroundColor(NomiIslandPalette.cream)
    } dynamicIsland: { context in
      let s = context.state
      let isApproval = s.status == "waitingApproval"
      return DynamicIsland {
        DynamicIslandExpandedRegion(.leading) {
          HStack(spacing: 6) {
            NomiIslandGlyph(isApproval: isApproval, size: 16)
            Text(s.hostName.isEmpty ? "Nomi" : s.hostName)
              .font(.caption.weight(.semibold))
              .foregroundStyle(NomiIslandPalette.cream)
              .lineLimit(1)
          }
        }
        DynamicIslandExpandedRegion(.trailing) {
          Text(s.badgeText)
            .font(.caption2.weight(.semibold))
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .background(
              Capsule().fill(
                isApproval
                  ? NomiIslandPalette.orange.opacity(0.22)
                  : NomiIslandPalette.green.opacity(0.18)
              )
            )
            .foregroundStyle(isApproval ? NomiIslandPalette.orange : NomiIslandPalette.green)
            .lineLimit(1)
        }
        DynamicIslandExpandedRegion(.center) {
          VStack(alignment: .leading, spacing: 3) {
            Text(s.sessionTitle.isEmpty ? "Nomi Agent" : s.sessionTitle)
              .font(.subheadline.weight(.semibold))
              .foregroundStyle(.white)
              .lineLimit(1)
            if !s.stepSummary.isEmpty {
              Text(s.stepSummary)
                .font(.caption)
                .foregroundStyle(NomiIslandPalette.secondary)
                .lineLimit(2)
            }
          }
          .frame(maxWidth: .infinity, alignment: .leading)
        }
        DynamicIslandExpandedRegion(.bottom) {
          HStack(spacing: 8) {
            if let openUrl = deepLink(host: "session", sessionId: s.sessionId) {
              Link(destination: openUrl) {
                Label(s.backend.isEmpty ? "Open" : s.backend, systemImage: "arrow.up.right.square")
                  .font(.caption.weight(.semibold))
                  .padding(.horizontal, 10)
                  .padding(.vertical, 6)
                  .background(Capsule().fill(Color.white.opacity(0.12)))
                  .foregroundStyle(NomiIslandPalette.cream)
              }
            }
            Spacer(minLength: 4)
            if isApproval && s.canQuickApprove {
              if let rejUrl = deepLink(host: "quick-reject", sessionId: s.sessionId) {
                Link(destination: rejUrl) {
                  Text("Reject")
                    .font(.caption.weight(.semibold))
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .background(Capsule().stroke(Color.white.opacity(0.28), lineWidth: 1))
                    .foregroundStyle(NomiIslandPalette.cream)
                }
              }
              if let appUrl = deepLink(host: "quick-approve", sessionId: s.sessionId) {
                Link(destination: appUrl) {
                  Text("Approve")
                    .font(.caption.weight(.semibold))
                    .padding(.horizontal, 14)
                    .padding(.vertical, 6)
                    .background(Capsule().fill(NomiIslandPalette.orange))
                    .foregroundStyle(.black)
                }
              }
            }
          }
        }
      } compactLeading: {
        NomiIslandGlyph(isApproval: isApproval, size: 14)
      } compactTrailing: {
        Text(compactTrailingLabel(s))
          .font(.caption2.weight(.semibold))
          .monospacedDigit()
          .foregroundStyle(isApproval ? NomiIslandPalette.orange : NomiIslandPalette.green)
          .lineLimit(1)
      } minimal: {
        NomiIslandGlyph(isApproval: isApproval, size: 13)
      }
      .widgetURL(deepLink(host: "session", sessionId: s.sessionId))
      .keylineTint(isApproval ? NomiIslandPalette.orange : NomiIslandPalette.green)
    }
  }

  private func compactTrailingLabel(_ s: NomiActivityAttributes.ContentState) -> String {
    if !s.badgeText.isEmpty {
      return s.badgeText
    }
    if s.approvalCount > 0 {
      return "\(s.approvalCount)"
    }
    return "\(max(1, s.runningCount))"
  }
}

private struct NomiLockScreenCard: View {
  let state: NomiActivityAttributes.ContentState

  var body: some View {
    let isApproval = state.status == "waitingApproval"
    VStack(alignment: .leading, spacing: 8) {
      HStack(spacing: 8) {
        NomiIslandGlyph(isApproval: isApproval, size: 18)
        Text(state.hostName.isEmpty ? "Nomi" : state.hostName)
          .font(.caption.weight(.semibold))
          .foregroundStyle(NomiIslandPalette.secondary)
          .lineLimit(1)
        if !state.backend.isEmpty {
          Text("· \(state.backend)")
            .font(.caption)
            .foregroundStyle(NomiIslandPalette.secondary)
            .lineLimit(1)
        }
        Spacer()
        Text(state.badgeText)
          .font(.caption2.weight(.semibold))
          .padding(.horizontal, 8)
          .padding(.vertical, 3)
          .background(
            Capsule().fill(
              isApproval
                ? NomiIslandPalette.orange.opacity(0.24)
                : NomiIslandPalette.green.opacity(0.20)
            )
          )
          .foregroundStyle(isApproval ? NomiIslandPalette.orange : NomiIslandPalette.green)
      }

      Text(state.sessionTitle.isEmpty ? "Nomi Agent" : state.sessionTitle)
        .font(.headline)
        .foregroundStyle(NomiIslandPalette.cream)
        .lineLimit(1)

      if !state.stepSummary.isEmpty {
        Text(state.stepSummary)
          .font(.subheadline)
          .foregroundStyle(NomiIslandPalette.secondary)
          .lineLimit(2)
      }

      if isApproval && state.canQuickApprove {
        HStack(spacing: 10) {
          if let rejUrl = deepLink(host: "quick-reject", sessionId: state.sessionId) {
            Link(destination: rejUrl) {
              Text("Reject")
                .font(.caption.weight(.semibold))
                .frame(maxWidth: .infinity)
                .padding(.vertical, 6)
                .background(Capsule().stroke(Color.white.opacity(0.28), lineWidth: 1))
                .foregroundStyle(NomiIslandPalette.cream)
            }
          }
          if let appUrl = deepLink(host: "quick-approve", sessionId: state.sessionId) {
            Link(destination: appUrl) {
              Text("Approve")
                .font(.caption.weight(.semibold))
                .frame(maxWidth: .infinity)
                .padding(.vertical, 6)
                .background(Capsule().fill(NomiIslandPalette.orange))
                .foregroundStyle(.black)
            }
          }
        }
        .padding(.top, 2)
      }
    }
    .padding(14)
  }
}

private func deepLink(host: String, sessionId: String) -> URL? {
  var comps = URLComponents()
  comps.scheme = "nomi-phone"
  comps.host = host
  if !sessionId.isEmpty {
    comps.queryItems = [URLQueryItem(name: "sessionId", value: sessionId)]
  }
  return comps.url
}
