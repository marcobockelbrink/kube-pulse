import KubePulseKit
import SwiftUI

/// Detail eines Clusters: Farbe, Zahlen, nicht bereite Nodes, crashende Pods,
/// Verlauf (letzte Einträge), letzter Puls, angemeldet als, Gerät gültig bis.
struct ClusterDetailView: View {
  @EnvironmentObject private var model: AppModel
  @EnvironmentObject private var session: AppSession
  @Environment(\.dismiss) private var dismiss
  @Environment(\.isDemo) private var isDemo
  let id: UUID
  @State private var confirmRemove = false

  var body: some View {
    TimelineView(.periodic(from: .now, by: 1)) { context in
      if let record = model.record(id) {
        content(record: record, now: context.date)
      } else {
        Color.clear
      }
    }
    .refreshable { await model.refresh([id]) }
    .background(Theme.background.ignoresSafeArea())
    .overlay {
      if let p = model.renewProgress, p.id == id {
        SignInProgressOverlay(
          title: "progress.renewTitle", progress: p.step,
          retry: {
            model.clearRenewProgress()
            Task { await model.renew(id) }
          },
          cancel: { model.clearRenewProgress() })
      }
    }
    .animation(.easeInOut(duration: 0.2), value: model.renewProgress)
    .task(id: model.renewProgress) {
      guard model.renewProgress?.step == .done else { return }
      try? await Task.sleep(for: .milliseconds(1200))
      guard !Task.isCancelled, model.renewProgress?.step == .done else { return }
      model.clearRenewProgress()
    }
    .navigationBarTitleDisplayMode(.inline)
    .confirmationDialog("detail.removeConfirm", isPresented: $confirmRemove, titleVisibility: .visible) {
      Button("detail.remove", role: .destructive) {
        Task {
          await model.remove(id)
          if model.record(id) == nil { dismiss() }
        }
      }
    } message: {
      Text("detail.removeMessage")
    }
  }

  private func content(record: ClusterRecord, now: Date) -> some View {
    let s = model.summary(of: id, now: now)
    return ScrollView {
      VStack(alignment: .leading, spacing: 18) {
        header(record: record, summary: s)
        // In der Demo gibt es nichts zu erneuern oder zu entfernen.
        if !isDemo, needsAction(record: record, summary: s, now: now) {
          renewCard(record: record, summary: s)
        }
        if !isDemo, model.needsNewInvitation(id) {
          newInvitationCard
        }
        if let note = stateNote(s) {
          Card {
            Label { Text(verbatim: note) } icon: { Image(systemName: "info.circle") }
              .font(.subheadline)
              .foregroundStyle(Theme.secondary)
          }
        }
        if case .updateRequired = s.state {
          StoreButton()
        }
        if s.pulse != nil {
          nodes(s, now: now)
          pods(s, now: now)
        }
        ClusterHistorySection(id: id)
        info(record: record, summary: s, now: now)
        if !isDemo {
          Button(role: .destructive) {
            confirmRemove = true
          } label: {
            Text("detail.remove")
              .font(.body.weight(.semibold))
              .frame(maxWidth: .infinity, minHeight: 50)
          }
          .disabled(model.busy != nil)
          .background(Theme.card, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
          .padding(.top, 4)
        }
      }
      .padding(.horizontal, 20)
      .padding(.bottom, 28)
    }
  }

  // MARK: Kopf

  private func header(record: ClusterRecord, summary s: ClusterSummary) -> some View {
    let style = LightStyle(s.light)
    return VStack(alignment: .leading, spacing: 14) {
      HStack(spacing: 14) {
        ZStack {
          Circle().fill(s.light == .red ? Color.white.opacity(0.18) : style.core).frame(width: 52, height: 52)
          Image(systemName: style.symbol)
            .font(.system(size: 24, weight: .bold))
            .foregroundStyle(s.light == .red ? Color.white : style.symbolColor)
        }
        .accessibilityHidden(true)
        VStack(alignment: .leading, spacing: 2) {
          Text(verbatim: record.config.name)
            .font(.system(size: 28, weight: .bold))
            .foregroundStyle(style.headerText)
            .lineLimit(2)
          Text(verbatim: "\(L10n.string(s.light.nameKey)) · \(s.reason())")
            .font(.subheadline.weight(.semibold))
            .foregroundStyle(style.headerSecondary)
        }
      }
      if let p = s.pulse {
        HStack(spacing: 8) {
          tile("\(p.nodesReady)/\(p.nodesTotal)", "detail.nodesReady", style: style)
          tile("\(p.podsRunning)", "detail.podsRunning", style: style)
          tile("\(p.podsCrashing)", "detail.podsCrashing", style: style,
               highlight: p.podsCrashing > 0 ? style.headerSecondary : nil)
        }
        .opacity(s.isStale ? 0.55 : 1)
      }
    }
    .padding(20)
    .background(style.headerBackground, in: RoundedRectangle(cornerRadius: 24, style: .continuous))
    .accessibilityElement(children: .combine)
  }

  private func tile(_ value: String, _ label: LocalizedStringKey, style: LightStyle, highlight: Color? = nil) -> some View {
    VStack(alignment: .leading, spacing: 2) {
      Text(verbatim: value)
        .font(.title3.weight(.bold))
        .foregroundStyle(highlight ?? style.headerText)
      Text(label)
        .font(.caption)
        .foregroundStyle(style.headerText.opacity(0.85))
    }
    .frame(maxWidth: .infinity, alignment: .leading)
    .padding(.horizontal, 12)
    .padding(.vertical, 10)
    .background(style.tileBackground, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
  }

  // MARK: Nodes und Pods

  @ViewBuilder
  private func nodes(_ s: ClusterSummary, now: Date) -> some View {
    VStack(alignment: .leading, spacing: 10) {
      SectionTitle("detail.nodes")
      if s.notReadyNodes.isEmpty {
        okRow("detail.allNodesReady")
      } else {
        VStack(spacing: 0) {
          ForEach(Array(s.notReadyNodes.enumerated()), id: \.offset) { i, n in
            HStack(spacing: 12) {
              Dot(color: LightStyle(.red).dot)
              VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: n.name)
                  .font(.system(.subheadline, design: .monospaced).weight(.medium))
                  .foregroundStyle(Theme.text)
                  .lineLimit(1)
                  .truncationMode(.middle)
                if !n.reason.isEmpty {
                  Text(verbatim: n.reason).font(.caption).foregroundStyle(Theme.secondary).lineLimit(1)
                }
              }
              Spacer(minLength: 8)
              Text(verbatim: notReadyText(n, now: now))
                .font(.footnote.weight(.semibold))
                .foregroundStyle(LightStyle(.red).dot)
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 14)
            if i < s.notReadyNodes.count - 1 || s.hiddenNotReadyNodes > 0 {
              Divider().overlay(Theme.separator)
            }
          }
          if s.hiddenNotReadyNodes > 0 {
            moreRow(L10n.format("detail.moreNodes %lld", s.hiddenNotReadyNodes))
          }
        }
        .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
      }
    }
  }

