import Foundation
import GRPCCore
import KubePulseKit

/// Texte aus `Localizable.xcstrings` für Code außerhalb von SwiftUI-`Text`.
/// `language` erzwingt eine Sprache (Tests); sonst gilt die Systemsprache.
enum L10n {
  static func string(_ key: String, language: String? = nil) -> String {
    bundle(language).localizedString(forKey: key, value: nil, table: nil)
  }

  static func format(_ key: String, _ args: any CVarArg..., language: String? = nil) -> String {
    let fmt = bundle(language).localizedString(forKey: key, value: nil, table: nil)
    let locale = language.map(Locale.init(identifier:)) ?? .current
    return String(format: fmt, locale: locale, arguments: args)
  }

  private static func bundle(_ language: String?) -> Bundle {
    guard let language, let path = Bundle.main.path(forResource: language, ofType: "lproj"),
      let b = Bundle(path: path)
    else { return .main }
    return b
  }

  /// Jünger als das gilt als „gerade eben“ (wie Android).
  static let justNowSeconds = 5

  /// „gerade eben“, „vor 5 s“, „vor 3 min“ …
  static func age(since date: Date, now: Date, language: String? = nil) -> String {
    let s = max(0, Int(now.timeIntervalSince(date)))
    if s < justNowSeconds { return string("age.justNow", language: language) }
    if s < 60 { return format("age.seconds %lld", s, language: language) }
    if s < 3600 { return format("age.minutes %lld", s / 60, language: language) }
    if s < 86_400 { return format("age.hours %lld", s / 3600, language: language) }
    return format("age.days %lld", s / 86_400, language: language)
  }

  /// „3 min“, „2 h“ … (Dauer ohne „vor“).
  static func duration(since date: Date, now: Date, language: String? = nil) -> String {
    let s = max(0, Int(now.timeIntervalSince(date)))
    if s < 60 { return format("duration.seconds %lld", s, language: language) }
    if s < 3600 { return format("duration.minutes %lld", s / 60, language: language) }
    if s < 86_400 { return format("duration.hours %lld", s / 3600, language: language) }
    return format("duration.days %lld", s / 86_400, language: language)
  }
}

/// Verständliche Meldung zu einem Fehler. Enthält nie Tokens, Zertifikate oder
/// Pod-Namen (die Fehler selbst enthalten keine).
enum UserMessage {
  static func text(for error: any Error) -> String {
    switch error {
    case let e as OIDCError:
      switch e {
      case .redirectNotAllowed: return L10n.string("error.redirect")
      case .network: return L10n.string("error.network")
      case .insecureURL, .issuerMismatch, .invalidDiscovery: return L10n.string("error.issuer")
      case .authorizationFailed: return L10n.string("error.loginRejected")
      case .invalidGrant, .loginRequired: return L10n.string("error.loginRequired")
      case .notSenderConstrained: return L10n.string("error.notBound")
      case .httpStatus(let s) where s == 429 || (500...599).contains(s): return L10n.string("error.issuerBusy")
      default: return L10n.string("error.loginFailed")
      }
    case let e as SecureStorageError:
      switch e {
      case .locked: return L10n.string("error.deviceLocked")
      case .secureEnclaveUnavailable: return L10n.string("error.secureEnclave")
      default: return L10n.string("error.keychain")
      }
    case is DeviceIdentityError: return L10n.string("state.deviceExpired")
    case let e as RPCError:
      switch e.code {
      case .permissionDenied: return L10n.string("error.enrollNotAuthorized")
      case .unauthenticated: return L10n.string("error.enrollRejected")
      default: return L10n.string("error.agentUnreachable")
      }
    case ClusterSettingsError.rateLimited: return L10n.string("settings.tooMany")
    case ClusterSettingsError.invalid: return L10n.string("settings.outOfRange")
    case AgentConnectionError.appTooOld: return L10n.string("error.appTooOld")
    case is AgentConnectionError: return L10n.string("error.agentUnreachable")
    case is URLError: return L10n.string("error.network")
    default: return L10n.string("error.unknown")
    }
  }
}
