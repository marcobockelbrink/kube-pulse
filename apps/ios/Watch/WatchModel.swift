import Foundation
import KubePulseCore
import Observation

/// Zustand der Uhr-App: nimmt Pakete des iPhones an, bestätigt sie, lädt nach und fragt bei leerer Ablage das iPhone.
@MainActor @Observable final class WatchModel {
  /// `nil`: noch nicht gelesen.
  private(set) var content: WatchContent?

  /// Frühestens so oft fragt die Uhr das iPhone nach dem ganzen Paket, und nur einmal je Öffnen der App.
  static let askAgainAfter: TimeInterval = 60
  private static let startedKey = "watch.started"
  /// Ende des Stands, mit dem das Zifferblatt zuletzt neu geladen wurde (`FaceReload`); überlebt den Neustart der App.
  private static let faceUntilKey = "watch.face.until"

  @ObservationIgnored private let store: WatchStore?
  @ObservationIgnored private let phone: any PhoneChannel
  @ObservationIgnored private let defaults: UserDefaults
  @ObservationIgnored private let now: @Sendable () -> Date
  @ObservationIgnored private let wipe: () throws -> Void
  @ObservationIgnored private let reloadFace: () -> Void
  @ObservationIgnored private var mayAsk = false
  @ObservationIgnored private var asked: Date?
  /// Beim Öffnen einmal nachsehen, ob das System noch ein Paket hat: Kam es vor dem ersten Entsperren, ging es verloren.
  @ObservationIgnored private var mayReread = false
  /// Zählt angenommene Pakete: Ein Laden, das davor begann, darf das Neue nicht überschreiben.
  @ObservationIgnored private var generation = 0

  /// `store` `nil`: keine gültige Keychain-Gruppe. `wipe` leert die Keychain der Uhr, `reloadFace` lädt das Zifferblatt neu.
  init(
    store: WatchStore?, phone: any PhoneChannel, defaults: UserDefaults, now: @escaping @Sendable () -> Date,
    wipe: @escaping () throws -> Void, reloadFace: @escaping () -> Void = {}
  ) {
    self.store = store
    self.phone = phone
    self.defaults = defaults
    self.now = now
    self.wipe = wipe
    self.reloadFace = reloadFace
  }

  #if DEBUG
    /// Vorschau ohne Ablage und iPhone (`WatchDemo`).
    init(preview: WatchContent) {
      content = preview
      (store, phone, defaults) = (nil, SilentPhone(), .standard)
      now = { Date() }
      wipe = {}
      reloadFace = {}
      isPreview = true
    }
    @ObservationIgnored private var isPreview = false
  #endif

  func becameActive() { (mayAsk, mayReread) = (true, true) }

  /// Neues Paket: speichern, erst dann bestätigen und zeigen. Unbekanntes ändert nichts und wird nicht bestätigt.
  func received(_ data: Data) async {
    guard let store = ready() else { return }
    // Start im Hintergrund: Noch nichts gelesen, das Zifferblatt zeigt aber das Gespeicherte.
    let stored = content == nil ? await store.content(fetching: false) : nil
    guard let saved = try? await store.accept(data) else { return }
    mayReread = false
    phone.send(.ack(seq: saved.seq, epoch: saved.epoch))
    generation += 1
    let before = content ?? stored
    await show(store, fetching: false)
    if saved.isNew { reloadIfNeeded(since: before, now: now()) }
  }

  /// Zeigt sofort das Gespeicherte und fragt dann den Relay.
  func refresh() async {
    #if DEBUG
      if isPreview { return }
    #endif
    guard let store = ready() else {
      content = WatchContent(source: .unreadable)
      return
    }
    if mayReread, let missed = phone.latestPayload { await received(missed) }
    if content == nil { await show(store, fetching: false) }
    let now = now(), before = content
    await show(store, fetching: true)
    reloadIfNeeded(since: before, now: now)
    askIfEmpty()
  }

  private func reloadIfNeeded(since before: WatchContent?, now: Date) {
    func face(_ c: WatchContent?) -> ComplicationContent? { c.map { ComplicationContent($0, at: now) } }
    if FaceReload.needed(
      changed: face(content) != face(before), shown: defaults.object(forKey: Self.faceUntilKey) as? Date,
      until: content.flatMap { ComplicationEntry.validUntil($0, now: now) }, now: now)
    {
      reload(at: now)
    }
  }

  private func reload(at now: Date) {
    defaults.set(content.flatMap { ComplicationEntry.validUntil($0, now: now) }, forKey: Self.faceUntilKey)
    reloadFace()
  }

  /// „Auf dem iPhone zeigen“.
  func open(_ id: UUID) async -> OpenResult { await phone.open(id) }

  private func show(_ store: WatchStore, fetching: Bool) async {
    var fetching = fetching
    while true {
      let started = generation
      let next = await store.content(fetching: fetching)
      if started == generation {
        content = next
        return
      }
      fetching = false
    }
  }

  private func askIfEmpty() {
    guard content?.source == .nothing, mayAsk else { return }
    if let asked, (0..<Self.askAgainAfter).contains(now().timeIntervalSince(asked)) { return }
    (mayAsk, asked) = (false, now())
    phone.send(.need)
  }

  /// Die Keychain überlebt das Löschen der App: Vor dem ersten Zugriff nach einer Neuinstallation leeren. Solange das
  /// nicht geht (Uhr noch nie entsperrt), wird nichts gelesen.
  private func ready() -> WatchStore? {
    guard let store else { return nil }
    if !defaults.bool(forKey: Self.startedKey) {
      guard (try? wipe()) != nil else { return nil }
      defaults.set(true, forKey: Self.startedKey)
      reload(at: now())  // es zeigt noch, was vor der Neuinstallation galt
    }
    return store
  }
}