  private func notReadyText(_ n: Kubepulse_V1_NotReadyNode, now: Date) -> String {
    guard n.hasSince else { return L10n.string("detail.notReady") }
    return L10n.format("detail.notReadyFor %@", L10n.duration(since: n.since.date, now: now))
  }

  @ViewBuilder
  private func pods(_ s: ClusterSummary, now: Date) -> some View {
    VStack(alignment: .leading, spacing: 10) {
      SectionTitle("detail.crashingPods")
      if s.crashingPods.isEmpty && s.hiddenCrashingPods == 0 {
        okRow("detail.noCrashingPods")
      } else {
        ForEach(Array(s.crashingPods.enumerated()), id: \.offset) { _, pod in
          Card {
            VStack(alignment: .leading, spacing: 6) {
              HStack(spacing: 8) {
                Text(verbatim: pod.name)
                  .font(.system(.subheadline, design: .monospaced).weight(.medium))
                  .foregroundStyle(Theme.text)
                  .lineLimit(1)
                  .truncationMode(.middle)
                Spacer(minLength: 8)
                Text(verbatim: "\(pod.restarts)×")
                  .font(.caption.weight(.semibold))
                  .foregroundStyle(Theme.warningText)
                  .padding(.horizontal, 8)
                  .padding(.vertical, 3)
                  .background(Theme.warningBackground, in: RoundedRectangle(cornerRadius: 8))
                  .accessibilityLabel(Text(L10n.format("detail.restarts %lld", Int(pod.restarts))))
              }
              Text(verbatim: ClusterSummary.podLine(pod, now: now))
                .font(.footnote)
                .foregroundStyle(Theme.secondary)
                .lineLimit(1)
            }
          }
        }
        if s.hiddenCrashingPods > 0 {
          moreRow(L10n.format("detail.moreCrashing %lld", s.hiddenCrashingPods))
            .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
        }
      }
    }
  }

  private func okRow(_ key: LocalizedStringKey) -> some View {
    Card {
      HStack(spacing: 12) {
        Image(systemName: "checkmark")
          .font(.system(size: 15, weight: .bold))
          .foregroundStyle(Color(light: 0x15803D, dark: 0x86EFAC))
          .frame(width: 32, height: 32)
          .background(Color(light: 0xDCFCE7, dark: 0x052E16), in: RoundedRectangle(cornerRadius: 10))
        Text(key).font(.subheadline).foregroundStyle(Theme.text)
      }
    }
  }

