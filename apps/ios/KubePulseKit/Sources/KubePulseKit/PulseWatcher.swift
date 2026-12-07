import Foundation
import GRPCCore

/// Exponentieller Backoff mit Streuung: `initial`, dann je Versuch doppelt,
/// höchstens `maximum`; die Streuung verschiebt um ±`jitter` (Anteil, höchstens
/// 0,5, damit die Wartezeit nie 0 wird). An der Obergrenze streut sie nur nach
/// unten (Ergebnis nie über `maximum`).
public struct Backoff: Sendable, Equatable {
  public var initial: Duration
  public var maximum: Duration
  public var jitter: Double

  public init(initial: Duration, maximum: Duration, jitter: Double) {
    self.initial = initial
    self.maximum = maximum
    self.jitter = min(max(jitter, 0), 0.5)
  }

  /// 1 s → 30 s, ±20 %.
  public static let standard = Backoff(initial: .seconds(1), maximum: .seconds(30), jitter: 0.2)

  /// Wartezeit vor dem Versuch nach `attempt` Fehlschlägen in Folge (ab 0).
  /// - Parameter random: Zufallswert 0…1 (0,5 = ohne Streuung).
  func delay(attempt: Int, random: Double) -> Duration {
    let base = initial * Self.power(min(attempt, 30))
    let capped = min(base, maximum)
    let factor = 1 + jitter * (2 * min(max(random, 0), 1) - 1)
    return min(capped * factor, maximum)
  }

  private static func power(_ n: Int) -> Int { 1 << n }
}

