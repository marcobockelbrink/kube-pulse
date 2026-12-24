import Foundation

/// Ein Eintrag im Verlauf: Farbwechsel vom Agenten oder Ereignis der App.
///
/// Zeit: Bei Agent-Einträgen (`.colorChange`, `.agentHistoryStart`) die Zeit des
/// Agenten (Puls bzw. `recording_since`), bei App-Ereignissen die lokale Geräteuhr.
/// Beide werden gemeinsam nach `time` sortiert; weichen die Uhren ab, kann die
/// Reihenfolge zwischen Agent- und App-Einträgen um diese Abweichung verrutschen.
///
/// `id`: bei Farbwechseln die ID des Agenten (Hash, gleich über alle Replikas),
/// bei App-Ereignissen eine UUID. Eindeutig ist das Paar (`clusterID`, `id`).
///
/// Enthält nie Tokens, Zertifikate oder Gerätedaten.
public struct LogEntry: Codable, Sendable, Identifiable, Equatable {
  public enum Kind: String, Codable, Sendable {
    case colorChange, clusterAdded, clusterRemoved, deviceEnrolled, deviceRenewed
    case loginRequired, notAuthorized, connectionLost, connectionRestored
    /// Ab hier ist der Agent-Verlauf dieses Clusters vollständig (`recording_since`).
    case agentHistoryStart
    /// Lücke im Agent-Verlauf: Der Agent zeichnet erst seit einem Zeitpunkt nach
    /// dem letzten Abruf auf (alle Replikas neu gestartet), dazwischen fehlen
    /// Wechsel. Erzeugt die App beim Zusammenführen, Zeit = `recording_since`.
    case historyGap
    /// Der Agent hat ältere Einträge verworfen (Obergrenze oder Alter), ohne
    /// Unterbrechung der Aufzeichnung. Erzeugt die App beim Zusammenführen,
    /// Zeit = `truncated_before`.
    case historyTruncated

    /// Änderungen der Node-Liste vom Agenten (Name in `reasons`): verschwunden (nicht geplant), entfernt vom
    /// Autoscaler oder wegen Wartung, entfernt aus anderem Grund, beigetreten, unbekannte Art (neutral).
    case nodeLost, nodeRemovedAutoscaler, nodeRemovedMaintenance, nodeRemoved, nodeJoined, nodeChanged

    /// Vom Agenten stammende Arten; alle anderen erzeugt die App.
    var isAgent: Bool { self == .colorChange || self == .agentHistoryStart || isNode }

    /// Eintrag zu einer Änderung der Node-Liste.
    public var isNode: Bool {
      switch self {
      case .nodeLost, .nodeRemovedAutoscaler, .nodeRemovedMaintenance, .nodeRemoved, .nodeJoined, .nodeChanged: true
      default: false
      }
    }
  }

  public var id: String
  public var clusterID: UUID
  public var time: Date
  public var kind: Kind
  /// Nur bei `.colorChange` gesetzt (Start-Einträge des Agenten werden nicht
  /// übernommen, die Marke `.agentHistoryStart` deckt sie ab).
  public var from: Light?
  public var to: Light?
  /// Gründe, sprachneutral: Node-Name (nicht bereit), `namespace/pod (N×)`
  /// (crashend, enthält immer `/`), `namespace/pod [Grund]` (startet nicht,
  /// Grund wie vom Agenten, z. B. `ImagePullBackOff`), `+N` (weitere crashende
  /// oder hängende Pods). Steuer- und Formatzeichen entfernt.
  public var reasons: [String]
  /// Nur bei `.agentHistoryStart`: letztes erfolgreiches Zusammenführen
  /// (Geräteuhr, ohne andere Änderung höchstens alle 10 min gespeichert).
  /// Fehlt bei älteren gespeicherten Marken.
  public var mergedAt: Date?

  public init(
    id: String, clusterID: UUID, time: Date, kind: Kind, from: Light? = nil, to: Light? = nil, reasons: [String] = [],
    mergedAt: Date? = nil
  ) {
    self.id = id
    self.clusterID = clusterID
    self.time = time
    self.kind = kind
    self.from = from
    self.to = to
    self.reasons = reasons
    self.mergedAt = mergedAt
  }
}

/// Ablage des Verlaufs (in der App `FileEventLogStore`, in Tests im Speicher).
public protocol EventLogStore: Sendable {
  func load() throws -> [LogEntry]
  func save(_ entries: [LogEntry]) throws
}

