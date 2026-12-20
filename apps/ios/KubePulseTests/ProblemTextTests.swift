import Foundation
import KubePulseKit
import XCTest

@testable import KubePulse

// Pods mit Problemen (crashend, hängend) und Node-Hinweise: Texte und Aufbereitung für das Detail.

final class ProblemTextTests: XCTestCase {
  private var utc: Calendar {
    var c = Calendar(identifier: .gregorian)
    c.timeZone = TimeZone(identifier: "UTC")!
    return c
  }

  /// 13.12.2026, 13:00 UTC.
  private let now = Date(timeIntervalSince1970: 1_797_166_800)

  private func at(_ hour: Int, _ minute: Int, daysAgo: Int = 0) -> Date {
    utc.date(from: DateComponents(year: 2026, month: 12, day: 13 - daysAgo, hour: hour, minute: minute))!
  }

  private func crashing(
    reason: String = "", exit: Int32? = nil, restarts: Int32 = 4, container: String = "", image: String = "",
    since: Date? = nil
  ) -> ProblemPod {
    ProblemPod(
      kind: .crashing, namespace: "owncloud", name: "appregistry-7d65-vghjm", reason: reason, exitCode: exit,
      restarts: restarts, container: container, image: image, since: since)
  }

  private func stuck(_ reason: String, container: String = "", image: String = "", since: Date? = nil) -> ProblemPod {
    ProblemPod(
      kind: .stuck, namespace: "owncloud", name: "collaboration-6fd4-mb7x", reason: reason, exitCode: nil,
      restarts: 0, container: container, image: image, since: since)
  }

  private func line(_ pod: ProblemPod, _ language: String) -> String {
    ProblemText.line(pod, now: now, language: language, calendar: utc)
  }

  private func details(_ pod: ProblemPod, _ language: String) -> [String] {
    ProblemText.details(pod, now: now, language: language, calendar: utc)
  }

  // MARK: Zeilen

  func testCrashingRowShowsReasonExitCodeAndRestarts() {
    let pod = crashing(
      reason: "OOMKilled", exit: 137, container: "registry", image: "reg.example.org/registry:1.4", since: at(12, 31))
    XCTAssertEqual(ProblemText.kind(.crashing, language: "de"), "stürzt ab")
    XCTAssertEqual(ProblemText.kind(.crashing, language: "en"), "crashing")
    XCTAssertEqual(line(pod, "de"), "OOMKilled · Exit 137 · 4 Neustarts")
    XCTAssertEqual(line(pod, "en"), "OOMKilled · Exit 137 · 4 restarts")
    // Erst nach dem Antippen: Container, seit wann, Image.
    XCTAssertEqual(details(pod, "de"), ["Container: registry · seit 12:31", "Image: reg.example.org/registry:1.4"])
    let english = details(pod, "en")
    XCTAssertEqual(english.count, 2)
    XCTAssertTrue(english.first?.hasPrefix("Container: registry · since 12:31") == true, "\(english)")
    // Exit-Code 0 ist ein echter Wert.
    XCTAssertEqual(line(crashing(reason: "Completed", exit: 0, restarts: 1), "de"), "Completed · Exit 0 · 1 Neustart")
  }

  /// Älterer Agent: nur Neustarts und Zeit, keine leeren Platzhalter.
  func testCrashingRowOfAnOlderAgentHasNoEmptyParts() {
    XCTAssertEqual(line(crashing(restarts: 3), "de"), "3 Neustarts")
    XCTAssertEqual(details(crashing(restarts: 3, since: at(12, 31)), "de"), ["seit 12:31"])
    XCTAssertEqual(details(crashing(restarts: 3), "de"), [])
    // Image ausgeblendet (Betreiber): nur der Container.
    XCTAssertEqual(details(crashing(reason: "Error", exit: 1, container: "web"), "de"), ["Container: web"])
  }

  func testStuckRowShowsReasonAndSince() {
    let pull = stuck("ImagePullBackOff", container: "web", image: "reg.example.org/web:2", since: at(12, 24))
    XCTAssertEqual(ProblemText.kind(.stuck, language: "de"), "hängt")
    XCTAssertEqual(ProblemText.kind(.stuck, language: "en"), "stuck")
    XCTAssertEqual(line(pull, "de"), "Image nicht ladbar · seit 12:24")
    XCTAssertTrue(line(pull, "en").hasPrefix("image cannot be pulled · since 12:24"), line(pull, "en"))
    XCTAssertEqual(details(pull, "de"), ["Container: web", "Image: reg.example.org/web:2"])
    let unschedulable = stuck("Unschedulable", since: at(12, 10))
    XCTAssertEqual(line(unschedulable, "de"), "passt auf keinen Node · seit 12:10")
    XCTAssertEqual(details(unschedulable, "de"), [])
    XCTAssertEqual(line(stuck(""), "de"), "")
  }

