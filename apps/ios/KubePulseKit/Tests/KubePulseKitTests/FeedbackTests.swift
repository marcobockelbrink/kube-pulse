import Foundation
import Testing
@testable import KubePulseKit

private let relay = URL(string: "https://relay.example.test")!

private func submission(email: String? = "a@b.de", images: [Data] = []) -> FeedbackSubmission {
  FeedbackSubmission(
    text: "Tolle App", email: email, appVersion: "1.0 (5)", osVersion: "27.2",
    installID: UUID(uuidString: "3F2B8C1E-4D5A-4B6C-8D7E-9F0A1B2C3D4E")!, images: images)
}

/// Teile eines multipart-Körpers als (Name, Dateiname?, Content-Type?, Inhalt).
private func parts(_ r: HTTPStub.Request) -> [(name: String, filename: String?, type: String?, value: Data)] {
  guard let ct = r.header("Content-Type"), let range = ct.range(of: "boundary=") else { return [] }
  let boundary = "--" + ct[range.upperBound...]
  let text = String(decoding: r.body, as: UTF8.self)
  var out: [(String, String?, String?, Data)] = []
  for chunk in text.components(separatedBy: boundary).dropFirst() where !chunk.hasPrefix("--") {
    guard let split = chunk.range(of: "\r\n\r\n") else { continue }
    let head = String(chunk[..<split.lowerBound])
    var value = String(chunk[split.upperBound...])
    if value.hasSuffix("\r\n") { value.removeLast(1) }
    func attr(_ key: String) -> String? {
      guard let r = head.range(of: key + "=\"") else { return nil }
      return String(head[r.upperBound...].prefix { $0 != "\"" })
    }
    let type = head.components(separatedBy: "\r\n").first { $0.lowercased().hasPrefix("content-type:") }
      .map { $0.dropFirst("content-type:".count).trimmingCharacters(in: .whitespaces) }
    out.append((attr("name") ?? "", attr("filename"), type, Data(value.utf8)))
  }
  return out
}

@Suite struct FeedbackTests {
  @Test func sendPostsMultipartToFeedbackPath() async throws {
    let stub = HTTPStub { _ in .init(status: 201, json: #"{"ok":true}"#) }
    let client = FeedbackClient(base: relay, session: stub.session)
    try await client.send(submission(images: [Data("img1".utf8), Data("img2".utf8)]))
    let reqs = stub.requests(to: "/v1/feedback")
    #expect(reqs.count == 1)
    let r = try #require(reqs.first)
    #expect(r.method == "POST")
    #expect(r.header("Content-Type")?.hasPrefix("multipart/form-data; boundary=") == true)
    let p = parts(r)
    let fields = Dictionary(p.filter { $0.filename == nil }.map { ($0.name, String(decoding: $0.value, as: UTF8.self)) }) { a, _ in a }
    #expect(fields["text"] == "Tolle App")
    #expect(fields["email"] == "a@b.de")
    #expect(fields["app_version"] == "1.0 (5)")
    #expect(fields["os_version"] == "27.2")
    #expect(fields["install_id"] == "3f2b8c1e-4d5a-4b6c-8d7e-9f0a1b2c3d4e")
    let imgs = p.filter { $0.name == "image" }
    #expect(imgs.count == 2)
    #expect(imgs.allSatisfy { $0.type == "image/jpeg" && $0.filename != nil })
    #expect(imgs.map { String(decoding: $0.value, as: UTF8.self) } == ["img1", "img2"])
  }

  @Test func emptyEmailIsOmitted() async throws {
    let stub = HTTPStub { _ in .init(status: 201, json: #"{"ok":true}"#) }
    try await FeedbackClient(base: relay, session: stub.session).send(submission(email: "  "))
    let r = try #require(stub.requests.first)
    #expect(!parts(r).contains { $0.name == "email" })
  }

  @Test(arguments: [
    (400, "invalid_text", FeedbackError.invalidText),
    (400, "invalid_email", .invalidEmail),
    (400, "invalid_image", .invalidImage),
    (400, "too_many_images", .invalidImage),
    (400, "invalid_field", .server),
    (413, "too_large", .tooLarge),
    (429, "rate_limited", .rateLimited),
    (500, "internal", .server),
    (502, "", .server),
  ])
  func mapsErrorCodes(status: Int, code: String, want: FeedbackError) async {
    let stub = HTTPStub { _ in .init(status: status, json: code.isEmpty ? "<html>" : #"{"error":"\#(code)"}"#) }
    await #expect(throws: want) {
      try await FeedbackClient(base: relay, session: stub.session).send(submission())
    }
  }

  @Test(arguments: [URLError.Code.notConnectedToInternet, .cannotFindHost, .timedOut, .networkConnectionLost, .cannotConnectToHost])
  func offlineMapsToOffline(code: URLError.Code) async {
    let stub = HTTPStub { _ in .init(networkError: code) }
    await #expect(throws: FeedbackError.offline) {
      try await FeedbackClient(base: relay, session: stub.session).send(submission())
    }
  }
}

@Suite struct FeedbackBusyTests {
  @Test(arguments: [(503, "busy"), (408, "timeout")])
  func busyAndTimeoutAreServerErrors(status: Int, code: String) async {
    let stub = HTTPStub { _ in .init(status: status, json: #"{"error":"\#(code)"}"#) }
    await #expect(throws: FeedbackError.server) {
      try await FeedbackClient(base: relay, session: stub.session).send(submission())
    }
  }
}
