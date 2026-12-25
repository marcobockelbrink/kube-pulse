package io.github.marcobockelbrink.kubepulse.wear.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.compose.currentStateAsState
import androidx.lifecycle.repeatOnLifecycle
import androidx.wear.compose.foundation.AmbientMode
import androidx.wear.compose.foundation.AmbientModeManager
import androidx.wear.compose.foundation.AmbientTickEffect
import androidx.wear.compose.foundation.LocalAmbientModeManager
import androidx.wear.compose.foundation.lazy.TransformingLazyColumn
import androidx.wear.compose.foundation.lazy.TransformingLazyColumnState
import androidx.wear.compose.foundation.lazy.items
import androidx.wear.compose.foundation.lazy.rememberTransformingLazyColumnState
import androidx.wear.compose.material3.AppScaffold
import androidx.wear.compose.material3.Button
import androidx.wear.compose.material3.ButtonDefaults
import androidx.wear.compose.material3.CircularProgressIndicator
import androidx.wear.compose.material3.MaterialTheme
import androidx.wear.compose.material3.ScreenScaffold
import androidx.wear.compose.material3.SurfaceTransformation
import androidx.wear.compose.material3.SwipeToDismissBox
import androidx.wear.compose.material3.lazy.rememberTransformationSpec
import androidx.wear.compose.material3.lazy.transformedHeight
import io.github.marcobockelbrink.kubepulse.core.watch.WatchContent
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetBoard
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetCluster
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.wear.R
import io.github.marcobockelbrink.kubepulse.wear.WearModel
import kotlinx.coroutines.delay
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID

private const val LIST = "list"

/** Liste der Cluster, darüber die Seite eines Clusters; Wischen oder Zurück schließt sie. */
@Composable
fun WearApp(model: WearModel, clock: Clock) = WearTheme {
    val content by model.content.collectAsStateWithLifecycle()
    val ambient = LocalAmbientModeManager.current
    val asleep = ambient?.currentAmbientMode is AmbientMode.Ambient
    val now = rememberNow(content, clock, ambient, asleep)
    KeepFresh(model, asleep)
    var open by rememberSaveable { mutableStateOf<String?>(null) }
    val shown = content?.clusters?.firstOrNull { it.first.id.toString() == open }
    // Entfernter Cluster: seine Seite schließen, auch wenn er später wiederkommt.
    LaunchedEffect(content, open) { if (content != null && shown == null) open = null }
    val outdated by model.phoneOutdated.collectAsStateWithLifecycle()
    BackHandler(enabled = shown != null) { open = null }
    val listState = rememberTransformingLazyColumnState()

    AppScaffold(Modifier.background(MaterialTheme.colorScheme.background)) {
        SwipeToDismissBox(
            onDismissed = { open = null },
            backgroundKey = LIST,
            contentKey = shown?.first?.id ?: LIST,
            // Auf der Liste schließt das Wischen des Systems die App.
            userSwipeEnabled = shown != null,
        ) { isBackground ->
            if (isBackground || shown == null) {
                ClusterListScreen(content, now, onOpen = { open = it.toString() }, listState, hidden = asleep, phoneOutdated = outdated)
            } else {
                ClusterScreen(shown.first, shown.second, content?.source == WatchContent.Source.DEMO, now, onShowOnPhone = { model.open(shown.first.id) }, hidden = asleep)
            }
        }
    }
}

/** Im Dauerdisplay fragt die App weder Relay noch Handy; beim Aufwachen gleich wieder. */
@Composable
private fun KeepFresh(model: WearModel, asleep: Boolean) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(model, lifecycle, asleep) {
        if (asleep) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            model.opened()
            model.keepFresh()
        }
    }
}

/** Wann der Inhalt spätestens neu zu rechnen ist: zur vollen Minute oder sobald eine Farbe oder ein Fehlertext abläuft. */
internal fun nextLook(content: WatchContent?, now: Instant): Instant {
    val clusters = content?.clusters.orEmpty()
    val faults = clusters.mapNotNull { (c, _) -> c.faultsAt?.plus(WidgetCluster.VALID_FOR)?.plusSeconds(1) }.filter { it > now }
    val minute = now.truncatedTo(ChronoUnit.MINUTES).plusSeconds(60)
    return (faults + listOfNotNull(WidgetBoard.nextChange(clusters.map { it.second }, now), minute)).min()
}