  func testStuckReasonsInGermanAndEnglish() {
    let expected: [(String, String, String)] = [
      ("Unschedulable", "passt auf keinen Node", "fits on no node"),
      ("ImagePullBackOff", "Image nicht ladbar", "image cannot be pulled"),
      ("ErrImagePull", "Image nicht ladbar", "image cannot be pulled"),
      ("ErrImageNeverPull", "Image nicht ladbar", "image cannot be pulled"),
      ("InvalidImageName", "Image nicht ladbar", "image cannot be pulled"),
      ("CreateContainerConfigError", "Konfiguration fehlerhaft", "configuration error"),
      ("CreateContainerError", "Container startet nicht", "container does not start"),
      ("RunContainerError", "Container startet nicht", "container does not start"),
      (
        "ContainerCreating", "Container wird nicht erstellt (z. B. Volume fehlt)",
        "container is not being created (e.g. missing volume)"
      ),
      // Unbekanntes bleibt, wie es ist.
      ("PodInitializing", "PodInitializing", "PodInitializing"),
    ]
    for (raw, de, en) in expected {
      XCTAssertEqual(ProblemText.stuckReason(raw, language: "de"), de, raw)
      XCTAssertEqual(ProblemText.stuckReason(raw, language: "en"), en, raw)
    }
  }

  /// Hängt ein Pod seit gestern, steht der Tag dabei (sonst wäre „seit 12:31“ irreführend).
  func testSinceOnAnotherDayNamesTheDay() {
    XCTAssertEqual(ProblemText.since(at(12, 31), now: now, language: "de", calendar: utc), "seit 12:31")
    let yesterday = ProblemText.since(at(12, 31, daysAgo: 1), now: now, language: "de", calendar: utc)
    XCTAssertTrue(yesterday.hasPrefix("seit 12. Dez"), yesterday)
    XCTAssertTrue(yesterday.hasSuffix("12:31"), yesterday)
  }

  func testRowIsSpokenAsOneSentence() {
    let pod = crashing(reason: "OOMKilled", exit: 137, container: "registry", since: at(12, 31))
    XCTAssertEqual(
      ProblemText.spoken(pod, expanded: false, now: now, language: "de", calendar: utc),
      "appregistry-7d65-vghjm, stürzt ab, OOMKilled, Exit 137, 4 Neustarts")
    XCTAssertEqual(
      ProblemText.spoken(pod, expanded: true, now: now, language: "de", calendar: utc),
      "appregistry-7d65-vghjm, stürzt ab, OOMKilled, Exit 137, 4 Neustarts, Container: registry, seit 12:31")
    XCTAssertEqual(
      ProblemText.spoken(stuck("Unschedulable"), expanded: false, now: now, language: "en", calendar: utc),
      "collaboration-6fd4-mb7x, stuck, fits on no node")
  }

  // MARK: Node-Hinweise

  func testNodeNoticeTexts() {
    var n = Kubepulse_V1_NodeNotice()
    n.memoryPressure = true
    n.unschedulable = true
    XCTAssertEqual(ProblemText.notice(n, language: "de"), "Speicher knapp, gesperrt")
    n.diskPressure = true
    n.pidPressure = true
    XCTAssertEqual(ProblemText.notice(n, language: "de"), "Speicher knapp, Platte knapp, Prozesse knapp, gesperrt")
    XCTAssertEqual(ProblemText.notice(n, language: "en"), "memory pressure, disk pressure, PID pressure, cordoned")
    XCTAssertEqual(ProblemText.notice(Kubepulse_V1_NodeNotice(), language: "de"), "")
  }

  // MARK: Aufbereitung (ClusterSummary)

  private func crashingPod(_ ns: String, _ name: String) -> Kubepulse_V1_CrashingPod {
    var c = Kubepulse_V1_CrashingPod()
    c.namespace = ns
    c.name = name
    c.restarts = 2
    return c
  }

