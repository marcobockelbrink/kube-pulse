import KubePulseKit
import SwiftUI

/// Detail eines Clusters: Farbe, Zahlen, Auslastung als Tachos (`LoadGauges`),
/// nicht bereite Nodes und Node-Hinweise, hängende Rollouts, Pods mit Problemen
/// (crashend, hängend) nach Namespace, Auslastung je Node (`NodeLoad`), Verlauf (letzte
/// Einträge), Sicherheitslücken, Zertifikate, letzter Puls, angemeldet als, Gerät gültig bis.
struct ClusterDetailView: View {
  @EnvironmentObject private var model: AppModel
  @EnvironmentObject private var session: AppSession
  @Environment(\.dismiss) private var dismiss
  @Environment(\.isDemo) private var isDemo
  @Environment(\.dynamicTypeSize) private var dynamicTypeSize
  @Environment(\.openURL) private var openURL
  let id: UUID
  @State private var confirmRemove = false
  /// Aufgeklappte Pod-Zeilen (`namespace/name/art`).
  @State private var expandedPods: Set<String> = []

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
    return ScrollViewReader { proxy in ScrollView {
      VStack(alignment: .leading, spacing: 18) {
        header(record: record, summary: s)
        // Direkt unter dem Kopf, auch bei Rot; Listen darunter bleiben wie sie sind.
        if let update = s.update { platformUpdateCard(update, now: now) }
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
          // Ältere Agenten melden keine Auslastung: dann gibt es beide Abschnitte nicht.
          if let resources = s.resources {
            LoadGauges(resources: resources, isStale: s.isStale)
          }
          nodes(s, now: now)
          // Über den Pods: crashende Pods eines Rollouts verweisen auf ihn.
          if s.showsRollouts { rollouts(s, now: now).id("rollouts") }
          pods(s, now: now)
          // Unter den Problemen, damit bis zu 20 Zeilen sie nicht nach unten schieben.
          let nodeResources = s.nodeResources
          if !nodeResources.isEmpty {
            NodeLoad(nodes: nodeResources, note: s.nodesListedNote(), isStale: s.isStale)
          }
          if let info = s.clusterInfo { versions(info, now: now).id("versions") }
          if let cve = s.cve { vulnerabilities(cve, now: now).id("cve") }
          if s.showsCerts, let certs = s.certs { certificates(certs, now: now).id("certs") }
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
    .readableColumn()
    #if DEBUG
      // Bildschirmfotos: `-KPDemoScrollCVE` springt zum Abschnitt „Sicherheitslücken“,
      // `-KPDemoScrollVersions` zu „Cluster“, `-KPDemoScrollRollouts` zu „Rollouts“, `-KPDemoScrollCerts` zu „Zertifikate“.
      .onAppear {
        let arguments = ProcessInfo.processInfo.arguments
        if arguments.contains("-KPDemoScrollCVE") { proxy.scrollTo("cve", anchor: .top) }
        if arguments.contains("-KPDemoScrollRollouts") { proxy.scrollTo("rollouts", anchor: .top) }
        if arguments.contains("-KPDemoScrollVersions") { proxy.scrollTo("versions", anchor: .top) }
        if arguments.contains("-KPDemoScrollCerts") { proxy.scrollTo("certs", anchor: .top) }
      }
    #endif
    }
  }

  // MARK: Kopf

  private func header(record: ClusterRecord, summary s: ClusterSummary) -> some View {
    let style = LightStyle(s)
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
          if s.isUpdating, let update = s.update {
            // Blau: statt „Grün · …“ der Satz zum Update; vorgelesen mit Komma.
            Text(verbatim: PlatformUpdateText.unbreakable(PlatformUpdateText.headline(update)))
              .font(.subheadline.weight(.semibold))
              .foregroundStyle(style.headerSecondary)
              .accessibilityLabel(Text(verbatim: PlatformUpdateText.spoken(update)))
          } else {
            Text(verbatim: s.statusLine())
              .font(.subheadline.weight(.semibold))
              .foregroundStyle(style.headerSecondary)
          }
        }
      }
      if let p = s.pulse {
        // Bei sehr großer Schrift untereinander, sonst bricht „13/14“ mitten in der Zahl um.
        let tiles = dynamicTypeSize.isAccessibilitySize ? AnyLayout(VStackLayout(spacing: 8)) : AnyLayout(HStackLayout(spacing: 8))
        tiles {
          tile("\(p.nodesReady)/\(p.nodesTotal)", "detail.nodesReady", style: style)
          tile("\(p.podsRunning)", "detail.podsRunning", style: style)
          let pods = s.podsTile
          tile("\(pods.value)", LocalizedStringKey(pods.labelKey), style: style,
               highlight: pods.value > 0 ? style.headerSecondary : nil)
        }
        .opacity(s.isStale ? 0.55 : 1)
      }
    }
    .padding(20)
    .background(style.headerBackground, in: RoundedRectangle(cornerRadius: 24, style: .continuous))
    .accessibilityElement(children: .combine)
  }

  /// Karte „Plattform-Update“: Titel links, Beginn rechts, Balken und Stand. Ohne Gesamtzahl kein Balken und
  /// kein Stand. Ein Element für VoiceOver; das Symbol steht still (keine Animation), die Farbe ist nie das
  /// einzige Zeichen (Titel und Symbol stehen da).
  private func platformUpdateCard(_ u: PlatformUpdate, now: Date) -> some View {
    let style = LightStyle.updating
    let since = PlatformUpdateText.cardSince(u, now: now)
    let progress = PlatformUpdateText.unbreakable(PlatformUpdateText.cardProgress(u))
    let title = PlatformUpdateText.cardTitle()
    let layout = dynamicTypeSize.isAccessibilitySize ? AnyLayout(VStackLayout(alignment: .leading, spacing: 4)) : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: 8))
    return Card {
      VStack(alignment: .leading, spacing: 10) {
        layout {
          Label {
            Text(verbatim: title).font(.subheadline.weight(.semibold)).foregroundStyle(Theme.text)
          } icon: {
            Image(systemName: style.symbol).foregroundStyle(style.dot)
          }
          if !since.isEmpty {
            if !dynamicTypeSize.isAccessibilitySize { Spacer(minLength: 8) }
            Text(verbatim: since).font(.footnote).foregroundStyle(Theme.secondary)
          }
        }
        if u.total > 0 {
          GeometryReader { geo in
            ZStack(alignment: .leading) {
              Capsule().fill(Theme.control)
              Capsule().fill(style.dot).frame(width: geo.size.width * CGFloat(u.done) / CGFloat(u.total))
            }
          }
          .frame(height: 8)
          Text(verbatim: progress).font(.footnote).foregroundStyle(Theme.secondary)
        }
      }
    }
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text(verbatim: [title, progress, since].filter { !$0.isEmpty }.joined(separator: ", ")))
  }

  private func tile(_ value: String, _ label: LocalizedStringKey, style: LightStyle, highlight: Color? = nil) -> some View {
    VStack(alignment: .leading, spacing: 2) {
      Text(verbatim: value)
        .font(.title3.weight(.bold))
        .foregroundStyle(highlight ?? style.headerText)
      // Eine Zeile („mit Problemen“ bräche sonst um); bei sehr großer Schrift zwei.
      Text(label)
        .font(.caption)
        .foregroundStyle(style.headerText.opacity(0.85))
        .lineLimit(dynamicTypeSize.isAccessibilitySize ? 2 : 1)
        .minimumScaleFactor(0.8)
    }
    .frame(maxWidth: .infinity, alignment: .leading)
    .padding(.horizontal, 10)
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
            // Nur „nicht bereit“ ist rot; beitretende und Nodes in Wartung sind grau (sie färben die Ampel nicht).
            let kind = NodeKind(n.state)
            let tone = LightStyle(kind == .notReady ? .red : .grey).dot
            HStack(spacing: 12) {
              Dot(color: tone)
              VStack(alignment: .leading, spacing: 2) {
                // Name und Grund sind schon gesäubert (`PulseDetails`).
                let reason = n.reason
                Text(verbatim: n.name)
                  .font(.system(.subheadline, design: .monospaced).weight(.medium))
                  .foregroundStyle(Theme.text)
                  .lineLimit(1)
                  .truncationMode(.middle)
                if !reason.isEmpty {
                  Text(verbatim: reason).font(.caption).foregroundStyle(Theme.secondary).lineLimit(1)
                }
              }
              Spacer(minLength: 8)
              Text(verbatim: NodeText.state(kind, since: n.hasSince ? n.since.agentDate : nil, now: now))
                .font(.footnote.weight(.semibold))
                .foregroundStyle(tone)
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
      nodeNotices(s)
    }
  }

  /// Nodes, die arbeiten, aber Aufmerksamkeit brauchen (Druck, gesperrt). Ändern die Farbe nie.
  @ViewBuilder
  private func nodeNotices(_ s: ClusterSummary) -> some View {
    // Nur Hinweise mit bekannter Angabe (`PulseDetails`): der Text ist nie leer.
    let notices = s.nodeNotices.map { (name: $0.name, text: ProblemText.notice($0)) }
    if s.showsNodeNotices {
      VStack(spacing: 0) {
        ForEach(Array(notices.enumerated()), id: \.offset) { i, n in
          HStack(spacing: 12) {
            Dot(color: LightStyle(.grey).dot)
            VStack(alignment: .leading, spacing: 2) {
              Text(verbatim: n.name)
                .font(.system(.subheadline, design: .monospaced).weight(.medium))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .truncationMode(.middle)
              Text(verbatim: n.text).font(.caption).foregroundStyle(Theme.secondary)
            }
            Spacer(minLength: 0)
          }
          .padding(.horizontal, 16)
          .padding(.vertical, 14)
          .accessibilityElement(children: .ignore)
          .accessibilityLabel(Text(verbatim: "\(n.name), \(L10n.string("detail.nodeNotice")): \(n.text)"))
          if i < notices.count - 1 || s.hiddenNodeNotices > 0 {
            Divider().overlay(Theme.separator)
          }
        }
        if s.hiddenNodeNotices > 0 {
          moreRow(L10n.format("detail.moreNodes %lld", s.hiddenNodeNotices))
        }
      }
      .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
    }
  }

  /// Hängende Rollouts (längste zuerst): Name, Art, Grund; darunter Namespace und seit wann.
  private func rollouts(_ s: ClusterSummary, now: Date) -> some View {
    VStack(alignment: .leading, spacing: 10) {
      SectionTitle("detail.rollouts")
      VStack(spacing: 0) {
        ForEach(Array(s.stuckRollouts.enumerated()), id: \.offset) { i, r in
          rolloutRow(r, now: now)
          if i < s.stuckRollouts.count - 1 || s.hiddenRollouts > 0 {
            Divider().overlay(Theme.separator)
          }
        }
        if s.hiddenRollouts > 0 {
          // Schlüssel der Pod-Liste wiederverwendet: der Text ist neutral („+N weitere“).
          moreRow(L10n.format("detail.moreCrashing %lld", s.hiddenRollouts))
        }
      }
      .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
    }
  }

  private func rolloutRow(_ r: ProblemRollout, now: Date) -> some View {
    // Alles schon gesäubert (`Rollouts.list`).
    let text = ProblemText.rollout(r)
    var placeParts = [r.namespace]
    if let since = r.since { placeParts.append(ProblemText.since(since, now: now)) }
    let place = placeParts.joined(separator: " · ")
    return VStack(alignment: .leading, spacing: 4) {
      HStack(spacing: 8) {
        Text(verbatim: r.name)
          .font(.system(.subheadline, design: .monospaced).weight(.medium))
          .foregroundStyle(Theme.text)
          .lineLimit(1)
          .truncationMode(.middle)
        Spacer(minLength: 8)
        if !r.kind.isEmpty {
          Text(verbatim: r.kind)
            .font(.caption.weight(.semibold))
            .foregroundStyle(Theme.warningText)
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .background(Theme.warningBackground, in: RoundedRectangle(cornerRadius: 8))
            .lineLimit(1)
        }
      }
      Text(verbatim: text).font(.footnote).foregroundStyle(Theme.text)
      Text(verbatim: place).font(.caption).foregroundStyle(Theme.secondary).lineLimit(1).truncationMode(.middle)
    }
    .padding(.horizontal, 16)
    .padding(.vertical, 12)
    .frame(maxWidth: .infinity, alignment: .leading)
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text(verbatim: [r.kind, text, place].filter { !$0.isEmpty }.joined(separator: ", ")))
  }

  /// Crashende und hängende Pods, nach Namespace gruppiert (meiste Probleme zuerst).
  @ViewBuilder
  private func pods(_ s: ClusterSummary, now: Date) -> some View {
    let groups = s.problemGroups
    VStack(alignment: .leading, spacing: 10) {
      SectionTitle(LocalizedStringKey(s.podsSectionKey))
      if groups.isEmpty && s.hiddenProblemPods == 0 {
        okRow("detail.noCrashingPods")
      } else {
        ForEach(Array(groups.enumerated()), id: \.offset) { _, group in
          VStack(spacing: 0) {
            HStack(spacing: 8) {
              Text(verbatim: group.namespace)
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .truncationMode(.middle)
              Spacer(minLength: 8)
              Text(verbatim: "\(group.pods.count)")
                .font(.subheadline.weight(.semibold).monospacedDigit())
                .foregroundStyle(Theme.secondary)
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 12)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(Text(verbatim:
              "\(group.namespace), \(L10n.format("detail.problemsInNamespace %lld", group.pods.count))"))
            .accessibilityAddTraits(.isHeader)
            ForEach(Array(group.pods.enumerated()), id: \.offset) { _, pod in
              Divider().overlay(Theme.separator)
              podRow(pod, now: now)
            }
          }
          .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
        }
        if s.hiddenProblemPods > 0 {
          moreRow(L10n.format("detail.moreCrashing %lld", s.hiddenProblemPods))
            .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
        }
      }
    }
  }

  /// Zeile eines Pods: Name, Art, darunter Grund und Zahlen. Antippen zeigt,
  /// was der Agent darüber hinaus liefert (Container, „seit …“, Image).
  @ViewBuilder
  private func podRow(_ pod: ProblemPod, now: Date) -> some View {
    let key = "\(pod.namespace)/\(pod.name)/\(pod.kind)"
    let details = ProblemText.details(pod, now: now)
    let open = !details.isEmpty && expandedPods.contains(key)
    let line = ProblemText.line(pod, now: now)
    let row = VStack(alignment: .leading, spacing: 4) {
      HStack(spacing: 8) {
        Text(verbatim: pod.name)
          .font(.system(.subheadline, design: .monospaced).weight(.medium))
          .foregroundStyle(Theme.text)
          .lineLimit(1)
          .truncationMode(.middle)
        Spacer(minLength: 8)
        Text(verbatim: ProblemText.kind(pod.kind))
          .font(.caption.weight(.semibold))
          .foregroundStyle(Theme.warningText)
          .padding(.horizontal, 8)
          .padding(.vertical, 3)
          .background(Theme.warningBackground, in: RoundedRectangle(cornerRadius: 8))
        if !details.isEmpty {
          Image(systemName: "chevron.down")
            .font(.caption.weight(.semibold))
            .foregroundStyle(Theme.secondary.opacity(0.6))
            .rotationEffect(.degrees(open ? 180 : 0))
        }
      }
      if !line.isEmpty {
        Text(verbatim: line).font(.footnote).foregroundStyle(Theme.secondary)
      }
      if open {
        ForEach(Array(details.enumerated()), id: \.offset) { _, detail in
          Text(verbatim: detail)
            .font(.footnote)
            .foregroundStyle(Theme.secondary)
            .lineLimit(3)
            .truncationMode(.middle)
        }
      }
    }
    .padding(.horizontal, 16)
    .padding(.vertical, 12)
    .frame(maxWidth: .infinity, alignment: .leading)
    .contentShape(Rectangle())
    let spoken = ProblemText.spoken(pod, expanded: open, now: now)
    if details.isEmpty {
      row
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(Text(verbatim: spoken))
    } else {
      Button {
        withAnimation(.easeInOut(duration: 0.2)) {
          if open { expandedPods.remove(key) } else { expandedPods.insert(key) }
        }
      } label: {
        row
      }
      .buttonStyle(.plain)
      .accessibilityLabel(Text(verbatim: spoken))
      .accessibilityValue(Text(open ? "detail.podExpanded" : "detail.podCollapsed"))
      .accessibilityHint(Text("detail.podHint"))
    }
  }

  // MARK: Versionen

  /// Was im Cluster läuft, neuerer Patch und Ende des Supports; ändert die Farbe nie.
  private func versions(_ info: ClusterInfo, now: Date) -> some View {
    VStack(alignment: .leading, spacing: 10) {
      SectionTitle("clusterInfo.title")
      Card {
        VStack(spacing: 12) {
          if let api = info.apiServer {
            versionRow("clusterInfo.kubernetes") {
              Text(verbatim: api)
              if let patch = ClusterInfoText.patch(info, now: now) {
                Text(verbatim: patch).font(.footnote).foregroundStyle(Theme.secondary)
              }
              if let support = ClusterInfoText.support(info, now: now) {
                let tone = info.supportTone(now: now)
                Label { Text(verbatim: support) } icon: {
                  if tone != .neutral { Image(systemName: "exclamationmark.triangle.fill") }
                }
                .font(.footnote.weight(tone == .neutral ? .regular : .semibold))
                .foregroundStyle(tone.color)
              }
            }
          }
          if !info.kubelets.isEmpty {
            versionRow("clusterInfo.nodes", spoken: ClusterInfoText.spoken(info.kubelets, hidden: info.hiddenKubelets)) {
              versionLines(ClusterInfoText.lines(info.kubelets, hidden: info.hiddenKubelets))
            }
          }
          if !info.systems.isEmpty {
            versionRow("clusterInfo.system", spoken: ClusterInfoText.spoken(info.systems, hidden: info.hiddenSystems)) {
              versionLines(ClusterInfoText.lines(info.systems, hidden: info.hiddenSystems))
            }
          }
        }
      }
    }
  }

  private func versionLines(_ lines: [String]) -> some View {
    ForEach(Array(lines.enumerated()), id: \.offset) { _, line in Text(verbatim: line) }
  }

  private func versionRow(
    _ label: LocalizedStringKey, spoken: String? = nil, @ViewBuilder value: () -> some View
  ) -> some View {
    // Bei sehr großer Schrift untereinander, sonst brechen Versionen mitten im Wort um.
    let stacked = dynamicTypeSize.isAccessibilitySize
    let layout = stacked ? AnyLayout(VStackLayout(alignment: .leading, spacing: 4)) : AnyLayout(HStackLayout(alignment: .firstTextBaseline))
    return layout {
      Text(label).foregroundStyle(Theme.secondary)
      if !stacked { Spacer(minLength: 12) }
      VStack(alignment: stacked ? .leading : .trailing, spacing: 3, content: value)
        .foregroundStyle(Theme.text)
        .multilineTextAlignment(stacked ? .leading : .trailing)
    }
    .frame(maxWidth: .infinity, alignment: .leading)
    .font(.subheadline)
    .accessibilityElement(children: spoken == nil ? .combine : .ignore)
    .accessibilityLabel(Text(label), isEnabled: spoken != nil)
    .accessibilityValue(Text(verbatim: spoken ?? ""), isEnabled: spoken != nil)
  }

  // MARK: Sicherheitslücken

  /// Offene CVEs im Kubernetes-Kern (vom Agenten abgeglichen); ändern die Farbe nie.
  @ViewBuilder
  private func vulnerabilities(_ cve: CVEList, now: Date) -> some View {
    VStack(alignment: .leading, spacing: 10) {
      HStack(alignment: .firstTextBaseline) {
        SectionTitle("cve.title")
        Spacer(minLength: 8)
        if cve.state == .ok, let at = cve.listTime {
          let stale = cve.isStale(now: now)
          // Veraltet (älter als 24 h): Stand in Gelb, damit niemand einer alten Lage traut.
          Label {
            Text(verbatim: L10n.format("cve.asOf %@", L10n.age(since: at, now: now)))
          } icon: {
            if stale { Image(systemName: "exclamationmark.triangle.fill") }
          }
          .labelStyle(.titleAndIcon)
          .font(.caption.weight(stale ? .semibold : .regular))
          .foregroundStyle(stale ? Theme.warningText : Theme.secondary)
          .accessibilityLabel(Text(verbatim: L10n.format("cve.asOf %@", L10n.age(since: at, now: now))
            + (stale ? ", " + L10n.string("cve.staleHint") : "")))
        }
      }
      switch cve.state {
      case .agentTooOld: cveNote("cve.agentTooOld")
      case .noPush: cveNote("cve.noPush")
      case .pending: cveNote("cve.pending")
      case .ok:
        if cve.total == 0 {
          okRow("cve.none")
        } else {
          VStack(spacing: 0) {
            ForEach(Array(cve.vulnerabilities.enumerated()), id: \.offset) { i, v in
              vulnerabilityRow(v)
              if i < cve.vulnerabilities.count - 1 || cve.hidden > 0 {
                Divider().overlay(Theme.separator)
              }
            }
            if cve.hidden > 0 {
              moreRow(L10n.format("cve.more %lld", cve.hidden))
            }
          }
          .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
        }
      }
    }
  }

  private func cveNote(_ key: LocalizedStringKey) -> some View {
    Card {
      Label { Text(key) } icon: { Image(systemName: "info.circle") }
        .font(.subheadline)
        .foregroundStyle(Theme.secondary)
    }
  }

  /// CVE-Nummer, Schweregrad, Komponente; darunter Versionen und Fix, Link nur bei `https`.
  private func vulnerabilityRow(_ v: Vulnerability) -> some View {
    VStack(alignment: .leading, spacing: 4) {
      HStack(spacing: 8) {
        Text(verbatim: v.id)
          .font(.system(.subheadline, design: .monospaced).weight(.medium))
          .foregroundStyle(Theme.text)
          .lineLimit(1)
          .truncationMode(.middle)
        Text(verbatim: CVEText.level(v.level))
          .font(.caption.weight(.semibold))
          .foregroundStyle(v.level.color)
        Spacer(minLength: 8)
        Text(verbatim: v.component)
          .font(.caption)
          .foregroundStyle(Theme.secondary)
          .lineLimit(1)
      }
      Text(verbatim: CVEText.versions(v))
        .font(.footnote)
        .foregroundStyle(Theme.secondary)
      if v.managed {
        Label { Text("cve.managed") } icon: { Image(systemName: "info.circle") }
          .font(.caption)
          .foregroundStyle(Theme.secondary)
      }
      if let url = v.url {
        // Nur geprüfte https-Links (`Vulnerability.safeURL`), geöffnet im Browser.
        Button {
          openURL(url)
        } label: {
          Label("cve.details", systemImage: "arrow.up.right.square")
            .font(.footnote.weight(.semibold))
        }
        .buttonStyle(.borderless)
        .tint(Theme.accent)
        .accessibilityHint(Text(verbatim: url.host() ?? ""))
      }
    }
    .padding(.horizontal, 16)
    .padding(.vertical, 12)
    .frame(maxWidth: .infinity, alignment: .leading)
  }

  // MARK: Zertifikate

  /// Ablaufende Kern-Zertifikate (vom Agenten ohne Secrets gelesen); ändern die Farbe nie.
  @ViewBuilder
  private func certificates(_ certs: CertList, now: Date) -> some View {
    VStack(alignment: .leading, spacing: 10) {
      HStack(alignment: .firstTextBaseline) {
        SectionTitle("cert.title")
        Spacer(minLength: 8)
        if let at = certs.checkedTime {
          Text(verbatim: L10n.format("cert.checked %@", L10n.age(since: at, now: now)))
            .font(.caption)
            .foregroundStyle(Theme.secondary)
        }
      }
      if !certs.certificates.isEmpty {
        VStack(spacing: 0) {
          ForEach(Array(certs.certificates.enumerated()), id: \.offset) { i, c in
            certificateRow(c, in: certs, now: now)
            if i < certs.certificates.count - 1 || certs.hidden > 0 {
              Divider().overlay(Theme.separator)
            }
          }
          if certs.hidden > 0 {
            moreRow(L10n.format("cert.more %lld", certs.hidden))
          }
        }
        .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
      }
      ForEach(CertText.kubeletLines(certs), id: \.self) { line in
        Label { Text(verbatim: line) } icon: { Image(systemName: "info.circle") }
          .font(.footnote)
          .foregroundStyle(Theme.secondary)
          .padding(.horizontal, 4)
      }
    }
  }

  /// Art und Name des Hauptfundorts, Restlaufzeit in der Farbe der Stufe; darunter weitere Fundorte und der Stand.
  private func certificateRow(_ c: CertEntry, in certs: CertList, now: Date) -> some View {
    let tone = c.tone(now: now)
    let remaining = CertText.remaining(c.notAfter, now: now)
    var notes: [String] = []
    if c.moreLocations > 0 { notes.append(L10n.format("cert.moreLocations %lld", c.moreLocations)) }
    if certs.isLastReadStale(c), let at = c.lastRead {
      notes.append(L10n.format("cert.lastRead %@", L10n.age(since: at, now: now)))
    }
    return VStack(alignment: .leading, spacing: 4) {
      // Erste Zeile Art und Restlaufzeit, zweite der Name über die volle Breite: Er wird nur gekürzt (in der
      // Mitte), wenn er auch dort nicht passt, nie wegen Art und Restlaufzeit.
      HStack(alignment: .firstTextBaseline, spacing: 8) {
        Text(verbatim: c.kind)
          .font(.caption.weight(.semibold))
          .foregroundStyle(Theme.secondary)
          .lineLimit(1)
        Spacer(minLength: 8)
        Text(verbatim: remaining)
          .font(.caption.weight(tone == .neutral ? .regular : .semibold))
          .foregroundStyle(tone.color)
          .lineLimit(1)
          .fixedSize()
      }
      Text(verbatim: c.name)
        .font(.system(.subheadline, design: .monospaced).weight(.medium))
        .foregroundStyle(Theme.text)
        .lineLimit(1)
        .truncationMode(.middle)
      if !notes.isEmpty {
        Text(verbatim: notes.joined(separator: " · "))
          .font(.footnote)
          .foregroundStyle(Theme.secondary)
      }
    }
    .padding(.horizontal, 16)
    .padding(.vertical, 12)
    .frame(maxWidth: .infinity, alignment: .leading)
    .accessibilityElement(children: .combine)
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
    case .noConnection: return s.isSleeping ? L10n.string("note.sleeping") : L10n.string("note.noConnection")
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
