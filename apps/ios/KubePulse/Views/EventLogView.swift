import KubePulseKit
import SwiftUI

/// Texte des Verlaufs in der Sprache der Anzeige. Das Log speichert Gründe
/// sprachneutral (Node-Name, `ns/pod (N×)`, `ns/pod [Grund]`, `+N`); die Wörter kommen erst hier dazu.
enum EventText {
  static func title(_ e: LogEntry, language: String? = nil) -> String {
    switch e.kind {
    case .colorChange:
      return "\(lightName(e.from, language)) → \(lightName(e.to, language))"
    case .clusterAdded: return L10n.string("event.clusterAdded", language: language)
    case .clusterRemoved: return L10n.string("event.clusterRemoved", language: language)
    case .deviceEnrolled: return L10n.string("event.deviceEnrolled", language: language)
    case .deviceRenewed: return L10n.string("event.deviceRenewed", language: language)
    case .loginRequired: return L10n.string("state.loginRequired", language: language)
    case .notAuthorized: return L10n.string("state.notAuthorized", language: language)
    case .connectionLost: return L10n.string("event.connectionLost", language: language)
    case .connectionRestored: return L10n.string("event.connectionRestored", language: language)
    case .agentHistoryStart: return L10n.string("event.agentHistoryStart", language: language)
    case .historyGap: return L10n.string("event.historyGap", language: language)
    case .historyTruncated: return L10n.string("event.historyTruncated", language: language)
    case .nodeLost: return nodeTitle("event.nodeLost %@", e, language)
    case .nodeRemovedAutoscaler: return nodeTitle("event.nodeRemovedAutoscaler %@", e, language)
    case .nodeRemovedMaintenance: return nodeTitle("event.nodeRemovedMaintenance %@", e, language)
    case .nodeRemoved: return nodeTitle("event.nodeRemoved %@", e, language)
    case .nodeJoined: return nodeTitle("event.nodeJoined %@", e, language)
    case .nodeChanged: return nodeTitle("event.nodeChanged %@", e, language)
    }
  }

  /// „node-3 verschwunden (…)“: Der Name steht im Titel (gesäubert, nie leer).
  private static func nodeTitle(_ key: String, _ e: LogEntry, _ language: String?) -> String {
    L10n.format(key, e.reasons.first ?? EventLog.emptyName, language: language)
  }

  /// Erklärung für Zeilen, die Fragen aufwerfen (Lücke, Kürzung); sonst nil.
  static func help(_ e: LogEntry, language: String? = nil) -> String? {
    switch e.kind {
    case .historyGap: L10n.string("event.historyGap.help", language: language)
    case .historyTruncated: L10n.string("event.historyTruncated.help", language: language)
    default: nil
    }
  }

  /// Für VoiceOver: „von Grün zu Gelb“ statt des Pfeils.
  static func spokenTitle(_ e: LogEntry, language: String? = nil) -> String {
    guard e.kind == .colorChange else { return title(e, language: language) }
    return L10n.format("event.colorChangeSpoken %@ %@", lightName(e.from, language), lightName(e.to, language),
                       language: language)
  }

  /// Ein Grund: `+N` → „+N weitere“, `ns/pod (N×)` unverändert, `ns/pod [Grund]`
  /// (Pod startet nicht) → „ns/pod (Image nicht ladbar)“, sonst Node → „… nicht bereit“.
  static func reason(_ raw: String, language: String? = nil) -> String {
    if raw.hasPrefix("+"), let n = Int(raw.dropFirst()) {
      return L10n.format("detail.moreCrashing %lld", n, language: language)
    }
    if raw.contains("/"), let stuck = EventLog.stuckParts(raw) {
      let why = stuck.reason.isEmpty
        ? ProblemText.kind(.stuck, language: language) : ProblemText.stuckReason(stuck.reason, language: language)
      return "\(stuck.name) (\(why))"
    }
    if raw.contains("/") { return raw }
    return L10n.format("reason.nodeNotReady %@", raw, language: language)
  }

  static func reasons(_ e: LogEntry, language: String? = nil) -> String {
    // Bei Node-Einträgen steht der Name schon im Titel.
    if e.kind.isNode { return "" }
    return e.reasons.map { reason($0, language: language) }.joined(separator: ", ")
  }

  /// Hinweis „Agent-Verlauf seit …“ zur Marke `agentHistoryStart`.
  static func agentSince(_ marker: LogEntry) -> String {
    L10n.format("history.agentSince %@", marker.time.formatted(date: .abbreviated, time: .shortened))
  }

  static func symbol(_ kind: LogEntry.Kind) -> String {
    switch kind {
    case .clusterAdded: "plus"
    case .clusterRemoved: "minus"
    case .deviceEnrolled, .deviceRenewed: "iphone"
    case .loginRequired: "person.crop.circle.badge.exclamationmark"
    case .notAuthorized: "lock"
    case .connectionLost: "wifi.slash"
    case .connectionRestored: "wifi"
    case .colorChange, .agentHistoryStart: "clock"
    case .historyGap, .historyTruncated: "clock.badge.exclamationmark"
    case .nodeLost: "exclamationmark.triangle"
    case .nodeRemovedAutoscaler, .nodeRemovedMaintenance, .nodeRemoved: "minus.circle"
    case .nodeJoined: "plus.circle"
    case .nodeChanged: "square.stack.3d.up"
    }
  }

