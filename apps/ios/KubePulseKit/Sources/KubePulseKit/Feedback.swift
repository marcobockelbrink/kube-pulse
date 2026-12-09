import Foundation

/// Eine Rückmeldung an den Relay-Server (`POST /v1/feedback`).
/// Bilder sind bereits verkleinerte JPEGs ohne Metadaten.
public struct FeedbackSubmission: Sendable, Equatable {
  public var text: String
  public var email: String?
  public var appVersion: String
  public var osVersion: String
  public var installID: UUID
  public var images: [Data]

  public init(text: String, email: String?, appVersion: String, osVersion: String, installID: UUID, images: [Data]) {
    self.text = text
    self.email = email
    self.appVersion = appVersion
    self.osVersion = osVersion
    self.installID = installID
    self.images = images
  }
}

/// Was beim Senden schiefgehen kann – so grob, wie die App es anzeigt.
public enum FeedbackError: Error, Equatable, Sendable {
  /// Kein Netz bzw. Server nicht erreichbar (auch ohne Internet).
  case offline
  case tooLarge
  case invalidText
  case invalidEmail
  case invalidImage
  case rateLimited
  case server
}

/// Schickt Feedback an den Relay-Server.
public struct FeedbackClient: Sendable {
  let base: URL
  let session: URLSession

  public init(base: URL, session: URLSession = .shared) {
    self.base = base
    self.session = session
  }

  public func send(_ s: FeedbackSubmission) async throws(FeedbackError) {
    let boundary = "kp-" + UUID().uuidString
    var req = URLRequest(url: base.appending(path: "v1/feedback"))
    req.httpMethod = "POST"
    req.timeoutInterval = 60
    req.setValue("multipart/form-data; boundary=\(boundary)", forHTTPHeaderField: "Content-Type")
    req.setValue("application/json", forHTTPHeaderField: "Accept")
    let body = Self.multipartBody(s, boundary: boundary)

    let data: Data
    let resp: URLResponse
    do {
      (data, resp) = try await session.upload(for: req, from: body)
    } catch {
      throw .offline
    }
    guard let http = resp as? HTTPURLResponse else { throw .server }
    if (200..<300).contains(http.statusCode) { return }
    throw Self.error(status: http.statusCode, body: data)
  }

  static func error(status: Int, body: Data) -> FeedbackError {
    struct Body: Decodable { let error: String }
    let code = (try? JSONDecoder().decode(Body.self, from: body))?.error
    switch (status, code) {
    case (413, _): return .tooLarge
    case (429, _): return .rateLimited
    case (400, "invalid_text"): return .invalidText
    case (400, "invalid_email"): return .invalidEmail
    case (400, "invalid_image"), (400, "too_many_images"): return .invalidImage
    default: return .server
    }
  }

  static func multipartBody(_ s: FeedbackSubmission, boundary: String) -> Data {
    var d = Data()
    func field(_ name: String, _ value: String) {
      d.append(Data("--\(boundary)\r\nContent-Disposition: form-data; name=\"\(name)\"\r\n\r\n".utf8))
      d.append(Data(value.utf8))
      d.append(Data("\r\n".utf8))
    }
    field("text", s.text)
    if let mail = s.email?.trimmingCharacters(in: .whitespacesAndNewlines), !mail.isEmpty {
      field("email", mail)
    }
    field("app_version", s.appVersion)
    field("os_version", s.osVersion)
    field("install_id", s.installID.uuidString.lowercased())
    for (i, img) in s.images.enumerated() {
      d.append(Data("--\(boundary)\r\nContent-Disposition: form-data; name=\"image\"; filename=\"image\(i + 1).jpg\"\r\nContent-Type: image/jpeg\r\n\r\n".utf8))
      d.append(img)
      d.append(Data("\r\n".utf8))
    }
    d.append(Data("--\(boundary)--\r\n".utf8))
    return d
  }
}
