import KubePulseKit
import SwiftUI

/// Auslastung des Clusters als drei Tachos: CPU, RAM, Pods. Die Farbe folgt
/// allein der gezeigten Zahl (`Load.light`) und ändert die Ampel nie; die Zahl
/// steht immer dabei und ist Teil der Ansage.
///
/// Nebeneinander in drei Spalten; die Zeilen darunter dürfen umbrechen
/// („keine / Messwerte“ bei großer Schrift). Bei den Bedienungshilfen-Größen
/// stehen die Tachos untereinander, der Text rechts daneben.
struct LoadGauges: View {
  @Environment(\.dynamicTypeSize) private var dynamicTypeSize
  let resources: ResourceUse
  /// Veraltete Daten gedimmt wie die Kacheln im Kopf.
  let isStale: Bool

  var body: some View {
    let stacked = dynamicTypeSize.isAccessibilitySize
    let layout =
      stacked
      ? AnyLayout(VStackLayout(alignment: .leading, spacing: 16)) : AnyLayout(HStackLayout(alignment: .top, spacing: 10))
    VStack(alignment: .leading, spacing: 10) {
      SectionTitle("resources.title")
      Card(padding: 12) {
        layout {
          LoadGauge(texts: ResourceText.cpuGauge(resources), share: resources.cpuShare, stacked: stacked)
          LoadGauge(texts: ResourceText.memoryGauge(resources), share: resources.memoryShare, stacked: stacked)
          LoadGauge(texts: ResourceText.podsGauge(resources), share: resources.podShare, stacked: stacked)
        }
        .opacity(isStale ? 0.55 : 1)
      }
    }
  }
}

/// Ein Tacho mit Titel, großer Zahl im Bogen und zwei Zeilen darunter
/// (`stacked`: Bogen links, Titel und die zwei Zeilen rechts daneben).
private struct LoadGauge: View {
  let texts: GaugeTexts
  let share: LoadShare
  let stacked: Bool

  private static let lineWidth: CGFloat = 9

  var body: some View {
    Group {
      if stacked {
        HStack(alignment: .center, spacing: 14) {
          arc.frame(width: 132)
          VStack(alignment: .leading, spacing: 2) {
            title
            if !texts.kind.isEmpty { kind }
            note
          }
          Spacer(minLength: 0)
        }
      } else {
        VStack(spacing: 4) {
          title
          arc.frame(maxWidth: 120)
          // Ohne „genutzt“ (keine Angabe) bleibt die Zeile leer, damit die drei Tachos gleich hoch sind.
          kind
          note.multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity)
      }
    }
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text(verbatim: texts.spoken))
  }

  private var title: some View {
    Text(verbatim: texts.title)
      .font(.caption.weight(.semibold))
      .foregroundStyle(Theme.secondary)
  }

  private var arc: some View {
    ZStack(alignment: .bottom) {
      GaugeArc(fraction: 1)
        .stroke(Theme.control, style: StrokeStyle(lineWidth: Self.lineWidth, lineCap: .round))
      if share.fraction > 0 {
        GaugeArc(fraction: share.fraction)
          .stroke(LightStyle(share.light).dot, style: StrokeStyle(lineWidth: Self.lineWidth, lineCap: .round))
      }
      Text(verbatim: texts.value)
        .font(.headline.weight(.bold).monospacedDigit())
        .foregroundStyle(Theme.text)
        .lineLimit(1)
        .minimumScaleFactor(stacked ? 0.4 : 0.6)
        .padding(.horizontal, Self.lineWidth + 8)
    }
    .padding(Self.lineWidth / 2)
    .aspectRatio(2, contentMode: .fit)
  }

  private var kind: some View {
    Text(verbatim: texts.kind.isEmpty ? " " : texts.kind)
      .font(.caption.weight(.medium))
      .foregroundStyle(Theme.text)
      .lineLimit(stacked ? 2 : 1)
      .minimumScaleFactor(0.8)
  }

  /// Zwei Zeilen statt einer verkleinerten: „keine Messwerte“ bleibt auch bei
  /// der größten Schrift in drei Spalten lesbar.
  private var note: some View {
    Text(verbatim: texts.note)
      .font(.caption2)
      .foregroundStyle(Theme.secondary)
      .lineLimit(2)
      .minimumScaleFactor(0.9)
      .fixedSize(horizontal: false, vertical: true)
  }
}