  private func stuckPod(_ ns: String, _ name: String, _ reason: String = "Unschedulable") -> Kubepulse_V1_StuckPod {
    var s = Kubepulse_V1_StuckPod()
    s.namespace = ns
    s.name = name
    s.reason = reason
    return s
  }

  private func summary(_ p: Kubepulse_V1_Pulse) -> ClusterSummary {
    ClusterSummary(state: .live(p, receivedAt: now), now: now)
  }

  func testSummaryGroupsProblemPodsAndCountsTheUnlisted() {
    var p = pulse(status: .yellow)
    p.crashingPods = [crashingPod("monitoring", "prom-0"), crashingPod("owncloud", "a"), crashingPod("owncloud", "b")]
    p.podsCrashing = 5
    p.stuckPods = [stuckPod("owncloud", "c", "ImagePullBackOff")]
    p.podsStuck = 4
    let s = summary(p)
    XCTAssertEqual(s.problemGroups.map(\.namespace), ["owncloud", "monitoring"])
    XCTAssertEqual(s.problemGroups.map(\.pods.count), [3, 1])
    // Zwei crashende und drei hängende Pods stehen nicht in den Listen.
    XCTAssertEqual(s.hiddenProblemPods, 5)
    XCTAssertEqual(s.podsSectionKey, "detail.problemPods")
    XCTAssertEqual(L10n.string(s.podsSectionKey, language: "de"), "Pods mit Problemen")
    XCTAssertEqual(L10n.string(s.podsSectionKey, language: "en"), "Pods with problems")
  }

  /// Älterer Agent (keine hängenden Pods, keine Hinweise): Überschrift und Kachel wie bisher.
  func testSummaryOfAnOlderAgentKeepsTheCrashWording() {
    var p = pulse(status: .yellow)
    p.crashingPods = [crashingPod("ns", "a")]
    p.podsCrashing = 3
    let s = summary(p)
    XCTAssertEqual(s.podsSectionKey, "detail.crashingPods")
    XCTAssertEqual(s.podsTile.value, 3)
    XCTAssertEqual(s.podsTile.labelKey, "detail.podsCrashing")
    XCTAssertTrue(s.nodeNotices.isEmpty)
    XCTAssertEqual(s.hiddenNodeNotices, 0)
    XCTAssertEqual(s.reason(language: "de"), "3 Pods crashen")
  }

  func testTileCountsStuckPodsToo() {
    var p = pulse(status: .yellow)
    p.podsCrashing = 3
    p.podsStuck = 2
    let s = summary(p)
    XCTAssertEqual(s.podsTile.value, 5)
    XCTAssertEqual(L10n.string(s.podsTile.labelKey, language: "de"), "mit Problemen")
    XCTAssertEqual(L10n.string(s.podsTile.labelKey, language: "en"), "with problems")
  }

  /// Gelb nur wegen hängender Pods: Der Grund nennt sie, nie „0 Pods crashen“.
  func testYellowFromStuckPodsAloneHasAReason() {
    var p = pulse(status: .yellow)
    p.podsStuck = 2
    XCTAssertEqual(summary(p).reason(language: "de"), "2 Pods hängen")
    XCTAssertEqual(summary(p).reason(language: "en"), "2 pods stuck")
    p.podsStuck = 1
    XCTAssertEqual(summary(p).reason(language: "de"), "1 Pod hängt")
    XCTAssertEqual(summary(p).reason(language: "en"), "1 pod stuck")
    p.podsCrashing = 3
    XCTAssertEqual(summary(p).reason(language: "de"), "3 Pods crashen, 1 Pod hängt")
    XCTAssertEqual(summary(p).reason(language: "en"), "3 pods crashing, 1 pod stuck")
  }

  func testOverviewLineNamesStuckPods() {
    var stuckOnly = pulse(status: .yellow)
    stuckOnly.podsStuck = 2
    var crashing = pulse(status: .yellow)
    crashing.podsCrashing = 1
    let green = pulse(status: .green)
    XCTAssertEqual(ClusterSummary.overviewPods([summary(green), summary(stuckOnly)], language: "de"), "2 Pods hängen")
    XCTAssertEqual(
      ClusterSummary.overviewPods([summary(crashing), summary(stuckOnly)], language: "de"), "1 Pod crasht, 2 Pods hängen")
    XCTAssertEqual(ClusterSummary.overviewPods([summary(crashing)], language: "de"), "1 Pod crasht")
    XCTAssertEqual(ClusterSummary.overviewPods([summary(green)], language: "de"), "keine Crashes")
    // Veraltete Daten zählen nicht (wie bisher).
    let stale = ClusterSummary(state: .live(stuckOnly, receivedAt: now.addingTimeInterval(-3600)), now: now)
    XCTAssertTrue(stale.isStale)
    XCTAssertEqual(ClusterSummary.overviewPods([stale], language: "de"), "keine Crashes")
  }

