package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowForward
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Lock
import androidx.compose.material.icons.filled.Warning
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.model.AddProgress
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.BusyStep
import io.github.marcobockelbrink.kubepulse.model.PendingCluster
import kotlinx.coroutines.delay

/**
 * Cluster hinzufügen (iOS `AddClusterView`): ohne Link die Anleitung (Link öffnen, QR-Code scannen, Link
 * einfügen); mit Link die Bestätigung mit allen Werten, dem SHA-256-Fingerprint der Server-CA und dem
 * Push-Schalter. Erst „Weiter zur Anmeldung“ speichert und kontaktiert etwas.
 */
@Composable
fun AddClusterScreen(model: AppModel, onClose: () -> Unit, onScanQr: (() -> Unit)?, scanFailed: Boolean) {
    val pending by model.pending.collectAsStateWithLifecycle()
    val busy by model.busy.collectAsStateWithLifecycle()
    val progress by model.addProgress.collectAsStateWithLifecycle()
    val unbound by model.unboundPrompt.collectAsStateWithLifecycle()
    val addPush by model.addPush.collectAsStateWithLifecycle()
    val isDemo by model.isDemo.collectAsStateWithLifecycle()
    val acknowledged by model.replacementAcknowledged.collectAsStateWithLifecycle()
    val notice by model.addNotice.collectAsStateWithLifecycle()
    val k = Kp.colors
    // Bleibt nach dem Einlösen stehen (die Bestätigung ist dann schon weg), damit die Fortschrittskarte passt.
    var inviteFlow by remember { mutableStateOf(false) }
    LaunchedEffect(pending) { pending?.let { inviteFlow = it.invite != null } }

    Box(Modifier.fillMaxSize()) {
        Column(Modifier.fillMaxSize().padding(horizontal = 20.dp).padding(top = 8.dp, bottom = 20.dp), verticalArrangement = Arrangement.spacedBy(18.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                TextButton(onClick = {
                    model.cancelAdd()
                    onClose()
                }, enabled = busy == null) { Text(stringResource(R.string.add_cancel), color = k.accent) }
                Box(Modifier.weight(1f))
                if (pending != null) {
                    Text(
                        stringResource(if (busy == BusyStep.REGISTERING) R.string.add_step2 else R.string.add_step1),
                        style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = k.secondary,
                    )
                }
            }
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(stringResource(R.string.add_title), fontSize = 30.sp, fontWeight = FontWeight.Bold, color = k.text, modifier = Modifier.semantics { heading() })
                Text(stringResource(R.string.add_subtitle), style = MaterialTheme.typography.bodyMedium, color = k.secondary)
            }
            Column(Modifier.weight(1f).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(18.dp)) {
                val p = pending
                if (p != null && p.invite != null) {
                    Hosts(p)
                    p.warnings.forEach { Warning(it) }
                    Replacement(p, acknowledged == p.id, enabled = busy == null) { model.acknowledgeReplacement(p.id, it) }
                    InviteValues(p)
                    InviteSteps(redeeming = busy != null)
                    if (model.pushInBuild && !isDemo) {
                        PushChoice(on = addPush, enabled = busy == null) { model.setAddPush(it) }
                    }
                    NoticeBox(stringResource(R.string.add_secure_key), k.infoBackground, k.infoText, icon = Icons.Filled.Lock)
                } else if (p != null) {
                    Hosts(p)
                    p.warnings.forEach { Warning(it) }
                    Values(p)
                    Steps(registering = busy == BusyStep.REGISTERING)
                    if (model.pushInBuild && !isDemo) {
                        PushChoice(on = addPush, enabled = busy == null) { model.setAddPush(it) }
                    }
                    NoticeBox(stringResource(R.string.add_secure_key), k.infoBackground, k.infoText, icon = Icons.Filled.Lock)
                } else {
                    HowTo(model, onScanQr, scanFailed)
                }
            }
            pending?.takeIf { it.invite != null }?.let { p ->
                PrimaryButton(
                    text = stringResource(if (busy != null) R.string.progress_redeeming else R.string.add_invite_continue),
                    onClick = { model.confirmAdd() },
                    enabled = busy == null && (p.replaces == null || acknowledged == p.id),
                    leading = if (busy != null) {
                        { CircularProgressIndicator(Modifier.size(18.dp), color = k.primaryButtonText, strokeWidth = 2.dp) }
                    } else {
                        null
                    },
                )
                Text(stringResource(R.string.add_invite_continue_hint), style = MaterialTheme.typography.bodySmall, color = k.secondary)
            }
            pending?.takeIf { it.invite == null }?.let { p ->
                PrimaryButton(
                    text = stringResource(
                        when (busy) {
                            BusyStep.REGISTERING -> R.string.add_registering
                            null -> R.string.add_continue
                            else -> R.string.add_signing_in
                        },
                    ),
                    onClick = { model.confirmAdd() },
                    enabled = busy == null && p.conflict == null,
                    leading = if (busy != null) {
                        { CircularProgressIndicator(Modifier.size(18.dp), color = k.primaryButtonText, strokeWidth = 2.dp) }
                    } else {
                        null
                    },
                )
            }
        }
        progress?.let { pr ->
            SignInProgressOverlay(
                title = stringResource(if (inviteFlow) R.string.progress_invite_title else R.string.progress_add_title),
                progress = pr,
                invite = inviteFlow,
                notice = notice?.let { stringResource(R.string.invite_person_differs, it) },
                retry = { model.retryAdd() },
                cancel = {
                    model.cancelAdd()
                    onClose()
                },
            )
            // „Fertig“ kurz stehen lassen, dann schließen.
            LaunchedEffect(pr) {
                if (pr == AddProgress.Done) {
                    // Mit Hinweis (andere Person als im Link) länger stehen lassen.
                    delay(if (model.addNotice.value != null) 4000 else 1200)
                    model.clearAddProgress()
                    onClose()
                }
            }
        }
    }

    unbound?.let { prompt ->
        AlertDialog(
            onDismissRequest = {}, // Abbrechen ist die sichere Wahl, aber nur ausdrücklich
            title = { Text(stringResource(R.string.add_unbound_title)) },
            text = { Text(stringResource(R.string.add_unbound_message) + "\n\n" + stringResource(R.string.add_unbound_issuer, prompt.issuerHost)) },
            confirmButton = {
                TextButton(onClick = { model.confirmUnbound(prompt.id) }) { Text(stringResource(R.string.add_unbound_confirm), color = k.error) }
            },
            dismissButton = {
                TextButton(onClick = {
                    model.cancelUnbound(prompt.id)
                    onClose()
                }) { Text(stringResource(R.string.add_unbound_cancel)) }
            },
        )
    }
}

