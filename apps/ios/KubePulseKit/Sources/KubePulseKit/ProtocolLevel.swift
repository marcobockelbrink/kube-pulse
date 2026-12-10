import GRPCCore

/// Protokollstufe von App und Agent (Spezifikation 2026-12-10-protocol-level-design):
/// die App sendet ihre Stufe als `kp-protocol`, der Agent meldet seine im Puls.
/// Fehlende Angaben (0) gelten als Stufe 1 und sperren nie.
public enum ProtocolLevel {
  /// Stufe dieser App.
  public static let app: Int32 = 1
  /// Älteste Agent-Stufe, mit der diese App arbeitet.
  public static let minAgent: Int32 = 1
  /// gRPC-Metadatum mit der App-Stufe, bei jedem Aufruf.
  public static let metadataKey = "kp-protocol"
  /// Trailer des Agenten mit der verlangten App-Stufe bei `app_too_old`.
  static let minAppTrailer = "kp-min-app-level"
  static let tooOldMessage = "app_too_old"

  /// 0 oder negativ (alter Agent ohne Feld) zählt als Stufe 1.
  public static func effective(_ level: Int32) -> Int32 { level > 0 ? level : 1 }

  /// Verlangte App-Stufe, wenn der Agent die App als zu alt abgelehnt hat
  /// (`FAILED_PRECONDITION` mit `app_too_old`); ohne lesbaren Trailer App-Stufe + 1.
  static func requiredLevel(rejectedBy error: RPCError) -> Int32? {
    guard error.code == .failedPrecondition, error.message == tooOldMessage else { return nil }
    let raw = error.metadata[stringValues: minAppTrailer].first(where: { _ in true })
    if let raw, let level = Int32(raw), level > app { return level }
    return app + 1
  }
}
