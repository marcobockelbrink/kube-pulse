import KubePulseKit
import SwiftUI

/// Startseite: großer Kreis mit dem schlimmsten Zustand über alle Cluster, ein
/// Satz dazu, darunter je Cluster eine Zeile (schlimmste zuerst).
struct OverviewView: View {
  @EnvironmentObject private var model: AppModel
  @EnvironmentObject private var session: AppSession
  @Environment(\.isDemo) private var isDemo
  @Environment(\.verticalSizeClass) private var verticalSizeClass
  @Binding var path: [UUID]
  @State private var showAdd = false
  @State private var showHistory = false

  /// Nur ein Blatt zugleich: zwei `.sheet` an derselben Ansicht schließen sich
  /// gegenseitig aus, ein Link bei offenen Einstellungen bliebe sonst unsichtbar.
  private enum Sheet: Identifiable {
    case settings, add
    var id: Self { self }
  }

  var body: some View {
    TimelineView(.periodic(from: .now, by: 1)) { context in
      content(now: context.date)
    }
    // Ziehen: graue Cluster sofort neu verbinden, ganzen Agent-Verlauf holen.
    .refreshable { await model.refresh(nil) }
    .background(Theme.background.ignoresSafeArea())
    .toolbar(.hidden, for: .navigationBar)
    .navigationDestination(isPresented: $showHistory) { EventLogView(clusterID: nil) }
    #if DEBUG
      .onAppear {
        let arguments = ProcessInfo.processInfo.arguments
        if arguments.contains("-KPDemoHistory") { showHistory = true }
        // Prüfung und Bildschirmfotos hoch oder quer (der Simulator läuft hier ohne Oberfläche).
        if let i = arguments.firstIndex(of: "-KPDemoOrientation"), i + 1 < arguments.count,
          let scene = UIApplication.shared.connectedScenes.first as? UIWindowScene
        {
          let mask: UIInterfaceOrientationMask = arguments[i + 1] == "landscape" ? .landscapeRight : .portrait
          scene.requestGeometryUpdate(.iOS(interfaceOrientations: mask))
        }
      }
    #endif
    // „Eigenen Cluster hinzufügen“ aus der Demo: hier im echten Modell öffnen.
    .onChange(of: session.openAddRequested, initial: true) { _, requested in
      guard requested, !isDemo else { return }
      session.openAddRequested = false
      showAdd = true
    }
    .errorAlert(enabled: sheet.wrappedValue == nil)
    // Einmal nach dem Update auf die Push-Version (nur mit vorhandenen Clustern).
    .alert(
      "push.intro.title",
      isPresented: Binding(
        get: { model.showPushIntro && sheet.wrappedValue == nil && !model.isLocked },
        set: { if !$0 { model.dismissPushIntro() } })
    ) {
      Button("push.intro.setUp") {
        model.dismissPushIntro()
        model.showSettings = true
      }
      Button("push.intro.later", role: .cancel) { model.dismissPushIntro() }
    } message: {
      Text("push.intro.message")
    }
    .sheet(item: sheet) { s in
      switch s {
      case .settings: SettingsView().demoBanner().errorAlert().lockCover()
      case .add: AddClusterView().errorAlert().lockCover()
      }
    }
  }

  /// Hinzufügen hat Vorrang (Plus-Knopf oder ein Link wartet auf Bestätigung);
  /// ein angenommener Link schließt die Einstellungen (`AppModel.add(link:)`).
  private var sheet: Binding<Sheet?> {
    Binding(
      get: {
        // Auch nach dem Hinzufügen offen, bis die Karte „Fertig“ gezeigt hat.
        if showAdd || model.pendingAdd != nil || model.addProgress != nil { return .add }
        return model.showSettings ? .settings : nil
      },
      set: { new in
        guard new == nil else { return }
        if showAdd || model.pendingAdd != nil || model.addProgress != nil {
          showAdd = false
          model.cancelAdd()
        } else {
          model.showSettings = false
        }
      })
  }