@Composable
private fun Hosts(p: PendingCluster) {
    val k = Kp.colors
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(k.card).padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        HostLine(stringResource(R.string.add_connects_to), p.agentHost)
        HostLine(stringResource(R.string.add_registers_at), p.enrollHost)
        if (p.invite != null) {
            HostLine(stringResource(R.string.add_invite_person), stringResource(R.string.invite_access_as, p.invitePerson ?: ""))
        } else {
            HostLine(stringResource(R.string.add_signs_in_at), p.issuerHost)
        }
        (p.conflict as? PendingCluster.Conflict.ClientIdMismatch)?.let {
            NoticeBox(stringResource(R.string.add_conflict_client, it.issuerHost), Color(0xFFB91C1C), Color.White, icon = Icons.Filled.Close)
        }
    }
}

@Composable
private fun HostLine(label: String, host: String) {
    Column(Modifier.semantics(mergeDescendants = true) {}) {
        Text(label, style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold), color = Kp.colors.secondary)
        Text(host, fontFamily = FontFamily.Monospace, fontWeight = FontWeight.SemiBold, fontSize = 19.sp, color = Kp.colors.text)
    }
}

@Composable
private fun Warning(w: PendingCluster.Warning) {
    val text = when (w) {
        is PendingCluster.Warning.SharedLogin -> stringResource(R.string.add_warn_shared_login, w.issuerHost, w.agentHost)
        is PendingCluster.Warning.EnrollHostDiffers -> stringResource(R.string.add_warn_enroll_host, w.enrollHost, w.agentHost)
    }
    NoticeBox(text, Kp.colors.warningBackground, Kp.colors.warningText, icon = Icons.Filled.Warning)
}

