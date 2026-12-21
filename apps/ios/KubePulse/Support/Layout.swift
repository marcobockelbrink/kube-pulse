import SwiftUI

/// Größe der Ampel auf der Übersicht. Bei wenig Höhe (iPhone und iPhone Duo quer) steht sie klein
/// neben der Überschrift, damit die Clusterliste ohne Scrollen sichtbar bleibt; sonst groß darüber.
enum OverviewLayout {
  enum LightSize: Equatable { case large, small }

  static func light(verticalSizeClass: UserInterfaceSizeClass?) -> LightSize {
    verticalSizeClass == .compact ? .small : .large
  }
}

/// Lesbare Spalte auf breiten Bildschirmen (iPad, iPhone Duo aufgeklappt, iPhone quer): Inhalt mittig,
/// höchstens `maxWidth` breit (samt dem bisherigen Rand von 20 pt je Seite); der Hintergrund und die
/// Scroll-Leiste bleiben am Rand.
enum ReadableColumn {
  static let maxWidth: CGFloat = 640

  /// Zusätzlicher Rand je Seite für eine Ansicht der Breite `containerWidth`.
  static func margin(containerWidth: CGFloat) -> CGFloat {
    max(0, ((containerWidth - maxWidth) / 2).rounded(.down))
  }
}

extension View {
  /// Begrenzt den Inhalt einer `ScrollView` auf die lesbare Spalte (`ReadableColumn`).
  func readableColumn() -> some View { modifier(ReadableColumnModifier()) }
}

private struct ReadableColumnModifier: ViewModifier {
  @State private var width: CGFloat = 0

  func body(content: Content) -> some View {
    content
      .contentMargins(.horizontal, ReadableColumn.margin(containerWidth: width), for: .scrollContent)
      .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
  }
}
