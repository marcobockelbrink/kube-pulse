package io.github.marcobockelbrink.kubepulse.ui

import io.github.marcobockelbrink.kubepulse.core.push.clockText
import android.app.TimePickerDialog
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.selection.selectable
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule
import io.github.marcobockelbrink.kubepulse.core.push.SleepTemplate
import java.time.ZoneId

/** Vorgabe, wenn „Eigene Zeiten“ gewählt wird. */
internal val DEFAULT_CUSTOM_SLEEP = SleepTemplate.Custom("22:00", "06:00", allWeekend = false)

/**
 * Abschnitt „Schlafzeiten“ auf der Cluster-Seite (iOS `SleepSection`): Vorlagen wie bei Gardener und eigene
 * Zeiten. Die Schlafzeit liegt beim Relay und gilt für alle Geräte des Clusters. Eine neue wird mit der
 * Zeitzone des Telefons gespeichert, eine bestehende behält ihre.
 *
 * @param schedule Schlafzeit beim Relay; `null` = keine.
 * @param busy gerade wird gespeichert (Auswahl gesperrt).
 * @param onChange neue Schlafzeit (`null` = keine).
 */
@Composable
internal fun SleepSection(schedule: SleepSchedule?, busy: Boolean, zone: String = ZoneId.systemDefault().id, onChange: (SleepSchedule?) -> Unit) {
    val current = SleepTemplate.of(schedule)
    // Auswahl, die eine auf einem anderen Gerät gesetzte Schlafzeit ersetzen würde (wartet auf Bestätigung).
    var replacement by remember { mutableStateOf<SleepTemplate?>(null) }

    fun apply(t: SleepTemplate) {
        // Gleiche Einschlaf- und Weckzeit ergäbe kein Fenster.
        if (t is SleepTemplate.Custom && t.sleepAt == t.wakeAt) return
        onChange(sleepScheduleFor(t, schedule, zone))
    }

    fun pick(t: SleepTemplate) {
        if (t::class == current::class) return
        // Eine fremde Schlafzeit nie stillschweigend überschreiben.
        if (current == SleepTemplate.Foreign) replacement = t else apply(t)
    }

    Section(stringResource(R.string.sleep_title), footer = stringResource(R.string.sleep_footer)) {
        ChoiceRow(stringResource(R.string.sleep_never), current == SleepTemplate.Never, !busy) { pick(SleepTemplate.Never) }
        Divider()
        ChoiceRow(stringResource(R.string.sleep_evenings), current == SleepTemplate.EveningsAndWeekends, !busy) { pick(SleepTemplate.EveningsAndWeekends) }
        Divider()
        ChoiceRow(stringResource(R.string.sleep_weekends), current == SleepTemplate.WeekendsOnly, !busy) { pick(SleepTemplate.WeekendsOnly) }
        Divider()
        ChoiceRow(stringResource(R.string.sleep_custom), current is SleepTemplate.Custom, !busy) { pick(DEFAULT_CUSTOM_SLEEP) }
        if (current == SleepTemplate.Foreign) {
            Divider()
            ChoiceRow(stringResource(R.string.sleep_foreign), true, !busy) {}
        }
        if (current is SleepTemplate.Custom) {
            Divider()
            TimeRow(stringResource(R.string.sleep_sleep_at), current.sleepAt, !busy) { apply(current.copy(sleepAt = it)) }
            Divider()
            TimeRow(stringResource(R.string.sleep_wake_at), current.wakeAt, !busy) { apply(current.copy(wakeAt = it)) }
            Divider()
            SwitchRow(stringResource(R.string.sleep_all_weekend), current.allWeekend, !busy) { apply(current.copy(allWeekend = it)) }
        }
        schedule?.let {
            Divider()
            Text(
                stringResource(R.string.sleep_zone, it.tz),
                Modifier.fillMaxWidth().padding(16.dp),
                color = Kp.colors.secondary,
            )
        }
    }
    replacement?.let { next ->
        AlertDialog(
            onDismissRequest = { replacement = null },
            title = { Text(stringResource(R.string.sleep_replace_title)) },
            text = { Text(stringResource(R.string.sleep_replace_message)) },
            confirmButton = {
                TextButton(onClick = {
                    replacement = null
                    apply(next)
                }) { Text(stringResource(R.string.sleep_replace_confirm), color = Kp.colors.error) }
            },
            dismissButton = { TextButton(onClick = { replacement = null }) { Text(stringResource(R.string.sleep_replace_cancel)) } },
        )
    }
}

/**
 * Die Schlafzeit zu einer Auswahl. Eine bestehende behält ihre Zeitzone (wer sie bearbeitet, verschiebt sie
 * nicht stillschweigend in die eigene); eine neue bekommt die des Telefons.
 */
internal fun sleepScheduleFor(t: SleepTemplate, current: SleepSchedule?, phoneZone: String): SleepSchedule? =
    t.schedule(current?.tz ?: phoneZone)

@Composable
private fun Divider() = HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)

@Composable
private fun ChoiceRow(label: String, selected: Boolean, enabled: Boolean, onClick: () -> Unit) {
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = 52.dp)
            .selectable(selected = selected, enabled = enabled, role = Role.RadioButton, onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(label, Modifier.weight(1f), color = Kp.colors.text)
        RadioButton(selected = selected, onClick = null, enabled = enabled)
    }
}

/** Zeile mit einer Uhrzeit "HH:MM"; Antippen öffnet die Uhrzeit-Auswahl des Systems (24 Stunden). */
@Composable
private fun TimeRow(label: String, clock: String, enabled: Boolean, onChange: (String) -> Unit) {
    val context = LocalContext.current
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = 52.dp)
            .clickable(enabled = enabled, role = Role.Button) {
                val (h, m) = clock.split(":").map { it.toIntOrNull() ?: 0 }.let { (it.getOrElse(0) { 0 }) to (it.getOrElse(1) { 0 }) }
                TimePickerDialog(context, { _, hour, minute -> onChange(clockText(hour, minute)) }, h, m, true).show()
            }
            .padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(label, Modifier.weight(1f), color = Kp.colors.text)
        Text(clock, color = Kp.colors.accent)
    }
}
