# Datenschutz

[English](privacy.md) · **Deutsch**

## App-Datenschutz in App Store Connect

Lässt sich nur in der Weboberfläche ändern, nicht per API.

**Was die App an den Entwickler sendet** (nur, wenn der Nutzer Mitteilungen einschaltet oder Feedback sendet;
kein Tracking):

| Apples Kategorie | Was | Wann | Zweck | Mit der Identität verknüpft |
|---|---|---|---|---|
| Kennungen → Geräte-ID | zufällige Geräte-ID, APNs-Token | Mitteilungen an | App-Funktionalität | nein (nur zufällige Kennungen) |
| Kontaktinformationen → E-Mail-Adresse | freiwillige Angabe | Feedback | Kundendienst (App-Funktionalität) | ja |
| Nutzerinhalte → Fotos, sonstige Inhalte | Text, bis zu 3 Bilder | Feedback | Kundendienst (App-Funktionalität) | ja |

**Warum Feedback als verknüpft gilt:** Der Server speichert Text und Bilder zusammen mit der E-Mail-Adresse, falls eine
angegeben ist, und die führt zu einer Person. App Store Connect kennt je Datentyp nur eine Antwort, deshalb gilt die strengere für alles Feedback.

**Warum Feedback überhaupt angegeben wird:** Apple nimmt freiwillige Feedback-Formulare nur aus, wenn alle Bedingungen erfüllt
sind, unter anderem muss das Formular den Namen oder Kontonamen des Nutzers deutlich zeigen. Die App hat keine Konten,
deshalb verlassen wir uns nicht auf die Ausnahme ([Apples Regeln](https://developer.apple.com/app-store/app-privacy-details/), gelesen am 26.12.2026).

**Stand im App Store am 23.12.2026** (öffentliche Seite, Version 1.3.1): „Kennungen: Geräte-ID“, nicht verknüpft, Zweck
„Sonstige Zwecke“. **Offen:** die Angaben zum Feedback fehlen dort, und der Zweck der Geräte-ID sollte
„App-Funktionalität“ sein.

Keine Analyse-, Werbe- oder Absturz-SDKs. Für die Überwachung spricht die App nur mit dem Agenten und dem Anmeldedienst
des Nutzers. Cluster-Liste, Verlauf (7 Tage), Tokens, Zertifikate und Geräteschlüssel bleiben auf dem Gerät.
Absturzberichte gibt es nur, falls der Nutzer sie in iOS für Entwickler freigibt (Apple-Standard, nicht Teil der App).

### Was der Relay für Mitteilungen speichert

Je Anmeldung Geräte-ID, APNs-Token, Schalter und Schwellen sowie den zuletzt gemeldeten und zugestellten Status. Je zufälliger
Cluster-ID offene Hinweise (Stufe und verschlüsselter Kurztext) und die verschlüsselten Einstellungen des Clusters.
Clusternamen und Details erreichen ihn nie im Klartext. Volltext: Webseite, Abschnitt `#push-ios`.

Ab der Version mit „Nicht erreichbar“ und Schlafzeiten (0.8.0 des Relays) speichert der Relay
zusätzlich je Cluster-ID die Zeit der letzten Meldung und der Abmeldung des Agenten sowie die
in der App gesetzten Schlafzeiten (Zeitzone, Wochenfenster). Das sind keine Daten über die
Person oder das Gerät; an den Angaben in App Store Connect ändert sich nichts.

Ab der Version mit Widgets fragen diese den Relay auch bei geschlossener App nach dem Status (nur Cluster mit einem
Schalter an, gleiche zufällige Kennungen). Gespeichert wird dabei nichts Neues; an den Angaben ändert sich nichts.

Ab Version 1.6 mit der App für die Apple Watch fragt auch die Uhr den Relay nach dem Status: dieselbe
Abfrage und dieselben zufälligen Kennungen wie bei den Widgets, unterschrieben mit einem abgeleiteten Leseschlüssel, der nur diesen
Stand lesen kann. Der Relay speichert dazu nichts Neues. Clusternamen, letzte Farbe, kurze Fehlertexte und der Leseschlüssel liegen im Schlüsselbund
der Uhr, eine Kopie des zuletzt Gesendeten im Schlüsselbund des iPhones; an den Entwickler geht davon nichts. An den Angaben ändert sich nichts.

Neuere Agenten melden dem Relay außerdem, dass ein Plattform-Update läuft (nicht welches). Das sind keine Daten über die Person oder
das Gerät. Volltext: Webseite, Abschnitt `#apple-watch`.

## Datenschutzerklärung

Maßgeblich ist die Webseite: <https://kube-pulse.app/datenschutz/> (Quelle: `site/public/datenschutz/index.html`).
Hier steht bewusst keine zweite Fassung.
