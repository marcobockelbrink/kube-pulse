import KubePulseKit
import Synchronization
import UserNotifications
import WatchConnectivity
import XCTest

@testable import KubePulse

// „Auf dem iPhone zeigen“: von der Nachricht der Uhr über die Mitteilung bis zur Cluster-Seite.

/// Mitteilungszentrale: Wie beim System ersetzt dieselbe Kennung die vorige Mitteilung.
final class FakeNoticeCenter: OpenNoticeCenter, @unchecked Sendable {
  typealias Hook = @MainActor @Sendable () async -> Void
  private struct State {
    var allowed = true
    var fails = false
    var posts = 0
    var duringCheck: Hook?
    var duringPost: Hook?
    var delivered: [String: OpenNotice] = [:]
  }
  private let m = Mutex(State())
  var posts: Int { m.withLock { $0.posts } }
  var delivered: [OpenNotice] { m.withLock { Array($0.delivered.values) } }
  func set(allowed: Bool = true, fails: Bool = false) { m.withLock { ($0.allowed, $0.fails) = (allowed, fails) } }
  /// Läuft, während das System noch antwortet bzw. bevor die Mitteilung liegt.
  func set(duringCheck: Hook? = nil, duringPost: Hook? = nil) { m.withLock { ($0.duringCheck, $0.duringPost) = (duringCheck, duringPost) } }
  func canShow() async -> Bool {
    await m.withLock { $0.duringCheck }?()
    return m.withLock { $0.allowed }
  }
  func removeOpenNotice(for id: UUID) async { m.withLock { s in s.delivered = s.delivered.filter { $0.value.clusterID != id } } }
  func post(_ notice: OpenNotice) async throws {
    await m.withLock { $0.duringPost }?()
    let id = notice.request.identifier
    try m.withLock {
      if $0.fails { throw CocoaError(.featureUnsupported) }
      $0.posts += 1
      $0.delivered[id] = notice
    }
  }
}

final class OpenNoticeTests: XCTestCase {
  func testNoticeNamesOnlyTheCluster() {
    let id = UUID(), r = OpenNotice(clusterID: id, name: "prod-1").request
    XCTAssertEqual(r.identifier, OpenNotice.identifier)
    XCTAssertNil(r.trigger, "sofort")
    XCTAssertEqual(r.content.title, L10n.format("watch.open.title %@", "prod-1"))
    XCTAssertEqual(r.content.body, L10n.string("watch.open.body"))
    XCTAssertNil(r.content.badge)
    XCTAssertEqual(r.content.userInfo.count, 1)
    XCTAssertNil(r.content.userInfo["cid"], "keine Push-Mitteilung")
    XCTAssertEqual(OpenNotice.clusterID(r.content.userInfo), id)
    XCTAssertNil(OpenNotice.clusterID([:]))
    XCTAssertNil(OpenNotice.clusterID(["watchOpen": "quatsch"]))
    XCTAssertEqual(L10n.format("watch.open.title %@", "prod-1", language: "de"), "prod-1 ansehen")
    XCTAssertEqual(L10n.format("watch.open.title %@", "prod-1", language: "en"), "View prod-1")
    for l in ["de", "en"] { XCTAssertNotEqual(L10n.string("watch.open.body", language: l), "watch.open.body") }
  }

  func testHandoffAcceptsOnlyAClusterID() {
    func activity(_ info: [AnyHashable: Any], type: String = WatchHandoff.activityType) -> NSUserActivity {
      let a = NSUserActivity(activityType: type)
      a.userInfo = info
      return a
    }
    let id = UUID()
    XCTAssertEqual(WatchHandoff.clusterID(activity(["cluster": id.uuidString])), id)
    XCTAssertNil(WatchHandoff.clusterID(activity(["cluster": id.uuidString], type: "io.example.other")))
    XCTAssertNil(WatchHandoff.clusterID(activity(["cluster": "quatsch"])))
    XCTAssertNil(WatchHandoff.clusterID(activity(["cluster": 1])))
    XCTAssertNil(WatchHandoff.clusterID(activity([:])))
    let types = Bundle(for: PushAppDelegate.self).object(forInfoDictionaryKey: "NSUserActivityTypes") as? [String]
    XCTAssertEqual(types, [WatchHandoff.activityType])
  }
}

