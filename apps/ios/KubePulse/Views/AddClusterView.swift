import AVFoundation
import KubePulseKit
import SwiftUI

/// Cluster hinzufügen: ohne wartenden Link eine Anleitung (Link öffnen, QR-Code
/// scannen oder Link einfügen); mit Link die Bestätigung mit allen Werten und
/// dem SHA-256-Fingerprint der Server-CA. Erst „Weiter zur Anmeldung“ speichert
/// und kontaktiert etwas.
///
/// Manuelle Eingabe aller Felder gibt es (noch) nicht: dafür bräuchte es die
/// Server-CA, die nur der Einrichtungs-Link sicher mitbringt.
struct AddClusterView: View {
  @EnvironmentObject private var model: AppModel
  @Environment(\.dismiss) private var dismiss
  /// Push beim Hinzufügen (vorbelegt aus der Voreinstellung).
  @State private var pushOn: Bool?
  @State private var scanning = false
  /// Gescannter Code; verarbeitet erst, wenn das Scanner-Blatt zu ist.
  @State private var scanned: String?
  @State private var scan: QRScanAvailability = .unsupported
  @Environment(\.scenePhase) private var phase
  @Environment(\.isDemo) private var isDemo

  var body: some View {
    VStack(alignment: .leading, spacing: 18) {
      topBar
      VStack(alignment: .leading, spacing: 6) {
        Text("add.title")
          .font(.system(size: 30, weight: .bold))
          .foregroundStyle(Theme.text)
        Text("add.subtitle")
          .font(.subheadline)
          .foregroundStyle(Theme.secondary)
      }
      ScrollView {
        VStack(alignment: .leading, spacing: 18) {
          if let p = model.pendingAdd {
            hosts(p)
            if p.replacesName != nil { replacement(p) }
            ForEach(Array(p.warnings.enumerated()), id: \.offset) { _, w in warning(w) }
            values(p)
            steps(invite: p.invite != nil)
            secureEnclaveNote
            if model.env.push != nil { pushChoice }
          } else {
            howTo
          }
        }
      }
      .scrollBounceBehavior(.basedOnSize)
      if let p = model.pendingAdd {
        Button {
          let push = model.env.push != nil && (pushOn ?? model.pushDefaults.anyOn)
          Task { await model.confirmAdd(p.id, push: push) }
        } label: {
          HStack(spacing: 8) {
            if model.busy != nil {
              ProgressView().tint(Theme.primaryButtonText)
              if p.invite != nil {
                Text(model.addProgress == .checkingServer ? "progress.checkingServer" : "progress.redeeming")
              } else {
                Text(model.busy == .registering ? "add.registering" : "add.signingIn")
              }
            } else {
              Text(p.invite != nil ? "add.inviteContinue" : "add.continue")
              Image(systemName: "arrow.right")
            }
          }
          .font(.headline)
          .frame(maxWidth: .infinity, minHeight: 54)
          .foregroundStyle(Theme.primaryButtonText)
          .background(Theme.primaryButton, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        }
        .disabled(model.busy != nil || p.conflict != nil || !replaceOK(p))
        .opacity(p.conflict != nil || !replaceOK(p) ? 0.4 : 1)
        .accessibilityHint(Text(
          p.invite != nil ? L10n.string("add.inviteContinueHint") : L10n.format("add.continueHint %@", p.issuerHost)))
      }
    }
    .padding(.horizontal, 20)
    .padding(.top, 16)
    .padding(.bottom, 20)
    .background(Theme.background.ignoresSafeArea())
    .overlay {
      if let progress = model.addProgress {
        VStack(spacing: 12) {
        SignInProgressOverlay(
          title: model.pendingAdd?.invite != nil ? "progress.inviteTitle" : "progress.addTitle", progress: progress,
          invite: model.pendingAdd?.invite != nil,
          retry: { Task { await model.retryAdd() } },
          cancel: {
            model.cancelAdd()
            dismiss()
          })
          .overlay(alignment: .bottom) {
            // Andere Person als im Link: kurz nennen, als wer der Zugang entstand.
            if progress == .done, let notice = model.addNotice {
              Text(verbatim: notice)
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(Theme.infoText)
                .padding(14)
                .background(Theme.infoBackground, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                .padding(.horizontal, 20)
                .padding(.bottom, 40)
            }
          }
        }
      }
    }
    .animation(.easeInOut(duration: 0.2), value: model.addProgress)
    // „Fertig“ kurz stehen lassen, dann schließen.
    .task(id: model.addProgress) {
      guard model.addProgress == .done else { return }
      // Mit Hinweis länger stehen lassen, damit er sich lesen lässt.
      try? await Task.sleep(for: .milliseconds(model.addNotice == nil ? 1200 : 4000))
      guard !Task.isCancelled, model.addProgress == .done else { return }
      model.clearAddProgress()
      dismiss()
    }
    .interactiveDismissDisabled(model.busy != nil || model.unboundPrompt != nil)
    .alert(
      "add.unboundTitle",
      isPresented: Binding(get: { model.unboundPrompt != nil }, set: { _ in }),
      presenting: model.unboundPrompt
    ) { prompt in
      // Abbrechen ist die sichere Wahl (Standard); Zustimmen nur ausdrücklich.
      Button("add.unboundCancel", role: .cancel) {
        Task {
          await model.cancelUnbound(prompt.id)
          dismiss()
        }
      }
      Button("add.unboundConfirm", role: .destructive) {
        Task { await model.confirmUnbound(prompt.id) }
      }
    } message: { prompt in
      Text(verbatim: L10n.string("add.unboundMessage") + "\n\n" + L10n.format("add.unboundIssuer %@", prompt.issuerHost))
    }
  }

  private var topBar: some View {
    HStack {
      Button("add.cancel") {
        model.cancelAdd()
        dismiss()
      }
      .foregroundStyle(Theme.accent)
      .frame(minHeight: 44)
      .disabled(model.busy != nil)
      Spacer()
      if let p = model.pendingAdd {
        // Einladung: Schritt 2 ist das Einlösen (vorher läuft die Serverprüfung).
        let second = p.invite != nil ? model.addProgress == .registering : model.busy == .registering
        Text(second ? "add.step2" : "add.step1")
          .font(.footnote.weight(.semibold))
          .foregroundStyle(Theme.secondary)
      }
    }
  }

  // MARK: Bestätigung

  /// Wohin die App sich verbindet – ganz oben, gut sichtbar.
  private func hosts(_ p: PendingCluster) -> some View {
    VStack(alignment: .leading, spacing: 12) {
      hostLine("add.connectsTo", p.agentHost, icon: "dot.radiowaves.left.and.right")
      hostLine("add.registersAt", p.enrollHost, icon: "person.badge.key")
      if p.invite != nil {
        // Vor jedem Senden: als wer der Zugang entsteht (Anzeige aus dem Link).
        Label { Text(verbatim: p.accessLine) } icon: { Image(systemName: "envelope.open") }
          .font(.headline)
          .foregroundStyle(Theme.text)
      } else {
        hostLine("add.signsInAt", p.issuerHost, icon: "person.crop.circle")
      }
      if let c = p.conflict, case .clientIDMismatch(let issuerHost) = c {
        alertBox(L10n.format("add.conflictClient %@", issuerHost), icon: "xmark.octagon.fill",
                 fg: .white, bg: LightStyle(.red).headerBackground)
      }
    }
    .padding(16)
    .frame(maxWidth: .infinity, alignment: .leading)
    .background(Theme.card, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
  }

  /// Ersetzen nur mit ausdrücklicher Zustimmung.
  private func replaceOK(_ p: PendingCluster) -> Bool {
    p.replaces == nil || model.replacementAcknowledged == p.id
  }

  /// Ersetzt einen entzogenen Cluster: Hinweis, ggf. Warnung zur anderen Server-CA, Zustimmung.
  private func replacement(_ p: PendingCluster) -> some View {
    VStack(alignment: .leading, spacing: 12) {
      alertBox(p.replaceLine, icon: "arrow.triangle.2.circlepath", fg: Theme.warningText, bg: Theme.warningBackground)
      if p.caChanged {
        alertBox(L10n.string("invite.replaceCAChanged"), icon: "xmark.octagon.fill",
                 fg: .white, bg: LightStyle(.red).headerBackground)
      }
      Toggle(isOn: Binding(
        get: { model.replacementAcknowledged == p.id },
        set: { model.acknowledgeReplacement(p.id, $0) })) {
        Text(verbatim: L10n.format("invite.replaceConfirm %@", p.replacesName ?? ""))
          .font(.subheadline.weight(.semibold))
          .foregroundStyle(Theme.text)
      }
      .padding(16)
      .background(Theme.control, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
    }
  }

  private func hostLine(_ label: LocalizedStringKey, _ host: String, icon: String) -> some View {
    HStack(alignment: .firstTextBaseline, spacing: 10) {
      Image(systemName: icon).foregroundStyle(Theme.secondary).frame(width: 22)
      VStack(alignment: .leading, spacing: 2) {
        Text(label).font(.caption.weight(.semibold)).foregroundStyle(Theme.secondary)
        Text(verbatim: host)
          .font(.system(.title3, design: .monospaced).weight(.semibold))
          .foregroundStyle(Theme.text)
          .fixedSize(horizontal: false, vertical: true)
      }
    }
    .accessibilityElement(children: .combine)
  }

  private func warning(_ w: PendingCluster.Warning) -> some View {
    let text: String
    switch w {
    case .sharedLogin(let issuerHost, let agentHost):
      text = L10n.format("add.warnSharedLogin %@ %@", issuerHost, agentHost)
    case .enrollHostDiffers(let agentHost, let enrollHost):
      text = L10n.format("add.warnEnrollHost %@ %@", enrollHost, agentHost)
    }
    return alertBox(text, icon: "exclamationmark.triangle.fill", fg: Theme.warningText, bg: Theme.warningBackground)
  }

  private func alertBox(_ text: String, icon: String, fg: Color, bg: Color) -> some View {
    HStack(alignment: .top, spacing: 12) {
      Image(systemName: icon).font(.title3)
      Text(verbatim: text)
        .font(.subheadline.weight(.semibold))
        .fixedSize(horizontal: false, vertical: true)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
    .foregroundStyle(fg)
    .padding(14)
    .background(bg, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
  }

  private func values(_ p: PendingCluster) -> some View {
    VStack(alignment: .leading, spacing: 10) {
      Label("add.checkValues", systemImage: "exclamationmark.shield")
        .font(.footnote.weight(.semibold))
        .foregroundStyle(Theme.warningText)
        .padding(.horizontal, 4)
      VStack(alignment: .leading, spacing: 0) {
        field("add.name", p.config.name)
        field("add.fingerprint", p.fingerprint, mono: true)
        field("add.agentAddress", p.config.addr)
        field("add.enrollAddress", p.config.enrollAddr)
        if let person = p.invitePerson {
          field("add.invitePerson", person, last: true)
        } else {
          field("add.issuer", p.config.oidc?.issuer.absoluteString ?? "")
          field("add.clientID", p.config.oidc?.clientID ?? "", last: true)
        }
      }
      .padding(.horizontal, 16)
      .padding(.vertical, 6)
      .background(Theme.card, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
    }
  }

  private func field(_ label: LocalizedStringKey, _ value: String, mono: Bool = false, last: Bool = false) -> some View {
    VStack(alignment: .leading, spacing: 4) {
      Text(label)
        .font(.caption.weight(.semibold))
        .foregroundStyle(Theme.secondary)
      Text(verbatim: value)
        .font(mono ? .system(.footnote, design: .monospaced) : .body)
        .foregroundStyle(Theme.text)
        .textSelection(.enabled)
        .fixedSize(horizontal: false, vertical: true)
    }
    .frame(maxWidth: .infinity, alignment: .leading)
    .padding(.vertical, 12)
    .overlay(alignment: .bottom) {
      if !last { Rectangle().fill(Theme.separator).frame(height: 1) }
    }
    .accessibilityElement(children: .combine)
  }

  private func steps(invite: Bool) -> some View {
    VStack(alignment: .leading, spacing: 12) {
      if invite {
        step(1, "add.inviteStep1Title", "add.inviteStep1Detail", active: model.addProgress != .registering)
        step(2, "add.inviteStep2Title", "add.inviteStep2Detail", active: model.addProgress == .registering)
      } else {
        step(1, "add.step1Title", "add.step1Detail", active: model.busy != .registering)
        step(2, "add.step2Title", "add.step2Detail", active: model.busy == .registering)
      }
    }
    .padding(.horizontal, 4)
  }

  private func step(_ n: Int, _ title: LocalizedStringKey, _ detail: LocalizedStringKey, active: Bool) -> some View {
    HStack(alignment: .top, spacing: 12) {
      Text(verbatim: "\(n)")
        .font(.footnote.weight(.bold))
        .frame(width: 28, height: 28)
        .foregroundStyle(active ? Theme.primaryButtonText : Theme.secondary)
        .background(active ? Theme.primaryButton : Theme.control, in: Circle())
      VStack(alignment: .leading, spacing: 2) {
        Text(title).font(.subheadline.weight(.semibold)).foregroundStyle(Theme.text)
        Text(detail).font(.footnote).foregroundStyle(Theme.secondary)
      }
    }
    .accessibilityElement(children: .combine)
  }

  private var secureEnclaveNote: some View {
    HStack(alignment: .top, spacing: 12) {
      Image(systemName: "checkmark.shield")
        .font(.title3)
      Text("add.secureEnclave")
        .font(.footnote)
        .fixedSize(horizontal: false, vertical: true)
    }
    .foregroundStyle(Theme.infoText)
    .padding(.horizontal, 16)
    .padding(.vertical, 14)
    .frame(maxWidth: .infinity, alignment: .leading)
    .background(Theme.infoBackground, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
  }

  // MARK: Anleitung ohne Link

  private var howTo: some View {
    VStack(alignment: .leading, spacing: 14) {
      Card {
        VStack(alignment: .leading, spacing: 12) {
          Label("add.howToLink", systemImage: "link")
          Label("add.howToQR", systemImage: "qrcode.viewfinder")
          Label("add.howToPaste", systemImage: "doc.on.clipboard")
        }
        .font(.subheadline)
        .foregroundStyle(Theme.text)
      }
      scanButton
      PasteButton(payloadType: String.self) { strings in
        guard let link = strings.first else { return }
        Task { @MainActor in model.add(link: link) }
      }
      .labelStyle(.titleAndIcon)
      .buttonBorderShape(.roundedRectangle(radius: 14))
      Text("add.manualLater")
        .font(.footnote)
        .foregroundStyle(Theme.secondary)
    }
    // Erlaubnis kann sich in den Einstellungen ändern: bei jeder Rückkehr neu prüfen.
    .onChange(of: phase, initial: true) { _, p in
      if p == .active { scan = QRScannerView.availability }
    }
    .sheet(isPresented: $scanning, onDismiss: {
      scan = QRScannerView.availability
      if let code = scanned {
        scanned = nil
        model.add(link: code)
      }
    }) {
      // Wie jedes Blatt: Sperrbildschirm darüber (sonst Kamerabild im App-Umschalter).
      QRScannerSheet { code in scanned = code }.lockCover()
    }
  }

  /// Kamera-Erlaubnis vorher selbst einholen; abgelehnt → Hinweis statt leerem Scanner.
  private func openScanner() async {
    if AVCaptureDevice.authorizationStatus(for: .video) == .notDetermined {
      _ = await AVCaptureDevice.requestAccess(for: .video)
    }
    scan = QRScannerView.availability
    if scan == .ready { scanning = true }
  }

  /// Knopf „QR-Code scannen“ (wie Android); abgelehnt: Hinweis mit Weg in die Einstellungen.
  @ViewBuilder private var scanButton: some View {
    if !isDemo {
      switch scan {
      case .ready:
        Button {
          Task { await openScanner() }
        } label: {
          Label("add.scanQR", systemImage: "qrcode.viewfinder").frame(maxWidth: .infinity)
        }
        .buttonStyle(.borderedProminent)
        .buttonBorderShape(.roundedRectangle(radius: 14))
        .controlSize(.large)
      case .denied:
        VStack(alignment: .leading, spacing: 8) {
          Label("add.scanDenied", systemImage: "camera.badge.ellipsis")
            .font(.footnote)
            .foregroundStyle(Theme.text)
          Button("add.openSettings") {
            if let url = URL(string: UIApplication.openSettingsURLString) { UIApplication.shared.open(url) }
          }
          .font(.footnote.weight(.semibold))
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.control, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
      case .unsupported:
        EmptyView()
      }
    }
  }
}

extension AddClusterView {
  /// Schalter „Benachrichtigen, wenn der Cluster rot wird“ mit Erklärung (wie Android).
  fileprivate var pushChoice: some View {
    VStack(alignment: .leading, spacing: 8) {
      Toggle(isOn: Binding(get: { pushOn ?? model.pushDefaults.anyOn }, set: { pushOn = $0 })) {
        Text("add.push.switch").font(.subheadline.weight(.semibold)).foregroundStyle(Theme.text)
      }
      Text("add.push.defaultsNote").font(.footnote).foregroundStyle(Theme.secondary)
      Text("add.push.footer").font(.footnote).foregroundStyle(Theme.secondary)
    }
    .padding(16)
    .background(Theme.control, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
  }
}

