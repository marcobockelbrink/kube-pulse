#if DEBUG
  import os
#endif

/// Dauer einzelner Schritte von Anmeldung und Registrierung, **nur in
/// Debug-Builds** (Release: reiner Durchreicher ohne Logger). Protokolliert
/// werden ausschließlich der Schrittname (fester Text) und die Dauer in
/// Millisekunden, nie Tokens, URLs, Namen oder Zertifikate. Zusätzlich ein
/// Signpost-Intervall je Schritt (Instruments, „os_signpost“).
///
/// Lesen: Console.app, Gerät/Simulator wählen, Filter
/// `subsystem:io.github.marcobockelbrink.kubepulse category:timing`
/// (Aktion → „Infomeldungen einschließen“ und „Debugmeldungen einschließen“).
/// Anleitung: docs/app-ios.md, „Zeitmessung (nur Debug-Builds)“.
public enum DebugTiming {
  #if DEBUG
    static let subsystem = "io.github.marcobockelbrink.kubepulse"
    private static let logger = Logger(subsystem: subsystem, category: "timing")
    private static let signposter = OSSignposter(subsystem: subsystem, category: "timing")
  #endif

  /// Führt `body` aus und misst die Dauer (nur Debug).
  public static func measure<T>(
    _ step: StaticString, isolation: isolated (any Actor)? = #isolation, _ body: () async throws -> T
  ) async rethrows -> T {
    #if DEBUG
      let state = signposter.beginInterval(step)
      let start = ContinuousClock.now
      defer {
        signposter.endInterval(step, state)
        record(step, ContinuousClock.now - start)
      }
    #endif
    return try await body()
  }

  /// Startpunkt für Schritte, die nicht in einen Block passen (z. B. über
  /// einen Rückruf hinweg); `end(_:_:)` schließt ab.
  public struct Mark: Sendable {
    #if DEBUG
      let start = ContinuousClock.now
    #endif
    public init() {}
  }

  public static func end(_ step: StaticString, _ mark: Mark) {
    #if DEBUG
      record(step, ContinuousClock.now - mark.start)
    #endif
  }

  #if DEBUG
    private static func record(_ step: StaticString, _ d: Duration) {
      let ms = Double(d.components.seconds) * 1000 + Double(d.components.attoseconds) / 1e15
      logger.debug("\(step, privacy: .public): \(ms, format: .fixed(precision: 1), privacy: .public) ms")
    }
  #endif
}