  // MARK: Zähler und Listen (dem Agenten wird nicht blind getraut)

  /// Liste gefüllt, Zähler 0: Es zählt, was gelistet ist (wie Android: max(Zähler, Liste)).
  func testListedPodsCountEvenWhenTheCounterIsZero() {
    var p = pulse(status: .yellow)
    p.stuckPods = [stuckPod("ns", "x")]
    let s = summary(p)
    XCTAssertEqual(s.reason(language: "de"), "1 Pod hängt")
    XCTAssertEqual(s.podsTile.value, 1)
    XCTAssertEqual(s.podsTile.labelKey, "detail.podsWithProblems")
    XCTAssertEqual(ClusterSummary.overviewPods([s], language: "de"), "1 Pod hängt")
    XCTAssertEqual(s.hiddenProblemPods, 0)
  }

  func testCounterSmallerThanTheListCountsTheList() {
    var p = pulse(status: .yellow)
    p.crashingPods = [crashingPod("ns", "a"), crashingPod("ns", "b"), crashingPod("ns", "c")]
    p.podsCrashing = 1
    p.stuckPods = [stuckPod("ns", "x"), stuckPod("ns", "y")]
    p.podsStuck = 1
    let s = summary(p)
    XCTAssertEqual(s.reason(language: "de"), "3 Pods crashen, 2 Pods hängen")
    XCTAssertEqual(s.podsTile.value, 5)
    XCTAssertEqual(ClusterSummary.overviewPods([s], language: "de"), "3 Pods crashen, 2 Pods hängen")
    XCTAssertEqual(s.hiddenProblemPods, 0)
  }

  /// Negative Zähler zählen als 0. Gelb ohne jeden bekannten Grund nennt nur die Farbe, nie „0 Pods crashen“.
  func testNegativeCountersNeverShowUp() {
    var p = pulse(status: .yellow)
    p.podsCrashing = -3
    p.podsStuck = -7
    let s = summary(p)
    XCTAssertEqual(s.reason(language: "de"), "Gelb")
    XCTAssertEqual(s.reason(language: "en"), "Yellow")
    XCTAssertEqual(s.podsTile.value, 0)
    XCTAssertEqual(s.hiddenProblemPods, 0)
    XCTAssertEqual(ClusterSummary.overviewPods([s], language: "de"), "keine Crashes")
    // Mit einem gelisteten Pod zählt der, nicht der negative Zähler.
    p.crashingPods = [crashingPod("ns", "a")]
    XCTAssertEqual(summary(p).reason(language: "de"), "1 Pod crasht")
  }

  /// Riesige Zähler sind auf 1 000 000 je Cluster begrenzt, auch in der Summe der Übersicht.
  func testHugeCountersAreClampedBeforeAdding() {
    var p = pulse(status: .yellow)
    p.podsCrashing = .max
    p.podsStuck = .max
    let s = summary(p)
    XCTAssertEqual(s.podsTile.value, 2_000_000)
    XCTAssertEqual(s.hiddenProblemPods, 2_000_000)
    XCTAssertEqual(
      ClusterSummary.overviewPods([s, summary(p)], language: "de"),
      ProblemText.pods(crashing: 2_000_000, stuck: 2_000_000, language: "de"))
  }

  // MARK: Node-Hinweise (Aufbereitung)