extension AppModelTests {
  private func openRig() async throws -> (session: AppSession, feed: WatchFeed, notices: FakeNoticeCenter, id: UUID) {
    let model = makeModel(), notices = FakeNoticeCenter(), session = AppSession(real: model)
    session.connectWatch(WatchPublisher(channel: FakeWatchChannel(), store: MemorySecrets()), notices: notices)
    let id = try await addCluster(model, name: "Produktion", push: false)
    return (session, try XCTUnwrap(session.watch), notices, id)
  }

  func testOpenPostsNotificationForKnownCluster() async throws {
    let r = try await openRig()
    let answer = await r.feed.open(r.id)
    XCTAssertEqual(answer, .shown)
    XCTAssertEqual(r.notices.delivered, [OpenNotice(clusterID: r.id, name: "Produktion")])
    XCTAssertNil(r.session.real.openClusterRequest, "öffnet nichts von selbst")
  }

  func testRepeatedOpenReplaces() async throws {
    let r = try await openRig()
    for _ in 0..<3 { _ = await r.feed.open(r.id) }
    XCTAssertEqual(r.notices.posts, 3)
    XCTAssertEqual(r.notices.delivered.count, 1)
  }

  /// Ohne Erlaubnis oder bei einem Fehler behauptet das iPhone nichts, und es fragt nicht nach der Erlaubnis.
  func testOpenNeverClaimsWhatWasNotShown() async throws {
    let r = try await openRig()
    r.notices.set(allowed: false)
    let off = await r.feed.open(r.id)
    XCTAssertEqual(off, .off)
    r.notices.set(fails: true)
    let failed = await r.feed.open(r.id)
    XCTAssertEqual(failed, .failed)
    XCTAssertEqual(r.notices.posts, 0)
  }

  func testOpenIgnoresUnknownAndMalformed() async throws {
    let r = try await openRig()
    let unknown = await r.feed.open(UUID())
    XCTAssertEqual(unknown, .failed)
    // Nachgereicht oder ohne Rückfrage: Die Uhr erführe nichts davon.
    await r.feed.received(.open(r.id)).value
    XCTAssertEqual(r.notices.posts, 0)

    for tap in [UUID(), nil] {
      let delegate = PushAppDelegate()
      delegate.attach(r.session)
      r.session.startDemo()
      delegate.opened(fromWatch: tap)
      XCTAssertNil(r.session.real.openClusterRequest)
      XCTAssertTrue(r.session.isDemo, "Unbekanntes ändert nichts")
      r.session.endDemo()
    }
  }

  /// Der ganze Weg durch `WatchLink`, wie beim System auf einem Hintergrundthread: genau eine Antwort.
  func testLinkAnswersOffTheMainThread() async throws {
    let r = try await openRig()
    WatchLink.feed = r.feed
    defer { WatchLink.feed = nil }
    func ask(_ m: [String: String]) async -> [String: String]? {
      await withCheckedContinuation { c in
        DispatchQueue.global().async {
          WatchLink().session(WCSession.default, didReceiveMessage: m) { c.resume(returning: $0 as? [String: String]) }
        }
      }
    }
    let known = await ask(["open": r.id.uuidString])
    XCTAssertEqual(known, ["open": "shown"])
    let unknown = await ask(["open": UUID().uuidString])
    XCTAssertEqual(unknown, ["open": "failed"])
    r.notices.set(allowed: false)
    let off = await ask(["open": r.id.uuidString])
    XCTAssertEqual(off, ["open": "off"])
    let malformed = await ask(["open": "quatsch"])
    XCTAssertEqual(malformed, [:])
    XCTAssertEqual(r.notices.posts, 1)
  }

