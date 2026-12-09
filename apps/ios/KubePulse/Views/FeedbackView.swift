import KubePulseKit
import PhotosUI
import SwiftUI

/// Feedback an den Entwickler: Text, freiwillige E-Mail, bis zu 3 Bilder.
/// Bei Fehlern bleiben alle Eingaben erhalten.
struct FeedbackView: View {
  @Environment(\.dismiss) private var dismiss
  @State private var text = ""
  @State private var email = ""
  @State private var picked: [PhotosPickerItem] = []
  @State private var images: [Attachment] = []
  @State private var sending = false
  @State private var errorMessage: LocalizedStringKey?
  @State private var sent = false

  static let maxImages = 3
  static let maxText = 4000

  struct Attachment: Identifiable {
    let id = UUID()
    let jpeg: Data
    let preview: UIImage
  }

  private var trimmed: String { text.trimmingCharacters(in: .whitespacesAndNewlines) }
  private var count: Int { Self.length(text) }
  private var canSend: Bool { !sending && !trimmed.isEmpty && count <= Self.maxText }

  /// Länge wie der Server sie zählt: Unicode-Skalare nach dem Entfernen von
  /// Leerraum am Rand (ein Familien-Emoji zählt 5).
  static func length(_ s: String) -> Int {
    s.trimmingCharacters(in: .whitespacesAndNewlines).unicodeScalars.count
  }

  var body: some View {
    Form {
      Section {
        TextField("feedback.text.placeholder", text: $text, axis: .vertical)
          .lineLimit(6...14)
        HStack {
          Spacer()
          Text(verbatim: "\(count)/\(Self.maxText)")
            .font(.caption.monospacedDigit())
            .foregroundStyle(count > Self.maxText ? .red : .secondary)
        }
      } header: {
        Text("feedback.text.header")
      }

      Section {
        TextField("feedback.email", text: $email)
          .keyboardType(.emailAddress)
          .textContentType(.emailAddress)
          .textInputAutocapitalization(.never)
          .autocorrectionDisabled()
      }

      Section {
        if !images.isEmpty {
          ScrollView(.horizontal) {
            HStack(spacing: 12) {
              ForEach(images) { a in
                Image(uiImage: a.preview)
                  .resizable()
                  .scaledToFill()
                  .frame(width: 84, height: 84)
                  .clipShape(RoundedRectangle(cornerRadius: 10))
                  .overlay(alignment: .topTrailing) {
                    Button {
                      images.removeAll { $0.id == a.id }
                    } label: {
                      Image(systemName: "xmark.circle.fill")
                        .symbolRenderingMode(.palette)
                        .foregroundStyle(.white, .black.opacity(0.6))
                        .font(.title3)
                    }
                    .accessibilityLabel(Text("feedback.images.remove"))
                    .padding(4)
                  }
              }
            }
            .padding(.vertical, 4)
          }
        }
        if images.count < Self.maxImages {
          PhotosPicker(
            selection: $picked, maxSelectionCount: Self.maxImages - images.count,
            matching: .images, photoLibrary: .shared()
          ) {
            Label("feedback.images.add", systemImage: "photo.badge.plus")
          }
        }
      } header: {
        Text("feedback.images.header")
      } footer: {
        Text("feedback.images.hint")
      }

      Section {
        Button {
          Task { await send() }
        } label: {
          HStack {
            Text(sending ? "feedback.sending" : "feedback.send")
            if sending {
              Spacer()
              ProgressView()
            }
          }
        }
        .disabled(!canSend)
      } footer: {
        Text("feedback.footer")
      }
    }
    .navigationTitle("feedback.title")
    .navigationBarTitleDisplayMode(.inline)
    .onChange(of: picked) { _, items in
      guard !items.isEmpty else { return }
      picked = []
      Task { await load(items) }
    }
    .alert("feedback.error.title", isPresented: Binding(get: { errorMessage != nil }, set: { if !$0 { errorMessage = nil } })) {
      Button("feedback.ok", role: .cancel) {}
    } message: {
      if let errorMessage { Text(errorMessage) }
    }
    .alert("feedback.thanks.title", isPresented: $sent) {
      Button("feedback.ok") { dismiss() }
    } message: {
      Text("feedback.thanks.message")
    }
  }

  private func load(_ items: [PhotosPickerItem]) async {
    for item in items where images.count < Self.maxImages {
      guard let raw = try? await item.loadTransferable(type: Data.self),
        let jpeg = FeedbackImages.prepare(raw),
        let preview = UIImage(data: jpeg)
      else {
        errorMessage = "feedback.error.invalidImage"
        continue
      }
      images.append(Attachment(jpeg: jpeg, preview: preview))
    }
  }

  private func send() async {
    guard canSend else { return }
    sending = true
    defer { sending = false }
    let submission = FeedbackSubmission(
      text: trimmed, email: email, appVersion: AppInfo.shortVersion(info: Bundle.main.infoDictionary),
      osVersion: UIDevice.current.systemVersion, installID: InstallID.current(), images: images.map(\.jpeg))
    do {
      try await FeedbackClient(base: RelayLinks.base).send(submission)
      sent = true
    } catch {
      errorMessage = Self.message(for: error)
    }
  }

  static func message(for error: FeedbackError) -> LocalizedStringKey {
    switch error {
    case .offline: "feedback.error.offline"
    case .tooLarge: "feedback.error.tooLarge"
    case .invalidText: "feedback.error.invalidText"
    case .invalidEmail: "feedback.error.invalidEmail"
    case .invalidImage: "feedback.error.invalidImage"
    case .rateLimited: "feedback.error.rateLimited"
    case .server: "feedback.error.server"
    }
  }
}
