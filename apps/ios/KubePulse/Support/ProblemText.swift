import Foundation
import KubePulseKit

/// Texte zu Pods mit Problemen (crashend, hängend) und zu Node-Hinweisen.
/// Alles, was hier hineingeht, ist schon gesäubert (`ProblemPods`, `ClusterSummary`).
enum ProblemText {
  /// „stürzt ab“ / „hängt“.
  static func kind(_ kind: ProblemPod.Kind, language: String? = nil) -> String {
    L10n.string(kind == .crashing ? "detail.kindCrashing" : "detail.kindStuck", language: language)
  }

  /// Warum ein Pod nicht startet, in Alltagssprache; unbekannte Werte bleiben, wie sie sind.
  static func stuckReason(_ raw: String, language: String? = nil) -> String {
    switch StuckReason(raw) {
    case .unschedulable: L10n.string("stuck.unschedulable", language: language)
    case .imagePull: L10n.string("stuck.imagePull", language: language)
    case .configError: L10n.string("stuck.configError", language: language)
    case .containerStart: L10n.string("stuck.containerStart", language: language)
    case .containerCreating: L10n.string("stuck.containerCreating", language: language)
    case .other(let value): value
    }
  }

  /// Zeile unter dem Pod-Namen. Crashend: „OOMKilled · Exit 137 · 4 Neustarts“
  /// (Grund roh, wie von Kubernetes; dazu „gehört zu Rollout web“, wenn er zu
  /// einem hängenden Rollout gehört), hängend: „Image nicht ladbar · seit 12:24“.
  /// Was fehlt (älterer Agent), fällt weg.
  static func line(_ pod: ProblemPod, now: Date, language: String? = nil, calendar: Calendar = .current) -> String {
    parts(pod, now: now, language: language, calendar: calendar).joined(separator: " · ")
  }

  /// Zeilen, die erst nach dem Antippen erscheinen: Container (crashend dazu
  /// „seit …“) und Image. Leer, wenn es nichts weiter zu zeigen gibt.
  static func details(_ pod: ProblemPod, now: Date, language: String? = nil, calendar: Calendar = .current) -> [String] {
    detailParts(pod, now: now, language: language, calendar: calendar)
      .map { $0.joined(separator: " · ") }
  }

  /// Für VoiceOver: Name, Art und die Zeile, ausgeklappt auch die Einzelheiten.
  static func spoken(
    _ pod: ProblemPod, expanded: Bool, now: Date, language: String? = nil, calendar: Calendar = .current
  ) -> String {
    var out = [pod.name, kind(pod.kind, language: language)]
    out += parts(pod, now: now, language: language, calendar: calendar)
    if expanded { out += detailParts(pod, now: now, language: language, calendar: calendar).flatMap { $0 } }
    return out.filter { !$0.isEmpty }.joined(separator: ", ")
  }

  /// „seit 12:31“; an einem anderen Tag mit Datum („seit 12. Dez., 12:31“).
  static func since(_ date: Date, now: Date, language: String? = nil, calendar: Calendar = .current) -> String {
    let locale = language.map(Locale.init(identifier:)) ?? .current
    let sameDay = calendar.isDate(date, inSameDayAs: now)
    var style = sameDay ? Date.FormatStyle.dateTime.hour().minute() : .dateTime.day().month(.abbreviated).hour().minute()
    style.locale = locale
    style.calendar = calendar
    style.timeZone = calendar.timeZone
    return L10n.format("detail.sinceTime %@", date.formatted(style), language: language)
  }

  /// „Speicher knapp, gesperrt“; leer, wenn der Hinweis nichts nennt.
  static func notice(_ n: Kubepulse_V1_NodeNotice, language: String? = nil) -> String {
    var out: [String] = []
    if n.memoryPressure { out.append(L10n.string("node.memoryPressure", language: language)) }
    if n.diskPressure { out.append(L10n.string("node.diskPressure", language: language)) }
    if n.pidPressure { out.append(L10n.string("node.pidPressure", language: language)) }
    if n.unschedulable { out.append(L10n.string("node.cordoned", language: language)) }
    return out.joined(separator: ", ")
  }

  /// Warum ein Rollout hängt: „Rollout von web hängt: neue Pods werden nicht
  /// bereit (1 von 3)“; unbekannter Grund (neuerer Agent): nur „Rollout von web hängt“.
  static func rollout(_ r: ProblemRollout, language: String? = nil) -> String {
    switch r.reason {
    case .notReady: L10n.format("rollout.notReady %@ %lld %lld", r.name, r.ready, r.desired, language: language)
    case .crashing:
      L10n.format(
        "rollout.crashing %@ %@", r.name, L10n.format("detail.restarts %lld", r.restarts, language: language),
        language: language)
    case .deadline: L10n.format("rollout.deadline %@", r.name, language: language)
    case .unknown: L10n.format("rollout.stuck %@", r.name, language: language)
    }
  }

  /// „3 Pods crashen, 1 Pod hängt, 1 Rollout hängt“ (Rollout-Teil wortgleich zum Push-Text);
  /// `nil`, wenn alles 0 ist.
  static func pods(crashing: Int, stuck: Int, rollouts: Int = 0, language: String? = nil) -> String? {
    var out: [String] = []
    if crashing > 0 { out.append(L10n.format("reason.podsCrashing %lld", crashing, language: language)) }
    if stuck > 0 { out.append(L10n.format("reason.podsStuck %lld", stuck, language: language)) }
    if rollouts > 0 { out.append(L10n.format("reason.rolloutsStuck %lld", rollouts, language: language)) }
    return out.isEmpty ? nil : out.joined(separator: ", ")
  }

  // MARK: intern

  private static func parts(_ pod: ProblemPod, now: Date, language: String?, calendar: Calendar) -> [String] {
    var out: [String] = []
    switch pod.kind {
    case .crashing:
      if !pod.reason.isEmpty { out.append(pod.reason) }
      if let code = pod.exitCode { out.append(L10n.format("detail.exitCode %lld", Int(code), language: language)) }
      out.append(L10n.format("detail.restarts %lld", Int(pod.restarts), language: language))
      if !pod.rollout.isEmpty { out.append(L10n.format("rollout.partOf %@", pod.rollout, language: language)) }
    case .stuck:
      if !pod.reason.isEmpty { out.append(stuckReason(pod.reason, language: language)) }
      if let since = pod.since { out.append(self.since(since, now: now, language: language, calendar: calendar)) }
    }
    return out
  }

  private static func detailParts(_ pod: ProblemPod, now: Date, language: String?, calendar: Calendar) -> [[String]] {
    var first: [String] = []
    if !pod.container.isEmpty { first.append(L10n.format("detail.container %@", pod.container, language: language)) }
    // Bei hängenden Pods steht „seit …“ schon in der Zeile.
    if pod.kind == .crashing, let since = pod.since {
      first.append(self.since(since, now: now, language: language, calendar: calendar))
    }
    var out = first.isEmpty ? [] : [first]
    if !pod.image.isEmpty { out.append([L10n.format("detail.image %@", pod.image, language: language)]) }
    return out
  }
}