  private func moreRow(_ text: String) -> some View {
    Text(verbatim: text)
      .font(.subheadline.weight(.semibold))
      .foregroundStyle(Theme.secondary)
      .frame(maxWidth: .infinity, alignment: .leading)
      .padding(.horizontal, 16)
      .padding(.vertical, 14)
  }

  // MARK: Info

  private func info(record: ClusterRecord, summary s: ClusterSummary, now: Date) -> some View {
    Card {
      VStack(spacing: 10) {
        infoRow("detail.lastPulse", s.receivedAt.map { L10n.age(since: $0, now: now) } ?? L10n.string("detail.noPulse"))
        if case .invite(let person, _) = record.config.access {
          infoRow("detail.access", L10n.format("cluster.viaInvite %@", person))
        } else {
          infoRow("detail.signedInAs", signedIn(record))
        }
        infoRow("detail.deviceValid", deviceValid(record, now: now))
      }
    }
  }

  private func infoRow(_ label: LocalizedStringKey, _ value: String) -> some View {
    HStack(alignment: .firstTextBaseline) {
      Text(label).foregroundStyle(Theme.secondary)
      Spacer(minLength: 12)
      Text(verbatim: value)
        .fontWeight(.medium)
        .foregroundStyle(Theme.text)
        .multilineTextAlignment(.trailing)
    }
    .font(.footnote)
    .accessibilityElement(children: .combine)
  }

  private func signedIn(_ record: ClusterRecord) -> String {
    let host = record.config.oidc.map { $0.issuer.host() ?? $0.issuer.absoluteString } ?? ""
    guard let name = record.signedInAs else { return host }
    return "\(name) · \(host)"
  }

  private func deviceValid(_ record: ClusterRecord, now: Date) -> String {
    let date = record.deviceNotAfter.formatted(date: .abbreviated, time: .omitted)
    let days = Int(record.deviceNotAfter.timeIntervalSince(now) / 86_400)
    if record.deviceNotAfter <= now { return L10n.string("detail.deviceExpired") }
    return L10n.format("detail.validUntil %@ %lld", date, max(0, days))
  }

  // MARK: Zustände ohne Daten, Erneuerung

  private func needsAction(record: ClusterRecord, summary s: ClusterSummary, now: Date) -> Bool {
    // Eingeladene Geräte melden sich nie an: Verlängern läuft selbst, sonst neue Einladung.
    if record.config.isInvite { return false }
    if record.needsRenewal(now: now) { return true }
    switch s.state {
    case .loginRequired, .deviceExpired: return true
    default: return false
    }
  }

  private func renewCard(record: ClusterRecord, summary s: ClusterSummary) -> some View {
    VStack(alignment: .leading, spacing: 12) {
      RenewalBanner()
      Button {
        Task { await model.renew(id) }
      } label: {
        HStack(spacing: 8) {
          if model.busy != nil { ProgressView().tint(Theme.primaryButtonText) }
          Text("detail.renew")
        }
        .font(.headline)
        .frame(maxWidth: .infinity, minHeight: 50)
        .foregroundStyle(Theme.primaryButtonText)
        .background(Theme.primaryButton, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
      }
      .disabled(model.busy != nil)
    }
  }

  /// Zugang entzogen oder abgelaufen (Einladung): neue Einladung scannen oder entfernen.
  private var newInvitationCard: some View {
    VStack(alignment: .leading, spacing: 12) {
      Button {
        // Hinzufügen öffnet die Übersicht; die neue Einladung ersetzt diesen Cluster.
        session.openAddRequested = true
        dismiss()
      } label: {
        Label("detail.scanNewInvitation", systemImage: "qrcode.viewfinder")
          .font(.headline)
          .frame(maxWidth: .infinity, minHeight: 50)
          .foregroundStyle(Theme.primaryButtonText)
          .background(Theme.primaryButton, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
      }
      .disabled(model.busy != nil)
      Button(role: .destructive) {
        confirmRemove = true
      } label: {
        Text("detail.remove").font(.body.weight(.semibold)).frame(maxWidth: .infinity, minHeight: 44)
      }
      .disabled(model.busy != nil)
    }
  }

  /// Erklärung bei Zuständen ohne (frische) Daten.
  private func stateNote(_ s: ClusterSummary) -> String? {
    switch s.state {
    case .noConnection: return L10n.string("note.noConnection")
    case .notAuthorized: return L10n.string("note.notAuthorized")
    case .deviceExpired where s.invite: return L10n.string("note.inviteExpired")
    case .loginRequired, .deviceExpired: return nil
    case .updateRequired: return L10n.string("note.updateRequired")
    case .agentTooOld: return L10n.string("note.agentTooOld")
    case .accessRevoked: return L10n.string("note.accessRevoked")
    case .live: return s.isStale ? L10n.string("note.stale") : nil
    }
  }
}