  /// Ein Hinweis ohne eine der vier bekannten Angaben (künftige Art) wird weder gezeigt noch mitgezählt.
  func testNoticeWithoutAKnownFlagIsNeitherListedNorCounted() {
    func notice(_ name: String, disk: Bool) -> Kubepulse_V1_NodeNotice {
      var n = Kubepulse_V1_NodeNotice()
      n.name = name
      n.diskPressure = disk
      return n
    }
    var p = pulse(status: .green)
    p.nodeNotices = [notice("worker-9", disk: false)]
    p.nodesNoticed = 1
    XCTAssertTrue(summary(p).nodeNotices.isEmpty)
    XCTAssertEqual(summary(p).hiddenNodeNotices, 0)

    p.nodeNotices = [notice("worker-9", disk: false), notice("worker-1", disk: true)]
    p.nodesNoticed = 2
    XCTAssertEqual(summary(p).nodeNotices.map(\.name), ["worker-1"])
    XCTAssertEqual(summary(p).hiddenNodeNotices, 0)

    // 25 Hinweise, 3 der 20 gelisteten ohne Angabe: 17 Zeilen, „+5 weitere“ (nur die nicht gelisteten).
    p.nodeNotices = (0..<25).map { notice("worker-\($0)", disk: $0 >= 3) }
    p.nodesNoticed = 25
    XCTAssertEqual(summary(p).nodeNotices.count, 17)
    XCTAssertEqual(summary(p).hiddenNodeNotices, 5)
  }

  /// Ein Puls, dessen einziger Hinweis keine bekannte Angabe hat, zeigt keine Hinweis-Karte.
  func testOnlyAFlaglessNoticeShowsNoCard() {
    var p = pulse(status: .green)
    p.nodeNotices = [Kubepulse_V1_NodeNotice()]
    p.nodesNoticed = 1
    XCTAssertFalse(summary(p).showsNodeNotices)
    p.nodeNotices[0].unschedulable = true
    XCTAssertTrue(summary(p).showsNodeNotices)
  }

  /// Nicht bereite Nodes: gesäubert, höchstens 20, ohne sichtbaren Namen „–“; der Rest als Zahl.
  func testNotReadyNodesAreCleanedAndCapped() {
    var p = pulse(status: .red, nodesReady: 0, nodesTotal: 30)
    p.notReadyNodes = (0..<30).map { i in
      var n = Kubepulse_V1_NotReadyNode()
      n.name = i == 0 ? "\u{200B}\u{00A0}" : "wor\u{202E}ker-\(i)"
      n.reason = "Kubelet\u{00A0}\u{00A0}stopped\u{1B}"
      return n
    }
    let s = summary(p)
    XCTAssertEqual(s.notReadyNodes.count, 20)
    XCTAssertEqual(s.notReadyNodes.prefix(2).map(\.name), ["–", "worker-1"])
    XCTAssertEqual(s.notReadyNodes.first?.reason, "Kubelet stopped")
    XCTAssertEqual(s.hiddenNotReadyNodes, 10)
  }

  /// Grenzwerte in den Node-Zählern lassen die App nicht abstürzen (kein Überlauf).
  func testExtremeNodeCountersDoNotOverflow() {
    let p = pulse(status: .red, nodesReady: .min, nodesTotal: .max)
    let s = summary(p)
    XCTAssertEqual(s.reason(language: "de"), L10n.format("reason.nodesNotReady %lld", 1_000_000, language: "de"))
    XCTAssertEqual(s.hiddenNotReadyNodes, 1_000_000)
  }

  func testYellowWithoutAKnownReasonNamesTheColourOnce() {
    let s = summary(pulse(status: .yellow))
    XCTAssertEqual(s.statusLine(language: "de"), "Gelb")
    var p = pulse(status: .yellow)
    p.podsCrashing = 3
    XCTAssertEqual(summary(p).statusLine(language: "de"), "Gelb · 3 Pods crashen")
  }

  func testNoticeForANodeWithoutAVisibleNameShowsADash() {
    var n = Kubepulse_V1_NodeNotice()
    n.name = "\u{200B}\u{00A0}"
    n.memoryPressure = true
    var p = pulse(status: .green)
    p.nodeNotices = [n]
    p.nodesNoticed = 1
    XCTAssertEqual(summary(p).nodeNotices.map(\.name), ["–"])
  }

  /// Aufklappen zeigt je nach Agent Container, Image oder nur „seit …“: der Hinweis verspricht nichts Bestimmtes.
  func testExpandHintIsNeutral() {
    XCTAssertEqual(L10n.string("detail.podHint", language: "de"), "Zeigt Details")
    XCTAssertEqual(L10n.string("detail.podHint", language: "en"), "Shows details")
  }

