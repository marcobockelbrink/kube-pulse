package io.github.marcobockelbrink.kubepulse.wear.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.wear.compose.foundation.lazy.TransformingLazyColumn
import androidx.wear.compose.foundation.lazy.TransformingLazyColumnScope
import androidx.wear.compose.foundation.lazy.rememberTransformingLazyColumnState
import androidx.wear.compose.material3.Button
import androidx.wear.compose.material3.ButtonDefaults
import androidx.wear.compose.material3.MaterialTheme
import androidx.wear.compose.material3.ScreenScaffold
import androidx.wear.compose.material3.SurfaceTransformation
import androidx.wear.compose.material3.lazy.rememberTransformationSpec
import androidx.wear.compose.material3.lazy.transformedHeight
import io.github.marcobockelbrink.kubepulse.core.watch.WatchCluster
import io.github.marcobockelbrink.kubepulse.core.watch.WatchFault
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetCluster
import io.github.marcobockelbrink.kubepulse.wear.OpenResult
import io.github.marcobockelbrink.kubepulse.wear.R
import kotlinx.coroutines.launch
import java.time.Instant

/** Ein Cluster: Farbe, Stand und was kaputt ist. [hidden]: ohne Namen und Fehlertexte, siehe [PrivateText]. */
@Composable
fun ClusterScreen(
    cluster: WatchCluster,
    widget: WidgetCluster,
    demo: Boolean,
    now: Instant,
    onShowOnPhone: suspend () -> OpenResult,
    hidden: Boolean = false,
) {
    val context = LocalContext.current
    val facts = remember(cluster, widget, now) { ClusterFacts(cluster, widget, now) }
    val scope = rememberCoroutineScope()
    val listState = rememberTransformingLazyColumnState()
    val transformation = rememberTransformationSpec()
    var asking by remember { mutableStateOf(false) }
    var result by remember { mutableStateOf<OpenResult?>(null) }
    // Die Antwort steht unter dem Knopf: hinscrollen, sonst bliebe sie auf der kleinen Anzeige verborgen.
    val answer = if (asking) stringResource(R.string.watch_open_asking) else result?.text(context)
    LaunchedEffect(answer) { if (answer != null) listState.animateScrollToItem(listState.layoutInfo.totalItemsCount - 1) }

    ScreenScaffold(scrollState = listState) { padding ->
        TransformingLazyColumn(Modifier.fillMaxSize(), listState, padding) {
            if (demo) item { DemoBanner() }
            // Ganz oben ist der Kreis schmal: mehr Rand, auch für lange Namen.
            item { PrivateText(cluster.name, hidden, Modifier.free().padding(horizontal = 18.dp).semantics(mergeDescendants = true) { heading() }, MaterialTheme.typography.titleMedium) }
            item {
                val look = LightLook.of(facts.status.light)
                Row(Modifier.free(), Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally), Alignment.CenterVertically) {
                    LightSymbol(look)
                    WholeText(stringResource(look.word), Modifier.weight(1f, fill = false), MaterialTheme.typography.titleSmall)
                }
            }
            small(facts.summary(context, now))
            facts.update?.let { item { WholeText(it, Modifier.free()) } }
            facts.details(context)?.let { item { WholeText(it, Modifier.free()) } }
            facts.seen(context)?.let(::small)
            facts.faults.forEach { item { Fault(it, hidden) } }
            if (facts.more > 0) small(more(context, facts.more))
            item {
                Button(
                    onClick = {
                        asking = true
                        result = null
                        scope.launch {
                            try {
                                result = onShowOnPhone()
                            } finally {
                                asking = false
                            }
                        }
                    },
                    Modifier.fillMaxWidth().transformedHeight(this, transformation).minimumVerticalContentPadding(ButtonDefaults.minimumVerticalListContentPadding),
                    enabled = !asking,
                    colors = ButtonDefaults.filledTonalButtonColors(),
                    transformation = SurfaceTransformation(transformation),
                ) {
                    Symbol(R.drawable.ic_phone, MaterialTheme.colorScheme.onSurfaceVariant)
                    WholeText(stringResource(R.string.watch_open), Modifier.weight(1f).padding(start = 8.dp), align = TextAlign.Start)
                }
            }
            answer?.let { item { WholeText(it, Modifier.free().semantics { liveRegion = LiveRegionMode.Polite }, MaterialTheme.typography.bodySmall) } }
        }
    }
}

private fun TransformingLazyColumnScope.small(text: String) =
    item { WholeText(text, Modifier.free(), MaterialTheme.typography.bodySmall, MaterialTheme.colorScheme.onSurfaceVariant) }

@Composable
private fun Fault(f: WatchFault, hidden: Boolean) = Column(
    Modifier.fillMaxWidth().background(MaterialTheme.colorScheme.surfaceContainer, MaterialTheme.shapes.large)
        .padding(horizontal = 14.dp, vertical = 8.dp).semantics(mergeDescendants = true) {},
) {
    PrivateText(f.subject, hidden, style = MaterialTheme.typography.titleSmall, align = TextAlign.Start)
    PrivateText(f.text, hidden, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, align = TextAlign.Start)
}