@Composable
private fun Values(p: PendingCluster) {
    val k = Kp.colors
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(Modifier.padding(horizontal = 4.dp), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
            Icon(Icons.Filled.Warning, contentDescription = null, tint = k.warningText, modifier = Modifier.size(16.dp))
            Text(stringResource(R.string.add_check_values), style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold), color = k.warningText)
        }
        SelectionContainer {
            Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(k.card).padding(horizontal = 16.dp, vertical = 6.dp)) {
                Field(stringResource(R.string.add_name), p.config.name)
                Field(stringResource(R.string.add_fingerprint), p.fingerprint, mono = true)
                Field(stringResource(R.string.add_agent_address), p.config.addr)
                Field(stringResource(R.string.add_enroll_address), p.config.enrollAddr)
                Field(stringResource(R.string.add_issuer), p.config.issuer.toString())
                Field(stringResource(R.string.add_client_id), p.config.clientId, last = true)
            }
        }
    }
}

/** Werte einer Einladung: kein Anmeldedienst, keine Client-ID; Person nur zur Anzeige. */
@Composable
private fun InviteValues(p: PendingCluster) {
    val k = Kp.colors
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(Modifier.padding(horizontal = 4.dp), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
            Icon(Icons.Filled.Warning, contentDescription = null, tint = k.warningText, modifier = Modifier.size(16.dp))
            Text(stringResource(R.string.add_check_values), style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold), color = k.warningText)
        }
        SelectionContainer {
            Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(k.card).padding(horizontal = 16.dp, vertical = 6.dp)) {
                Field(stringResource(R.string.add_name), p.config.name)
                Field(stringResource(R.string.add_invite_person), p.invitePerson ?: "")
                Field(stringResource(R.string.add_fingerprint), p.fingerprint, mono = true)
                Field(stringResource(R.string.add_agent_address), p.config.addr)
                Field(stringResource(R.string.add_enroll_address), p.config.enrollAddr, last = true)
            }
        }
    }
}

/** Ersetzen eines entzogenen bzw. abgelaufenen eingeladenen Clusters: Hinweis, ggf. CA-Warnung, ausdrückliche Zustimmung. */
@Composable
private fun Replacement(p: PendingCluster, on: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) {
    val name = p.replacesName ?: return
    val k = Kp.colors
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        NoticeBox(stringResource(R.string.invite_replaces, name), k.warningBackground, k.warningText, icon = Icons.Filled.Warning)
        if (p.caChanged) {
            NoticeBox(stringResource(R.string.invite_replace_ca_changed), Color(0xFFB91C1C), Color.White, icon = Icons.Filled.Warning)
        }
        Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(k.card)) {
            SwitchRow(stringResource(R.string.invite_replace_confirm, name), on, enabled, onChange = onChange)
        }
    }
}

@Composable
private fun InviteSteps(redeeming: Boolean) {
    Column(Modifier.padding(horizontal = 4.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Step(1, stringResource(R.string.add_invite_step1_title), stringResource(R.string.add_invite_step1_detail), active = !redeeming)
        Step(2, stringResource(R.string.add_invite_step2_title), stringResource(R.string.add_invite_step2_detail), active = redeeming)
    }
}

@Composable
private fun Field(label: String, value: String, mono: Boolean = false, last: Boolean = false) {
    Column(Modifier.fillMaxWidth().padding(vertical = 12.dp).semantics(mergeDescendants = true) {}) {
        Text(label, style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold), color = Kp.colors.secondary)
        Text(
            value,
            fontFamily = if (mono) FontFamily.Monospace else FontFamily.Default,
            style = if (mono) MaterialTheme.typography.bodySmall else MaterialTheme.typography.bodyLarge,
            color = Kp.colors.text,
        )
    }
    if (!last) androidx.compose.material3.HorizontalDivider(color = Kp.colors.separator)
}

/**
 * Einwilligung in Push für diesen Cluster: erst mit „Weiter“ und Schalter an meldet die App das Gerät bei
 * Google (FCM) und beim Push-Server an. Nicht in der Demo und nicht in Builds ohne Push.
 */