  /// Ohne Szene (die Uhr startet die App im Hintergrund) steht die Sitzung schon nach dem Start, und es gibt nur eine.
  func testLaunchWithoutASceneMakesOneSession() async throws {
    let r = try await openRig(), center = UNUserNotificationCenter.current(), before = center.delegate
    defer { center.delegate = before }
    let delegate = PushAppDelegate()
    var made = 0
    delegate.makeBoot = {
      made += 1
      return .ready(r.session)
    }
    _ = delegate.application(.shared, didFinishLaunchingWithOptions: nil)
    XCTAssertEqual(made, 1)
    delegate.opened(fromWatch: r.id)
    XCTAssertEqual(r.session.real.openClusterRequest, r.id, "schon mit der Sitzung verbunden")
    guard case .ready(let session) = delegate.boot else { return XCTFail("keine Sitzung") }
    XCTAssertTrue(session === r.session)
    XCTAssertEqual(made, 1)
  }

  /// Beim Start war die Liste noch nicht lesbar: vor der Antwort einmal nachlesen.
  func testOpenReadsTheListAgain() async throws {
    let first = try await openRig()
    clusterStore.failLoad = true
    let model = makeModel(), notices = FakeNoticeCenter(), session = AppSession(real: model)
    session.connectWatch(WatchPublisher(channel: FakeWatchChannel(), store: MemorySecrets()), notices: notices)
    let feed = try XCTUnwrap(session.watch)
    let unread = await feed.open(first.id)
    XCTAssertEqual(unread, .failed)
    clusterStore.failLoad = false
    WatchLink.feed = feed
    defer { WatchLink.feed = nil }
    let answers = Mutex<[[String: String]]>([]), id = first.id.uuidString
    let done = expectation(description: "Antwort")
    done.assertForOverFulfill = true
    DispatchQueue.global().async {
      WatchLink().session(WCSession.default, didReceiveMessage: ["open": id]) { a in
        answers.withLock { $0.append(a as? [String: String] ?? [:]) }
        done.fulfill()
      }
    }
    await fulfillment(of: [done], timeout: 10)
    XCTAssertEqual(answers.withLock { $0 }, [["open": "shown"]])
    XCTAssertEqual(notices.delivered.map(\.clusterID), [first.id])
  }

  func testRemovedClusterTakesItsNoticeAlong() async throws {
    let r = try await openRig()
    let other = try await addCluster(r.session.real, name: "Staging", push: false)
    _ = await r.feed.open(r.id)
    await r.session.real.remove(other)
    try await Task.sleep(for: .milliseconds(100))
    XCTAssertEqual(r.notices.delivered.map(\.clusterID), [r.id], "nur die des entfernten")
    await r.session.real.remove(r.id)
    for _ in 0..<100 where !r.notices.delivered.isEmpty { try await Task.sleep(for: .milliseconds(20)) }
    XCTAssertEqual(r.notices.delivered, [])
  }

  /// Entfernt, während das System noch nach der Erlaubnis gefragt wird: keine Mitteilung mehr.
  func testNoNoticeForAClusterRemovedDuringTheCheck() async throws {
    let r = try await openRig(), model = r.session.real, id = r.id
    r.notices.set(duringCheck: { await model.remove(id) })
    let answer = await r.feed.open(id)
    XCTAssertEqual(answer, .failed)
    XCTAssertEqual(r.notices.posts, 0)
  }

  /// Entfernt, während die Mitteilung eingereicht wird: Das Aufräumen fand noch nichts, also nimmt `open` sie zurück.
  func testNoticeIsTakenBackIfTheClusterIsRemovedWhilePosting() async throws {
    let r = try await openRig(), model = r.session.real, notices = r.notices, id = r.id
    notices.set(duringPost: {
      await model.remove(id)
      try? await Task.sleep(for: .milliseconds(100))
    })
    let answer = await r.feed.open(id)
    XCTAssertEqual(answer, .failed)
    XCTAssertEqual(notices.posts, 1)
    XCTAssertEqual(notices.delivered, [])
  }