/// Beobachtet den Puls eines Clusters und hält den Zustand für die Ansicht.
///
/// - Bei jedem Fehler sofort `.noConnection` (nie das letzte Grün stehen
///   lassen), dann Neuaufbau mit Backoff; nach einem empfangenen Puls beginnt
///   der Backoff wieder bei `initial`.
/// - Schweigt der Agent länger als `stallTimeout(intervalSeconds)`, gilt die
///   Verbindung als verloren (auch ohne TCP-Abbruch, z. B. Netzwechsel).
/// - Lehnt der Agent das Token ab (`unauthenticated`), wird es erzwungen
///   erneuert. Ohne Puls davor sofort neu verbinden, nach Pulsen mit Backoff.
///   Wird schon das erneuerte Token ohne Puls abgelehnt, oder folgen zwei
///   erzwungene Erneuerungen in Folge einer Ablehnung (ohne stabile Phase von
///   `stablePulseCount` Pulsen dazwischen) → `.loginRequired`. So kann ein
///   fehlerhafter Agent keine endlosen Erneuerungen beim Anmeldedienst auslösen.
/// - `permissionDenied` (RBAC) → `.notAuthorized`. Eine Ablehnung des
///   Client-Zertifikats im TLS-Handshake bleibt `.noConnection`.
/// - `.loginRequired`, `.notAuthorized` und `.deviceExpired` beenden die
///   Versuche bis zum nächsten `start()`.
/// - Streams aus `states()` überdauern `stop()`/`start()` und enden erst mit
///   dem Watcher. Die Schleife hält den Watcher nur schwach: wird er
///   freigegeben, endet sie.
/// - `receivedAt` ist die lokale Empfangszeit.
public actor PulseWatcher {
  public private(set) var state: ClusterState = .noConnection

  private let connect: @Sendable () async throws -> any PulseSource
  private let accessToken: @Sendable (_ forceRefresh: Bool) async throws -> String
  private let backoff: Backoff
  private let stallTimeout: @Sendable (Int32) -> Duration
  private let sleep: @Sendable (Duration) async throws -> Void
  private var task: Task<Void, Never>?
  private var generation = 0
  private var subscribers: [UUID: AsyncStream<ClusterState>.Continuation] = [:]

  /// Frist ohne Puls: 2 × Intervall + 10 s (wie die Veraltung der Ampel).
  public static let defaultStallTimeout: @Sendable (Int32) -> Duration = { interval in
    let i = interval > 0 ? min(interval, maxPulseIntervalSeconds) : 30
    return .seconds(2 * Int64(i) + 10)
  }

  /// - Parameters:
  ///   - connect: Verbindung je Aufbau, z. B. `AgentConnection(config:, device: try await enrollment.identity(for:))`.
  ///     Wirft sie `DeviceIdentityError`, wird der Zustand `.deviceExpired` (bzw. bei `.notEnrolled` ebenso).
  ///   - accessToken: Token je Aufbau, z. B. `{ try await tokenManager.accessToken(issuer: i, forceRefresh: $0) }`;
  ///     `true` nach einer Ablehnung durch den Agenten (erneuern, auch wenn noch gültig).
  public init(
    connect: @escaping @Sendable () async throws -> any PulseSource,
    accessToken: @escaping @Sendable (_ forceRefresh: Bool) async throws -> String,
    backoff: Backoff = .standard,
    stallTimeout: @escaping @Sendable (Int32) -> Duration = PulseWatcher.defaultStallTimeout,
    sleep: @escaping @Sendable (Duration) async throws -> Void = { try await Task.sleep(for: $0) }
  ) {
    self.sleep = sleep
    self.connect = connect
    self.accessToken = accessToken
    self.backoff = backoff
    self.stallTimeout = stallTimeout
  }

  /// Zustandsänderungen, beginnend mit dem aktuellen Zustand. Jeder Aufruf
  /// liefert einen eigenen Stream; er endet, wenn der Aufrufer aufhört zu lesen.
  public func states() -> AsyncStream<ClusterState> {
    let (stream, continuation) = AsyncStream.makeStream(of: ClusterState.self, bufferingPolicy: .bufferingNewest(16))
    let id = UUID()
    subscribers[id] = continuation
    continuation.yield(state)
    continuation.onTermination = { [weak self] _ in
      Task { await self?.unsubscribe(id) }
    }
    return stream
  }

  /// Startet (bzw. erneuert) die Beobachtung.
  public func start() {
    task?.cancel()
    generation += 1
    let deps = Loop(
      watcher: Weak(self), gen: generation, connect: connect, accessToken: accessToken,
      backoff: backoff, stallTimeout: stallTimeout, sleep: sleep)
    task = Task { await deps.run() }
  }

  /// Beendet die Beobachtung. Ein `.live`-Zustand wird zu `.noConnection`.
  /// Streams aus `states()` laufen weiter (für ein späteres `start()`).
  public func stop() {
    task?.cancel()
    task = nil
    generation += 1
    if case .live = state { set(.noConnection) }
  }

  deinit {
    task?.cancel()
    for c in subscribers.values { c.finish() }
  }

  private func unsubscribe(_ id: UUID) { subscribers[id] = nil }

  private func set(_ new: ClusterState) {
    // Gleiche Nicht-live-Zustände nicht wiederholen (Neuversuche ohne Änderung).
    switch (state, new) {
    case (.noConnection, .noConnection), (.loginRequired, .loginRequired), (.deviceExpired, .deviceExpired),
      (.notAuthorized, .notAuthorized):
      return
    default: break
    }
    state = new
    for c in subscribers.values { c.yield(new) }
  }

  /// Nur der aktuelle Lauf darf den Zustand ändern.
  fileprivate func update(_ new: ClusterState, gen: Int) {
    guard gen == generation else { return }
    set(new)
  }

  fileprivate func isCurrent(_ gen: Int) -> Bool { gen == generation }

  /// So viele Pulse auf einer Verbindung gelten als stabile Phase; danach
  /// beginnt die Zählung der erzwungenen Erneuerungen von vorn.
  public static let stablePulseCount = 3
  /// Höchstens so viele erzwungene Erneuerungen in Folge enden in einer
  /// erneuten Ablehnung, bevor `.loginRequired` gilt.
  static let maxForcedRefreshes = 2

  enum Classified { case noConnection, loginRequired, deviceExpired, tokenRejected, notAuthorized }

  static func classify(_ error: any Error) -> Classified {
    switch error {
    case OIDCError.loginRequired, OIDCError.invalidGrant: return .loginRequired
    case is DeviceIdentityError: return .deviceExpired
    case let e as RPCError:
      // Antworten des Agenten; Handshake-Fehler (auch abgelehntes
      // Client-Zertifikat) kommen als `unavailable` und bleiben .noConnection.
      switch e.code {
      case .unauthenticated: return .tokenRejected
      case .permissionDenied: return .notAuthorized
      default: return .noConnection
      }
    default: return .noConnection
    }
  }
}

enum PulseWatcherError: Error { case stalled, released }

/// Schwacher Verweis auf den Watcher (die Schleife hält ihn nicht fest).
private final class Weak<T: AnyObject & Sendable>: Sendable {
  weak let value: T?
  init(_ value: T) { self.value = value }
}

