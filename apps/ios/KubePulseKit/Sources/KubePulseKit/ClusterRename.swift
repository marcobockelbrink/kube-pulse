import Foundation

/// Fehler beim Umbenennen eines Clusters. `duplicate` trägt den kollidierenden
/// Cluster, damit der Hinweis Adresse/ID nennen kann.
public enum ClusterRenameError: Error, Equatable, Sendable {
  /// Leer oder nur Leerzeichen.
  case empty
  /// Ein anderer Cluster heißt bereits so.
  case duplicate(cluster: ClusterConfig)
}

/// Validierung für das Umbenennen eines Clusters (Name gilt pro Gerät). In Push
/// erscheint der neue Name, weil die App den Push-Eintrag der geteilten Keychain
/// mitzieht (`AppModel.rename`); aus ihm liest die Notification Service Extension.
public enum ClusterRename {
  /// Liefert den getrimmten Namen oder wirft. `id` ist der eigene Cluster (sein
  /// aktueller Name ist erlaubt); Duplikate gegen `clusters` werden abgelehnt.
  public static func validate(newName: String, clusters: [ClusterConfig], id: UUID) throws -> String {
    let trimmed = newName.trimmingCharacters(in: .whitespacesAndNewlines)
    if trimmed.isEmpty {
      throw ClusterRenameError.empty
    }
    if let other = clusters.first(where: { $0.id != id && $0.name == trimmed }) {
      throw ClusterRenameError.duplicate(cluster: other)
    }
    return trimmed
  }
}
