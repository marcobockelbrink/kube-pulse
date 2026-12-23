# Status-Widgets (iOS und Android), Schritt 1

Stand 23.12.2026, mit Marco abgesprochen („passt!“).

**Ziel:** Den Stand der Cluster sehen, ohne die App zu öffnen; je Widget wählbar, welche Cluster.

**Regeln**
1. Der Relay liefert Geräten die Ampelfarbe: schlechteste Replika, keine nach 20 min Stille oder Abmeldung.
2. Schlimmster Cluster zuerst, „+N weitere“, immer mit „Stand“. Alter Stand wird grau.
3. Geplant schlafende Cluster erscheinen ruhig. „Nicht erreichbar“ nur, wenn der Relay es beim Lesen so sah;
   nach der Weckzeit gilt wie beim Relay eine Schonzeit von 20 min.
4. Auf dem Sperrbildschirm Farben und Anzahl, keine Clusternamen.
5. Antippen öffnet die Cluster-Seite, die App-Sperre bleibt davor.

**Wege:** (a) Das Widget fragt den Agenten selbst: verworfen, weil zwei Prozesse sich beim rotierenden
Erneuerungs-Token in die Quere kämen und viele Agenten nur im privaten Netz stehen. (b) Nur was die App zuletzt sah:
wäre kurz nach dem Schließen grau. (c) **Gewählt:** Relay plus letzte Ablesung der App, die jüngere gilt.

**Eigene Festlegungen:** Ein Stand gilt eine Stunde ab der letzten Meldung des Clusters, weil die Systeme nur alle 20 bis 60 min neu laden. Die Farbe
hält der Relay nur im Speicher. Android ohne Glance (keine neuen Berechtigungen), mit einem eigenen Widget ohne Namen.

**Nicht hier:** Anstoß durch den Relay bei jedem Wechsel (heute nur mit Status-Mitteilung), Blau über den Relay,
Live-Aktivität/Live-Update, Kontrollzentrum und Schnelleinstellungen.