  private func content(now: Date) -> some View {
    let light = model.overall(at: now)
    let rows = model.rows(now: now)
    return ScrollView {
      VStack(spacing: 20) {
        header
        switch OverviewLayout.light(verticalSizeClass: verticalSizeClass) {
        case .large:
          BigLight(light: light)
            .padding(.top, 12)
          headline(light: light, rows: rows, now: now, alignment: .center)
        case .small:
          // Wenig Höhe (quer): Ampel klein neben dem Satz, die Liste bleibt sichtbar.
          HStack(spacing: 16) {
            BigLight(light: light, size: .small)
            headline(light: light, rows: rows, now: now, alignment: .leading)
            Spacer(minLength: 0)
          }
        }
        if model.needsAppUpdate {
          UpdateBanner()
        }
        if rows.contains(where: { $0.needsRenewal(now: now) }) {
          RenewalBanner()
        }
        VStack(spacing: 10) {
          ForEach(rows) { r in
            Button {
              path.append(r.id)
            } label: {
              ClusterRow(record: r, summary: model.summary(of: r.id, now: now), now: now)
            }
            .buttonStyle(.plain)
          }
        }
        if !rows.isEmpty || !model.events.isEmpty {
          HistoryButton(latest: model.events.first { $0.kind != .agentHistoryStart }, now: now) { showHistory = true }
            .accessibilityIdentifier("kp.overview.history")
        }
        if rows.isEmpty {
          Button {
            showAdd = true
          } label: {
            Label("overview.addFirst", systemImage: "plus")
              .font(.headline)
              .frame(maxWidth: .infinity, minHeight: 54)
              .foregroundStyle(Theme.primaryButtonText)
              .background(Theme.primaryButton, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
          }
          DemoStartButton { session.startDemo() }
        }
        footer.padding(.top, 8)
      }
      .padding(.horizontal, 20)
      .padding(.bottom, 28)
    }
    .readableColumn()
  }

  private var header: some View {
    HStack(alignment: .bottom) {
      VStack(alignment: .leading, spacing: 2) {
        Text(verbatim: "Kube Pulse")
          .font(.footnote.weight(.semibold))
          .textCase(.uppercase)
          .tracking(1)
          .foregroundStyle(Theme.secondary)
        Text("overview.title")
          .font(.system(size: 34, weight: .bold))
          .foregroundStyle(Theme.text)
      }
      Spacer()
      CircleButton(systemImage: "gearshape", label: "settings.title") { model.showSettings = true }
        .accessibilityIdentifier("kp.overview.settings")
      // In der Demo führt Hinzufügen hinaus (Demo endet, echtes Hinzufügen öffnet).
      CircleButton(systemImage: "plus", label: "add.title") {
        if isDemo { session.endDemoAndAddCluster() } else { showAdd = true }
      }
    }
    .padding(.top, 8)
  }

  @ViewBuilder
  private func headline(light: Light, rows: [ClusterRecord], now: Date, alignment: TextAlignment) -> some View {
    VStack(alignment: alignment == .leading ? .leading : .center, spacing: 6) {
      Text(verbatim: sentence(light: light, rows: rows, now: now))
        .font(.system(size: rows.isEmpty || light == .green ? 30 : 24, weight: .bold))
        .multilineTextAlignment(alignment)
        .foregroundStyle(Theme.text)
      Text(verbatim: subline(rows: rows, now: now))
        .font(.subheadline)
        .multilineTextAlignment(alignment)
        .foregroundStyle(Theme.secondary)
    }
    .accessibilityElement(children: .combine)
  }

  /// „Alles grün“ bzw. „Produktion: 1 Node nicht bereit“ (schlimmster Cluster).
  private func sentence(light: Light, rows: [ClusterRecord], now: Date) -> String {
    guard let worst = rows.first else { return L10n.string("overview.noClusters") }
    if light == .green { return L10n.string("overview.allGreen") }
    return "\(worst.config.name): \(model.summary(of: worst.id, now: now).reason())"
  }

  private func subline(rows: [ClusterRecord], now: Date) -> String {
    if rows.isEmpty { return L10n.string("overview.noClustersHint") }
    var ready = 0, others = 0
    let summaries = rows.map { model.summary(of: $0.id, now: now) }
    for s in summaries {
      if let p = s.pulse, !s.isStale { ready += Int(p.nodesReady) }
      if s.light != .green, !s.isSleeping { others += 1 }
    }
    var parts = [L10n.format("overview.clusters %lld", rows.count)]
    parts.append(L10n.format("overview.nodesReady %lld", ready))
    parts.append(ClusterSummary.overviewPods(summaries))
    if others > 1 { parts.append(L10n.format("overview.notGreen %lld", others)) }
    return parts.joined(separator: " · ")
  }

  private var footer: some View {
    HStack(spacing: 8) {
      Image(systemName: "eye")
      Text("overview.footer")
    }
    .font(.footnote)
    .foregroundStyle(Theme.secondary)
  }
}

/// „Demo ansehen“ auf dem Begrüßungsbildschirm, mit kurzem Hinweis darunter.
struct DemoStartButton: View {
  let action: () -> Void

