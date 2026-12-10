import Foundation
import StoreKit

/// Wohin der Knopf „Im App Store öffnen“ führt: aus TestFlight installiert in
/// die TestFlight-App, sonst in den App Store.
enum StoreLink {
  static let appID = "6844105474"

  static func url(isTestFlight: Bool) -> URL {
    isTestFlight
      ? URL(string: "itms-beta://beta.itunes.apple.com/v1/app/\(appID)")!
      : URL(string: "https://apps.apple.com/app/id\(appID)")!
  }

  /// TestFlight-Builds laufen in der Sandbox-Umgebung. Nur für die Wahl des
  /// Links (ungeprüfte Nutzlast genügt), nie für Sicherheitsentscheidungen;
  /// im Zweifel der App Store.
  static func isTestFlight() async -> Bool {
    guard let result = try? await AppTransaction.shared else { return false }
    return result.unsafePayloadValue.environment == .sandbox
  }
}
