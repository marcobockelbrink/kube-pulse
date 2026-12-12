import SwiftUI

/// Gut sichtbarer Fortschritt nach dem Tippen auf „Weiter zur Anmeldung“ bzw.
/// „Neu anmelden“: Anmelden … → Angemeldet → Gerät wird registriert … → Fertig.
/// Bei einem Fehler die Meldung mit „Erneut versuchen“ und „Abbrechen“.
/// VoiceOver sagt jeden Schrittwechsel an; Schrift wächst mit Dynamic Type.
struct SignInProgressCard: View {
  let title: LocalizedStringKey
  let progress: AddProgress
  /// Einladung: „Server prüfen“ → „Einladung einlösen“ statt Anmelden und Registrieren.
  var invite = false
  var retry: () -> Void
  var cancel: () -> Void

  private enum RowState { case pending, active, done }

  var body: some View {
    VStack(alignment: .leading, spacing: 16) {
      Text(title)
        .font(.title3.weight(.bold))
        .foregroundStyle(Theme.text)
        .accessibilityAddTraits(.isHeader)
      if case .failed(let message) = progress {
        failure(message)
      } else {
        VStack(alignment: .leading, spacing: 14) {
          if invite {
            row(signInState, active: "progress.checkingServer", done: "progress.serverChecked", pending: "progress.checkingServer")
            row(registerState, active: "progress.redeeming", done: "progress.redeemed", pending: "progress.redeem")
          } else {
            row(signInState, active: progress == .checkingServer ? "progress.checkingServer" : "progress.signingIn",
                done: "progress.signedIn", pending: "progress.signingIn")
            row(registerState, active: "progress.registering", done: "progress.registered", pending: "progress.register")
          }
          row(progress == .done ? .done : .pending, active: "progress.done", done: "progress.done", pending: "progress.done")
        }
      }
    }
    .padding(20)
    .frame(maxWidth: .infinity, alignment: .leading)
    .background(Theme.card, in: RoundedRectangle(cornerRadius: 22, style: .continuous))
    .overlay(
      RoundedRectangle(cornerRadius: 22, style: .continuous).strokeBorder(Theme.separator, lineWidth: 1)
    )
    .shadow(color: .black.opacity(0.18), radius: 24, y: 8)
    .onChange(of: progress, initial: true) { _, p in announce(p) }
  }

  private var signInState: RowState {
    progress == .signingIn || progress == .checkingServer ? .active : .done
  }

  private var registerState: RowState {
    switch progress {
    case .checkingServer, .signingIn, .signedIn: return .pending
    case .registering: return .active
    case .done, .failed: return .done
    }
  }

  private func row(_ state: RowState, active: String, done: String, pending: String) -> some View {
    let key = state == .done ? done : state == .active ? active : pending
    let text = L10n.string(key)
    return HStack(spacing: 14) {
      ZStack {
        switch state {
        case .done:
          Image(systemName: "checkmark.circle.fill")
            .font(.title2)
            .foregroundStyle(Self.okColor)
        case .active:
          ProgressView().controlSize(.regular).tint(Theme.text)
        case .pending:
          Image(systemName: "circle")
            .font(.title2)
            .foregroundStyle(Theme.secondary)
        }
      }
      .frame(width: 30, height: 30)
      Text(verbatim: text)
        .font(state == .active ? .headline : .body)
        .foregroundStyle(state == .pending ? Theme.secondary : Theme.text)
        .fixedSize(horizontal: false, vertical: true)
    }
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text(verbatim: L10n.format(
      state == .done ? "progress.stepDone %@" : state == .active ? "progress.stepActive %@" : "progress.stepPending %@",
      text)))
  }

  private func failure(_ message: String) -> some View {
    VStack(alignment: .leading, spacing: 16) {
      HStack(alignment: .top, spacing: 12) {
        Image(systemName: "exclamationmark.octagon.fill")
          .font(.title2)
          .foregroundStyle(Self.errorColor)
          .accessibilityHidden(true)
        VStack(alignment: .leading, spacing: 4) {
          Text("progress.failedTitle").font(.headline).foregroundStyle(Theme.text)
          Text(verbatim: message)
            .font(.body)
            .foregroundStyle(Theme.text)
            .fixedSize(horizontal: false, vertical: true)
        }
      }
      .accessibilityElement(children: .combine)
      ViewThatFits(in: .horizontal) {
        HStack(spacing: 12) { retryButton; cancelButton }
        VStack(spacing: 10) { retryButton; cancelButton }
      }
    }
  }

  private var retryButton: some View {
    Button(action: retry) {
      Text("progress.retry")
        .font(.headline)
        .frame(maxWidth: .infinity, minHeight: 50)
        .foregroundStyle(Theme.primaryButtonText)
        .background(Theme.primaryButton, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
    }
  }

  private var cancelButton: some View {
    Button(action: cancel) {
      Text("progress.cancel")
        .font(.headline)
        .frame(maxWidth: .infinity, minHeight: 50)
        .foregroundStyle(Theme.text)
        .background(Theme.control, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
    }
  }

  /// Ansage bei jedem Schrittwechsel (VoiceOver).
  private func announce(_ p: AddProgress) {
    let text: String
    switch p {
    case .checkingServer: text = L10n.string("progress.checkingServer")
    case .signingIn: text = L10n.string("progress.signingIn")
    case .signedIn: text = L10n.string("progress.signedIn")
    case .registering: text = L10n.string(invite ? "progress.redeeming" : "progress.registering")
    case .done: text = L10n.string("progress.done")
    case .failed(let m): text = L10n.string("progress.failedTitle") + ". " + m
    }
    AccessibilityNotification.Announcement(text).post()
  }

  static let okColor = Color(light: 0x15803D, dark: 0x86EFAC)
  static let errorColor = Color(light: 0xB91C1C, dark: 0xFCA5A5)
}

/// Abgedunkelter Hintergrund mit der Karte in der Mitte (über Bestätigung bzw. Detail).
struct SignInProgressOverlay: View {
  let title: LocalizedStringKey
  let progress: AddProgress
  var invite = false
  var retry: () -> Void
  var cancel: () -> Void

  var body: some View {
    ZStack {
      Color.black.opacity(0.45).ignoresSafeArea()
        .accessibilityHidden(true)
      ScrollView {
        SignInProgressCard(title: title, progress: progress, invite: invite, retry: retry, cancel: cancel)
          .padding(.horizontal, 20)
          .frame(maxWidth: 520)
          .frame(maxWidth: .infinity)
      }
      .scrollBounceBehavior(.basedOnSize)
      .defaultScrollAnchor(.center)
    }
    .accessibilityAddTraits(.isModal)
    .transition(.opacity)
  }
}
