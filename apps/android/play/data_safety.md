# Datensicherheit / Data safety (Google Play Console)

Antworten für das Formular „Datensicherheit“ in der Play Console. Muss zur
Datenschutzseite passen: [/datenschutz/](https://kube-pulse.app/datenschutz/)
bzw. [/en/privacy/](https://kube-pulse.app/en/privacy/) (Abschnitt
„Benachrichtigungen (Android)“). Ändert sich, was die App sendet, beides zusammen ändern.

Stand: Version mit Push, ohne Feedback (Feedback kommt später, dann unten ergänzen). Die Uhr-App für Wear OS (noch nicht
veröffentlicht) ändert an den Antworten nichts, siehe [Uhr-App](#uhr-app-wear-os--watch-app).

## Überblick / Overview

| Frage | Antwort |
| --- | --- |
| Erhebt oder teilt die App erforderliche Nutzerdatentypen? / Does your app collect or share any of the required user data types? | **Ja / Yes** (nur Geräte-/sonstige IDs, nur bei eingeschalteten Benachrichtigungen) |
| Werden alle erhobenen Daten bei der Übertragung verschlüsselt? / Is all collected data encrypted in transit? | **Ja / Yes** (TLS zu Push-Server und FCM; zu Cluster und Anmeldedienst TLS 1.3 bzw. HTTPS) |
| Können Nutzer die Löschung ihrer Daten beantragen? / Do you provide a way for users to request that their data is deleted? | **Ja / Yes**: Schalter aus oder Cluster entfernen meldet das Gerät ab; Deinstallieren; formlos per E-Mail an app@bockelbrink.net |
| Konto erstellen in der App? / Account creation | **Nein / No** – die App hat keine eigenen Konten; Anmeldung erfolgt beim Anmeldedienst des Nutzers (OIDC) |
| Werbung / Ads | **Nein / No** |
| Unabhängige Sicherheitsprüfung (MASA) | Nein / No |

## Datentypen / Data types

### Geräte- oder andere IDs / Device or other IDs — **erhoben / collected**

- Was: FCM-Registrierungstoken, eine zufällige Geräte-ID dieser Installation
  (von der App erzeugt, nicht die Android-ID) und eine zufällige Cluster-ID.
- Wann: nur nach ausdrücklicher Bestätigung durch den Nutzer – beim Hinzufügen
  eines Clusters mit dem Schalter „Benachrichtigen, wenn der Cluster rot wird“
  (vorbelegt nach der Voreinstellung in den Einstellungen) und „Weiter zur
  Anmeldung“, oder später mit einem Schalter auf der Cluster-Seite. Bleibt der
  Schalter aus, richtet die App keinen Push ein. Vorher spricht die App weder mit
  Google Firebase noch mit dem Push-Server
  (`firebase_messaging_auto_init_enabled=false`); der QR-Code-Scanner ist ein
  Modul der Google-Play-Dienste und hat damit nichts zu tun.
- Erhoben / collected: **ja** – der Push-Server (Relay, Standard: Server des
  Entwicklers bei Hetzner, Deutschland) speichert Token, Geräte-ID, Schalter und Schwellen sowie den zuletzt gemeldeten und zugestellten
  Status, dazu je zufälliger Cluster-ID letzte Meldung, Abmeldung, Schlafzeiten (Zeitzone, Wochenfenster), offene
  Hinweise (Kurztext verschlüsselt) und verschlüsselte Einstellungen.
- Widgets fragen den Push-Server auch bei geschlossener App nach dem Status, nur für Cluster mit mindestens einem
  eingeschalteten Schalter und mit denselben zufälligen Kennungen. Gespeichert wird dabei nichts Neues.
- Geteilt / shared: **nein** im Sinne von Google Play: Firebase Cloud Messaging ist
  ein Dienstleister, der die Daten im Auftrag zustellt (Ausnahme „Dienstleister“).
- Verarbeitung flüchtig? / Ephemeral: **nein** (gespeichert bis zur Abmeldung).
- Erforderlich oder optional: **optional** (Nutzer bestätigt Benachrichtigungen je Cluster).
- Zweck / Purpose: **App-Funktionalität / App functionality** (Zustellung der
  gewünschten Benachrichtigungen). Nicht für Analyse, Werbung, Personalisierung,
  Betrugsprävention oder Kontoverwaltung.

### Alles andere / Everything else — **nicht erhoben / not collected**

- Standort, persönliche Daten (Name, E-Mail, …), Finanzdaten, Gesundheit,
  Nachrichten, Fotos/Videos, Audio, Dateien, Kalender, Kontakte, App-Aktivität,
  Web-Browsing, App-Info und -Leistung (keine Absturz- oder Diagnose-SDKs):
  **nicht erhoben**.
- Clusterdaten, Anmelde-Tokens, Zertifikate und Schlüssel bleiben auf dem Gerät
  (verschlüsselt, nicht in Backups) und gehen nur an den eigenen Cluster und den
  eigenen Anmeldedienst des Nutzers. Das ist nach Googles Definition keine Erhebung
  durch den Entwickler (Daten gehen nicht an den Entwickler oder Dritte in seinem Auftrag).
- Benachrichtigungsinhalte: Google und der Push-Server sehen nur Cluster-ID,
  Status (rot/gelb/grün, nicht erreichbar, nicht aufgewacht, wieder erreichbar) bzw. bei Hinweisen Art, Anzahl und
  höchste Stufe, dazu optional ein Ende-zu-Ende-verschlüsseltes Detailfeld;
  Clusternamen und Klartext setzt erst das Telefon ein.
- QR-Codes: Google-Code-Scanner der Play-Dienste, auf dem Gerät; die App bekommt nur
  den gelesenen Text, keine Kamera-Berechtigung.
- Feedback (E-Mail, Bilder) gibt es in der Android-App noch nicht. Kommt es dazu:
  „Persönliche Daten → E-Mail-Adresse (optional)“, „Fotos und Videos → Fotos
  (optional)“, „Nachrichten → Sonstige In-App-Nachrichten“, je erhoben, nicht geteilt,
  Zweck „Entwicklerkommunikation“, Löschung nach 12 Monaten oder auf Anfrage.

## Uhr-App (Wear OS) / Watch app

Gilt nur, wenn die Uhr-App installiert ist. Die Antworten oben bleiben, wie sie sind; Volltext: Datenschutzseite, Abschnitt `#wear-os`.

- **Geräte- oder andere IDs:** Die Uhr fragt den Push-Server nach dem Status, auch bei geschlossener App für das Zifferblatt. Es ist
  dieselbe Abfrage mit denselben zufälligen Kennungen (Cluster-ID, Geräte-ID) wie bei den Widgets, unterschrieben mit einem
  abgeleiteten Leseschlüssel, der nur diesen Stand lesen kann. Der Push-Server speichert dazu nichts Neues: kein neuer Datentyp, kein
  neuer Zweck. Die Uhr-App hat kein Firebase und meldet sich nicht selbst für Benachrichtigungen an.
- **Vom Handy zur Uhr:** Clusternamen, letzte Farbe mit Zeit, höchstens fünf Fehler in Kurzform, Update-Fortschritt, Adresse des
  Push-Servers, die Kennungen und der Leseschlüssel. Das geht nur an die eigene Uhr des Nutzers, nicht an den Entwickler oder Dritte in
  seinem Auftrag: nach Googles Definition keine Erhebung und keine Weitergabe.
- **Weg:** Data Layer der Google-Play-Dienste, über Bluetooth; ohne Bluetooth-Verbindung über Server von Google, laut Google
  Ende-zu-Ende verschlüsselt (<https://developer.android.com/training/wearables/data/overview>). Ende-zu-Ende verschlüsselte Daten,
  die nur Absender und Empfänger lesen können, zählen im Formular nicht als erhoben. Das System behält eine Kopie, bis alle Uhren mit
  der Uhr-App den Empfang bestätigt haben; dann löscht die Handy-App sie dort.
- **Auf der Uhr:** verschlüsselte Datei, Schlüssel im Android Keystore der Uhr, nicht im Backup. Unverschlüsselt nur, was das
  Zifferblatt zuletzt bekam (Farbe, Zahl, Zeit, ohne Namen).
- **Löschung:** Cluster abwählen (Einstellungen → „Uhr“) oder entfernen löscht ihn auf der Uhr mit dem nächsten Stand vom Handy;
  Deinstallieren der Uhr-App löscht ihre Daten.

*English:* this section only applies when the watch app is installed, and it changes none of the answers above. The watch asks the push
server for the status with the same random IDs as the widgets (no new data type, nothing new stored). Names, colours, short faults and
the read key go from the phone to the user's own watch only, over the Data Layer of Google Play services: Bluetooth, or Google's
servers when there is no Bluetooth connection, end-to-end encrypted according to Google. The system keeps a copy until every watch with
the watch app has confirmed receipt. On the watch this is stored in an encrypted file (key in
the Keystore, not in backups). Only what the watch face last received is stored unencrypted: colour, number and time, without names.

## Löschung / Deletion

- In der App: alle Schalter eines Clusters aus oder Cluster entfernen → Abmeldung
  beim Push-Server (`DELETE /v1/subscriptions/{cluster_id}/{device_id}`).
- Deinstallation: FCM meldet das Token als ungültig (`UNREGISTERED`), der Server
  löscht die Anmeldung; Cluster ohne Meldung seit 90 Tagen werden samt Anmeldungen gelöscht.
- Auf Anfrage: app@bockelbrink.net.
