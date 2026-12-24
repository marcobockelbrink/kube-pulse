import Foundation

/// Was die Notification Service Extension aus einer Mitteilung macht: Name und Status nur,
/// wenn der Cluster bekannt und der Schalter des Status an ist; Details nur mit Schalter und
/// gültigem Inhalt. Sonst der allgemeine Text. Gruppiert wird je `cid`. Hinweise (`notice_new`,
/// `notice_resolved`) brauchen eine Schwelle der Art; den Kurztext gibt es nur mit Details-Schalter.
public enum PushRewrite {
  public struct Content: Equatable, Sendable {
    public let title: String
    public let body: String
    /// `threadIdentifier`; `nil` bei ungültiger Kennung.
    public let thread: String?
  }

  public static func content(userInfo: [AnyHashable: Any], entry: PushEntry?, language: String, now: Date = Date()) -> Content {
    guard let notice = PushNotice(userInfo: userInfo) else {
      let t = PushText.render(PushNotice(clusterID: "", status: nil, details: nil), name: nil, details: nil, language: language)
      return Content(title: t.title, body: t.body, thread: nil)
    }
    if notice.status?.isNotice == true { return noticeContent(notice, entry: entry, language: language, now: now) }
    var name: String?
    var details: PushDetails?
    if let e = entry, e.config.clusterID == notice.clusterID, let status = notice.status, e.switches.allows(status) {
      name = e.name
      // Details gibt es nur zu Rot, Gelb und Grün.
      if e.switches.details, [.red, .yellow, .green].contains(status) {
        details = DetailCipher.openOrNil(key: e.config.detailKey, clusterID: notice.clusterID, blob: notice.details)
      }
    }
    let t = PushText.render(notice, name: name, details: details, language: language)
    return Content(title: t.title, body: t.body, thread: notice.clusterID)
  }

  private static func noticeContent(_ n: PushNotice, entry: PushEntry?, language: String, now: Date) -> Content {
    // Nur mit der Schwelle der jeweiligen Art kennt die App den Cluster beim Namen; andere Arten bleiben allgemein.
    guard let e = entry, e.config.clusterID == n.clusterID, let kind = n.kind else {
      return general(n, language: language)
    }
    func plain(_ blob: String?) -> Data? {
      guard e.switches.details, let blob else { return nil }
      return try? NoticeCipher.open(key: e.config.detailKey, clusterID: n.clusterID, kind: kind, blob: blob)
    }
    switch kind {
    case "cve" where e.switches.cveMin != .off:
      let details = plain(n.details).flatMap { try? CVEDetails(json: $0) }
      let t = PushText.render(n, name: e.name, notice: details, language: language)
      return Content(title: t.title, body: t.body, thread: n.clusterID)
    case "cert" where e.switches.certMin != .off:
      let details = plain(n.details).flatMap { try? CertDetails(json: $0) }
      let t = PushText.render(n, name: e.name, cert: details, language: language, now: now)
      return Content(title: t.title, body: t.body, thread: n.clusterID)
    case "node" where e.switches.nodeLost:
      let details = plain(n.details).flatMap { try? NodeDetails(json: $0) }
      let t = PushText.render(n, name: e.name, node: details, language: language)
      return Content(title: t.title, body: t.body, thread: n.clusterID)
    case "support" where e.switches.supportEnd:
      let details = plain(n.details).flatMap { try? SupportDetails(json: $0) }
      let t = PushText.render(n, name: e.name, support: details, language: language, now: now)
      return Content(title: t.title, body: t.body, thread: n.clusterID)
    default:
      return general(n, language: language)
    }
  }

  private static func general(_ n: PushNotice, language: String) -> Content {
    let t = PushText.render(n, name: nil, notice: nil, language: language)
    return Content(title: t.title, body: t.body, thread: n.clusterID)
  }
}

extension PushSwitches {
  func allows(_ s: PushStatus) -> Bool {
    switch s {
    case .red: red
    case .yellow: yellow
    case .green: green
    case .unreachable, .notAwake, .reachable: unreachable
    case .noticeNew, .noticeResolved: false  // eigener Weg (`noticeContent`)
    }
  }
}
