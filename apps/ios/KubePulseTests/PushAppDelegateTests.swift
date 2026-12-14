import UserNotifications
import XCTest

@testable import KubePulse

/// iOS verlangt, dass die App eine Mitteilung auf dem Hauptthread quittiert;
/// sonst bricht UIKit mit einer Assertion ab (Absturz beim Antippen, Build 13).
@MainActor
final class PushAppDelegateTests: XCTestCase {
  /// Leere Objekte genügen: geprüft wird nur, auf welchem Thread quittiert wird.
  /// Die Klassen haben keinen öffentlichen Initialisierer, daher über die Laufzeit.
  /// Eine leere Antwort hat keine Aktion (nil wird zu ""), zählt also nicht als Antippen.
  private func empty<T: NSObject>(_: T.Type) throws -> T {
    let type = try XCTUnwrap(NSClassFromString(String(describing: T.self)) as? NSObject.Type)
    return try XCTUnwrap(type.init() as? T)
  }

  /// Fehlt die Methode, bliebe der optionale Aufruf ohne Rückruf und der Test hinge.
  private func delegateResponding(to selector: Selector) throws -> any UNUserNotificationCenterDelegate {
    let delegate = PushAppDelegate()
    XCTAssertTrue(delegate.responds(to: selector), "Rückruf fehlt: \(selector)")
    try XCTSkipUnless(delegate.responds(to: selector))
    return delegate
  }

  private let didReceive = #selector(
    UNUserNotificationCenterDelegate.userNotificationCenter(_:didReceive:withCompletionHandler:))
  private let willPresent = #selector(
    UNUserNotificationCenterDelegate.userNotificationCenter(_:willPresent:withCompletionHandler:))

  func testTapIsAcknowledgedOnTheMainThread() async throws {
    let delegate = try delegateResponding(to: didReceive)
    let response = try empty(UNNotificationResponse.self)
    let onMain = await withCheckedContinuation { (done: CheckedContinuation<Bool, Never>) in
      delegate.userNotificationCenter?(.current(), didReceive: response) {
        done.resume(returning: Thread.isMainThread)
      }
    }
    XCTAssertTrue(onMain, "das Antippen muss auf dem Hauptthread quittiert werden")
  }

  func testForegroundNotificationIsAnsweredOnTheMainThread() async throws {
    let delegate = try delegateResponding(to: willPresent)
    let notification = try empty(UNNotification.self)
    let (onMain, options) = await withCheckedContinuation {
      (done: CheckedContinuation<(Bool, UNNotificationPresentationOptions), Never>) in
      delegate.userNotificationCenter?(.current(), willPresent: notification) { options in
        done.resume(returning: (Thread.isMainThread, options))
      }
    }
    XCTAssertTrue(onMain, "die Anzeige im Vordergrund muss auf dem Hauptthread beantwortet werden")
    XCTAssertEqual(options, PushAppDelegate.foregroundOptions)
  }

  /// Auch wenn iOS den Rückruf einmal nicht auf dem Hauptthread liefert.
  func testTapFromABackgroundThreadIsAcknowledgedOnTheMainThread() async throws {
    let delegate = try delegateResponding(to: didReceive)
    nonisolated(unsafe) let response = try empty(UNNotificationResponse.self)
    let onMain = await withCheckedContinuation { (done: CheckedContinuation<Bool, Never>) in
      DispatchQueue.global().async {
        delegate.userNotificationCenter?(.current(), didReceive: response) {
          done.resume(returning: Thread.isMainThread)
        }
      }
    }
    XCTAssertTrue(onMain, "das Antippen muss auf dem Hauptthread quittiert werden")
  }
}

extension AppModelTests {
  /// Das Antippen hat die App gestartet: Der Cluster öffnet sich, sobald die Sitzung steht.
  func testTapBeforeAttachOpensClusterAfterAttach() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    let id = try await addCluster(model, name: "Produktion", push: true)
    let delegate = PushAppDelegate()
    delegate.opened(cid: cfg.clusterID)
    XCTAssertNil(model.openClusterRequest, "ohne Sitzung noch nichts")
    delegate.attach(AppSession(real: model))
    XCTAssertEqual(model.openClusterRequest, id)
  }

  /// Die Sitzung steht schon: Der Cluster öffnet sich sofort.
  func testTapWithSessionOpensCluster() async throws {
    let cfg = try pushConfig(1)
    let rig = pushRig(.available(cfg))
    let model = makeModel(push: rig.env)
    await model.didReceiveAPNsToken(apnsToken)
    let id = try await addCluster(model, name: "Produktion", push: true)
    let delegate = PushAppDelegate()
    let session = AppSession(real: model)
    delegate.attach(session)
    delegate.opened(cid: cfg.clusterID)
    XCTAssertEqual(model.openClusterRequest, id)
  }
}