  func testNodeNoticesAreStrippedAndCapped() {
    var p = pulse(status: .green)
    p.nodeNotices = (0..<30).map { i in
      var n = Kubepulse_V1_NodeNotice()
      n.name = "wor\u{202E}ker-\(i)\n"
      n.diskPressure = true
      return n
    }
    p.nodesNoticed = 34
    let s = summary(p)
    XCTAssertEqual(s.nodeNotices.count, ProblemPods.maxListed)
    XCTAssertEqual(s.nodeNotices.first?.name, "worker-0")
    XCTAssertEqual(s.hiddenNodeNotices, 14)
  }

  // MARK: Verlauf

  func testHistoryShowsStuckPodsWithTheirReason() {
    XCTAssertEqual(
      EventText.reason("shop/cart-0 [ImagePullBackOff]", language: "de"), "shop/cart-0 (Image nicht ladbar)")
    XCTAssertEqual(
      EventText.reason("shop/cart-0 [ImagePullBackOff]", language: "en"), "shop/cart-0 (image cannot be pulled)")
    XCTAssertEqual(EventText.reason("mon/loki-0 [Unschedulable]", language: "de"), "mon/loki-0 (passt auf keinen Node)")
    XCTAssertEqual(EventText.reason("ns/pod [SomethingNew]", language: "de"), "ns/pod (SomethingNew)")
    // Ohne Grund: wenigstens, dass er hängt.
    XCTAssertEqual(EventText.reason("ns/pod []", language: "de"), "ns/pod (hängt)")
    XCTAssertEqual(EventText.reason("ns/pod []", language: "en"), "ns/pod (stuck)")
    // Crashende Pods und Nodes wie bisher.
    XCTAssertEqual(EventText.reason("payments/api-7f9c (14×)", language: "de"), "payments/api-7f9c (14×)")
    XCTAssertEqual(EventText.reason("worker [4]", language: "de"), "worker [4] nicht bereit")
  }

  // MARK: Rollouts

  private func stuckRollout(_ reason: ProblemRollout.Reason, ready: Int = 1, desired: Int = 3, restarts: Int = 0) -> ProblemRollout {
    ProblemRollout(
      namespace: "shop", name: "web", kind: "Deployment", reason: reason, ready: ready, updated: 3, desired: desired,
      restarts: restarts, since: nil)
  }

  func testRolloutTextPerReason() {
    XCTAssertEqual(
      ProblemText.rollout(stuckRollout(.notReady), language: "de"),
      "Rollout von web hängt: neue Pods werden nicht bereit (1 von 3)")
    XCTAssertEqual(
      ProblemText.rollout(stuckRollout(.notReady), language: "en"),
      "Rollout of web is stuck: new pods do not become ready (1 of 3)")
    XCTAssertEqual(
      ProblemText.rollout(stuckRollout(.crashing, restarts: 5), language: "de"),
      "Rollout von web hängt: neue Pods crashen (5 Neustarts)")
    XCTAssertEqual(
      ProblemText.rollout(stuckRollout(.crashing, restarts: 1), language: "de"),
      "Rollout von web hängt: neue Pods crashen (1 Neustart)")
    XCTAssertEqual(
      ProblemText.rollout(stuckRollout(.crashing, restarts: 5), language: "en"),
      "Rollout of web is stuck: new pods crash (5 restarts)")
    XCTAssertEqual(
      ProblemText.rollout(stuckRollout(.crashing, restarts: 1), language: "en"),
      "Rollout of web is stuck: new pods crash (1 restart)")
    XCTAssertEqual(ProblemText.rollout(stuckRollout(.deadline), language: "de"), "Rollout von web hängt: Frist überschritten")
    XCTAssertEqual(
      ProblemText.rollout(stuckRollout(.deadline), language: "en"), "Rollout of web is stuck: progress deadline exceeded")
    // Unbekannter Grund (neuerer Agent): nur, dass er hängt.
    XCTAssertEqual(ProblemText.rollout(stuckRollout(.unknown), language: "de"), "Rollout von web hängt")
    XCTAssertEqual(ProblemText.rollout(stuckRollout(.unknown), language: "en"), "Rollout of web is stuck")
  }

  /// Crashender Pod eines hängenden Rollouts: Zusatz in der Zeile, auch für VoiceOver.
  func testCrashingPodOfARolloutSaysSo() {
    var pod = crashing(reason: "Error", exit: 1, restarts: 5)
    pod.rollout = "web"
    XCTAssertEqual(line(pod, "de"), "Error · Exit 1 · 5 Neustarts · gehört zu Rollout web")
    XCTAssertEqual(line(pod, "en"), "Error · Exit 1 · 5 restarts · part of rollout web")
    XCTAssertTrue(
      ProblemText.spoken(pod, expanded: false, now: now, language: "de", calendar: utc).hasSuffix("gehört zu Rollout web"))
    XCTAssertEqual(line(crashing(reason: "Error", exit: 1, restarts: 5), "de"), "Error · Exit 1 · 5 Neustarts")
  }

