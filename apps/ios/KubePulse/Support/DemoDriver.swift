import Foundation
import KubePulseKit

/// Spielt im Demo-Modell ein zyklisches Drehbuch ab: alle `stepEvery` ein
/// Wechsel (genau ein Cluster, genau ein passender Eintrag im Demo-Verlauf),
/// alle `freshEvery` frische Empfangszeiten, damit nichts als veraltet gilt.
/// Berührt nur das übergebene Modell (siehe `DemoScenario`).
@MainActor final class DemoDriver {
  /// Schritte ab dem Startzustand von `DemoScenario.makeModel` (danach von vorn).
  enum Step: CaseIterable {
    case stagingGreen, productionGreen, labLost, labBack, stagingYellow, productionRed
  }

  private let model: AppModel
  private let now: @Sendable () -> Date
  private var next = 0
  private var tasks: [Task<Void, Never>] = []

  init(model: AppModel, now: @escaping @Sendable () -> Date = { Date() }) {
    self.model = model
    self.now = now
  }

  var isRunning: Bool { !tasks.isEmpty }

  /// Nächster Schritt des Drehbuchs.
  func step() {
    let step = Step.allCases[next]
    next = (next + 1) % Step.allCases.count
    let t = now()
    let ids = model.clusters.map(\.id)
    guard ids.count >= 3 else { return }
    let (prod, staging, lab) = (ids[0], ids[1], ids[2])
    switch step {
    case .stagingGreen:
      model.setState(.live(DemoScenario.stagingGreen(), receivedAt: t), for: staging)
      logColorChange(staging, from: .yellow, to: .green, at: t)
    case .productionGreen:
      model.setState(.live(DemoScenario.productionGreen(now: t), receivedAt: t), for: prod)
      logColorChange(prod, from: .red, to: .green, at: t)
    case .labLost:
      // Wie im echten Modell: Verbindung weg = kein Puls, grau.
      model.setState(.noConnection, for: lab)
      model.updateEventLog { log in try? await log.record(.connectionLost, clusterID: lab) }
    case .labBack:
      model.setState(.live(DemoScenario.labGreen(), receivedAt: t), for: lab)
      model.updateEventLog { log in try? await log.record(.connectionRestored, clusterID: lab) }
    case .stagingYellow:
      model.setState(.live(DemoScenario.stagingYellow(now: t), receivedAt: t), for: staging)
      // Gründe wie im Verlauf beim Start: die schlimmsten Pods, Rest als „+N“.
      logColorChange(staging, from: .green, to: .yellow, at: t) { e in
        let reasons = DemoScenario.stagingYellowEvent(now: t)
        e.crashingPods = reasons.crashingPods
        e.podsCrashing = reasons.podsCrashing
        e.stuckPods = reasons.stuckPods
        e.podsStuck = reasons.podsStuck
      }
    case .productionRed:
      model.setState(.live(DemoScenario.productionRed(now: t), receivedAt: t), for: prod)
      logColorChange(prod, from: .green, to: .red, at: t) { e in
        e.notReadyNodes = [DemoScenario.worker4(since: t)]
      }
    }
  }

  /// Setzt die Empfangszeit aller Cluster mit Puls auf jetzt.
  func refreshTimestamps() {
    let t = now()
    for (id, state) in model.states {
      if case .live(let pulse, _) = state { model.setState(.live(pulse, receivedAt: t), for: id) }
    }
  }

  /// Startet den Takt (ein zweiter Start ersetzt den ersten, nie zwei Takte).
  func start(stepEvery: Duration = .seconds(75), freshEvery: Duration = .seconds(5)) {
    stop()
    refreshTimestamps()
    tasks = [
      repeating(every: stepEvery) { $0.step() },
      repeating(every: freshEvery) { $0.refreshTimestamps() },
    ]
  }

  func stop() {
    for t in tasks { t.cancel() }
    tasks = []
  }

  private func repeating(every interval: Duration, _ action: @escaping @MainActor (DemoDriver) -> Void) -> Task<Void, Never> {
    Task { [weak self] in
      while !Task.isCancelled {
        try? await Task.sleep(for: interval)
        guard !Task.isCancelled, let self else { return }
        action(self)
      }
    }
  }

  /// Farbwechsel wie vom Agenten gemeldet (Gründe aus den Feldern des Ereignisses).
  private func logColorChange(
    _ id: UUID, from: Kubepulse_V1_Status, to: Kubepulse_V1_Status, at t: Date,
    _ fill: (inout Kubepulse_V1_PulseEvent) -> Void = { _ in }
  ) {
    var e = Kubepulse_V1_PulseEvent()
    // Hex-ID wie beim Agenten (sonst verwirft `EventLog.merge` den Eintrag).
    e.id = UUID().uuidString.replacingOccurrences(of: "-", with: "").lowercased()
    e.time = .init(date: t)
    e.from = from
    e.to = to
    fill(&e)
    let event = e
    model.updateEventLog { log in
      try? await log.merge(agent: [event], clusterID: id, recordingSince: nil)
    }
  }
}
