# Hängende Rollouts erkennen

Stand: 18.12.2026 · von Marco freigegeben (19.12.2026)

## Warum

Marco (18.12.2026): „Neue Pods werden nicht ready, die alten laufen weiter – oder die Pods
booten immer wieder in einer Schleife.“ Den ersten Fall sieht Kube Puls heute gar nicht (Pods
laufen, crashen nicht, Ampel grün). Den zweiten sieht es als crashende Pods, aber ohne Bezug
zum Rollout.

## Ziele / Nicht-Ziele / Anti-Ziele

- Ziele: Ein hängender Rollout von Deployment, StatefulSet oder DaemonSet färbt die Ampel
  **gelb** (Marco: „gelb färben passt“), steht in der App mit Grund und löst die bestehende
  Gelb-Mitteilung aus. Crashende Pods eines Rollouts werden ihm zugeordnet. iOS und Android
  gleich.
- Nicht-Ziele: Rollouts zurückrollen oder pausieren; Argo Rollouts/Flux-Objekte; Einträge im
  Ereignis-Log (kann später kommen).
- Anti-Ziele: Ein normaler, noch laufender Rollout wird gelb; ein pausiertes Deployment wird
  gelb; ein StatefulSet/DaemonSet mit `updateStrategy: OnDelete` wird gelb, weil niemand Pods
  löscht.

## Ansatz

Gewählt: Ampel gelb, bestehender Gelb-Weg. Verworfen: eigener Hinweis wie CVE/Zertifikat – ein
hängender Rollout ist ein aktuelles Problem, kein Vorlauf-Thema.

## Wann hängt ein Rollout

| Objekt | Bedingung |
|---|---|
| Deployment | Bedingung `Progressing=False` mit Grund `ProgressDeadlineExceeded` (Kubernetes rechnet `progressDeadlineSeconds`, Standard 600 s) und `spec.paused` nicht gesetzt |
| StatefulSet (`RollingUpdate`) | `updateRevision ≠ currentRevision` **oder** `readyReplicas < replicas`, und dieser Zustand für dieselbe `updateRevision` seit **10 Minuten** |
| DaemonSet (`RollingUpdate`) | `observedGeneration == generation` und (`updatedNumberScheduled < desiredNumberScheduled` oder `numberUnavailable > 0`) seit **10 Minuten** für dieselbe `generation` |

- Die 10 Minuten zählt der Agent im Speicher je Objekt und Revision/Generation. Ein
  Agent-Neustart startet die Uhr neu (hinnehmbar: höchstens 10 Minuten Verzögerung).
  *(mein Vorschlag)*
- Grund je Rollout: `crashing` (neue Pods crashen, mit Neustarts), `not_ready` (neue Pods
  laufen, werden nicht bereit), `deadline` (Deployment-Frist überschritten, sonst kein Befund).
- Zuordnung neuer Pods: Deployment über das ReplicaSet mit dem aktuellen `pod-template-hash`;
  StatefulSet/DaemonSet über das Label `controller-revision-hash` = neue Revision.
- Crashende Pods eines hängenden Rollouts stehen in der App unter dem Rollout; in der
  Crash-Liste mit dem Zusatz „gehört zu Rollout `web`“, damit nichts doppelt zählt.
  `PodsCrashing` bleibt die volle Zahl.

## Umsetzung (knapp)

- RBAC: `list`/`watch` auf `deployments`, `replicasets`, `statefulsets`, `daemonsets`
  (`apps`). Keine Secrets.
- `pulse.Pulse`: `StuckRollouts []StuckRollout` (`Namespace`, `Name`, `Kind`, `Reason`,
  `Ready`, `Updated`, `Desired`, `Restarts`, `Since`; höchstens 20, längste zuerst),
  `RolloutsStuck int`. Ampel: `RolloutsStuck > 0` → gelb (Regel neben `PodsCrashing`/`PodsStuck`,
  `internal/pulse/pulse.go:433`).
- Push-Details: `rollouts_stuck` als Zahl, Namen `ns/name` vorn in der Namensliste.
- Proto: `repeated StuckRollout stuck_rollouts = 26; int32 rollouts_stuck = 27;` (additiv).
- Apps: Abschnitt „Rollouts“ im Detail, Problemtext „Rollout von web hängt: neue Pods werden
  nicht bereit (1 von 3)“ bzw. „… crashen (5 Neustarts)“; Mitteilungstext bei Gelb nennt den
  Rollout. Demo-Modus bekommt ein Beispiel.
- Ältere Apps zeigen Gelb ohne Begründung. Hinnehmbar, weil Apps und Agent in derselben
  Version erscheinen. *(mein Vorschlag)*

## Tests (Auszug)

- Deployment mit `ProgressDeadlineExceeded` → gelb, Grund `not_ready`/`crashing`/`deadline`
  je nach neuen Pods; pausiert → nicht gelb.
- Deployment mitten im Rollout (Progressing=True) → nicht gelb.
- StatefulSet neue Revision, neuer Pod nicht bereit: 9 min → grün, 10 min → gelb; nach Abschluss
  → grün.
- StatefulSet/DaemonSet `OnDelete` → nie gelb.
- DaemonSet `numberUnavailable > 0` 10 min → gelb.
- Crashender Pod mit passendem `pod-template-hash` → dem Rollout zugeordnet.