/// Lokaler Verlauf aller Cluster: App-Ereignisse und zusammengeführte
/// Farbwechsel der Agent-Replikas. Je Cluster höchstens `maxAgentEntries`
/// Farbwechsel und `maxAppEntries` App-Ereignisse (plus die Marke), höchstens
/// `maxAge` alt; neueste zuerst. Die Grenzen gelten je Cluster, damit ein
/// Agent mit vielen Wechseln weder andere Cluster noch die App-Ereignisse
/// verdrängt; die Gesamtgröße wächst nur mit der Zahl der Cluster. Schreibt nach jeder Änderung in die Ablage,
/// nie bevor der gespeicherte Verlauf gelesen wurde. Kein Logging.
public actor EventLog {
  /// Farbwechsel je Cluster (wie der Ringpuffer des Agenten).
  public static let defaultMaxAgentEntries = 200
  /// App-Ereignisse je Cluster.
  public static let defaultMaxAppEntries = 100
  /// Änderungen der Node-Liste je Cluster (wie beim Agenten); sie verdrängen keine Farbwechsel.
  public static let maxNodeEntries = 100
  public static let defaultMaxAge: TimeInterval = 7 * 86400
  /// Feste ID der Marke „Verlauf vollständig ab“ (eine je Cluster).
  static let historyStartID = "agent-history-start"
  /// Obergrenzen gegen übergroße Agent-Daten (der Agent kappt schon; doppelt hält besser).
  static let maxAgentIDLength = 64
  static let maxReasonItems = 20
  /// Obergrenze für Namen in einem zusammengeführten Eintrag. Eine Meldung nennt
  /// höchstens 20 Nodes, 20 crashende und 20 hängende Pods und wird so nie gekappt.
  static let maxMergedReasons = 3 * maxReasonItems
  static let maxRemainder = 999_999_999
  public static let maxFieldLength = 253
  /// Obergrenze für Gründe (`OOMKilled`, `ImagePullBackOff` …).
  public static let maxReasonLength = 64
  /// `clean` liest höchstens so viele Zeichen je erlaubtem Zeichen (ein Agent
  /// kappt selbst; wer Megabytes schickt, bekommt sie nicht durchsucht).
  static let cleanScanFactor = 4
  /// Anzeige für einen Namen, von dem nach dem Säubern nichts übrig ist.
  public static let emptyName = "–"
  /// Gleicher Farbwechsel innerhalb dieses Abstands, ohne Wechsel dazwischen = derselbe
  /// Wechsel, von mehreren Replikas gesehen (jede hasht ihre eigene Pulszeit).
  static let replicaWindow: TimeInterval = 120
  /// Agent-Zeiten weiter als das in der Zukunft werden verworfen (Uhrenabweichung).
  static let maxFutureSkew: TimeInterval = 300
  /// `mergedAt` der Marke wird ohne andere Änderung höchstens so oft gespeichert
  /// (sonst schriebe jeder Abruf die Datei); genau gilt der Wert im Speicher.
  static let mergedAtSaveInterval: TimeInterval = 600

  private let store: any EventLogStore
  private let now: @Sendable () -> Date
  private let maxAgentEntries: Int
  private let maxAppEntries: Int
  private let maxAge: TimeInterval
  private var cache: [LogEntry]?
  /// Stand im Speicher ist noch nicht gespeichert (letztes Speichern schlug fehl).
  private var dirty = false
  /// Letztes erfolgreiches Zusammenführen je Cluster in dieser Sitzung (genauer
  /// als das gespeicherte `mergedAt`, das nur alle 10 min nachgezogen wird).
  private var lastMerge: [UUID: Date] = [:]

  public init(
    store: any EventLogStore, now: @escaping @Sendable () -> Date = { Date() },
    maxAgentEntries: Int = EventLog.defaultMaxAgentEntries, maxAppEntries: Int = EventLog.defaultMaxAppEntries,
    maxAge: TimeInterval = EventLog.defaultMaxAge
  ) {
    self.store = store
    self.now = now
    self.maxAgentEntries = maxAgentEntries
    self.maxAppEntries = maxAppEntries
    self.maxAge = maxAge
  }

  /// Einträge, neueste zuerst; `cluster == nil` = alle Cluster. Leer, solange
  /// die Ablage nicht lesbar ist (z. B. vor dem ersten Entsperren).
  public func entries(cluster: UUID?) -> [LogEntry] {
    let cutoff = now().addingTimeInterval(-maxAge)
    return ((try? loaded()) ?? []).filter { $0.time >= cutoff && (cluster == nil || $0.clusterID == cluster) }
  }

  /// Zeichnet ein App-Ereignis auf (lokale Zeit). Nur Zustandswechsel: Ist das
  /// letzte App-Ereignis dieses Clusters von derselben Art, passiert nichts
  /// (zweimal `.connectionLost` = ein Eintrag). Agent-Arten werden ignoriert.
  public func record(_ kind: LogEntry.Kind, clusterID: UUID) throws {
    guard !kind.isAgent, kind != .historyGap, kind != .historyTruncated else { return }
    var all = try loaded()
    let lastApp = all.first { $0.clusterID == clusterID && !$0.kind.isAgent && $0.kind != .historyGap && $0.kind != .historyTruncated }
    if lastApp?.kind == kind { return }
    all.append(LogEntry(id: UUID().uuidString, clusterID: clusterID, time: now(), kind: kind))
    try commit(all)
  }

  /// Führt die Antwort einer Agent-Replika ein (höchstens 200 Ereignisse).
  ///
  /// - Farbwechsel ohne Duplikate: gleiche ID, oder gleicher Cluster, gleiches
  ///   `from`/`to`, höchstens 120 s Abstand und kein Wechsel dazwischen
  ///   (dieselbe Änderung, von zwei Replikas gesehen) – der frühere Eintrag
  ///   bleibt und nennt zusätzlich die Gründe, die nur die andere Replika sah.
  /// - Start-Einträge des Agenten (`from` unbekannt) werden nicht übernommen.
  /// - Ungültige IDs, fehlende Zeit oder Zeit > 5 min in der Zukunft: verworfen.
  /// - `recordingSince` setzt die Marke „Verlauf vollständig ab“; es bleibt die
  ///   früheste gesehene (springt nicht zwischen Replikas). Ausnahme: Liegt
  ///   `recordingSince` mehr als 120 s nach dem letzten erfolgreichen
  ///   Zusammenführen (im Speicher, sonst `mergedAt` der Marke, das ohne andere
  ///   Änderung nur alle 10 min gespeichert wird), wurden alle Replikas neu
  ///   gestartet und Wechsel dazwischen fehlen: Eintrag `.historyGap` bei
  ///   `recordingSince`, die Marke rückt dorthin vor. Die 120 s fangen kleine
  ///   Uhrenabweichungen zwischen Agent und Gerät ab. `nil`, mehr als 5 min in
  ///   der Zukunft oder älter als `maxAge`: Marke unverändert (nur `mergedAt`
  ///   neu). Die Marke kann fehlen (noch nie geliefert oder `mergedAt` älter
  ///   als `maxAge` und weggekappt).
  /// - `coveredSince` (Agent mit Replika-Abdeckung) ersetzt `recordingSince` als
  ///   Grundlage der Marke und der Lückenprüfung: Startet nur eine Replika neu
  ///   und eine andere deckt den Zeitraum ab, ist es keine Lücke. Ohne Lücke:
  ///   Liegt `truncatedBefore` mehr als 120 s nach dem letzten Zusammenführen,
  ///   fehlen Einträge, die der Agent verworfen hat: Eintrag `.historyTruncated`
  ///   bei `truncatedBefore`, die Marke rückt dorthin vor. Ohne beide Felder
  ///   (älterer Agent) gilt allein `recordingSince` wie zuvor.
  /// - Ändert sich nichts, wird nicht geschrieben.
  public func merge(
    agent events: [Kubepulse_V1_PulseEvent], clusterID: UUID, recordingSince: Date?,
    coveredSince: Date? = nil, truncatedBefore: Date? = nil
  ) throws {
    var all = try loaded()
    let latest = now().addingTimeInterval(Self.maxFutureSkew)
    // Älteste zuerst, damit Wechsel einer Antwort schon da sind, bevor ein
    // späterer gleicher Wechsel geprüft wird (Flattern bleibt erhalten).
    let incoming = events.prefix(AgentConnection.maxEvents)
      .compactMap { Self.entry(from: $0, clusterID: clusterID) }
      .filter { $0.time <= latest }
      .sorted { $0.time < $1.time }
    for entry in incoming {
      if all.contains(where: { $0.clusterID == clusterID && $0.id == entry.id }) { continue }
      if entry.kind.isNode {
        // Dieselbe Änderung, von einer anderen Replika gesehen: die frühere Meldung bleibt.
        if let i = all.firstIndex(where: { Self.sameNodeChange($0, entry, in: all) }) {
          if entry.time < all[i].time { all[i] = entry }
        } else {
          all.append(entry)
        }
        continue
      }
      if let i = all.firstIndex(where: { Self.sameChange($0, entry, in: all) }) {
        // Die frühere Meldung bleibt; Gründe, die nur die andere Replika sah, kommen dazu.
        var kept = entry.time < all[i].time ? entry : all[i]
        let other = entry.time < all[i].time ? all[i] : entry
        kept.reasons = Self.mergedReasons(kept.reasons, other.reasons)
        all[i] = kept
        continue
      }
      all.append(entry)
    }
    let mergedAt = now()
    let oldest = mergedAt.addingTimeInterval(-maxAge)
    let marker = all.firstIndex { $0.clusterID == clusterID && $0.kind == .agentHistoryStart }
    let base = (coveredSince ?? recordingSince).flatMap { $0 <= latest && $0 >= oldest ? $0 : nil }
    let cut = truncatedBefore.flatMap { $0 <= latest ? $0 : nil }
    // Beginn der Abdeckung: nie vor `truncatedBefore`, das der Agent verworfen hat.
    let start = base.map { b in cut.map { max(b, $0) } ?? b }
    if let marker {
      let stored = all[marker].mergedAt
      let last = [stored, lastMerge[clusterID]].compactMap { $0 }.max()
      if let last, let base, base > last.addingTimeInterval(Self.replicaWindow) {
        all.append(LogEntry(id: UUID().uuidString, clusterID: clusterID, time: base, kind: .historyGap))
        all[marker].time = base
      } else if let last, let cut, cut > last.addingTimeInterval(Self.replicaWindow) {
        all.append(LogEntry(id: UUID().uuidString, clusterID: clusterID, time: cut, kind: .historyTruncated))
        all[marker].time = cut
      } else if let start, start < all[marker].time {
        all[marker].time = start
      }
    } else if let start {
      all.append(
        LogEntry(
          id: Self.historyStartID, clusterID: clusterID, time: start, kind: .agentHistoryStart,
          mergedAt: mergedAt))
    }
    lastMerge[clusterID] = mergedAt
    // Gespeichertes `mergedAt` nachziehen, wenn ohnehin geschrieben wird oder es
    // veraltet ist; sonst bliebe jeder Abruf ein Schreibvorgang.
    if let i = all.firstIndex(where: { $0.clusterID == clusterID && $0.kind == .agentHistoryStart }) {
      let stale = all[i].mergedAt.map { mergedAt.timeIntervalSince($0) >= Self.mergedAtSaveInterval } ?? true
      if stale || bounded(all) != cache { all[i].mergedAt = mergedAt }
    }
    try commit(all)
  }

  /// Derselbe Farbwechsel, von verschiedenen Replikas gemeldet: gleiche Farben,
  /// höchstens 120 s Abstand und kein anderer Farbwechsel des Clusters
  /// dazwischen (sonst ist es ein Flattern). Die Gründe dürfen abweichen:
  /// Replikas messen Sekunden versetzt und sehen andere Pods abstürzen.
  static func sameChange(_ x: LogEntry, _ y: LogEntry, in all: [LogEntry]) -> Bool {
    guard x.kind == .colorChange, y.kind == .colorChange, x.clusterID == y.clusterID,
      x.from == y.from, x.to == y.to,
      abs(x.time.timeIntervalSince(y.time)) <= replicaWindow
    else { return false }
    let lo = min(x.time, y.time), hi = max(x.time, y.time)
    return !all.contains { e in
      e.kind == .colorChange && e.clusterID == x.clusterID && e.time > lo && e.time < hi
    }
  }

  /// Dieselbe Änderung der Node-Liste, von verschiedenen Replikas gemeldet: gleiche Art, gleicher Name, höchstens
  /// 120 s Abstand und keine andere Änderung dieses Nodes dazwischen.
  static func sameNodeChange(_ x: LogEntry, _ y: LogEntry, in all: [LogEntry]) -> Bool {
    guard x.kind.isNode, x.kind == y.kind, x.clusterID == y.clusterID, x.reasons == y.reasons,
      abs(x.time.timeIntervalSince(y.time)) <= replicaWindow
    else { return false }
    let lo = min(x.time, y.time), hi = max(x.time, y.time)
    return !all.contains { e in
      e.kind.isNode && e.clusterID == x.clusterID && e.reasons == x.reasons && e.kind != x.kind && e.time > lo && e.time < hi
    }
  }

  /// Gründe zweier Meldungen desselben Wechsels: erst die behaltenen, dann die,
  /// die nur die andere Replika nennt (Vergleich ohne Zähler). Höchstens
  /// `maxMergedReasons` Namen; ungenannte Pods stehen als `+N` am Ende.
  ///
  /// Fixpunkt für jede Eingabe: Das Ergebnis noch einmal mit derselben anderen
  /// Meldung zusammengeführt ergibt dasselbe (sonst schriebe jeder Abruf den
  /// Verlauf neu). Deshalb werden Namen, die nicht mehr passen, nicht addiert:
  /// `+N` ist mindestens die Zahl der Pods, die keinen Platz fanden.
  static func mergedReasons(_ kept: [String], _ other: [String]) -> [String] {
    let a = split(kept), b = split(other)
    var names = Array(a.names.prefix(maxMergedReasons))
    // Es gilt die Zählung des behaltenen Eintrags (plus dessen Pods über der Obergrenze).
    var more = min(a.more + a.names.dropFirst(maxMergedReasons).filter(isPod).count, maxRemainder)
    var seen = Set(names.map(reasonName))
    var skippedPods = 0
    for r in b.names where seen.insert(reasonName(r)).inserted {
      if names.count < maxMergedReasons {
        names.append(r)
        // Neu genannte Pods zählen zu den bisher ungenannten ("+N" schrumpft, nie unter 0).
        if isPod(r), more > 0 { more -= 1 }
      } else if isPod(r) {
        skippedPods += 1
      }
    }
    more = max(more, skippedPods)
    return more > 0 ? names + ["+\(more)"] : names
  }

  /// Trennt Namen vom Rest-Zähler `+N`. Der Zähler ist begrenzt: die Gründe
  /// kommen von einem Agenten, dem die App nicht blind traut.
  private static func split(_ reasons: [String]) -> (names: [String], more: Int) {
    var names: [String] = [], more = 0
    for r in reasons {
      if let n = remainder(r) { more = min(more + n, maxRemainder) } else { names.append(r) }
    }
    return (names, more)
  }

  // Alle Prüfungen am Text zählen Unicode-Skalare, nicht Grapheme (wie Kotlin, das Zeichen und Codepunkte
  // sieht): `+` mit kombinierendem Zeichen dahinter ist weiter ein `+`, `/` und ` [` ebenso. Swift-String-
  // Vergleiche (`hasPrefix`, `contains`, `range(of:)` ohne `.literal`) arbeiten dagegen auf Graphemen.

  private static func hasPrefixScalars(_ s: String, _ prefix: String) -> Bool {
    s.unicodeScalars.starts(with: prefix.unicodeScalars)
  }

  private static func hasSuffixScalars(_ s: String, _ suffix: String) -> Bool {
    s.unicodeScalars.reversed().starts(with: suffix.unicodeScalars.reversed())
  }

  /// Teilt am letzten Vorkommen von `separator` (Skalarfolge): Text davor und danach.
  private static func splitAtLast(_ s: String, _ separator: String) -> (head: String, tail: String)? {
    let scalars = Array(s.unicodeScalars), sep = Array(separator.unicodeScalars)
    guard !sep.isEmpty, scalars.count >= sep.count else { return nil }
    var i = scalars.count - sep.count
    while i >= 0 {
      if scalars[i..<(i + sep.count)].elementsEqual(sep) {
        var head = String.UnicodeScalarView(), tail = String.UnicodeScalarView()
        head.append(contentsOf: scalars[..<i])
        tail.append(contentsOf: scalars[(i + sep.count)...])
        return (String(head), String(tail))
      }
      i -= 1
    }
    return nil
  }

  private static func containsSlash(_ s: String) -> Bool { s.unicodeScalars.contains("/") }

  /// `+N` mit höchstens neun Ziffern, sonst `nil`.
  private static func remainder(_ r: String) -> Int? {
    guard hasPrefixScalars(r, "+") else { return nil }
    let digits = r.unicodeScalars.dropFirst()
    guard (1...9).contains(digits.count), digits.allSatisfy({ ("0"..."9").contains($0) }) else { return nil }
    return Int(String(digits))
  }

  /// Name aus `ns/pod (N×)`; `nil` für alles andere. Pods enthalten immer `/`
  /// (`namespace/pod`), Node-Namen nie: ein Node `a (2×)` bleibt ein Node.
  private static func crashingName(_ r: String) -> String? {
    guard hasSuffixScalars(r, "×)"), let (name, _) = splitAtLast(r, " (") else { return nil }
    return containsSlash(name) ? name : nil
  }

  private static func isPod(_ r: String) -> Bool { crashingName(r) != nil || stuckParts(r) != nil }

  /// Zerlegt `ns/pod [Grund]` (Pod startet nicht); `nil` für alles andere, auch
  /// für einen Node, der `a [b]` heißt (ohne `/` im Namen ist es kein Pod).
  /// Der Grund enthält nie eckige Klammern (`reasons(of:)` entfernt sie), das
  /// letzte ` [` trennt deshalb immer den Namen ab.
  public static func stuckParts(_ r: String) -> (name: String, reason: String)? {
    guard hasSuffixScalars(r, "]"), !hasSuffixScalars(r, "×)"), let (name, rest) = splitAtLast(r, " [") else { return nil }
    guard containsSlash(name) else { return nil }
    var reason = rest.unicodeScalars
    reason.removeLast()
    return (name, String(reason))
  }

  /// Grund ohne Zähler und ohne Ursache: `ns/pod (N×)` und `ns/pod [Grund]` →
  /// `ns/pod`. Replikas, die Sekunden versetzt messen, sehen sonst andere
  /// Restart-Zahlen oder Wartegründe (`ErrImagePull` / `ImagePullBackOff`).
  static func reasonName(_ r: String) -> String {
    crashingName(r) ?? stuckParts(r)?.name ?? r
  }

  /// Zeit des jüngsten gespeicherten Agent-Farbwechsels des Clusters (für
  /// den Abruf ab); `nil`, wenn keiner da oder die Ablage nicht lesbar ist.
  public func newestAgentChange(cluster: UUID) -> Date? {
    ((try? loaded()) ?? []).first { $0.clusterID == cluster && $0.kind == .colorChange }?.time
  }

  /// Löscht alle Einträge des Clusters (beim Entfernen des Clusters).
  public func removeCluster(_ clusterID: UUID) throws {
    var all = try loaded()
    all.removeAll { $0.clusterID == clusterID }
    lastMerge[clusterID] = nil
    try commit(all)
  }

  /// Löscht den ganzen Verlauf (z. B. nach Neuinstallation). Schreibt immer,
  /// auch wenn die Ablage nicht lesbar war.
  public func wipe() throws {
    cache = []
    lastMerge = [:]
    dirty = true
    try store.save([])
    dirty = false
  }

  // MARK: intern

  /// Lädt beim ersten Zugriff. Beschädigter Inhalt (`DecodingError`, z. B.
  /// andere Version) ergibt einen leeren Verlauf, den der nächste Schreibvorgang
  /// ersetzt. Lesefehler (z. B. Datei vor dem ersten Entsperren geschützt) gehen
  /// an den Aufrufer, nichts wird gemerkt: Der nächste Aufruf versucht es neu,
  /// und ungelesene Daten werden nie überschrieben.
  private func loaded() throws -> [LogEntry] {
    if let cache { return cache }
    let entries: [LogEntry]
    do {
      entries = bounded(try store.load())
    } catch is DecodingError {
      entries = []
    }
    cache = entries
    return entries
  }

  /// Sortiert, kappt, merkt und speichert, aber nur bei Änderung oder wenn das
  /// letzte Speichern fehlschlug. Der Speicherfehler geht an den Aufrufer; der
  /// Stand im Speicher gilt trotzdem und wird beim nächsten Aufruf erneut gespeichert.
  private func commit(_ entries: [LogEntry]) throws {
    let result = bounded(entries)
    guard dirty || result != cache else { return }
    cache = result
    dirty = true
    try store.save(result)
    dirty = false
  }

  private func bounded(_ entries: [LogEntry]) -> [LogEntry] {
    let cutoff = now().addingTimeInterval(-maxAge)
    let sorted = entries.filter { $0.time >= cutoff || ($0.kind == .agentHistoryStart && ($0.mergedAt ?? $0.time) >= cutoff) }.sorted {
      $0.time != $1.time ? $0.time > $1.time : $0.id > $1.id
    }
    // Neueste zuerst: je Cluster und Gruppe die ersten behalten.
    var agent: [UUID: Int] = [:], app: [UUID: Int] = [:], nodes: [UUID: Int] = [:]
    return sorted.filter { e in
      switch e.kind {
      // Höchstens eine je Cluster; bleibt, solange zuletzt innerhalb von
      // `maxAge` zusammengeführt (sonst ginge die Lückenerkennung verloren).
      // Angezeigt wird sie nur mit `time` innerhalb von `maxAge` (`entries`).
      case .agentHistoryStart: return (e.mergedAt ?? e.time) >= cutoff
      case .colorChange:
        agent[e.clusterID, default: 0] += 1
        return agent[e.clusterID]! <= maxAgentEntries
      case let k where k.isNode:
        nodes[e.clusterID, default: 0] += 1
        return nodes[e.clusterID]! <= Self.maxNodeEntries
      default:
        app[e.clusterID, default: 0] += 1
        return app[e.clusterID]! <= maxAppEntries
      }
    }
  }

  /// Eintrag aus einem Agent-Ereignis; `nil` bei ungültiger ID, ohne brauchbare Zeit oder
  /// für den Start-Eintrag (`from` unbekannt).
  static func entry(from event: Kubepulse_V1_PulseEvent, clusterID: UUID) -> LogEntry? {
    let id = event.id
    guard !id.isEmpty, id.utf8.count <= maxAgentIDLength,
      id.unicodeScalars.allSatisfy({ ("0"..."9").contains($0) || ("a"..."f").contains($0) }),
      event.hasTime, let time = event.time.agentDate
    else { return nil }
    if event.hasNodeEvent {
      // Ereignis zur Node-Liste (die Ampel bleibt, wie sie ist): nur der Name steht in `reasons`.
      return LogEntry(
        id: id, clusterID: clusterID, time: time, kind: nodeKind(event.nodeEvent), reasons: [cleanName(event.nodeEvent.name)])
    }
    guard let from = light(of: event.from) else { return nil }
    return LogEntry(
      id: id, clusterID: clusterID, time: time, kind: .colorChange,
      from: from, to: light(of: event.to) ?? .grey, reasons: reasons(of: event))
  }

  private static func nodeKind(_ e: Kubepulse_V1_NodeEvent) -> LogEntry.Kind {
    switch (e.kind, e.reason) {
    case ("lost", _): .nodeLost
    case ("removed", "autoscaler"): .nodeRemovedAutoscaler
    case ("removed", "maintenance"): .nodeRemovedMaintenance
    case ("removed", _): .nodeRemoved
    case ("joined", _): .nodeJoined
    default: .nodeChanged
    }
  }

  /// Gründe wie in der CLI (`kubepulse events`), aber sprachneutral.
  public static func reasons(of event: Kubepulse_V1_PulseEvent) -> [String] {
    var out: [String] = []
    for node in event.notReadyNodes.prefix(maxReasonItems) {
      let name = clean(node.name)
      // "+…" ist dem Rest-Zähler vorbehalten (und kein gültiger Node-Name).
      if !name.isEmpty, !hasPrefixScalars(name, "+") { out.append(name) }
    }
    let pods = event.crashingPods.prefix(maxReasonItems)
    for pod in pods {
      out.append("\(clean(pod.namespace))/\(clean(pod.name)) (\(max(pod.restarts, 0))×)")
    }
    let stuck = event.stuckPods.prefix(maxReasonItems)
    for pod in stuck {
      // Ohne eckige Klammern im Grund, damit `stuckParts` den Namen sicher abtrennt.
      // Erst kappen, dann filtern: nie den ganzen (beliebig langen) Text durchlaufen.
      var reason = clean(pod.reason, max: maxReasonLength).unicodeScalars
      reason.removeAll { $0 == "[" || $0 == "]" }
      out.append("\(clean(pod.namespace))/\(clean(pod.name)) [\(String(reason))]")
    }
    // Ein Zähler für alle ungenannten Pods, crashend wie hängend.
    let more = max(Int(event.podsCrashing) - pods.count, 0) + max(Int(event.podsStuck) - stuck.count, 0)
    if more > 0 { out.append("+\(more)") }
    return out
  }

  /// Säubert, was vom Agenten kommt und angezeigt wird:
  ///
  /// - Steuerzeichen (z. B. ESC, Zeilenumbruch, Tabulator), Zeilen- und
  ///   Absatztrenner, Formatzeichen (Kategorie Cf: Bidi-Overrides, Nullbreite
  ///   U+200B/C/D, U+2060, U+FEFF, U+061C, weiches Trennzeichen, Tag-Zeichen
  ///   U+E00xx), privat genutzte, Surrogate und nicht vergebene Zeichen entfallen
  ///   ersatzlos (`a\nb` wird `ab`).
  /// - Übriger Unicode-Leerraum (Leerzeichen, geschütztes Leerzeichen, Geviert …)
  ///   wird je Folge zu einem Leerzeichen; am Anfang und Ende entfällt er.
  /// - Höchstens `maxLength` Unicode-Skalare (nicht Grapheme: ein Buchstabe mit
  ///   100 000 kombinierenden Zeichen wäre sonst ein „Zeichen“).
  /// - Gelesen werden höchstens `cleanScanFactor` × `maxLength` Skalare, auch
  ///   wenn die Eingabe viel länger ist.
  public static func clean(_ s: String, max maxLength: Int = maxFieldLength) -> String {
    clean(scalars: s.unicodeScalars, max: maxLength)
  }

  /// Wie `clean(_:max:)`, über beliebige Skalar-Folgen (Tests zählen, wie weit gelesen wird).
  static func clean(scalars input: some Sequence<Unicode.Scalar>, max maxLength: Int) -> String {
    var out = String.UnicodeScalarView()
    var count = 0
    var scanned = 0
    var pendingSpace = false
    let scanLimit = maxLength * cleanScanFactor
    guard maxLength > 0 else { return "" }
    for scalar in input {
      scanned += 1
      switch scalar.properties.generalCategory {
      case .control, .format, .lineSeparator, .paragraphSeparator, .surrogate, .privateUse, .unassigned:
        break
      default:
        if scalar.properties.isWhitespace {
          // Leerraum am Anfang entfällt; sonst erst schreiben, wenn noch etwas folgt.
          pendingSpace = count > 0
        } else {
          // Leerzeichen und Zeichen passen nur zusammen hinein (nie ein Leerzeichen am Ende).
          if pendingSpace {
            if count + 2 > maxLength { return String(out) }
            out.append(" ")
            count += 1
            pendingSpace = false
          }
          out.append(scalar)
          count += 1
        }
      }
      if count >= maxLength || scanned >= scanLimit { break }
    }
    return String(out)
  }

  /// Gesäuberter Name für die Anzeige; „–“, wenn nichts übrig bleibt.
  public static func cleanName(_ s: String) -> String {
    let name = clean(s)
    return name.isEmpty ? emptyName : name
  }

  private static func light(of status: Kubepulse_V1_Status) -> Light? {
    switch status {
    case .green: .green
    case .yellow: .yellow
    case .red: .red
    default: nil
    }
  }
}