  var body: some View {
    VStack(spacing: 8) {
      Button(action: action) {
        Label("demo.start", systemImage: "play.circle")
          .font(.headline)
          .frame(maxWidth: .infinity, minHeight: 54)
          .foregroundStyle(Theme.text)
          .background(Theme.control, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
      }
      .accessibilityHint(Text("demo.startHint"))
      Text("demo.startHint")
        .font(.footnote)
        .multilineTextAlignment(.center)
        .foregroundStyle(Theme.secondary)
        .accessibilityHidden(true)
    }
  }
}

/// Großer Kreis mit zwei Ringen, Farbe und Symbol des Zustands.
struct BigLight: View {
  let light: Light
  /// Klein (quer auf dem iPhone): gleiche Ringe, auf ein Drittel verkleinert.
  var size: OverviewLayout.LightSize = .large
  var body: some View {
    let style = LightStyle(light)
    let k: CGFloat = size == .large ? 1 : 64.0 / 184.0
    ZStack {
      Circle().fill(style.core.opacity(0.10)).frame(width: 184 * k, height: 184 * k)
      Circle().fill(style.core.opacity(0.18)).frame(width: 136 * k, height: 136 * k)
      Circle().fill(style.core).frame(width: 96 * k, height: 96 * k)
      Image(systemName: style.symbol)
        .font(.system(size: 44 * k, weight: .bold))
        .foregroundStyle(style.symbolColor)
    }
    .accessibilityElement()
    .accessibilityLabel(Text(LocalizedStringKey(light.nameKey)))
  }
}

struct ClusterRow: View {
  @Environment(\.isDemo) private var isDemo
  let record: ClusterRecord
  let summary: ClusterSummary
  let now: Date

  var body: some View {
    HStack(spacing: 12) {
      Dot(color: LightStyle(summary).dot)
      // Der Name geht vor: Wird es eng (iPhone Duo, große Schrift), kürzt zuerst der Grund rechts.
      Text(verbatim: record.config.name)
        .font(.body.weight(.semibold))
        .foregroundStyle(Theme.text)
        .lineLimit(1)
        .layoutPriority(1)
      if AgentUpdate.showHint(agent: summary.pulse?.agentVersion, app: AgentUpdate.appVersion, isDemo: isDemo) {
        Image(systemName: "arrow.up.circle.fill")
          .font(.footnote.weight(.semibold))
          .foregroundStyle(Theme.warningText)
          .accessibilityLabel(Text(L10n.string("overview.agentUpdate")))
      }
      // Sicherheitslücken: Schild und Anzahl, ändern die Ampel nie.
      if let badge = summary.cve?.badge { CVEBadge(badge: badge) }
      // Zertifikate, die in 30 Tagen oder früher ablaufen: Schlüssel und Anzahl, ändern die Ampel nie.
      if let badge = summary.certs?.badge(now: now) { CertBadge(badge: badge) }
      Spacer(minLength: 8)
      Text(verbatim: detail)
        .font(.footnote)
        .foregroundStyle(Theme.secondary)
        .lineLimit(1)
      Image(systemName: "chevron.right")
        .font(.footnote.weight(.semibold))
        .foregroundStyle(Theme.secondary.opacity(0.6))
    }
    .padding(.horizontal, 16)
    .padding(.vertical, 14)
    .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
    .contentShape(Rectangle())
    .accessibilityElement(children: .combine)
    .accessibilityAddTraits(.isButton)
  }

