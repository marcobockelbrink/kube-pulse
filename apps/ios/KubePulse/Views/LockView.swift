import SwiftUI

/// Sperrbildschirm: deckt alles ab, solange die App gesperrt oder nicht aktiv ist
/// (auch im App-Umschalter), und zeigt nichts vom Inhalt.
struct LockView: View {
  @EnvironmentObject private var model: AppModel

  var body: some View {
    VStack(spacing: 18) {
      Spacer()
      ZStack {
        Circle().fill(Theme.control).frame(width: 96, height: 96)
        Image(systemName: "lock.fill")
          .font(.system(size: 38, weight: .semibold))
          .foregroundStyle(Theme.text)
      }
      Text(verbatim: "kube-pulse")
        .font(.title2.weight(.bold))
        .foregroundStyle(Theme.text)
      if model.isLocked {
        Text("lock.locked")
          .font(.subheadline)
          .foregroundStyle(Theme.secondary)
        Button {
          Task { await model.unlock() }
        } label: {
          Label("lock.unlock", systemImage: "faceid")
            .font(.headline)
            .padding(.horizontal, 24)
            .frame(minHeight: 50)
            .foregroundStyle(Theme.primaryButtonText)
            .background(Theme.primaryButton, in: Capsule())
        }
        .padding(.top, 8)
      }
      Spacer()
    }
    .frame(maxWidth: .infinity, maxHeight: .infinity)
    .background(Theme.background.ignoresSafeArea())
  }
}

/// Legt den Sperrbildschirm über eine Ansicht (Hauptansicht und jedes Blatt,
/// weil Blätter über der Hauptansicht liegen).
struct LockCover: ViewModifier {
  @EnvironmentObject private var model: AppModel
  @Environment(\.scenePhase) private var phase

  func body(content: Content) -> some View {
    let covered = model.isLocked || phase != .active
    content
      .accessibilityHidden(covered)
      .overlay {
        if covered { LockView().transition(.opacity) }
      }
  }
}

extension View {
  func lockCover() -> some View { modifier(LockCover()) }
}