/// Verlauf als JSON-Datei (Application Support), atomar geschrieben, Dateischutz
/// `completeUntilFirstUserAuthentication`, vom Backup ausgenommen.
public struct FileEventLogStore: EventLogStore {
  public let url: URL

  public init(url: URL) {
    self.url = url
  }

  /// `Application Support/KubePulse/events.json`.
  public static func standard() throws -> FileEventLogStore {
    guard let base = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first else {
      throw CocoaError(.fileNoSuchFile)
    }
    return FileEventLogStore(url: base.appendingPathComponent("KubePulse", isDirectory: true)
      .appendingPathComponent("events.json"))
  }

  public func load() throws -> [LogEntry] {
    guard FileManager.default.fileExists(atPath: url.path) else { return [] }
    let d = JSONDecoder()
    d.dateDecodingStrategy = .secondsSince1970
    return try d.decode([LogEntry].self, from: Data(contentsOf: url))
  }

  public func save(_ entries: [LogEntry]) throws {
    var dir = url.deletingLastPathComponent()
    try FileManager.default.createDirectory(
      at: dir, withIntermediateDirectories: true,
      attributes: [.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication])
    var noBackup = URLResourceValues()
    noBackup.isExcludedFromBackup = true
    try dir.setResourceValues(noBackup)
    let e = JSONEncoder()
    e.dateEncodingStrategy = .secondsSince1970
    try e.encode(entries).write(to: url, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
    // Atomares Schreiben ersetzt die Datei: Attribut jedes Mal neu setzen.
    var file = url
    try file.setResourceValues(noBackup)
  }
}