@Composable
private fun PushChoice(on: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) {
    val k = Kp.colors
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(k.card)) {
            SwitchRow(stringResource(R.string.add_push_switch), on, enabled, onChange = onChange)
        }
        Text(
            stringResource(R.string.add_push_defaults_note),
            style = MaterialTheme.typography.bodySmall,
            color = k.secondary,
            modifier = Modifier.padding(horizontal = 4.dp),
        )
        Text(
            stringResource(R.string.add_push_footer),
            style = MaterialTheme.typography.bodySmall,
            color = k.secondary,
            modifier = Modifier.padding(horizontal = 4.dp),
        )
    }
}

@Composable
private fun Steps(registering: Boolean) {
    Column(Modifier.padding(horizontal = 4.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Step(1, stringResource(R.string.add_step1_title), stringResource(R.string.add_step1_detail), active = !registering)
        Step(2, stringResource(R.string.add_step2_title), stringResource(R.string.add_step2_detail), active = registering)
    }
}

@Composable
private fun Step(n: Int, title: String, detail: String, active: Boolean) {
    val k = Kp.colors
    Row(Modifier.semantics(mergeDescendants = true) {}, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Box(
            Modifier.size(28.dp).clip(CircleShape).background(if (active) k.primaryButton else k.control),
            contentAlignment = Alignment.Center,
        ) {
            Text("$n", fontWeight = FontWeight.Bold, fontSize = 13.sp, color = if (active) k.primaryButtonText else k.secondary)
        }
        Column {
            Text(title, style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold), color = k.text)
            Text(detail, style = MaterialTheme.typography.bodySmall, color = k.secondary)
        }
    }
}

/** Anleitung ohne Link: Link öffnen, QR-Code scannen (Google Code Scanner, ohne Kamera-Berechtigung) oder einfügen. */
@Composable
private fun HowTo(model: AppModel, onScanQr: (() -> Unit)?, scanFailed: Boolean) {
    val k = Kp.colors
    val clipboard = LocalClipboardManager.current
    Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
        KpCard {
            Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                HowToLine(R.drawable.ic_link, stringResource(R.string.add_how_to_link))
                HowToLine(R.drawable.ic_qr, stringResource(R.string.add_how_to_qr))
                HowToLine(R.drawable.ic_paste, stringResource(R.string.add_how_to_paste))
            }
        }
        if (onScanQr != null) {
            PrimaryButton(stringResource(R.string.add_scan_qr), onScanQr, leading = { Icon(painterResource(R.drawable.ic_qr), null) })
        }
        SecondaryButton(
            stringResource(R.string.add_paste),
            { clipboard.getText()?.text?.takeIf { it.isNotBlank() }?.let { model.add(it) } },
            leading = { Icon(painterResource(R.drawable.ic_paste), null) },
        )
        if (scanFailed) {
            NoticeBox(stringResource(R.string.add_scan_unavailable), k.warningBackground, k.warningText, icon = Icons.Filled.Warning)
        }
        Text(stringResource(R.string.add_manual_later), style = MaterialTheme.typography.bodySmall, color = k.secondary)
    }
}

@Composable
private fun HowToLine(icon: Int, text: String) {
    Row(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
        Icon(painterResource(icon), contentDescription = null, tint = Kp.colors.secondary, modifier = Modifier.size(20.dp))
        Text(text, style = MaterialTheme.typography.bodyMedium, color = Kp.colors.text)
    }
}

/**
 * Gut sichtbarer Fortschritt (iOS `SignInProgressCard`): Anmelden … → Angemeldet → Gerät wird registriert …
 * → Fertig. Bei einem Fehler die Meldung mit „Erneut versuchen“ und „Abbrechen“. Sprachausgabe sagt jeden
 * Schrittwechsel an (Live-Region).
 */