  private static func lightName(_ light: Light?, _ language: String?) -> String {
    L10n.string((light ?? .grey).nameKey, language: language)
  }
}

extension LogEntry {
  /// Eindeutig über alle Cluster (die `id` allein nur je Cluster).
  var key: String { "\(clusterID.uuidString)/\(id)" }
}

/// Punkt eines Eintrags: Farbwechsel in der neuen Farbe mit Symbol und
/// Helligkeit wie die Ampel, App-Ereignisse grau mit eigenem Symbol.
struct EventDot: View {
  let entry: LogEntry
  var size: CGFloat = 28

  var body: some View {
    ZStack {
      if entry.kind == .colorChange {
        let style = LightStyle(entry.to ?? .grey)
        Circle().fill(style.core)
        Image(systemName: style.symbol)
          .font(.system(size: size * 0.43, weight: .bold))
          .foregroundStyle(style.symbolColor)
      } else {
        Circle().fill(Theme.control)
        Image(systemName: EventText.symbol(entry.kind))
          .font(.system(size: size * 0.43, weight: .semibold))
          .foregroundStyle(Theme.secondary)
      }
    }
    .frame(width: size, height: size)
    .accessibilityElement()
    .accessibilityLabel(Text(label))
  }

  private var label: String {
    switch entry.kind {
    case .colorChange: L10n.string((entry.to ?? .grey).nameKey)
    case .historyGap, .historyTruncated: EventText.title(entry)
    case let k where k.isNode: EventText.title(entry)
    default: L10n.string("history.appEvent")
    }
  }
}

/// ⓘ an einer Zeile: zeigt die Erklärung in einem Popover (auf dem iPhone als Blase).
struct InfoButton: View {
  let text: String
  @State private var shown = false

  var body: some View {
    Button { shown = true } label: {
      Image(systemName: "info.circle")
        .font(.body)
        .foregroundStyle(Theme.secondary)
        .frame(minWidth: 28, minHeight: 28)
        .frame(minWidth: 44, minHeight: 44)
        .contentShape(Rectangle())
        // Trefferfläche 44 × 44 pt; das negative Padding hält das Zeilenlayout bei 28 pt.
        .padding(-8)
    }
    .buttonStyle(.plain)
    .accessibilityLabel(Text("history.explanation"))
    .popover(isPresented: $shown) {
      Text(verbatim: text)
        .font(.subheadline)
        .foregroundStyle(Theme.text)
        .fixedSize(horizontal: false, vertical: true)
        .padding(16)
        .frame(maxWidth: 320, alignment: .leading)
        .presentationCompactAdaptation(.popover)
    }
  }
}

/// Zeile eines Eintrags. Mit `clusterName` (Übersicht über alle Cluster) steht
/// der Name oben, sonst das Ereignis. `showDay`: Datum mit anzeigen, wenn nicht heute.
struct EventRow: View {
  let entry: LogEntry
  var clusterName: String?
  var showDay = false

  var body: some View {
    let title = EventText.title(entry)
    let reasons = EventText.reasons(entry)
    HStack(alignment: .top, spacing: 12) {
      rowContent(title: title, reasons: reasons)
      if let help = EventText.help(entry) { InfoButton(text: help) }
    }
    .padding(.horizontal, 16)
    .padding(.vertical, 12)
  }

  private func rowContent(title: String, reasons: String) -> some View {
    HStack(alignment: .top, spacing: 12) {
      EventDot(entry: entry)
      VStack(alignment: .leading, spacing: 3) {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
          Text(verbatim: clusterName ?? title)
            .font(.subheadline.weight(.semibold))
            .foregroundStyle(Theme.text)
            .lineLimit(clusterName == nil ? nil : 1)  // das Ereignis bricht um, nur der Name wird gekürzt
          Spacer(minLength: 8)
          Text(verbatim: timeText)
            .font(.footnote.monospacedDigit())
            .foregroundStyle(Theme.secondary)
        }
        if clusterName != nil {
          Text(verbatim: title)
            .font(.subheadline)
            .foregroundStyle(Theme.text)
        }
        if !reasons.isEmpty {
          Text(verbatim: reasons)
            .font(.footnote)
            .foregroundStyle(Theme.secondary)
            .lineLimit(3)
            .truncationMode(.middle)
        }
      }
    }
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text(verbatim: spoken))
  }

  private var timeText: String {
    if showDay && !Calendar.current.isDateInToday(entry.time) {
      return entry.time.formatted(.dateTime.day().month(.abbreviated).hour().minute())
    }
    return entry.time.formatted(date: .omitted, time: .shortened)
  }

  private var spoken: String {
    [clusterName, EventText.spokenTitle(entry), EventText.reasons(entry), timeText]
      .compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: ", ")
  }
}

