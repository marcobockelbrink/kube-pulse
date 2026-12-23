package io.github.marcobockelbrink.kubepulse.widget

import android.app.Activity
import android.appwidget.AppWidgetManager
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.lifecycle.lifecycleScope
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.ui.Kp
import io.github.marcobockelbrink.kubepulse.ui.KubePulsTheme
import io.github.marcobockelbrink.kubepulse.ui.windowPrivacy
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.util.UUID

/** Auswahl der Cluster eines Widgets (beim Anlegen oder über „Einstellungen“ am Widget). Nichts angehakt: alle. */
class WidgetConfigActivity : ComponentActivity() {
    private data class Choices(val clusters: List<Pair<UUID, String>>, val chosen: Set<UUID>)

    private var choices by mutableStateOf<Choices?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        // Clusternamen nie in der App-Übersicht (wie MainActivity).
        val p = windowPrivacy(Build.VERSION.SDK_INT, isDemo = false)
        if (p.secureFlag) window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) setRecentsScreenshotEnabled(p.recentsScreenshots)
        val id = intent.getIntExtra(AppWidgetManager.EXTRA_APPWIDGET_ID, AppWidgetManager.INVALID_APPWIDGET_ID)
        val result = Intent().putExtra(AppWidgetManager.EXTRA_APPWIDGET_ID, id)
        setResult(Activity.RESULT_CANCELED, result) // Zurück ohne Speichern: Widget nicht anlegen bzw. unverändert
        val host = applicationContext as? WidgetHost
        if (id == AppWidgetManager.INVALID_APPWIDGET_ID || host == null) return finish()
        lifecycleScope.launch {
            choices = withContext(Dispatchers.IO) {
                runCatching {
                    val d = host.widgetData()
                    Choices(d.clusters().orEmpty().map { it.id to it.name }.sortedBy { it.second.lowercase() }, d.chosen(id).orEmpty())
                }.getOrDefault(Choices(emptyList(), emptySet()))
            }
        }
        setContent {
            KubePulsTheme {
                choices?.let { c ->
                    WidgetChoice(c.clusters, c.chosen) { ids ->
                        lifecycleScope.launch {
                            withContext(Dispatchers.IO) {
                                val d = host.widgetData()
                                d.choose(id, ids)
                                Widgets.draw(applicationContext, d, id)
                                Widgets.scope.launch {
                                    runCatching {
                                        d.refresh(ids.ifEmpty { null })
                                        Widgets.drawAll(applicationContext, d)
                                    }
                                }
                            }
                            setResult(Activity.RESULT_OK, result)
                            finish()
                        }
                    }
                }
            }
        }
    }
}

@Composable
fun WidgetChoice(clusters: List<Pair<UUID, String>>, initial: Set<UUID>, onSave: (Set<UUID>) -> Unit) {
    // Entfernte Cluster aus der alten Auswahl fallen beim Speichern weg.
    var chosen by remember { mutableStateOf(initial.intersect(clusters.map { it.first }.toSet())) }
    Column(
        Modifier.fillMaxSize().background(Kp.colors.background).safeDrawingPadding().padding(20.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(stringResource(R.string.widget_choose), Modifier.semantics { heading() }, style = MaterialTheme.typography.headlineSmall)
        Text(stringResource(if (clusters.isEmpty()) R.string.widget_choose_empty else R.string.widget_choose_hint))
        LazyColumn(Modifier.weight(1f)) {
            items(clusters, key = { it.first }) { (id, name) ->
                Row(
                    Modifier.fillMaxWidth().heightIn(min = 48.dp).toggleable(id in chosen, role = Role.Checkbox) { on ->
                        chosen = if (on) chosen + id else chosen - id
                    },
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Checkbox(id in chosen, onCheckedChange = null, Modifier.padding(end = 12.dp))
                    Text(name)
                }
            }
        }
        Button({ onSave(chosen) }, Modifier.fillMaxWidth()) { Text(stringResource(R.string.widget_save)) }
    }
}
