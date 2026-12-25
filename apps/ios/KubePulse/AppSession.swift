import Foundation
import SwiftUI

/// Hält das echte Modell und, solange die Demo läuft, ein eigenes Demo-Modell
/// samt Taktgeber. Beide mischen sich nie: Die Demo wird bei jedem Start frisch
/// erzeugt und beim Beenden ganz verworfen.
@MainActor final class AppSession: ObservableObject {
  let real: AppModel
  @Published private(set) var demo: AppModel?
  /// „Eigenen Cluster hinzufügen“ aus der Demo: Die Übersicht öffnet danach das
  /// Hinzufügen-Blatt im echten Modell und setzt den Wunsch zurück.
  @Published var openAddRequested = false
  private(set) var driver: DemoDriver?
  /// Verbindung zur Apple Watch; `nil` ohne WatchConnectivity (iPad), in Vorschau und Tests.
  private(set) var watch: WatchFeed?
  private let makeDemo: @MainActor () -> (AppModel, DemoDriver)

  init(
    real: AppModel,
    makeDemo: @escaping @MainActor () -> (AppModel, DemoDriver) = {
      let model = DemoScenario.makeModel()
      return (model, DemoDriver(model: model))
    }
  ) {
    self.real = real
    self.makeDemo = makeDemo
  }

  func connectWatch(_ publisher: WatchPublisher, notices: any OpenNoticeCenter = SystemNotifications()) {
    watch = WatchFeed(session: self, publisher: publisher, notices: notices)
  }

  var isDemo: Bool { demo != nil }

  /// Das gerade angezeigte Modell.
  var shown: AppModel { demo ?? real }

  /// Startet die Demo (läuft sie schon, bleibt es bei der einen).
  func startDemo() {
    guard demo == nil else { return }
    let (model, driver) = makeDemo()
    // Die Szene ist schon aktiv: das Demo-Modell gleich so behandeln.
    model.sceneBecameActive()
    driver.start()
    self.driver = driver
    demo = model
  }

  /// Beendet die Demo: Taktgeber stoppen, Modell und Einstellungen verwerfen.
  func endDemo() {
    driver?.stop()
    driver = nil
    guard demo != nil else { return }
    demo = nil
    DemoScenario.resetDefaults()
  }

  func endDemoAndAddCluster() {
    endDemo()
    openAddRequested = true
  }

  /// Einrichtungs-Link: geht immer an das echte Modell, eine laufende Demo endet.
  func handle(url: URL) {
    endDemo()
    real.add(from: url)
  }

  /// Rückkehr geht nur an das angezeigte Modell (sonst fragte das echte
  /// Modell mitten in der Demo nach Face ID). Endet die Demo, meldet die neue
  /// Wurzelansicht die aktive Szene, und das echte Modell sperrt nach der
  /// Karenzzeit. In der Demo sofort frische Zeitstempel (der Takt ruhte).
  func sceneBecameActive() {
    shown.sceneBecameActive()
    watch?.enteredForeground()
    driver?.refreshTimestamps()
  }

  /// Hintergrund geht an beide Modelle: Das echte Modell merkt sich die Zeit
  /// für die Sperre, auch wenn gerade die Demo zu sehen ist.
  func sceneEnteredBackground() {
    watch?.enteredBackground()  // vor dem Stoppen: danach ist kein Cluster mehr verbunden
    real.sceneEnteredBackground()
    demo?.sceneEnteredBackground()
  }
}

private struct IsDemoKey: EnvironmentKey {
  static let defaultValue = false
}

extension EnvironmentValues {
  /// `true` in der Demo: Ansichten blenden Aktionen aus, die echte Daten
  /// bräuchten (Entfernen, Erneuern, App-Sperre).
  var isDemo: Bool {
    get { self[IsDemoKey.self] }
    set { self[IsDemoKey.self] = newValue }
  }
}

extension AppSession {
  /// Angetippte Mitteilung: gehört immer zum echten Modell, eine laufende Demo endet.
  func openFromPush(userInfo: [AnyHashable: Any]) {
    endDemo()
    real.openFromPush(userInfo: userInfo)
  }

  /// Angetipptes Widget: wie eine Mitteilung.
  func openFromWidget(_ id: UUID) {
    endDemo()
    real.openFromWidget(id)
  }

  /// Angetippte Mitteilung „prod-1 ansehen“ oder Handoff von der Uhr: wie ein Widget, aber Unbekanntes beendet auch die
  /// Demo nicht. Zeigt die Uhr gerade die Demo, öffnet sich deren Cluster.
  func openFromWatch(_ id: UUID) {
    if let demo, demo.record(id) != nil {
      demo.openFromWidget(id)
    } else if real.record(id) != nil {
      openFromWidget(id)
    }
  }
}
