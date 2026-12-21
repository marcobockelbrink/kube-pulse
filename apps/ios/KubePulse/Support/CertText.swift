import Foundation
import KubePulseKit

/// Texte zu Zertifikaten im Detail und in den Einstellungen.
enum CertText {
  /// Ab so vielen Tagen zählt die Restlaufzeit in Jahren.
  static let yearsFromDays = 730

  /// „läuft ab in 5 Tagen“, ab 2 Jahren „läuft ab in 9 Jahren“, unter 24 Stunden „läuft heute ab“, „abgelaufen“.
  static func remaining(_ notAfter: Date, now: Date, language: String? = nil) -> String {
    let r = notAfter.timeIntervalSince(now)
    if r <= 0 { return L10n.string("cert.expired", language: language) }
    let days = Int(r / 86_400)
    if days < 1 { return L10n.string("cert.expiresToday", language: language) }
    if days >= yearsFromDays { return L10n.format("cert.expiresInYears %lld", days / 365, language: language) }
    return L10n.format("cert.expiresInDays %lld", days, language: language)
  }

  /// Zeile zum Stand der Kubelet-Prüfung; `nil`, wenn der Agent nichts dazu sagt.
  static func kubelet(_ list: CertList, language: String? = nil) -> String? {
    switch list.kubelet {
    case .ok?: L10n.string("cert.kubelet.ok", language: language)
    case .noAccess?: L10n.string("cert.kubelet.noAccess", language: language)
    case .partial(let n)?: L10n.format("cert.kubelet.partial %lld", n, language: language)
    case .off?: L10n.string("cert.kubelet.off", language: language)
    case nil: nil
    }
  }

  /// Alle Zeilen zum Stand der Kubelet-Prüfung. Bei teils nicht erreichten Kubelets kommt
  /// zur Zahl auch „nur Serving-Zertifikat sichtbar“ hinzu, denn auch die erreichten
  /// Kubelets zeigen nur dieses. Leer, wenn der Agent nichts sagt.
  static func kubeletLines(_ list: CertList, language: String? = nil) -> [String] {
    guard let line = kubelet(list, language: language) else { return [] }
    if case .partial? = list.kubelet {
      return [line, L10n.string("cert.kubelet.ok", language: language)]
    }
    return [line]
  }

  /// Schlüssel der Auswahl „aus / alle Stufen / nur 7 Tage“.
  static func thresholdKey(_ t: CertThreshold) -> String {
    t == .off ? "push.cert.off" : "push.cert.\(t.rawValue)"
  }
}
