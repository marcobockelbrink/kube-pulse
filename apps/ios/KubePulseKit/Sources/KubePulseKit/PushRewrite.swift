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

  public static func content(userInfo: [AnyHashable: Any], entry: PushEntry?, language: String) -> Content {
    guard let notice = PushNotice(userInfo: userInfo) else {
      let t = PushText.render(PushNotice(clusterID: "", status: nil, details: nil), name: nil, details: nil, language: language)
      return Content(title: t.title, body: t.body, thread: nil)
    }
    if notice.status?.isNotice == true { return noticeContent(notice, entry: entry, language: language) }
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

  private static func noticeContent(_ n: PushNotice, entry: PushEntry?, language: String) -> Content {
    var name: String?
    var details: CVEDetails?
    // Bisher gibt es nur die Art `cve`; andere bleiben beim allgemeinen Text.
    if let e = entry, e.config.clusterID == n.clusterID, n.kind == "cve", e.switches.cveMin != .off {
      name = e.name
      if e.switches.details, let blob = n.details,
        let plain = try? NoticeCipher.open(key: e.config.detailKey, clusterID: n.clusterID, kind: "cve", blob: blob)
      {
        details = try? CVEDetails(json: plain)
      }
    }
    let t = PushText.render(n, name: name, notice: details, language: language)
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