@Composable
fun SignInProgressOverlay(
    title: String,
    progress: AddProgress,
    retry: () -> Unit,
    cancel: () -> Unit,
    invite: Boolean = false,
    notice: String? = null,
) {
    val k = Kp.colors
    val res = LocalResources.current
    Box(
        Modifier
            .fillMaxSize()
            .background(Color.Black.copy(alpha = 0.45f))
            .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null) {},
        contentAlignment = Alignment.Center,
    ) {
        Column(
            Modifier
                .padding(horizontal = 20.dp)
                .widthIn(max = 520.dp)
                .fillMaxWidth()
                .clip(RoundedCornerShape(22.dp))
                .background(k.card)
                .padding(20.dp)
                .semantics { liveRegion = LiveRegionMode.Polite },
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Text(title, style = MaterialTheme.typography.titleLarge.copy(fontWeight = FontWeight.Bold), color = k.text, modifier = Modifier.semantics { heading() })
            if (progress is AddProgress.Failed) {
                Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    Icon(Icons.Filled.Close, contentDescription = null, tint = k.error)
                    Column {
                        Text(stringResource(R.string.progress_failed_title), style = MaterialTheme.typography.titleMedium, color = k.text)
                        Text(problemText(res, progress.problem), style = MaterialTheme.typography.bodyLarge, color = k.text)
                    }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    PrimaryButton(stringResource(R.string.progress_retry), retry, Modifier.weight(1f))
                    SecondaryButton(stringResource(R.string.progress_cancel), cancel, Modifier.weight(1f))
                }
            } else if (invite) {
                // Einladung: Server prüfen → Einladung einlösen → Fertig (kein Anmelden).
                val check = if (progress == AddProgress.CheckingServer) StepState.ACTIVE else StepState.DONE
                val redeem = when (progress) {
                    AddProgress.CheckingServer -> StepState.PENDING
                    AddProgress.Done -> StepState.DONE
                    else -> StepState.ACTIVE
                }
                ProgressRow(check, R.string.progress_checking_server, R.string.progress_server_checked, R.string.progress_checking_server)
                ProgressRow(redeem, R.string.progress_redeeming, R.string.progress_redeemed, R.string.progress_redeem)
                ProgressRow(if (progress == AddProgress.Done) StepState.DONE else StepState.PENDING, R.string.progress_done, R.string.progress_done, R.string.progress_done)
                if (progress == AddProgress.Done && notice != null) {
                    Text(notice, style = MaterialTheme.typography.bodyMedium, color = k.text)
                }
            } else {
                val checking = progress == AddProgress.CheckingServer
                val signIn = if (progress == AddProgress.SigningIn || checking) StepState.ACTIVE else StepState.DONE
                val register = when (progress) {
                    AddProgress.CheckingServer, AddProgress.SigningIn, AddProgress.SignedIn -> StepState.PENDING
                    AddProgress.Registering -> StepState.ACTIVE
                    else -> StepState.DONE
                }
                ProgressRow(
                    signIn, if (checking) R.string.progress_checking_server else R.string.progress_signing_in,
                    R.string.progress_signed_in, R.string.progress_signing_in,
                )
                ProgressRow(register, R.string.progress_registering, R.string.progress_registered, R.string.progress_register)
                ProgressRow(if (progress == AddProgress.Done) StepState.DONE else StepState.PENDING, R.string.progress_done, R.string.progress_done, R.string.progress_done)
            }
        }
    }
}

private enum class StepState { PENDING, ACTIVE, DONE }

@Composable
private fun ProgressRow(state: StepState, active: Int, done: Int, pending: Int) {
    val k = Kp.colors
    Row(Modifier.heightIn(min = 30.dp).semantics(mergeDescendants = true) {}, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        Box(Modifier.size(30.dp), contentAlignment = Alignment.Center) {
            when (state) {
                StepState.DONE -> Icon(Icons.Filled.CheckCircle, contentDescription = null, tint = k.ok, modifier = Modifier.size(28.dp))
                StepState.ACTIVE -> CircularProgressIndicator(Modifier.size(22.dp), color = k.text, strokeWidth = 2.5.dp)
                StepState.PENDING -> Box(Modifier.size(24.dp).clip(CircleShape).background(k.control))
            }
        }
        Text(
            stringResource(if (state == StepState.DONE) done else if (state == StepState.ACTIVE) active else pending),
            style = if (state == StepState.ACTIVE) MaterialTheme.typography.titleMedium else MaterialTheme.typography.bodyLarge,
            color = if (state == StepState.PENDING) k.secondary else k.text,
        )
    }
}