/// Die Beobachtungsschleife eines `start()`. Enthält nur unveränderliche
/// Abhängigkeiten und den Watcher schwach.
private struct Loop: Sendable {
  let watcher: Weak<PulseWatcher>
  let gen: Int
  let connect: @Sendable () async throws -> any PulseSource
  let accessToken: @Sendable (_ forceRefresh: Bool) async throws -> String
  let backoff: Backoff
  let stallTimeout: @Sendable (Int32) -> Duration
  let sleep: @Sendable (Duration) async throws -> Void

  /// Zustand setzen; `false`, wenn der Watcher weg oder der Lauf veraltet ist.
  private func update(_ state: ClusterState) async -> Bool {
    guard let w = watcher.value, await w.isCurrent(gen) else { return false }
    await w.update(state, gen: gen)
    return true
  }

  private func stillCurrent() async -> Bool {
    guard !Task.isCancelled, let w = watcher.value else { return false }
    return await w.isCurrent(gen)
  }

  func run() async {
    var failures = 0
    var forceRefresh = false
    var forcedRejections = 0
    while await stillCurrent() {
      let lastPulse = LastPulse()
      let forced = forceRefresh
      forceRefresh = false
      var resetBackoff = false
      do {
        let source = try await connect()
        try await watch(source, forceRefresh: forced, lastPulse: lastPulse)  // endet immer mit Fehler
      } catch {
        guard await stillCurrent() else { return }
        let pulses = await lastPulse.count
        switch PulseWatcher.classify(error) {
        case .loginRequired:
          _ = await update(.loginRequired)
          return
        case .deviceExpired:
          _ = await update(.deviceExpired)
          return
        case .notAuthorized:
          _ = await update(.notAuthorized)
          return
        case .tokenRejected:
          if forced && pulses == 0 {
            // Schon das frisch erneuerte Token wird abgelehnt.
            _ = await update(.loginRequired)
            return
          }
          if pulses >= PulseWatcher.stablePulseCount { forcedRejections = 0; resetBackoff = true }
          if forced { forcedRejections += 1 }
          if forcedRejections >= PulseWatcher.maxForcedRefreshes {
            _ = await update(.loginRequired)
            return
          }
          guard await update(.noConnection) else { return }
          forceRefresh = true
          // Erste Ablehnung ohne Puls: sofort mit erneuertem Token. Nach Pulsen
          // normaler Backoff (Zähler läuft weiter, außer nach stabiler Phase).
          if pulses == 0 { continue }
        case .noConnection:
          guard await update(.noConnection) else { return }
          resetBackoff = pulses > 0
        }
      }
      if resetBackoff { failures = 0 }
      let wait = backoff.delay(attempt: failures, random: Double.random(in: 0...1))
      failures += 1
      do { try await sleep(wait) } catch { return }
    }
  }

  /// Liest den Stream, bis er endet, ein Fehler kommt, die Frist ohne Puls
  /// abläuft oder der Watcher freigegeben wird. Endet immer mit einem Fehler.
  private func watch(_ source: any PulseSource, forceRefresh: Bool, lastPulse: LastPulse) async throws {
    let token = accessToken
    let stream = source.watch(accessToken: { try await token(forceRefresh) })
    let stall = stallTimeout
    try await withThrowingTaskGroup(of: Void.self) { group in
      group.addTask {
        for try await pulse in stream {
          await lastPulse.record(interval: pulse.intervalSeconds)
          guard await update(.live(pulse, receivedAt: Date())) else { throw PulseWatcherError.released }
        }
        throw AgentConnectionError.streamEnded
      }
      group.addTask {
        while true {
          let (since, interval) = await lastPulse.snapshot()
          let deadline = since + stall(interval)
          if ContinuousClock.now >= deadline { throw PulseWatcherError.stalled }
          try await Task.sleep(until: deadline, clock: .continuous)
        }
      }
      defer { group.cancelAll() }
      _ = try await group.next()
    }
  }
}

/// Zeitpunkt (monoton) und Intervall des letzten Pulses.
actor LastPulse {
  private(set) var since = ContinuousClock.now
  private(set) var interval: Int32 = 0
  private(set) var count = 0
  func record(interval: Int32) {
    since = .now
    self.interval = interval
    count += 1
  }
  func snapshot() -> (ContinuousClock.Instant, Int32) { (since, interval) }
}