  /// „6/6 Nodes · vor 5 s“ bzw. Grund ohne Daten.
  private var detail: String {
    if let at = summary.receivedAt, summary.light == .green {
      return "\(summary.reason()) · \(L10n.age(since: at, now: now))"
    }
    if let at = summary.receivedAt, summary.isStale {
      return "\(summary.reason()) · \(L10n.age(since: at, now: now))"
    }
    return summary.reason()
  }
}

/// Knopf „Verlauf“ unter den Clustern, mit dem Alter des neuesten Eintrags.
struct HistoryButton: View {
  let latest: LogEntry?
  let now: Date
  let action: () -> Void

  var body: some View {
    Button(action: action) {
      HStack(spacing: 12) {
        Image(systemName: "clock.arrow.circlepath")
          .font(.body.weight(.semibold))
          .foregroundStyle(Theme.secondary)
          .accessibilityHidden(true)
        Text("history.title")
          .font(.body.weight(.semibold))
          .foregroundStyle(Theme.text)
        Spacer(minLength: 8)
        if let latest {
          Text(verbatim: L10n.age(since: latest.time, now: now))
            .font(.footnote)
            .foregroundStyle(Theme.secondary)
            .lineLimit(1)
        }
        Image(systemName: "chevron.right")
          .font(.footnote.weight(.semibold))
          .foregroundStyle(Theme.secondary.opacity(0.6))
          .accessibilityHidden(true)
      }
      .padding(.horizontal, 16)
      .padding(.vertical, 14)
      .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
      .contentShape(Rectangle())
    }
    .buttonStyle(.plain)
    .accessibilityElement(children: .combine)
  }
}

struct CircleButton: View {
  let systemImage: String
  let label: LocalizedStringKey
  let action: () -> Void
  var body: some View {
    Button(action: action) {
      Image(systemName: systemImage)
        .font(.system(size: 18, weight: .semibold))
        .frame(width: 44, height: 44)
        .foregroundStyle(Theme.text)
        .background(Theme.control, in: Circle())
    }
    .accessibilityLabel(Text(label))
  }
}

/// Sammelhinweis: mindestens ein Cluster verlangt eine neuere App.
struct UpdateBanner: View {
  var body: some View {
    VStack(alignment: .leading, spacing: 12) {
      HStack(spacing: 12) {
        Image(systemName: "arrow.down.app")
          .font(.title3)
        Text("update.banner")
          .font(.subheadline.weight(.semibold))
          .frame(maxWidth: .infinity, alignment: .leading)
      }
      .foregroundStyle(Theme.warningText)
      StoreButton()
    }
    .padding(.horizontal, 16)
    .padding(.vertical, 14)
    .background(Theme.warningBackground, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
  }
}

/// Öffnet Kube Pulse im App Store (aus TestFlight installiert: in TestFlight).
struct StoreButton: View {
  @Environment(\.openURL) private var openURL

  var body: some View {
    Button {
      Task { openURL(StoreLink.url(isTestFlight: await StoreLink.isTestFlight())) }
    } label: {
      Text("update.openStore")
        .font(.headline)
        .frame(maxWidth: .infinity, minHeight: 50)
        .foregroundStyle(Theme.primaryButtonText)
        .background(Theme.primaryButton, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
    }
  }
}

/// Hinweis ab Tag 20 der Kettenlaufzeit.
struct RenewalBanner: View {
  var body: some View {
    HStack(spacing: 12) {
      Image(systemName: "clock.badge.exclamationmark")
        .font(.title3)
      Text("renewal.banner")
        .font(.subheadline.weight(.semibold))
        .frame(maxWidth: .infinity, alignment: .leading)
    }
    .foregroundStyle(Theme.warningText)
    .padding(.horizontal, 16)
    .padding(.vertical, 14)
    .background(Theme.warningBackground, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
  }
}
