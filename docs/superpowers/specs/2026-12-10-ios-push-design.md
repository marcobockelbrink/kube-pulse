# iOS-Push: Benachrichtigungen bei Statuswechsel

Stand: 10.12.2026 · Ablauf von Marco freigegeben („ja, passt so“)

## Warum

Die iOS-App soll alles können, was die Android-App kann (Marco: gleicher Funktionsumfang).
Android hat Push seit PR #44; Relay (APNs, PR #34/#38) und Agent (`GetPushConfig`) sind fertig.
Es fehlt nur die iOS-App. Grundlage: Teil 3 von `2026-12-09-push-feedback-design.md`, verfeinert
so, wie Android es gebaut hat.

## Ziele / Nicht-Ziele / Anti-Ziele

- Ziel: Wer es bestätigt, bekommt eine Mitteilung „<Name> ist rot/gelb/wieder grün“, optional mit
  Details – gleiche Schalter, Voreinstellung, Texte und Abläufe wie Android.
- Nicht-Ziel: Widget, Live Activities, Änderungen an Relay oder Agent, Debug-Builds mit Push.
- Anti-Ziele (wäre ein Fehlschlag, auch wenn es technisch läuft):
  - Die App spricht mit Apple-Push oder dem Relay, bevor der Nutzer Push bestätigt hat.
  - Clustername, Details im Klartext, Token oder Schlüssel erreichen Apple, den Relay oder ein Log.
  - Die Erlaubnis-Abfrage von iOS erscheint ohne vorherige Bestätigung in der App.
  - Ein Fehler beim Push stört Ampel, Anmeldung oder Verlauf.

## Ansätze

Nur ein sinnvoller Weg: Android-Ablauf in iOS-Stil, Zustellung über die vorhandene
APNs-Anbindung des Relays, Text-Anpassung in einer Notification Service Extension.
- Verworfen: Mitteilungen ganz unterdrücken (wie Android bei entfernten Clustern) – geht auf iOS
  nur mit der Sonderberechtigung `com.apple.developer.usernotifications.filtering`, die Apple
  einzeln genehmigt. Stattdessen: allgemeiner Text (siehe unten).
- Verworfen: stille Pushes (`content-available`) mit lokaler Mitteilung – iOS drosselt sie und
  stellt sie bei beendeter App nicht zuverlässig zu.

## Entwurf

### Einschalten und Schalter

- **Beim Hinzufügen** (Bestätigungsschritt vor „Weiter zur Anmeldung“): Schalter
  „Benachrichtigen, wenn der Cluster rot wird“, vorbelegt aus der Voreinstellung (an = die ganze
  Voreinstellung übernehmen; ist sie ganz aus: nur Rot). Erst nach „Weiter zur Anmeldung“ mit
  Schalter an: Erlaubnis anfragen, APNs-Token holen, beim Relay anmelden.
- **Cluster-Seite:** Abschnitt Benachrichtigungen mit Schaltern Rot, Gelb, „Wieder grün“,
  Details (Texte wie Android). Erster Schalter an → wie oben.
- **Einstellungen:** Voreinstellung für neue Cluster (Rot an, Rest aus; änderbar).
- **Bestehende Cluster nach dem Update** auf die Push-Version: Schalter aus; die App zeigt einmal
  den Hinweis „Benachrichtigungen für deine Cluster einrichten?“ mit Sprung auf die Cluster-Seite
  bzw. in die Einstellungen (Entwurf 09.12.).
- In der Demo und in Builds ohne Push (Debug) fehlen Schalter und Hinweis.

### Anmeldung beim Relay

- `GetPushConfig` beim Agenten (bestehender abgesicherter Kanal) liefert `relay_url`,
  `cluster_id`, `subscribe_key`, `detail_key`. Agent ohne Push (`Unimplemented` oder Push im
  Chart aus): Hinweis auf der Cluster-Seite statt Schaltern (Text wie Android).
- `PUT /v1/subscriptions/{cluster_id}/{device_id}` mit `platform: "ios"`, APNs-Token (Hex),
  `environment: "production"`, Schaltern; Unterschrift HMAC mit `subscribe_key` wie in
  `docs/relay.md` (Kopfzeilen `KP-Timestamp`, `KP-Signature`). `device_id`: zufällige 32 Hex je
  Gerät, in der Keychain.
