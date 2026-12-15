import KubePulseKit
import SwiftUI

/// Abschnitt „Schlafzeiten“ auf der Cluster-Seite (wie Android): Vorlagen wie bei Gardener und eigene
/// Zeiten. Die Schlafzeit liegt beim Relay und gilt für alle Geräte des Clusters; nur sichtbar, wenn die
/// App für den Cluster mit dem Relay spricht.
struct SleepSection: View {
  @EnvironmentObject private var model: AppModel
  let id: UUID

  /// Auswahl, die eine auf einem anderen Gerät gesetzte Schlafzeit ersetzen würde (wartet auf Bestätigung).
  @State private var replacement: SleepTemplate?
  @State private var saving = false
  @State private var pending: Task<Void, Never>?

  private enum Choice: Hashable { case never, evenings, weekends, custom, foreign }

  static let defaultCustom = SleepTemplate.custom(sleepAt: "22:00", wakeAt: "06:00", allWeekend: false)

  var body: some View {
    if model.sleepAvailable(id) {
      let schedule = model.sleepSchedule(of: id)
      let current = SleepTemplate(of: schedule)
      Section {
        Picker("sleep.title", selection: Binding(get: { choice(current) }, set: { pick($0, current: current) })) {
          Text("sleep.never").tag(Choice.never)
          Text("sleep.evenings").tag(Choice.evenings)
          Text("sleep.weekends").tag(Choice.weekends)
          Text("sleep.custom").tag(Choice.custom)
          if current == .foreign { Text("sleep.foreign").tag(Choice.foreign) }
        }
        .pickerStyle(.inline)
        .labelsHidden()
        if case .custom(let sleepAt, let wakeAt, let allWeekend) = current {
          DatePicker(
            "sleep.sleepAt", selection: time(sleepAt) { apply(.custom(sleepAt: $0, wakeAt: wakeAt, allWeekend: allWeekend)) },
            displayedComponents: .hourAndMinute)
          DatePicker(
            "sleep.wakeAt", selection: time(wakeAt) { apply(.custom(sleepAt: sleepAt, wakeAt: $0, allWeekend: allWeekend)) },
            displayedComponents: .hourAndMinute)
          Toggle(
            "sleep.allWeekend",
            isOn: Binding(get: { allWeekend }, set: { apply(.custom(sleepAt: sleepAt, wakeAt: wakeAt, allWeekend: $0)) }))
        }
        if let tz = schedule?.tz {
          Text(verbatim: L10n.format("sleep.zone %@", tz)).font(.footnote).foregroundStyle(.secondary)
        }
        if saving {
          HStack(spacing: 10) {
            ProgressView()
            Text("sleep.saving").foregroundStyle(.secondary)
          }
        }
      } header: {
        Text("sleep.title")
      } footer: {
        Text("sleep.footer")
      }
      .disabled(saving)
      .confirmationDialog(
        "sleep.replace.title", isPresented: Binding(get: { replacement != nil }, set: { if !$0 { replacement = nil } }),
        titleVisibility: .visible
      ) {
        Button("sleep.replace.confirm", role: .destructive) {
          if let r = replacement { apply(r) }
        }
        Button("sleep.replace.cancel", role: .cancel) {}
      } message: {
        Text("sleep.replace.message")
      }
      .task(id: id) { await model.refreshRelayState(id, force: true) }
    }
  }

  private func choice(_ t: SleepTemplate) -> Choice {
    switch t {
    case .never: .never
    case .eveningsAndWeekends: .evenings
    case .weekendsOnly: .weekends
    case .custom: .custom
    case .foreign: .foreign
    }
  }

  private func pick(_ c: Choice, current: SleepTemplate) {
    let next: SleepTemplate
    switch c {
    case .never: next = .never
    case .evenings: next = .eveningsAndWeekends
    case .weekends: next = .weekendsOnly
    case .custom: next = Self.defaultCustom
    case .foreign: return
    }
    guard choice(current) != c else { return }
    // Eine fremde Schlafzeit nie stillschweigend überschreiben.
    if current == .foreign { replacement = next } else { apply(next) }
  }

  /// Die Schlafzeit zu einer Auswahl. Eine bestehende behält ihre Zeitzone (wer sie bearbeitet, verschiebt
  /// sie nicht stillschweigend in die eigene); eine neue bekommt die des Telefons.
  static func schedule(_ t: SleepTemplate, editing current: SleepSchedule?, phoneZone: String) -> SleepSchedule? {
    t.schedule(tz: current?.tz ?? phoneZone)
  }

  /// Speichert die Auswahl. Gleiche Einschlaf- und Weckzeit ergäbe kein Fenster. Kurz gewartet wird, damit
  /// das Drehen an der Uhrzeit nicht jede Zwischenstellung zum Relay schickt.
  private func apply(_ t: SleepTemplate) {
    if case .custom(let a, let b, _) = t, a == b { return }
    let isTimeEdit = if case .custom = t, case .custom = SleepTemplate(of: model.sleepSchedule(of: id)) { true } else { false }
    pending?.cancel()
    pending = Task {
      if isTimeEdit {
        try? await Task.sleep(for: .milliseconds(800))
        if Task.isCancelled { return }
      }
      saving = true
      await model.setSleep(
        Self.schedule(t, editing: model.sleepSchedule(of: id), phoneZone: TimeZone.current.identifier), for: id)
      saving = false
    }
  }

  /// "HH:MM" als Uhrzeit für den `DatePicker`.
  private func time(_ clock: String, set: @escaping (String) -> Void) -> Binding<Date> {
    let cal = Calendar.current
    return Binding(
      get: {
        let p = clock.split(separator: ":").compactMap { Int($0) }
        return cal.date(bySettingHour: p.first ?? 0, minute: p.count > 1 ? p[1] : 0, second: 0, of: Date()) ?? Date()
      },
      set: { d in
        let c = cal.dateComponents([.hour, .minute], from: d)
        let next = String(format: "%02d:%02d", c.hour ?? 0, c.minute ?? 0)
        if next != clock { set(next) }
      })
  }
}