/// Halbkreis von links (0 %) über oben nach rechts (100 %).
private struct GaugeArc: Shape {
  /// 0 bis 1.
  var fraction: Double

  func path(in rect: CGRect) -> Path {
    var p = Path()
    p.addArc(
      center: CGPoint(x: rect.midX, y: rect.maxY), radius: min(rect.width / 2, rect.height),
      startAngle: .degrees(180), endAngle: .degrees(180 + 180 * min(max(fraction, 0), 1)), clockwise: false)
    return p
  }
}

/// Auslastung je Node: Name, darunter ein Balken für CPU und einer für RAM, in
/// der Reihenfolge des Agenten (die am stärksten ausgelasteten zuerst).
struct NodeLoad: View {
  let nodes: [NodeResourceUse]
  /// „Die 20 am stärksten ausgelasteten von 37 Nodes“, wenn nicht alle gelistet sind.
  let note: String?
  let isStale: Bool

  var body: some View {
    VStack(alignment: .leading, spacing: 10) {
      SectionTitle("resources.perNode")
      VStack(spacing: 0) {
        ForEach(Array(nodes.enumerated()), id: \.offset) { i, node in
          row(node)
          if i < nodes.count - 1 || note != nil {
            Divider().overlay(Theme.separator)
          }
        }
        if let note {
          Text(verbatim: note)
            .font(.footnote)
            .foregroundStyle(Theme.secondary)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 16)
            .padding(.vertical, 12)
        }
      }
      .opacity(isStale ? 0.55 : 1)
      .background(Theme.card, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
    }
  }

  private func row(_ node: NodeResourceUse) -> some View {
    VStack(alignment: .leading, spacing: 8) {
      Text(verbatim: node.name)
        .font(.system(.subheadline, design: .monospaced).weight(.medium))
        .foregroundStyle(Theme.text)
        .lineLimit(1)
        .truncationMode(.middle)
      HStack(alignment: .top, spacing: 16) {
        bar("resources.cpu", node.resources.cpuShare)
        bar("resources.memory", node.resources.memoryShare)
      }
    }
    .padding(.horizontal, 16)
    .padding(.vertical, 12)
    .frame(maxWidth: .infinity, alignment: .leading)
    .accessibilityElement(children: .ignore)
    .accessibilityLabel(Text(verbatim: ResourceText.nodeSpoken(node)))
  }

  private func bar(_ label: LocalizedStringKey, _ share: LoadShare) -> some View {
    VStack(alignment: .leading, spacing: 3) {
      HStack(spacing: 8) {
        Text(label)
          .font(.caption)
          .foregroundStyle(Theme.secondary)
        Capsule()
          .fill(Theme.control)
          .frame(height: 8)
          .overlay(alignment: .leading) {
            GeometryReader { geo in
              Capsule()
                .fill(LightStyle(share.light).dot)
                .frame(width: geo.size.width * share.fraction)
            }
          }
        Text(verbatim: ResourceText.percent(share.percent))
          .font(.caption.weight(.semibold).monospacedDigit())
          .foregroundStyle(Theme.text)
          .lineLimit(1)
          .fixedSize()
      }
      if let hint = ResourceText.barHint(share) {
        Text(verbatim: hint)
          .font(.caption2)
          .foregroundStyle(Theme.secondary)
      }
    }
    .frame(maxWidth: .infinity, alignment: .leading)
  }
}
