import Foundation
import KubePulseKit

/// Texte eines Tachos: `title` („CPU“), die große Zahl `value`, darunter `kind`
/// (was die Zahl zeigt: „genutzt“, „belegt“ oder „reserviert“) und klein `note`
/// („reserviert 63 %“, „keine Messwerte“, „212 / 550“). `spoken` ist die eine
/// Ansage für VoiceOver, mit den absoluten Werten.
struct GaugeTexts: Equatable {
  var title: String
  var value: String
  var kind: String
  var note: String
  var spoken: String
}

/// Texte zur Auslastung (Tachos, Balken je Node). Die Zahlen kommen geprüft
/// aus `ResourceUse` (`KubePulseKit`); sie ändern die Ampel nie.
enum ResourceText {
  /// „42 %“ (Deutsch mit geschütztem Leerzeichen, Englisch „42%“); ohne Zahl „–“.
  static func percent(_ percent: Int?, language: String? = nil) -> String {
    guard let percent else { return L10n.string("resources.unknown", language: language) }
    return L10n.format("resources.percent %lld", percent, language: language)
  }

  /// „3,4 von 8 Kernen“ aus Tausendstel Kernen.
  static func cores(_ milli: Int64, of capacityMilli: Int64, language: String? = nil) -> String {
    // „von 1 Kern“, sonst „Kernen“ (auch bei 0,5 oder 1,5).
    let key = capacityMilli == 1000 ? "resources.core %@ %@" : "resources.cores %@ %@"
    return L10n.format(
      key, amount(Double(milli) / 1000, language: language), amount(Double(capacityMilli) / 1000, language: language),
      language: language)
  }

  /// „12,4 von 32 GiB“; unter 1 GiB Kapazität in MiB.
  static func memory(_ bytes: Int64, of capacityBytes: Int64, language: String? = nil) -> String {
    let (unit, name) = capacityBytes >= gib ? (gib, "GiB") : (mib, "MiB")
    return L10n.format(
      "resources.amount %@ %@ %@", amount(Double(bytes) / Double(unit), language: language),
      amount(Double(capacityBytes) / Double(unit), language: language), name, language: language)
  }

  static func cpuGauge(_ r: ResourceUse, language: String? = nil) -> GaugeTexts {
    usageGauge("resources.cpu", r.cpuShare, used: r.cpuUsedMilli, requested: r.cpuRequestedMilli, language: language) {
      cores($0, of: r.cpuCapacityMilli, language: language)
    }
  }

  static func memoryGauge(_ r: ResourceUse, language: String? = nil) -> GaugeTexts {
    usageGauge(
      "resources.memory", r.memoryShare, used: r.memoryUsedBytes, requested: r.memoryRequestedBytes, language: language
    ) {
      memory($0, of: r.memoryCapacityBytes, language: language)
    }
  }

  /// Belegte Pod-Plätze: „39 %“, „belegt“, „212 / 550“.
  static func podsGauge(_ r: ResourceUse, language: String? = nil) -> GaugeTexts {
    let title = L10n.string("resources.pods", language: language)
    guard let percent = r.podShare.percent else { return unknownGauge(title, language: language) }
    let spoken = [
      L10n.format("resources.spokenPodsUsed %lld", percent, language: language),
      L10n.format("resources.podsOf %lld %lld", r.pods, r.podsCapacity, language: language),
    ]
    return GaugeTexts(
      title: title, value: self.percent(percent, language: language),
      kind: L10n.string("resources.podsUsed", language: language),
      note: L10n.format("resources.podsCount %lld %lld", r.pods, r.podsCapacity, language: language),
      spoken: "\(title): \(spoken.joined(separator: separator))")
  }

  /// „reserviert“ unter einem Balken, der mangels Messwerten die Reservierung
  /// zeigt; `nil` mit Messwerten oder ohne Zahl.
  static func barHint(_ share: LoadShare, language: String? = nil) -> String? {
    share.percent != nil && !share.measured ? L10n.string("resources.requested", language: language) : nil
  }

