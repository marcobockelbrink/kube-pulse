package io.github.marcobockelbrink.kubepulse.ui

import android.content.res.Resources
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.NodeResourceUse
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.Share
import io.github.marcobockelbrink.kubepulse.core.cpuShare
import io.github.marcobockelbrink.kubepulse.core.memoryShare
import io.github.marcobockelbrink.kubepulse.core.podShare

/** Halbkreis des Tachos: links beginnen, im Uhrzeigersinn bis rechts. */
private const val ARC_START = 180f
private const val ARC_SWEEP = 180f

/** Breite zu Höhe des Tachos (Halbkreis plus Platz für die runden Enden). */
private const val GAUGE_ASPECT = 1.8f

/** Zeilenhöhe der Zahl im Tacho im Verhältnis zur Schriftgröße (24 zu 18 wie bisher). */
private const val GAUGE_VALUE_LINE_HEIGHT = 24f / 18f

/** Veraltete Daten treten zurück, wie die Kacheln im Kopf. */
private const val STALE_ALPHA = 0.55f

/**
 * Auslastung des ganzen Clusters im Detail: drei Tachos (CPU, RAM, Pods). Die große Zahl ist der
 * Verbrauch; meldet der Cluster keinen, die Reservierung. Die Farbe folgt der gezeigten Zahl (ab 80 %
 * gelb, ab 90 % rot), die Zahl steht immer dabei. Ohne Angaben (ältere Agenten) gibt es den Abschnitt nicht.
 */
@Composable
internal fun LoadGauges(res: Resources, pulse: PulseSnapshot, stale: Boolean) {
    val r = pulse.resources ?: return
    Column(Modifier.alpha(if (stale) STALE_ALPHA else 1f), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        SectionTitle(stringResource(R.string.resources_title))
        KpCard {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Gauge(cpuGauge(res, r), r.cpuShare())
                Gauge(memoryGauge(res, r), r.memoryShare())
                Gauge(podsGauge(res, r), r.podShare())
            }
        }
    }
}

/**
 * Auslastung je Node: CPU und RAM als Balken, in der Reihenfolge des Agenten (der am stärksten
 * ausgelastete zuerst). Die Liste kann 20 Zeilen lang sein und steht deshalb unter den Problemlisten.
 * Ohne Angaben zum Cluster (ältere Agenten) oder ohne Nodes gibt es sie nicht.
 */
@Composable
internal fun NodeLoad(res: Resources, pulse: PulseSnapshot, stale: Boolean) {
    val nodes = pulse.nodeResources
    if (pulse.resources == null || nodes.isEmpty()) return
    Column(Modifier.alpha(if (stale) STALE_ALPHA else 1f), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        SectionTitle(stringResource(R.string.resources_per_node))
        Column(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
            nodes.forEachIndexed { i, n ->
                if (i > 0) HorizontalDivider(color = Kp.colors.separator)
                NodeLoadRow(res, n)
            }
            nodesListedNote(res, nodes.size, pulse.nodesTotal)?.let { note ->
                HorizontalDivider(color = Kp.colors.separator)
                Text(
                    note,
                    Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
                    style = MaterialTheme.typography.bodySmall,
                    color = Kp.colors.secondary,
                )
            }
        }
    }
}

/**
 * Ein Tacho: Titel, Bogen mit der Zahl darin, darunter was die Zahl zeigt. Für TalkBack eine Ansage.
 * Die Zahl wächst mit der Schriftgröße des Geräts nur so weit, wie sie in den Bogen passt
 * ([gaugeValueSizeDp]); die Zeilen darunter brechen um.
 */
@Composable
private fun RowScope.Gauge(texts: GaugeTexts, share: Share) {
    val colour = lightStyle(share.light).dot
    val track = Kp.colors.control
    Column(
        Modifier.weight(1f).clearAndSetSemantics { contentDescription = texts.spoken },
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        Text(texts.title, style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold), color = Kp.colors.secondary)
        BoxWithConstraints(Modifier.widthIn(max = 132.dp).fillMaxWidth().aspectRatio(GAUGE_ASPECT), contentAlignment = Alignment.BottomCenter) {
            Canvas(Modifier.matchParentSize()) {
                val stroke = 8.dp.toPx()
                // Der Halbkreis füllt die Breite; die runden Enden brauchen oben und unten eine halbe Strichstärke.
                val diameter = minOf(size.width - stroke, (size.height - stroke) * 2)
                val topLeft = Offset((size.width - diameter) / 2, stroke / 2)
                val arc = Size(diameter, diameter)
                val style = Stroke(stroke, cap = StrokeCap.Round)
                drawArc(track, ARC_START, ARC_SWEEP, useCenter = false, topLeft = topLeft, size = arc, style = style)
                if (share.fraction > 0f) {
                    drawArc(colour, ARC_START, ARC_SWEEP * share.fraction, useCenter = false, topLeft = topLeft, size = arc, style = style)
                }
            }
            val density = LocalDensity.current
            // In dp gerechnet und zurück in sp: die Schriftgröße des Geräts ist in gaugeValueSizeDp schon enthalten.
            val valueSize = with(density) { gaugeValueSizeDp(maxWidth.value, fontScale).dp.toSp() }
            Text(
                texts.value,
                fontSize = valueSize,
                lineHeight = valueSize * GAUGE_VALUE_LINE_HEIGHT,
                fontWeight = FontWeight.Bold,
                color = Kp.colors.text,
                maxLines = 1,
                softWrap = false,
            )
        }
        if (texts.kind.isNotEmpty()) {
            Text(texts.kind, style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold), color = Kp.colors.text)
        }
        Text(texts.note, style = MaterialTheme.typography.labelSmall, color = Kp.colors.secondary, textAlign = TextAlign.Center)
    }
}

/** Ein Node: Name, darunter CPU und RAM als Balken mit Zahl. Für TalkBack eine Ansage. */
@Composable
private fun NodeLoadRow(res: Resources, n: NodeResourceUse) {
    val spoken = nodeLoadSpoken(res, n)
    Column(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp).clearAndSetSemantics { contentDescription = spoken },
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(shownName(n.name), fontFamily = FontFamily.Monospace, fontWeight = FontWeight.Medium, color = Kp.colors.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
        Row(horizontalArrangement = Arrangement.spacedBy(16.dp)) {
            LoadBar(res, stringResource(R.string.resources_cpu), n.resources.cpuShare())
            LoadBar(res, stringResource(R.string.resources_memory), n.resources.memoryShare())
        }
    }
}

/** „CPU ▓▓▓▓░░░░ 48 %“; zeigt der Balken die Reservierung (keine Messwerte), steht „reserviert“ darunter. */
@Composable
private fun RowScope.LoadBar(res: Resources, label: String, share: Share) {
    val colour = lightStyle(share.light).dot
    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(label, style = MaterialTheme.typography.labelSmall, color = Kp.colors.secondary)
            Box(Modifier.weight(1f).height(8.dp).clip(CircleShape).background(Kp.colors.control)) {
                if (share.fraction > 0f) {
                    Box(Modifier.fillMaxWidth(share.fraction).fillMaxHeight().clip(CircleShape).background(colour))
                }
            }
            Text(
                percentText(res, share.percent),
                Modifier.widthIn(min = 40.dp),
                style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold),
                color = Kp.colors.text,
                textAlign = TextAlign.End,
                maxLines = 1,
            )
        }
        if (share.percent != null && !share.measured) {
            Text(stringResource(R.string.resources_requested), style = MaterialTheme.typography.labelSmall, color = Kp.colors.secondary)
        }
    }
}