  func testLeavingTheDemoTakesItsNoticeAlong() async throws {
    let r = try await openRig()
    _ = await r.feed.open(r.id)
    r.session.startDemo()
    r.session.endDemo()
    try await Task.sleep(for: .milliseconds(100))
    XCTAssertEqual(r.notices.delivered.map(\.clusterID), [r.id], "die eines eigenen Clusters bleibt")
    r.session.startDemo()
    let sample = try XCTUnwrap(r.session.demo?.clusters.first)
    _ = await r.feed.open(sample.id)
    XCTAssertEqual(r.notices.delivered.map(\.clusterID), [sample.id])
    r.session.endDemo()
    for _ in 0..<100 where !r.notices.delivered.isEmpty { try await Task.sleep(for: .milliseconds(20)) }
    XCTAssertEqual(r.notices.delivered, [])
  }

  /// iPhone-Paket mit diesem Eintrag `KPWatchApp`, immer ohne Ordner `Watch`.
  private func phoneApp(_ watch: String?) throws -> URL {
    let app = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
    try FileManager.default.createDirectory(at: app, withIntermediateDirectories: true)
    addTeardownBlock { try? FileManager.default.removeItem(at: app) }
    let info = watch.map { ["KPWatchApp": $0] } ?? [:]
    try PropertyListSerialization.data(fromPropertyList: info, format: .xml, options: 0).write(to: app.appending(path: "Info.plist"))
    return app
  }

  /// Ohne Uhr-App gebaut (`WATCH=NO`) gibt es keine Verbindung und damit weder die Seite „Uhr“ noch ein Paket.
  func testNoConnectionWhenBuiltWithoutAWatchApp() throws {
    for value in [nil, "", "NO"] {
      let session = AppSession(real: makeModel())
      WatchLink.connect(session, app: try phoneApp(value)) { _ in XCTFail("verbunden") }
      XCTAssertNil(session.watch, "KPWatchApp = \(value ?? "fehlt")")
    }
  }

  /// TestFlight und App Store liefern die Uhr-App direkt an die Uhr: Im iPhone-Paket fehlt dann der Ordner `Watch`.
  /// Die Verbindung zur Uhr muss trotzdem stehen; ob es eine Uhr-App gibt, steht in der Info.plist.
  func testStoreDeliveryWithoutTheWatchFolderStillConnects() throws {
    let session = AppSession(real: makeModel()), before = WatchLink.feed
    defer { WatchLink.feed = before }
    var activated: [WatchLink] = []
    WatchLink.connect(session, app: try phoneApp("YES")) { activated.append($0) }
    XCTAssertNotNil(session.watch)
    XCTAssertEqual(activated.count, 1)
    XCTAssertIdentical(session.watch?.link, activated.first)
    XCTAssertIdentical(WatchLink.feed, session.watch, "Empfänger für Nachrichten der Uhr")
  }

  func testTapOpensBehindLock() async throws {
    let r = try await openRig()
    XCTAssertTrue(r.session.real.isLocked)
    r.session.real.showSettings = true
    let delegate = PushAppDelegate()
    delegate.opened(fromWatch: r.id)
    XCTAssertNil(r.session.real.openClusterRequest, "ohne Sitzung noch nichts")
    delegate.attach(r.session)
    XCTAssertEqual(r.session.real.openClusterRequest, r.id)
    XCTAssertFalse(r.session.real.showSettings)
    XCTAssertTrue(r.session.real.isLocked, "die Sperre bleibt davor")
  }

  /// Zeigt die Uhr die Demo, öffnet sich deren Cluster und die Demo läuft weiter; ein eigener Cluster beendet sie.
  func testOpenDuringTheDemo() async throws {
    let r = try await openRig()
    r.session.startDemo()
    let sample = try XCTUnwrap(r.session.demo?.clusters.first)
    let answer = await r.feed.open(sample.id)
    XCTAssertEqual(answer, .shown)
    r.session.openFromWatch(sample.id)
    XCTAssertEqual(r.session.demo?.openClusterRequest, sample.id)
    r.session.openFromWatch(r.id)
    XCTAssertFalse(r.session.isDemo)
    XCTAssertEqual(r.session.real.openClusterRequest, r.id)
  }
}