  /// Ansage einer Node-Zeile: „worker-2: CPU 65 Prozent genutzt, RAM 91 Prozent genutzt“.
  static func nodeSpoken(_ n: NodeResourceUse, language: String? = nil) -> String {
    let cpu = "\(L10n.string("resources.cpu", language: language)) \(spokenShare(n.resources.cpuShare, language: language))"
    let memory =
      "\(L10n.string("resources.memory", language: language)) \(spokenShare(n.resources.memoryShare, language: language))"
    return "\(n.name): \(cpu)\(separator)\(memory)"
  }

  /// „Die 20 am stärksten ausgelasteten von 37 Nodes“; `nil`, wenn alle Nodes gelistet sind.
  static func nodesListed(_ listed: Int, of total: Int, language: String? = nil) -> String? {
    total > listed ? L10n.format("resources.nodesListed %lld %lld", listed, total, language: language) : nil
  }

  // MARK: intern

  private static let mib: Int64 = 1024 * 1024
  private static let gib: Int64 = 1024 * mib
  private static let separator = ", "

  /// Zahl mit höchstens einer Nachkommastelle in der Sprache der App („4,2“, „8“).
  private static func amount(_ value: Double, language: String?) -> String {
    amountFormatter(language: language).string(from: NSNumber(value: max(0, value))) ?? ""
  }

  /// Je Sprache ein Formatierer, einmal gebaut (die Texte entstehen bei jedem Zeichnen neu).
  /// `NSCache` und ein fertig eingestellter `NumberFormatter` sind threadsicher
  /// (der Formatierer wird nach dem Ablegen nicht mehr verändert).
  nonisolated(unsafe) private static let amountFormatters = NSCache<NSString, NumberFormatter>()

  static func amountFormatter(language: String?) -> NumberFormatter {
    let locale = language.map(Locale.init(identifier:)) ?? .current
    let key = locale.identifier as NSString
    if let known = amountFormatters.object(forKey: key) { return known }
    let f = NumberFormatter()
    f.locale = locale
    f.numberStyle = .decimal
    f.maximumFractionDigits = 1
    f.usesGroupingSeparator = false
    f.roundingMode = .halfUp
    amountFormatters.setObject(f, forKey: key)
    return f
  }

  /// Tacho ohne Kapazität: „–“ und „keine Angabe“.
  private static func unknownGauge(_ title: String, language: String?) -> GaugeTexts {
    let noData = L10n.string("resources.noData", language: language)
    return GaugeTexts(title: title, value: percent(nil, language: language), kind: "", note: noData, spoken: "\(title): \(noData)")
  }

  /// Tacho für CPU oder Speicher; `absolute` macht aus einem Wert „4,2 von 8 Kernen“.
  private static func usageGauge(
    _ titleKey: String, _ share: LoadShare, used: Int64?, requested: Int64, language: String?,
    absolute: (Int64) -> String
  ) -> GaugeTexts {
    let title = L10n.string(titleKey, language: language)
    guard let percent = share.percent else { return unknownGauge(title, language: language) }
    let spokenRequested = share.requestedPercent.map {
      L10n.format("resources.spokenRequested %lld", $0, language: language)
    }
    if let used {
      let spoken = [L10n.format("resources.spokenUsed %lld", percent, language: language), spokenRequested, absolute(used)]
      return GaugeTexts(
        title: title, value: self.percent(percent, language: language),
        kind: L10n.string("resources.used", language: language),
        note: L10n.format(
          "resources.requestedPercent %@", self.percent(share.requestedPercent, language: language), language: language),
        spoken: "\(title): \(spoken.compactMap { $0 }.joined(separator: separator))")
    }
    let noMetrics = L10n.string("resources.noMetrics", language: language)
    let spoken = [spokenRequested, absolute(requested), noMetrics]
    return GaugeTexts(
      title: title, value: self.percent(percent, language: language),
      kind: L10n.string("resources.requested", language: language), note: noMetrics,
      spoken: "\(title): \(spoken.compactMap { $0 }.joined(separator: separator))")
  }

  /// „65 Prozent genutzt“, „80 Prozent reserviert“ oder „keine Angabe“.
  private static func spokenShare(_ share: LoadShare, language: String?) -> String {
    guard let percent = share.percent else { return L10n.string("resources.noData", language: language) }
    return L10n.format(
      share.measured ? "resources.spokenUsed %lld" : "resources.spokenRequested %lld", percent, language: language)
  }
}
