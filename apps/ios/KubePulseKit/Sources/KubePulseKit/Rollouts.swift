import Foundation

/// Ein hängender Rollout (Deployment, StatefulSet, DaemonSet) für die Anzeige.
/// Texte vom Agenten gesäubert (`EventLog.clean`); Namespace und Name nie leer
/// („–“), Zahlen nie negativ.
public struct ProblemRollout: Equatable, Sendable {
  /// Warum der Rollout hängt (Wire-Werte `crashing`, `not_ready`, `deadline`);
  /// unbekannte Werte (neuerer Agent) als `unknown`.
  public enum Reason: Equatable, Sendable {
    case crashing, notReady, deadline, unknown

    public init(_ raw: String) {
      switch raw {
      case "crashing": self = .crashing
      case "not_ready": self = .notReady
      case "deadline": self = .deadline
      default: self = .unknown
      }
    }
  }

  public var namespace: String
  public var name: String
  /// `Deployment`, `StatefulSet`, `DaemonSet`; unbekannte Arten, wie sie sind.
  public var kind: String
  public var reason: Reason
  /// Bereite neue Pods.
  public var ready: Int
  /// Neue Pods (aktuelle Revision).
  public var updated: Int
  /// Gewünschte Pods.
  public var desired: Int
  /// Neustarts der neuen Pods.
  public var restarts: Int
  public var since: Date?

  public init(
    namespace: String, name: String, kind: String, reason: Reason, ready: Int, updated: Int, desired: Int,
    restarts: Int, since: Date?
  ) {
    self.namespace = namespace
    self.name = name
    self.kind = kind
    self.reason = reason
    self.ready = ready
    self.updated = updated
    self.desired = desired
    self.restarts = restarts
    self.since = since
  }
}

public enum Rollouts {
  /// Höchstens `ProblemPods.maxListed` Rollouts in der Reihenfolge des Agenten (längste zuerst), gesäubert.
  public static func list(_ rollouts: [Kubepulse_V1_StuckRollout]) -> [ProblemRollout] {
    rollouts.prefix(ProblemPods.maxListed).map { r in
      ProblemRollout(
        namespace: EventLog.cleanName(r.namespace), name: EventLog.cleanName(r.name),
        kind: EventLog.clean(r.kind, max: EventLog.maxReasonLength), reason: .init(r.reason),
        ready: max(0, Int(r.ready)), updated: max(0, Int(r.updated)), desired: max(0, Int(r.desired)),
        restarts: max(0, Int(r.restarts)), since: r.hasSince ? r.since.agentDate : nil)
    }
  }
}