- Alle Schalter aus oder Cluster entfernt → `DELETE`. Neues APNs-Token → alle Cluster mit Push neu
  anmelden. Antworten des Relays wie Android einordnen (`409 too_many_devices`, `429`, `503` …).
- Scheitert die Anmeldung, bleibt die Wahl gespeichert und wird beim nächsten Vordergrund oder
  Öffnen der Cluster-Seite nachgeholt, höchstens 3 Versuche, dann mit Hinweis verworfen
  (Entscheidung Marco: 3 Versuche bleiben).
- Unterschrift und Fehlerzuordnung gegen die gemeinsamen Vektoren in `testdata/push/vectors.json`.

### Zustellung und Anzeige

- Der Relay schickt `aps.alert.loc-key = "push.generic"`, `mutable-content: 1`, `cid`, `st`,
  optional `d` (Details, AES-256-GCM mit `detail_key`). `push.generic` steht im String-Katalog der
  App („Ein Cluster hat seinen Status geändert“ / „A cluster changed its status“).
- **Notification Service Extension** (neues Ziel, gleiche Keychain-Gruppe
  `…kubepulse.shared` wie die App): liest zu `cid` Namen, `detail_key` und Schalter aus der
  Keychain, setzt Titel „<Name> ist rot“ / „ist gelb“ / „ist wieder grün“ und, wenn Details an
  und entschlüsselbar, den Text (Format wie Android `PushText`, Namen bereinigt und gekürzt).
  Unbekannter Cluster, Schalter aus, ungültige Daten oder Zeitüberschreitung → allgemeiner Text.
- Gruppierung je Cluster (`threadIdentifier` = `cid`); Antippen öffnet die Cluster-Seite.
- Ist die App im Vordergrund, erscheint die Mitteilung trotzdem als Banner (wie Android; Entscheidung
  des Entwurfs).
- Entfernen eines Clusters nimmt auch seine zugestellten Mitteilungen weg.

### Erlaubnis abgelehnt

- Lehnt der Nutzer die iOS-Abfrage direkt beim Einschalten ab (oder sind Mitteilungen schon aus,
  sodass iOS nicht mehr fragt): wie Android keine Anmeldung beim Relay, Schalter gehen zurück auf
  aus, Hinweis „Mitteilungen sind aus“ mit Sprung in die iOS-Einstellungen. iOS fragt nur einmal;
  danach führt nur der Sprung in die Einstellungen weiter.
- Hat der Nutzer Mitteilungen in iOS abgelehnt oder später ausgeschaltet: Hinweis auf der
  Cluster-Seite („Mitteilungen sind in den iOS-Einstellungen aus“) mit Sprung in die
  App-Einstellungen; die Schalter bleiben, Anmeldung beim Relay bleibt bestehen.

### Sicherheit und Datenschutz

- `subscribe_key`, `detail_key`, `device_id` und APNs-Token nur in der Keychain (dieses Gerät,
  nicht synchronisiert); nie geloggt. Die Extension bekommt keinen Netzzugriff auf den Agenten.
- Relay-Adresse nur `https`; Antworten des Relays begrenzt gelesen.
- Neuinstallation: wie bisher löscht die App alte Keychain-Einträge, inklusive der Push-Daten.
- Datenschutz-Text der Webseite (de/en) und App-Store-Datenschutzangaben um iOS-Push ergänzen
  (App Privacy pflegt Marco von Hand).

## Fertig heißt

- Gemergter PR mit Tests gegen `testdata/push/vectors.json`, Simulator-Prüfung der Extension per
  `xcrun simctl push` und einer Prüfliste für den echten Test mit einem TestFlight-Build.
- TestFlight-Upload nur auf Marcos Freigabe. Die App-ID der Extension
  (`io.github.marcobockelbrink.kubepulse.NotificationService`) lege ich vor dem Upload selbst per
  App-Store-Connect-API an (Entscheidung des Entwurfs; Signierung sonst automatisch, Team wie die App).

## Dem Bauenden überlassen

- Aufteilung zwischen KubePulseKit (Relay-Client, Unterschrift, Detail-Entschlüsselung, Texte –
  mit Tests gegen die Vektoren) und App/Extension.
- Wie die App das APNs-Token bekommt (AppDelegate-Adapter) und wie Wiederholungen geplant werden.
- Genaue Stelle des Hinweises für bestehende Cluster.
- Test zuerst je Verhalten, rot zeigen, dann umsetzen.