/// Verlauf: neueste oben, nach Tagen gruppiert. `clusterID == nil`: alle Cluster.
struct EventLogView: View {
  @EnvironmentObject private var model: AppModel
  let clusterID: UUID?

  private struct Day: Identifiable {
    let id: Date
    var entries: [LogEntry]
  }

  var body: some View {
    let all = clusterID.map { model.events(for: $0) } ?? model.events
    let rows = all.filter { $0.kind != .agentHistoryStart }
    let markers = all.filter { $0.kind == .agentHistoryStart }
    ScrollView {
      LazyVStack(alignment: .leading, spacing: 18) {
        if rows.isEmpty {
          Card {
            Text("history.empty").font(.subheadline).foregroundStyle(Theme.secondary)
          }
        }
        ForEach(days(rows)) { day in
          VStack(alignment: .leading, spacing: 10) {
            SectionTitle(verbatim: dayTitle(day.id))
              .accessibilityAddTraits(.isHeader)
            VStack(spacing: 0) {
              ForEach(Array(day.entries.enumerated()), id: \.element.key) { i, e in
                EventRow(entry: e, clusterName: clusterID == nil ? name(of: e) : nil)
                  .accessibilityIdentifier("kp.event.row")
                if i < day.entries.count - 1 { Divider().overlay(Theme.separator) }
              }
            }
            .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
          }
        }
        ForEach(markers, id: \.key) { m in
          Text(verbatim: clusterID == nil ? "\(name(of: m)): \(EventText.agentSince(m))" : EventText.agentSince(m))
            .font(.caption)
            .foregroundStyle(Theme.secondary)
            .padding(.horizontal, 4)
        }
      }
      .padding(.horizontal, 20)
      .padding(.top, 8)
      .padding(.bottom, 28)
    }
    .readableColumn()
    .background(Theme.background.ignoresSafeArea())
    .navigationTitle(title)
    .navigationBarTitleDisplayMode(.inline)
  }

  private var title: Text {
    if let clusterID, let r = model.record(clusterID) {
      return Text("history.titleCluster \(r.config.name)")
    }
    return Text("history.title")
  }

  private func name(of e: LogEntry) -> String {
    model.record(e.clusterID)?.config.name ?? L10n.string("history.removedCluster")
  }

  /// Einträge (neueste zuerst) nach Kalendertag, Reihenfolge bleibt.
  private func days(_ entries: [LogEntry]) -> [Day] {
    var out: [Day] = []
    for e in entries {
      let d = Calendar.current.startOfDay(for: e.time)
      if out.last?.id == d { out[out.count - 1].entries.append(e) } else { out.append(Day(id: d, entries: [e])) }
    }
    return out
  }

  private func dayTitle(_ day: Date) -> String {
    if Calendar.current.isDateInToday(day) { return L10n.string("history.today") }
    if Calendar.current.isDateInYesterday(day) { return L10n.string("history.yesterday") }
    return day.formatted(.dateTime.weekday(.wide).day().month(.wide))
  }
}

/// Abschnitt „Verlauf“ im Detail: die letzten Einträge und „Alle anzeigen“.
struct ClusterHistorySection: View {
  @EnvironmentObject private var model: AppModel
  let id: UUID
  static let limit = 5

  var body: some View {
    let all = model.events(for: id)
    let rows = all.filter { $0.kind != .agentHistoryStart }
    let marker = all.first { $0.kind == .agentHistoryStart }
    VStack(alignment: .leading, spacing: 10) {
      SectionTitle("history.title")
      VStack(spacing: 0) {
        if rows.isEmpty {
          Text("history.empty")
            .font(.subheadline)
            .foregroundStyle(Theme.secondary)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 16)
            .padding(.vertical, 14)
        } else {
          let shown = Array(rows.prefix(Self.limit))
          ForEach(Array(shown.enumerated()), id: \.element.key) { i, e in
            EventRow(entry: e, showDay: true)
            if i < shown.count - 1 || rows.count > Self.limit { Divider().overlay(Theme.separator) }
          }
          if rows.count > Self.limit {
            NavigationLink {
              EventLogView(clusterID: id)
            } label: {
              HStack {
                Text("history.showAll")
                  .font(.subheadline.weight(.semibold))
                  .foregroundStyle(Theme.accent)
                Spacer()
                Image(systemName: "chevron.right")
                  .font(.footnote.weight(.semibold))
                  .foregroundStyle(Theme.secondary.opacity(0.6))
              }
              .padding(.horizontal, 16)
              .padding(.vertical, 14)
              .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
          }
        }
      }
      .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
      if let marker {
        Text(verbatim: EventText.agentSince(marker))
          .font(.caption)
          .foregroundStyle(Theme.secondary)
          .padding(.horizontal, 4)
      }
    }
  }
}