  func testRolloutSectionTitle() {
    XCTAssertEqual(L10n.string("detail.rollouts", language: "de"), "Rollouts")
    XCTAssertEqual(L10n.string("detail.rollouts", language: "en"), "Rollouts")
  }

  /// Gelistete Rollouts gesäubert, Rest als „+N weitere“; ältere Agenten: kein Abschnitt.
  func testSummaryListsRolloutsAndCountsTheUnlisted() {
    var p = pulse(status: .yellow)
    p.stuckRollouts = (0..<25).map { i in
      var r = Kubepulse_V1_StuckRollout()
      r.namespace = "shop"
      r.name = "web-\(i)\u{0007}"
      r.kind = "Deployment"
      r.reason = "not_ready"
      r.ready = -1
      r.desired = 3
      return r
    }
    p.rolloutsStuck = 27
    let s = summary(p)
    XCTAssertEqual(s.stuckRollouts.count, ProblemPods.maxListed)
    XCTAssertEqual(s.stuckRollouts.first?.name, "web-0")
    XCTAssertEqual(s.stuckRollouts.first?.ready, 0)
    XCTAssertEqual(s.hiddenRollouts, 7)
    XCTAssertTrue(s.showsRollouts)
    XCTAssertEqual(L10n.format("detail.moreCrashing %lld", s.hiddenRollouts, language: "de"), "+7 weitere")
    // Zähler kleiner als die Liste oder negativ: die Liste zählt.
    p.rolloutsStuck = -5
    XCTAssertEqual(summary(p).hiddenRollouts, 5)
    XCTAssertFalse(summary(pulse(status: .green)).showsRollouts)
    XCTAssertEqual(summary(pulse(status: .green)).stuckRollouts, [])
  }

  /// Gelb nur wegen eines hängenden Rollouts nennt ihn in Kopfzeile und Übersicht (wie der Push-Text).
  /// Die Pod-Kachel zählt ihn nicht: Rollouts sind keine Pods.
  func testYellowNamesStuckRolloutsInHeaderAndOverview() {
    func rollout(_ name: String) -> Kubepulse_V1_StuckRollout {
      var r = Kubepulse_V1_StuckRollout()
      r.namespace = "shop"
      r.name = name
      r.kind = "Deployment"
      r.reason = "not_ready"
      return r
    }
    var p = pulse(status: .yellow)
    p.stuckRollouts = [rollout("web")]
    p.rolloutsStuck = 1
    let s = summary(p)
    XCTAssertEqual(s.statusLine(language: "de"), "Gelb · 1 Rollout hängt")
    XCTAssertEqual(s.statusLine(language: "en"), "Yellow · 1 rollout stuck")
    XCTAssertEqual(ClusterSummary.overviewPods([s], language: "de"), "1 Rollout hängt")
    XCTAssertEqual(ClusterSummary.overviewPods([s], language: "en"), "1 rollout stuck")
    XCTAssertEqual(s.podsTile.value, 0)
    // Gezählt wird alles, auch was nicht gelistet ist.
    p.rolloutsStuck = 3
    XCTAssertEqual(summary(p).statusLine(language: "de"), "Gelb · 3 Rollouts hängen")
    XCTAssertEqual(summary(p).statusLine(language: "en"), "Yellow · 3 rollouts stuck")
    // Crashende Pods und Rollouts: beide Teile.
    var both = pulse(status: .yellow)
    both.podsCrashing = 2
    both.stuckRollouts = [rollout("web")]
    both.rolloutsStuck = 1
    XCTAssertEqual(summary(both).statusLine(language: "de"), "Gelb · 2 Pods crashen, 1 Rollout hängt")
    XCTAssertEqual(ClusterSummary.overviewPods([summary(both)], language: "de"), "2 Pods crashen, 1 Rollout hängt")
    XCTAssertEqual(summary(both).podsTile.value, 2)
    XCTAssertEqual(ProblemText.pods(crashing: 0, stuck: 0, rollouts: 2, language: "en"), "2 rollouts stuck")
  }
}
