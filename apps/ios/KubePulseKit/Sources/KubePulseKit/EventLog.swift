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

    /// Vom Agenten stammende Arten; alle anderen erzeugt die App.
    var isAgent: Bool { self == .colorChange || self == .agentHistoryStart }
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
  /// (crashend, enthält immer `/`), `+N` (weitere crashende Pods). Steuer- und
  /// Formatzeichen entfernt.
  public var reasons: [String]

  public init(
    id: String, clusterID: UUID, time: Date, kind: Kind, from: Light? = nil, to: Light? = nil, reasons: [String] = []
  ) {
    self.id = id
    self.clusterID = clusterID
    self.time = time
    self.kind = kind
    self.from = from
    self.to = to
    self.reasons = reasons
  }
}

/// Ablage des Verlaufs (in der App `FileEventLogStore`, in Tests im Speicher).
public protocol EventLogStore: Sendable {
  func load() throws -> [LogEntry]
  func save(_ entries: [LogEntry]) throws
}

/// Lokaler Verlauf aller Cluster: App-Ereignisse und zusammengeführte
/// Farbwechsel der Agent-Replikas. Höchstens `maxEntries` Einträge und
/// `maxAge` alt; neueste zuerst. Schreibt nach jeder Änderung in die Ablage,
/// nie bevor der gespeicherte Verlauf gelesen wurde. Kein Logging.
public actor EventLog {
  public static let defaultMaxEntries = 500
  public static let defaultMaxAge: TimeInterval = 7 * 86400
  /// Feste ID der Marke „Verlauf vollständig ab“ (eine je Cluster).
  static let historyStartID = "agent-history-start"
  /// Obergrenzen gegen übergroße Agent-Daten (der Agent kappt schon; doppelt hält besser).
  static let maxAgentIDLength = 64
  static let maxReasonItems = 20
  static let maxFieldLength = 253
  /// Gleicher Farbwechsel mit gleichen Gründen innerhalb dieses Abstands = derselbe
  /// Wechsel, von mehreren Replikas gesehen (jede hasht ihre eigene Pulszeit).
  static let replicaWindow: TimeInterval = 120
  /// Agent-Zeiten weiter als das in der Zukunft werden verworfen (Uhrenabweichung).
  static let maxFutureSkew: TimeInterval = 300

  private let store: any EventLogStore
  private let now: @Sendable () -> Date
  private let maxEntries: Int
  private let maxAge: TimeInterval
  private var cache: [LogEntry]?

  public init(
    store: any EventLogStore, now: @escaping @Sendable () -> Date = { Date() },
    maxEntries: Int = EventLog.defaultMaxEntries, maxAge: TimeInterval = EventLog.defaultMaxAge
  ) {
    self.store = store
    self.now = now
    self.maxEntries = maxEntries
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
    guard !kind.isAgent else { return }
    var all = try loaded()
    let lastApp = all.first { $0.clusterID == clusterID && !$0.kind.isAgent }
    if lastApp?.kind == kind { return }
    all.append(LogEntry(id: UUID().uuidString, clusterID: clusterID, time: now(), kind: kind))
    try commit(all)
  }

  /// Führt die Antwort einer Agent-Replika ein (höchstens 200 Ereignisse).
  ///
  /// - Farbwechsel ohne Duplikate: gleiche ID, oder gleicher Cluster, gleiches
  ///   `from`/`to`, gleiche Gründe und höchstens 120 s Abstand (dieselbe
  ///   Änderung, von zwei Replikas gesehen) – der frühere Eintrag bleibt.
  /// - Start-Einträge des Agenten (`from` unbekannt) werden nicht übernommen.
  /// - Ungültige IDs, fehlende Zeit oder Zeit > 5 min in der Zukunft: verworfen.
  /// - `recordingSince` setzt die Marke „Verlauf vollständig ab“; es bleibt die
  ///   früheste gesehene (springt nicht zwischen Replikas). `nil` lässt sie
  ///   unverändert. Die Marke kann fehlen (noch nie geliefert oder älter als
  ///   `maxAge` und weggekappt).
  /// - Ändert sich nichts, wird nicht geschrieben.
  public func merge(agent events: [Kubepulse_V1_PulseEvent], clusterID: UUID, recordingSince: Date?) throws {
    var all = try loaded()
    let latest = now().addingTimeInterval(Self.maxFutureSkew)
    for event in events.prefix(AgentConnection.maxEvents) {
      guard let entry = Self.entry(from: event, clusterID: clusterID), entry.time <= latest else { continue }
      if all.contains(where: { $0.clusterID == clusterID && $0.id == entry.id }) { continue }
      if let i = all.firstIndex(where: { Self.sameChange($0, entry) }) {
        if entry.time < all[i].time { all[i] = entry }
        continue
      }
      all.append(entry)
    }
    if let recordingSince {
      let marker = all.firstIndex { $0.clusterID == clusterID && $0.kind == .agentHistoryStart }
      if let marker {
        if recordingSince < all[marker].time { all[marker].time = recordingSince }
      } else {
        all.append(LogEntry(id: Self.historyStartID, clusterID: clusterID, time: recordingSince, kind: .agentHistoryStart))
      }
    }
    try commit(all)
  }

  /// Derselbe Farbwechsel, von verschiedenen Replikas gemeldet.
  static func sameChange(_ x: LogEntry, _ y: LogEntry) -> Bool {
    x.kind == .colorChange && y.kind == .colorChange && x.clusterID == y.clusterID
      && x.from == y.from && x.to == y.to && x.reasons == y.reasons
      && abs(x.time.timeIntervalSince(y.time)) <= replicaWindow
  }

  /// Löscht alle Einträge des Clusters (beim Entfernen des Clusters).
  public func removeCluster(_ clusterID: UUID) throws {
    var all = try loaded()
    all.removeAll { $0.clusterID == clusterID }
    try commit(all)
  }

  /// Löscht den ganzen Verlauf (z. B. nach Neuinstallation). Schreibt immer,
  /// auch wenn die Ablage nicht lesbar war.
  public func wipe() throws {
    cache = []
    try store.save([])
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

  /// Sortiert, kappt, merkt und speichert, aber nur bei Änderung. Der
  /// Speicherfehler geht an den Aufrufer; der Stand im Speicher gilt trotzdem.
  private func commit(_ entries: [LogEntry]) throws {
    let result = bounded(entries)
    guard result != cache else { return }
    cache = result
    try store.save(result)
  }

  private func bounded(_ entries: [LogEntry]) -> [LogEntry] {
    let cutoff = now().addingTimeInterval(-maxAge)
    let sorted = entries.filter { $0.time >= cutoff }.sorted {
      $0.time != $1.time ? $0.time > $1.time : $0.id > $1.id
    }
    return Array(sorted.prefix(maxEntries))
  }

  /// Eintrag aus einem Agent-Ereignis; `nil` bei ungültiger ID, ohne Zeit oder
  /// für den Start-Eintrag (`from` unbekannt).
  static func entry(from event: Kubepulse_V1_PulseEvent, clusterID: UUID) -> LogEntry? {
    let id = event.id
    guard !id.isEmpty, id.utf8.count <= maxAgentIDLength,
      id.unicodeScalars.allSatisfy({ ("0"..."9").contains($0) || ("a"..."f").contains($0) }),
      event.hasTime, let from = light(of: event.from)
    else { return nil }
    return LogEntry(
      id: id, clusterID: clusterID, time: event.time.date, kind: .colorChange,
      from: from, to: light(of: event.to) ?? .grey, reasons: reasons(of: event))
  }

  /// Gründe wie in der CLI (`kubepulse events`), aber sprachneutral.
  static func reasons(of event: Kubepulse_V1_PulseEvent) -> [String] {
    var out: [String] = []
    for node in event.notReadyNodes.prefix(maxReasonItems) {
      let name = clean(node.name)
      if !name.isEmpty { out.append(name) }
    }
    let pods = event.crashingPods.prefix(maxReasonItems)
    for pod in pods {
      out.append("\(clean(pod.namespace))/\(clean(pod.name)) (\(max(pod.restarts, 0))×)")
    }
    let more = Int(event.podsCrashing) - pods.count
    if more > 0 { out.append("+\(more)") }
    return out
  }

  /// Entfernt Steuer-, Format- und Trennzeichen (z. B. ESC, Zeilenumbrüche,
  /// Bidi-Overrides) und kappt die Länge.
  static func clean(_ s: String) -> String {
    var scalars = String.UnicodeScalarView()
    for scalar in s.unicodeScalars {
      switch scalar.properties.generalCategory {
      case .control, .format, .lineSeparator, .paragraphSeparator, .surrogate, .privateUse, .unassigned:
        continue
      default:
        scalars.append(scalar)
      }
    }
    return String(String(scalars).prefix(maxFieldLength))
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