/**
 * Der Zeitpunkt, für den gezeigt wird: neu mit jedem neuen Inhalt, zu [nextLook] und beim Wechsel ins Dauerdisplay und
 * zurück. Dort ruht die Uhr, und `delay` kommt zu spät: Dann rechnen die Ticks des Systems, sonst bliebe ein altes Grün stehen.
 */
@Composable
private fun rememberNow(content: WatchContent?, clock: Clock, ambient: AmbientModeManager?, asleep: Boolean): Instant {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val state by lifecycle.currentStateAsState()
    var tick by remember(clock) { mutableStateOf(clock.instant()) }
    LaunchedEffect(content, clock, lifecycle, asleep) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (true) {
                val now = clock.instant()
                tick = now
                delay(Duration.between(now, nextLook(content, now)).toMillis())
            }
        }
    }
    ambient?.AmbientTickEffect { tick = clock.instant() }
    return remember(tick, content, clock, asleep, state) { clock.instant() }
}

/** Startseite: gewählte Cluster, der schlimmste zuerst. [hidden]: ohne Namen, siehe [PrivateText]. */
@Composable
fun ClusterListScreen(
    content: WatchContent?,
    now: Instant,
    onOpen: (UUID) -> Unit,
    listState: TransformingLazyColumnState = rememberTransformingLazyColumnState(),
    hidden: Boolean = false,
    phoneOutdated: Boolean = false,
) {
    val context = LocalContext.current
    ScreenScaffold(scrollState = listState) { padding ->
        if (content == null) {
            Box(Modifier.fillMaxSize(), Alignment.Center) { CircularProgressIndicator() }
            return@ScreenScaffold
        }
        val hint = hint(context, content, phoneOutdated)
        val board = remember(content, now) { WidgetBoard.of(content.clusters.map { it.second }, null, now) }
        val facts = remember(content, now) { content.clusters.associate { (c, w) -> c.id to ClusterFacts(c, w, now) } }
        val transformation = rememberTransformationSpec()
        TransformingLazyColumn(Modifier.fillMaxSize(), listState, padding) {
            if (hint != null) {
                item {
                    val icon = if (content.source == WatchContent.Source.UNREADABLE) R.drawable.ic_lock else R.drawable.ic_phone
                    Symbol(icon, MaterialTheme.colorScheme.onSurfaceVariant, 28.dp)
                }
                item { WholeText(hint, Modifier.free(), MaterialTheme.typography.titleMedium) }
                return@TransformingLazyColumn
            }
            if (content.source == WatchContent.Source.DEMO) item { DemoBanner() }
            items(board.rows, key = { it.id.toString() }) { row ->
                ClusterRow(
                    row.name, hidden, facts.getValue(row.id), onClick = { onOpen(row.id) },
                    Modifier.fillMaxWidth().transformedHeight(this, transformation).minimumVerticalContentPadding(ButtonDefaults.minimumVerticalListContentPadding),
                    SurfaceTransformation(transformation),
                )
            }
            item { WholeText(stand(context, board.stand, now), Modifier.free(), MaterialTheme.typography.bodySmall, MaterialTheme.colorScheme.onSurfaceVariant) }
        }
    }
}

@Composable
private fun ClusterRow(name: String, hidden: Boolean, facts: ClusterFacts, onClick: () -> Unit, modifier: Modifier, transformation: SurfaceTransformation) {
    val context = LocalContext.current
    val look = LightLook.of(facts.status.light)
    // Grün sagt „ok“, bekannte Fehler ihre Zahl (wenn sie so alt ist wie die Farbe); alles andere steht als Wort unter dem Namen.
    val trailing = when {
        facts.status.light == WidgetLight.GREEN -> context.getString(R.string.watch_ok)
        facts.listed > 0 -> facts.listed.toString()
        else -> null
    }
    val spoken = facts.spoken(context, name.takeIf { !hidden })
    Button(onClick, modifier.semantics { contentDescription = spoken }, colors = ButtonDefaults.filledTonalButtonColors(), transformation = transformation) {
        LightSymbol(look)
        Column(Modifier.weight(1f).padding(horizontal = 8.dp)) {
            PrivateText(name, hidden, style = MaterialTheme.typography.titleMedium, align = TextAlign.Start)
            if (trailing == null) {
                WholeText(context.getString(look.word), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, align = TextAlign.Start)
            }
        }
        if (trailing != null) WholeText(trailing, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}
