import SwiftUI

/// Wurzel der App: zeigt das echte Modell oder, solange die Demo läuft, das
/// Demo-Modell (frische Ansichten bei jedem Wechsel, kein Pfad bleibt hängen).
struct SessionRootView: View {
  @ObservedObject var session: AppSession

  var body: some View {
    RootView(model: session.shown)
      .id(ObjectIdentifier(session.shown))
      .demoBanner()
      .environment(\.isDemo, session.isDemo)
      .environmentObject(session)
  }
}

/// Band oben in der Demo: „Demo · erfundene Daten“, „Eigenen Cluster
/// hinzufügen“ und „Beenden“. Bei großer Schrift untereinander.
struct DemoBanner: View {
  @EnvironmentObject private var session: AppSession

  var body: some View {
    ViewThatFits(in: .horizontal) {
      HStack(spacing: 12) {
        label
        Spacer(minLength: 4)
        addButton.fixedSize()
        endButton
      }
      VStack(alignment: .leading, spacing: 8) {
        label
        HStack(spacing: 12) {
          addButton.fixedSize()
          Spacer(minLength: 4)
          endButton
        }
      }
      // Sehr große Schrift: alles untereinander, Texte umbrechen.
      VStack(alignment: .leading, spacing: 8) {
        label.fixedSize(horizontal: false, vertical: true)
        addButton.fixedSize(horizontal: false, vertical: true)
        endButton
      }
    }
    // Das Band soll den Inhalt nicht verdrängen; größer bleibt es lesbar.
    .dynamicTypeSize(...DynamicTypeSize.accessibility2)
    .padding(.horizontal, 16)
    .padding(.vertical, 8)
    .frame(maxWidth: .infinity, alignment: .leading)
    .foregroundStyle(Theme.infoText)
    .background(Theme.infoBackground.ignoresSafeArea(edges: .top))
  }

  private var label: some View {
    Label {
      Text("demo.banner").font(.subheadline.weight(.semibold))
    } icon: {
      Image(systemName: "play.rectangle.on.rectangle")
    }
    // Nur der Text, nicht der Name des Symbols.
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text("demo.banner"))
    .accessibilityAddTraits(.isHeader)
  }

  private var addButton: some View {
    Button {
      session.endDemoAndAddCluster()
    } label: {
      Text("demo.addOwn")
        .font(.subheadline.weight(.semibold))
        .underline()
        .frame(minHeight: 32)
        .contentShape(Rectangle())
    }
    .buttonStyle(.plain)
  }

  private var endButton: some View {
    Button {
      session.endDemo()
    } label: {
      Text("demo.end")
        .font(.subheadline.weight(.bold))
        .padding(.horizontal, 14)
        .frame(minHeight: 32)
        .foregroundStyle(Theme.infoBackground)
        .background(Theme.infoText, in: Capsule())
    }
    .buttonStyle(.plain)
    .fixedSize()
  }
}

extension View {
  /// Band über der Ansicht, solange die Demo läuft (Hauptansicht und Blätter).
  func demoBanner() -> some View { modifier(DemoBannerModifier()) }
}

private struct DemoBannerModifier: ViewModifier {
  @EnvironmentObject private var session: AppSession

  func body(content: Content) -> some View {
    // Über dem Inhalt statt `safeAreaInset`: Den Einschub reicht der
    // NavigationStack (Leiste ausgeblendet) nicht an die Übersicht weiter.
    VStack(spacing: 0) {
      if session.isDemo { DemoBanner() }
      content
    }
  }
}
