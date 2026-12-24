import Foundation

/// Ein Pod mit Problem für die Anzeige: crasht oder startet nicht („hängt“).
/// Alle Texte stammen vom Agenten und sind gesäubert (`EventLog.clean`);
/// Namespace und Name sind nie leer („–“, wenn nach dem Säubern nichts bleibt).
public struct ProblemPod: Equatable, Sendable {
  public enum Kind: Equatable, Sendable { case crashing, stuck }

  public var kind: Kind
  public var namespace: String
  public var name: String
  /// Crashend: Grund von Kubernetes (`OOMKilled`, `Error` …), wird roh gezeigt.
  /// Hängend: `Unschedulable` oder der Wartegrund des Containers (siehe `StuckReason`).
  /// Leer bei älteren Agenten.
  public var reason: String
  /// Nur crashend; `nil` = unbekannt (0 ist ein echter Wert).
  public var exitCode: Int32?
  /// Nur crashend, nie negativ.
  public var restarts: Int32
  /// Leer, wenn unbekannt (älterer Agent, `Unschedulable`).
  public var container: String
  /// Leer, wenn unbekannt oder vom Betreiber ausgeblendet.
  public var image: String
  public var since: Date?
  /// Nur crashend: Name des hängenden Rollouts im selben Namespace, zu dem der Pod
  /// gehört (gesäubert); leer, wenn keiner (oder älterer Agent).
  public var rollout: String

  public init(
    kind: Kind, namespace: String, name: String, reason: String, exitCode: Int32?, restarts: Int32,
    container: String, image: String, since: Date?, rollout: String = ""
  ) {
    self.kind = kind
    self.namespace = namespace
    self.name = name
    self.reason = reason
    self.exitCode = exitCode
    self.restarts = restarts
    self.container = container
    self.image = image
    self.since = since
    self.rollout = rollout
  }
}

/// Pods mit Problemen eines Namespace.
public struct ProblemGroup: Equatable, Sendable {
  public var namespace: String
  public var pods: [ProblemPod]
}

public enum ProblemPods {
  /// Je Liste höchstens so viele Einträge (der Agent kappt schon bei 20; doppelt hält besser).
  public static let maxListed = 20

  /// Crashende und hängende Pods nach Namespace: die Gruppe mit den meisten
  /// Problemen zuerst, bei Gleichstand nach Namen. In der Gruppe erst die
  /// crashenden, dann die hängenden, je in der Reihenfolge des Agenten.
  public static func groups(crashing: [Kubepulse_V1_CrashingPod], stuck: [Kubepulse_V1_StuckPod]) -> [ProblemGroup] {
    let pods = crashing.prefix(maxListed).map(pod) + stuck.prefix(maxListed).map(pod)
    var groups: [ProblemGroup] = []
    var index: [String: Int] = [:]
    for p in pods {
      if let i = index[p.namespace] {
        groups[i].pods.append(p)
      } else {
        index[p.namespace] = groups.count
        groups.append(ProblemGroup(namespace: p.namespace, pods: [p]))
      }
    }
    return groups.sorted {
      $0.pods.count != $1.pods.count ? $0.pods.count > $1.pods.count : $0.namespace < $1.namespace
    }
  }

  static func pod(_ p: Kubepulse_V1_CrashingPod) -> ProblemPod {
    ProblemPod(
      kind: .crashing, namespace: EventLog.cleanName(p.namespace), name: EventLog.cleanName(p.name),
      reason: EventLog.clean(p.reason, max: EventLog.maxReasonLength),
      exitCode: p.hasExitCode ? p.exitCode : nil, restarts: max(p.restarts, 0),
      container: EventLog.clean(p.container), image: EventLog.clean(p.image),
      since: p.hasSince ? p.since.agentDate : nil, rollout: EventLog.clean(p.rollout))
  }

  static func pod(_ p: Kubepulse_V1_StuckPod) -> ProblemPod {
    ProblemPod(
      kind: .stuck, namespace: EventLog.cleanName(p.namespace), name: EventLog.cleanName(p.name),
      reason: EventLog.clean(p.reason, max: EventLog.maxReasonLength), exitCode: nil, restarts: 0,
      container: EventLog.clean(p.container), image: EventLog.clean(p.image),
      since: p.hasSince ? p.since.agentDate : nil)
  }
}

/// Warum ein Pod nicht startet, für den Text der Anzeige zusammengefasst.
public enum StuckReason: Equatable, Sendable {
  case unschedulable, imagePull, configError, containerStart, containerCreating
  case other(String)

  /// Unbekannte Werte bleiben, wie sie sind (gesäubert und gekürzt).
  public init(_ raw: String) {
    switch raw {
    case "Unschedulable": self = .unschedulable
    case "ImagePullBackOff", "ErrImagePull", "ErrImageNeverPull", "InvalidImageName": self = .imagePull
    case "CreateContainerConfigError": self = .configError
    case "CreateContainerError", "RunContainerError": self = .containerStart
    case "ContainerCreating": self = .containerCreating
    default: self = .other(EventLog.clean(raw, max: EventLog.maxReasonLength))
    }
  }
}
